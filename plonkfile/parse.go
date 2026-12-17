package plonkfile

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"golang.org/x/text/unicode/norm"
)

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func parse(data []byte, path string) (map[string]cty.Value, error) {
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("variables file exceeds 1 MiB")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("variables file must be UTF-8 without NUL")
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	file, diags := hclsyntax.ParseConfig(data, path, hcl.InitialPos)
	if diags.HasErrors() {
		messages := []string{}
		for _, d := range diags {
			if d.Severity == hcl.DiagError {
				where := path
				if d.Subject != nil {
					where = d.Subject.String()
				}
				messages = append(messages, fmt.Sprintf("%s: %s", where, d.Summary))
			}
		}
		return nil, fmt.Errorf("invalid variables syntax:\n%s", strings.Join(messages, "\n"))
	}
	body := file.Body.(*hclsyntax.Body)
	attributes := map[string]*hclsyntax.Attribute{}
	groups := map[string]bool{}
	var collect func(*hclsyntax.Body, string, int) error
	collect = func(body *hclsyntax.Body, prefix string, depth int) error {
		if depth >= maxDepth && len(body.Blocks) > 0 {
			return fmt.Errorf("variable path exceeds 16 segments")
		}
		for _, name := range slices.Sorted(maps.Keys(body.Attributes)) {
			attr := body.Attributes[name]
			if !validName.MatchString(name) {
				return fmt.Errorf("%s: invalid variable name", attr.NameRange)
			}
			key := prefix + name
			if groups[key] || attributes[key] != nil {
				return fmt.Errorf("%s: duplicate variable or scalar/group conflict", attr.NameRange)
			}
			if err := checkExpression(attr.Expr); err != nil {
				return fmt.Errorf("%s: variable %s: %w", attr.Expr.Range(), key, err)
			}
			attributes[key] = attr
		}
		for _, block := range body.Blocks {
			if len(block.Labels) != 0 || !validName.MatchString(block.Type) {
				return fmt.Errorf("%s: groups require an unlabelled lower-case name", block.DefRange())
			}
			key := prefix + block.Type
			if groups[key] || attributes[key] != nil {
				return fmt.Errorf("%s: duplicate group or scalar/group conflict", block.DefRange())
			}
			groups[key] = true
			if len(groups)+len(attributes) > maxValues {
				return fmt.Errorf("variables file exceeds 1024 values and groups")
			}
			if err := collect(block.Body, key+".", depth+1); err != nil {
				return err
			}
		}
		if len(groups)+len(attributes) > maxValues {
			return fmt.Errorf("variables file exceeds 1024 values and groups")
		}
		return nil
	}
	if err := collect(body, "", 1); err != nil {
		return nil, err
	}
	values := map[string]cty.Value{}
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{
		"file": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "path", Type: cty.String}},
			Type:   function.StaticReturnType(cty.String),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				data, err := readCredential(filepath.Dir(path), args[0].AsString())
				if err != nil {
					return cty.NilVal, credentialReadReason(err)
				}
				defer clear(data)
				text := string(data)
				if strings.HasSuffix(text, "\r\n") {
					text = strings.TrimSuffix(text, "\r\n")
				} else {
					text = strings.TrimSuffix(text, "\n")
				}
				if !norm.NFC.IsNormalString(text) {
					return cty.NilVal, fmt.Errorf("file() credential Unicode would change; use NFC-normalized credentials")
				}
				return cty.StringVal(text), nil
			},
		}),
	}}
	visiting := map[string]bool{}
	var resolve func(string) (cty.Value, error)
	resolve = func(name string) (cty.Value, error) {
		if value, ok := values[name]; ok {
			return value, nil
		}
		attr := attributes[name]
		if attr == nil {
			return cty.NilVal, fmt.Errorf("reference %s must name a scalar in the same variables file", name)
		}
		if visiting[name] {
			return cty.NilVal, fmt.Errorf("cyclic variable reference at %s", name)
		}
		visiting[name] = true
		var value cty.Value
		if ref, ok := attr.Expr.(*hclsyntax.ScopeTraversalExpr); ok {
			target, err := ReferenceName(ref.Traversal)
			if err != nil {
				return cty.NilVal, err
			}
			value, err = resolve(target)
			if err != nil {
				return cty.NilVal, fmt.Errorf("%s: variable %s: %w", attr.Expr.Range(), name, err)
			}
		} else {
			var diags hcl.Diagnostics
			value, diags = attr.Expr.Value(ctx)
			if diags.HasErrors() {
				for _, diag := range diags {
					if call, ok := hcl.DiagnosticExtra[hclsyntax.FunctionCallDiagExtra](diag); ok {
						if err := call.FunctionCallError(); err != nil {
							return cty.NilVal, fmt.Errorf("%s: variable %s: file(): %w", attr.Expr.Range(), name, err)
						}
					}
				}
				return cty.NilVal, fmt.Errorf("%s: variable %s could not evaluate file(); supply a string path", attr.Expr.Range(), name)
			}
		}
		if value.IsNull() || !value.IsWhollyKnown() {
			return cty.NilVal, fmt.Errorf("%s: variable %s must be a string, integer or bool", attr.Expr.Range(), name)
		}
		switch value.Type() {
		case cty.String:
		case cty.Bool:
		case cty.Number:
			if _, accuracy := value.AsBigFloat().Int64(); accuracy != 0 {
				return cty.NilVal, fmt.Errorf("%s: variable %s must be a signed 64-bit integer", attr.Expr.Range(), name)
			}
		default:
			return cty.NilVal, fmt.Errorf("%s: variable %s must be a string, integer or bool", attr.Expr.Range(), name)
		}
		text := textValue(value)
		if len(text) > maxValueSize || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return cty.NilVal, fmt.Errorf("%s: variable %s must be UTF-8 without NUL, at most 64 KiB", attr.Expr.Range(), name)
		}
		values[name] = value
		delete(visiting, name)
		return value, nil
	}
	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		if _, err := resolve(name); err != nil {
			return nil, err
		}
	}
	return values, nil
}

func checkExpression(expr hclsyntax.Expression) error {
	switch e := expr.(type) {
	case *hclsyntax.ScopeTraversalExpr:
		_, err := ReferenceName(e.Traversal)
		return err
	case *hclsyntax.LiteralValueExpr:
		return nil
	case *hclsyntax.TemplateExpr:
		for _, part := range e.Parts {
			if _, ok := part.(*hclsyntax.LiteralValueExpr); !ok {
				return fmt.Errorf("interpolation and template directives are not allowed")
			}
		}
		return nil
	case *hclsyntax.UnaryOpExpr:
		literal, ok := e.Val.(*hclsyntax.LiteralValueExpr)
		if e.Op == hclsyntax.OpNegate && ok && literal.Val.Type() == cty.Number {
			return nil
		}
	case *hclsyntax.FunctionCallExpr:
		if e.Name != "file" {
			return fmt.Errorf("function %s is not available", e.Name)
		}
		if len(e.Args) == 1 && !e.ExpandFinal {
			arg, ok := e.Args[0].(*hclsyntax.TemplateExpr)
			if ok && arg.IsStringLiteral() {
				return nil
			}
		}
		return fmt.Errorf("file() requires one literal path")
	}
	return fmt.Errorf("only literals, unary minus, file() and direct plonk references are allowed")
}

func textValue(v cty.Value) string {
	switch v.Type() {
	case cty.String:
		return v.AsString()
	case cty.Bool:
		return strconv.FormatBool(v.True())
	default:
		n, _ := v.AsBigFloat().Int64()
		return strconv.FormatInt(n, 10)
	}
}

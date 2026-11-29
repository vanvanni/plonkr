package plonkfile

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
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
		for _, d := range diags {
			if d.Severity == hcl.DiagError {
				return nil, fmt.Errorf("%s: invalid variables syntax", d.Subject)
			}
		}
	}
	body := file.Body.(*hclsyntax.Body)
	if len(body.Blocks) > 0 {
		return nil, fmt.Errorf("%s: blocks are reserved; use name = value", body.Blocks[0].DefRange())
	}
	if len(body.Attributes) > maxValues {
		return nil, fmt.Errorf("variables file exceeds 1024 values")
	}
	values := map[string]cty.Value{}
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{
		"file": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "path", Type: cty.String}},
			Type:   function.StaticReturnType(cty.String),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				data, err := readCredential(filepath.Dir(path), args[0].AsString())
				if err != nil {
					return cty.NilVal, fmt.Errorf("file() target is missing or unsafe")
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
	for name, attr := range body.Attributes {
		if !validName.MatchString(name) {
			return nil, fmt.Errorf("%s: invalid variable name", attr.NameRange)
		}
		if err := checkExpression(attr.Expr); err != nil {
			return nil, fmt.Errorf("%s: variable %s: %w", attr.Expr.Range(), name, err)
		}
		value, diags := attr.Expr.Value(ctx)
		if diags.HasErrors() {
			return nil, fmt.Errorf("%s: variable %s: could not read file() target (missing, unsafe, or Unicode would change; credentials must be NFC)", attr.Expr.Range(), name)
		}
		if value.IsNull() || !value.IsWhollyKnown() {
			return nil, fmt.Errorf("%s: variable %s must be a string, integer or bool", attr.Expr.Range(), name)
		}
		switch value.Type() {
		case cty.String:
		case cty.Bool:
		case cty.Number:
			if _, accuracy := value.AsBigFloat().Int64(); accuracy != 0 {
				return nil, fmt.Errorf("%s: variable %s must be a signed 64-bit integer", attr.Expr.Range(), name)
			}
		default:
			return nil, fmt.Errorf("%s: variable %s must be a string, integer or bool", attr.Expr.Range(), name)
		}
		text := textValue(value)
		if len(text) > maxValueSize || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return nil, fmt.Errorf("%s: variable %s must be UTF-8 without NUL, at most 64 KiB", attr.Expr.Range(), name)
		}
		values[name] = value
	}
	return values, nil
}

func checkExpression(expr hclsyntax.Expression) error {
	switch e := expr.(type) {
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
	return fmt.Errorf("only literals, unary minus and file() are allowed")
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

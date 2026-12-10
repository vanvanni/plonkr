package profile

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Locals are immutable expressions owned by one profile, never an include or
// snippet's caller. Dependency order and input provenance are checked once.
type localVariables struct {
	definitions map[string]*hclsyntax.Attribute
	inputs      map[string][]hcl.Traversal
	order       []string
}

func readLocals(body *hclsyntax.Body) (*localVariables, error) {
	locals := &localVariables{
		definitions: map[string]*hclsyntax.Attribute{},
		inputs:      map[string][]hcl.Traversal{},
		order:       []string{},
	}
	seen := false
	for _, block := range body.Blocks {
		if block.Type != "vars" {
			continue
		}
		if seen || len(block.Labels) != 0 || len(block.Body.Blocks) != 0 {
			return nil, fmt.Errorf("%s: vars must be one unlabelled block containing attributes only", block.DefRange())
		}
		seen = true
		locals.definitions = block.Body.Attributes
	}
	if len(locals.definitions) > 1000 {
		return nil, fmt.Errorf("vars exceeds 1000 definitions")
	}
	visiting := map[string]bool{}
	depths := map[string]int{}
	var visit func(string, int) error
	visit = func(name string, depth int) error {
		attr, ok := locals.definitions[name]
		if !ok {
			return fmt.Errorf("unknown local variable vars.%s", name)
		}
		if visiting[name] {
			return fmt.Errorf("%s: local variable dependency cycle at vars.%s", attr.Range(), name)
		}
		if depth >= maxDepth {
			return fmt.Errorf("%s: local variable dependency depth exceeds %d", attr.Range(), maxDepth)
		}
		if _, ok := locals.inputs[name]; ok {
			return nil
		}
		if !argumentName.MatchString(name) {
			return fmt.Errorf("%s: invalid local variable name", attr.Range())
		}
		visiting[name] = true
		depths[name] = 1
		inputs := []hcl.Traversal{}
		for _, traversal := range attr.Expr.Variables() {
			switch traversal.RootName() {
			case "args":
				inputs = append(inputs, traversal)
			case "vars":
				dependency, err := localName(traversal)
				if err != nil {
					return err
				}
				if err := visit(dependency, depth+1); err != nil {
					return err
				}
				inputs = append(inputs, locals.inputs[dependency]...)
				depths[name] = max(depths[name], 1+depths[dependency])
			default:
				return fmt.Errorf("%s: vars values may reference only args inputs and vars values", traversal.SourceRange())
			}
		}
		var callErr error
		hclsyntax.VisitAll(attr.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
			if _, ok := n.(*hclsyntax.FunctionCallExpr); ok {
				callErr = fmt.Errorf("%s: vars values do not permit function calls", attr.Range())
			}
			return nil
		})
		if callErr != nil {
			return callErr
		}
		if depths[name] > maxDepth {
			return fmt.Errorf("%s: local variable dependency depth exceeds %d", attr.Range(), maxDepth)
		}
		unique := map[string]bool{}
		locals.inputs[name] = []hcl.Traversal{}
		for _, traversal := range inputs {
			key := traversal.SourceRange().String()
			if !unique[key] {
				locals.inputs[name] = append(locals.inputs[name], traversal)
				unique[key] = true
			}
		}
		visiting[name] = false
		locals.order = append(locals.order, name)
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(locals.definitions)) {
		if err := visit(name, 0); err != nil {
			return nil, err
		}
	}
	return locals, nil
}

func localName(traversal hcl.Traversal) (string, error) {
	if len(traversal) == 2 {
		if attr, ok := traversal[1].(hcl.TraverseAttr); ok {
			return attr.Name, nil
		}
	}
	return "", fmt.Errorf("%s: use a local variable as vars.NAME", traversal.SourceRange())
}

func (l *localVariables) context(ctx *hcl.EvalContext, names []string) (*hcl.EvalContext, hcl.Diagnostics) {
	required := map[string]bool{}
	var require func(string)
	require = func(name string) {
		if required[name] {
			return
		}
		required[name] = true
		for _, traversal := range l.definitions[name].Expr.Variables() {
			if traversal.RootName() == "vars" {
				dependency, _ := localName(traversal)
				require(dependency)
			}
		}
	}
	for _, name := range names {
		require(name)
	}
	values := map[string]cty.Value{}
	child := ctx.NewChild()
	child.Variables = map[string]cty.Value{}
	for _, name := range l.order {
		if !required[name] {
			continue
		}
		child.Variables["vars"] = cty.ObjectVal(values)
		attr := l.definitions[name]
		v, diags := attr.Expr.Value(child)
		if diags.HasErrors() {
			return nil, diags
		}
		if v.IsNull() || !scalarLocalType(v.Type()) {
			r := attr.Range()
			return nil, hcl.Diagnostics{&hcl.Diagnostic{
				Severity: hcl.DiagError, Summary: "Invalid local variable value",
				Detail: "vars values must be non-null strings, numbers or booleans.", Subject: &r,
			}}
		}
		if v.IsKnown() && v.Type() == cty.String && len(v.AsString()) > maxArgumentSize {
			r := attr.Range()
			return nil, hcl.Diagnostics{&hcl.Diagnostic{
				Severity: hcl.DiagError, Summary: "Local variable exceeds 64 KiB", Subject: &r,
			}}
		}
		values[name] = v
	}
	child.Variables["vars"] = cty.ObjectVal(values)
	return child, nil
}

func scalarLocalType(t cty.Type) bool {
	return t == cty.String || t == cty.Number || t == cty.Bool
}

type localExpression struct {
	hclsyntax.Expression
	locals *localVariables
	names  []string
}

func (e localExpression) Value(ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	child, diags := e.locals.context(ctx, e.names)
	if diags.HasErrors() {
		return cty.DynamicVal, diags
	}
	return e.Expression.Value(child)
}

func (e localExpression) Variables() []hcl.Traversal {
	inputs := []hcl.Traversal{}
	for _, traversal := range e.Expression.Variables() {
		if traversal.RootName() != "vars" {
			inputs = append(inputs, traversal)
			continue
		}
		name, _ := localName(traversal) // Validated before the wrapper is installed.
		inputs = append(inputs, e.locals.inputs[name]...)
	}
	return inputs
}

func (l *localVariables) scope(expr hclsyntax.Expression) (hclsyntax.Expression, error) {
	names := []string{}
	for _, traversal := range expr.Variables() {
		if traversal.RootName() != "vars" {
			continue
		}
		name, err := localName(traversal)
		if err != nil {
			return nil, err
		}
		if _, ok := l.definitions[name]; !ok {
			return nil, fmt.Errorf("%s: unknown local variable vars.%s", traversal.SourceRange(), name)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return expr, nil
	}
	// Structural checks inspect nested function arguments directly (for example
	// run's forwarding map). Give those expressions the same local scope.
	hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		if call, ok := n.(*hclsyntax.FunctionCallExpr); ok {
			for i, arg := range call.Args {
				if _, already := arg.(localExpression); already {
					continue
				}
				argNames := []string{}
				for _, traversal := range arg.Variables() {
					if traversal.RootName() == "vars" {
						name, _ := localName(traversal)
						argNames = append(argNames, name)
					}
				}
				if len(argNames) > 0 {
					call.Args[i] = localExpression{Expression: arg, locals: l, names: argNames}
				}
			}
		}
		return nil
	})
	// Function arguments now carry their own scope. Keep a root function call
	// visible to structural visitors such as run/script discovery.
	names = []string{}
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == "vars" {
			name, _ := localName(traversal)
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return expr, nil
	}
	return localExpression{Expression: expr, locals: l, names: names}, nil
}

func (l *localVariables) scopeBody(body *hclsyntax.Body, inputs bool) error {
	for _, attr := range body.Attributes {
		if inputs {
			for _, traversal := range attr.Expr.Variables() {
				if traversal.RootName() == "vars" {
					return fmt.Errorf("%s: argument declarations cannot reference vars", traversal.SourceRange())
				}
			}
			continue
		}
		var err error
		attr.Expr, err = l.scope(attr.Expr)
		if err != nil {
			return err
		}
	}
	for _, block := range body.Blocks {
		if block.Type == "vars" {
			continue
		}
		if err := l.scopeBody(block.Body, inputs || block.Type == "arguments"); err != nil {
			return err
		}
	}
	return nil
}

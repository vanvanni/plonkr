package profile

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/vanvanni/plonkr/plonkfile"
	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

var environmentToken = regexp.MustCompile(`\$\{?(PLONK_[A-Za-z0-9_]*)`)
var variableName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// EnvironmentNames conservatively scans commands, including quotes and comments.
func EnvironmentNames(command string) []string {
	names := map[string]bool{}
	for _, m := range environmentToken.FindAllStringSubmatch(command, -1) {
		name := strings.TrimPrefix(m[1], "PLONK_")
		if strings.ToUpper(name) != name || !variableName.MatchString(strings.ToLower(name)) {
			names["invalid token $"+m[1]] = true
			continue
		}
		names[strings.ToLower(name)] = true
	}
	return slices.Sorted(maps.Keys(names))
}

func plonkNames(expr hcl.Expression) []string {
	names := map[string]bool{}
	for _, t := range expr.Variables() {
		if t.RootName() == "plonk" {
			if name, err := plonkfile.ReferenceName(t); err == nil {
				names[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// PreparationVariables identifies missing values needed before graph discovery.
// Base is the setup root used for ordinary .plonkr discovery.
type PreparationVariables struct {
	Names []string
	Base  string
}

func (e *PreparationVariables) Error() string {
	return "unresolved profile variables: " + strings.Join(e.Names, ", ")
}

type variableError struct {
	error
	text string
}

func (e variableError) Error() string { return e.text }
func (e variableError) Unwrap() error { return e.error }

func variableRedactor(values map[string]cty.Value) *secret.Redactor {
	r := &secret.Redactor{}
	for _, v := range values {
		r.AddForms(secret.New(variableText(v)))
	}
	return r
}

// Redactor returns an owned mask for preparation errors, help and prompts.
// The caller clears it after writing output.
func (p *Program) Redactor() *secret.Redactor {
	r := variableRedactor(p.variables)
	p.addDerivedSecrets(r, nil)
	return r
}

func addSensitiveValue(r *secret.Redactor, v cty.Value) {
	if v == cty.NilVal || v.IsNull() || !v.IsKnown() {
		return
	}
	switch {
	case v.Type() == cty.String:
		r.AddForms(secret.New(v.AsString()))
	case v.Type() == actionType:
		a := v.EncapsulatedValue().(*action)
		for _, text := range []string{a.step.Text, a.step.Resource, a.flag, a.script} {
			r.AddForms(secret.New(text))
		}
		for _, child := range a.children {
			addSensitiveValue(r, child)
		}
		for _, value := range a.arguments {
			addSensitiveValue(r, value)
		}
	case v.CanIterateElements():
		for it := v.ElementIterator(); it.Next(); {
			_, value := it.Element()
			addSensitiveValue(r, value)
		}
	}
}

func recordExpressionSecrets(r *secret.Redactor, expr hclsyntax.Expression, ctx *hcl.EvalContext) {
	if r == nil {
		return
	}
	hclsyntax.VisitAll(expr, func(node hclsyntax.Node) hcl.Diagnostics {
		if expression, ok := node.(hclsyntax.Expression); ok && len(expression.Variables()) > 0 {
			if value, diags := expression.Value(ctx); !diags.HasErrors() {
				addSensitiveValue(r, value)
			}
		}
		return nil
	})
}

func (p *Program) addDerivedSecrets(r *secret.Redactor, bindings map[string]cty.Value) {
	var walk func(*hclsyntax.Body, *hcl.EvalContext)
	walk = func(body *hclsyntax.Body, ctx *hcl.EvalContext) {
		for _, attr := range body.Attributes {
			if len(plonkNames(attr.Expr)) == 0 && len(p.preparationNames) == 0 {
				continue
			}
			if len(attr.Expr.Variables()) == 0 {
				continue
			}
			eval := ctx.NewChild()
			switch attr.Name {
			case "setup":
				eval.Functions = p.phase(PhaseSetup).Functions
			case "script", "commands":
				eval.Functions = p.phase(PhaseScript).Functions
			}
			recordExpressionSecrets(r, attr.Expr, eval)
		}
		for _, block := range body.Blocks {
			walk(block.Body, ctx)
		}
	}
	for file, doc := range p.documents {
		ctx := unknownArguments(doc.arguments)
		if bound, ok := bindings[file]; ok {
			ctx = argumentContext(bound.AsValueMap())
		}
		walk(doc.body, p.variableContext(ctx))
		// Register literal nested credentials before compilation can fail or emit
		// a task label. This also covers inactive catalogs without reading files.
		for _, b := range doc.body.Blocks {
			if b.Type != "plugin" || len(b.Labels) != 1 {
				continue
			}
			spec, ok := p.plugins.Get(b.Labels[0])
			if !ok {
				continue
			}
			for name, attr := range b.Body.Attributes {
				value, diags := attr.Expr.Value(p.pluginContext(ctx, nil))
				if !diags.HasErrors() {
					registerSecret(r, spec.Settings, name, value)
				}
			}
		}
	}
}

func (p *Program) requirePreparationVariables(expr hcl.Expression) error {
	missing := []string{}
	for _, name := range plonkNames(expr) {
		p.variableNames[name] = true
		p.preparationNames[name] = true
		if _, ok := p.variables[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return &PreparationVariables{Names: missing, Base: p.base}
	}
	return nil
}

// Syntax wrappers preserve source ranges and variable provenance while allowing
// early decoders (includes, defaults and asset paths) to evaluate plonk values.
type variableExpression struct {
	hclsyntax.Expression
	program *Program
}

func (e variableExpression) Value(ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	for current := ctx; current != nil; current = current.Parent() {
		if _, ok := current.Variables["plonk"]; ok {
			return e.Expression.Value(ctx)
		}
	}
	return e.Expression.Value(e.program.variableContext(ctx))
}

func (p *Program) scopeVariables(body *hclsyntax.Body) {
	for _, attr := range body.Attributes {
		if len(plonkNames(attr.Expr)) > 0 {
			attr.Expr = variableExpression{Expression: attr.Expr, program: p}
		}
	}
	for _, block := range body.Blocks {
		p.scopeVariables(block.Body)
	}
}

func (p *Program) variableContext(ctx *hcl.EvalContext) *hcl.EvalContext {
	values := map[string]cty.Value{}
	for name := range p.variableNames {
		values[name] = cty.StringVal("[unresolved]")
	}
	maps.Copy(values, p.variables)
	object, err := plonkfile.Object(values)
	if err != nil {
		// Conflicting profile references are diagnosed before this context is used.
		object = cty.EmptyObjectVal
	}
	child := ctx.NewChild()
	child.Variables = map[string]cty.Value{"plonk": object}
	return child
}

func variableText(v cty.Value) string {
	switch v.Type() {
	case cty.String:
		return v.AsString()
	case cty.Bool:
		return strconv.FormatBool(v.True())
	case cty.Number:
		return v.AsBigFloat().Text('f', 0)
	}
	return ""
}

// BaseDirectory is the single trusted discovery directory for this graph.
func (p *Program) BaseDirectory() string { return p.base }

// VariableNeeds resolves arguments and expands commands without configuring plugins.
// Disabled steps and bypassed tasks never require variables.
func (p *Program) VariableNeeds(args map[string]cty.Value, flags, bypass map[string]bool) ([]string, []string, error) {
	plan, err := p.bind(args, false)
	if err != nil {
		return nil, nil, err
	}
	return p.variableNeeds(plan, flags, bypass)
}

func (p *Program) variableNeeds(plan *Plan, flags, bypass map[string]bool) ([]string, []string, error) {
	names := map[string]bool{}
	var reports []string
	plugins := map[string]bool{}
	add := func(ns []string, destination string) {
		for _, n := range ns {
			names[n] = true
			reports = append(reports, n+" -> "+destination)
		}
	}
	add(slices.Sorted(maps.Keys(p.preparationNames)), "profile values")
	for _, t := range plan.Tasks {
		if t.Bypass || bypass[t.Name] {
			continue
		}
		add(EnvironmentNames(strings.Join(t.Lock.Eval, "\n")), "lock "+strconv.Quote(t.Name))
		for _, step := range t.Steps {
			if len(step.MissingFlags(flags)) > 0 {
				continue
			}
			if step.Op == OpShell {
				add(EnvironmentNames(step.Text), "step "+strconv.Quote(t.Name))
			}
			if step.Op == OpUnit {
				add(plan.Units[step.Resource].Variables, "unit "+step.Resource)
			}
			if step.Op == OpSSHConnect {
				add(step.Connection.Variables, "ssh_connect identity_file")
			}
			pn, rn := step.Plugin, step.Resource
			if step.Op == OpSSHConnect && step.Connection.Source != "" {
				pn, rn, _ = strings.Cut(step.Connection.Source, ".")
			}
			if pn != "" {
				plugins[pn] = true
				if entry, ok := plan.definitionBlocks[pn][rn]; ok {
					for _, a := range entry.block.Body.Attributes {
						add(plonkNames(a.Expr), "plugin "+pn+"."+rn)
					}
				}
			}
		}
	}
	for _, doc := range p.documents {
		for _, b := range doc.pluginBlocks {
			if b.Type == "plugin" && plugins[b.Labels[0]] {
				for _, a := range b.Body.Attributes {
					add(plonkNames(a.Expr), "plugin "+b.Labels[0])
				}
			}
		}
	}
	for name := range names {
		if strings.HasPrefix(name, "invalid token $") {
			return nil, nil, fmt.Errorf("%s: use $PLONK_ followed by the upper-case variable name", name)
		}
	}
	slices.Sort(reports)
	reports = slices.Compact(reports)
	return slices.Sorted(maps.Keys(names)), reports, nil
}

// BindVariables binds controller values without mutating the reusable program.
func (p *Program) BindVariables(args, values map[string]cty.Value, selection ...map[string]bool) (*Plan, error) {
	namespace := map[string]cty.Value{}
	for name := range p.variableNames {
		namespace[name] = cty.StringVal("[unresolved]")
	}
	maps.Copy(namespace, values)
	if _, err := plonkfile.Object(namespace); err != nil {
		return nil, err
	}
	copy := *p
	copy.variables = maps.Clone(values)
	if len(p.preparationNames) > 0 && !maps.EqualFunc(p.variables, values, cty.Value.RawEquals) {
		prepared, err := PrepareWithVariables(p.source, p.entry, p.base, values, p.plugins)
		if err != nil {
			return nil, err
		}
		prepared.entryName = p.entryName
		copy = *prepared
	}
	if len(selection) == 2 {
		copy.selectedFlags = selection[0]
		copy.selectedBypass = selection[1]
	}
	return copy.Bind(args)
}

// CheckVariables checks transport limits before keys, logs or SSH are touched.
func (p *Plan) CheckVariables(flags, bypass map[string]bool, tty bool) error {
	if tty && p.ProtectCommands {
		return fmt.Errorf("profiles with interpolated .plonkr values cannot use --tty")
	}
	check := func(command, label string) error {
		size := 0
		names := EnvironmentNames(command)
		if len(names) > 0 && tty {
			return fmt.Errorf("%s needs variables and cannot use --tty", label)
		}
		for _, n := range names {
			v, ok := p.Variables[n]
			if !ok {
				return fmt.Errorf("%s: missing variable %q", label, n)
			}
			size += len(v.Reveal())
		}
		if size > 128<<10 {
			return fmt.Errorf("%s: variables exceed 128 KiB", label)
		}
		return nil
	}
	for _, t := range p.Tasks {
		if t.Bypass || bypass[t.Name] {
			continue
		}
		for _, command := range t.Lock.Eval {
			if err := check(command, "lock "+t.Name); err != nil {
				return err
			}
		}
		for _, s := range t.Steps {
			if s.Op == OpShell && len(s.MissingFlags(flags)) == 0 {
				if err := check(s.Text, "step "+t.Name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sensitivePluginAttributes(b *hclsyntax.Block) []string {
	var names []string
	for n, a := range b.Body.Attributes {
		sensitive := len(plonkNames(a.Expr)) > 0
		hclsyntax.VisitAll(a.Expr, func(node hclsyntax.Node) hcl.Diagnostics {
			if call, ok := node.(*hclsyntax.FunctionCallExpr); ok && call.Name == "read_file" {
				sensitive = true
			}
			return nil
		})
		if sensitive {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}

func (p *Program) checkVariableLocations(body *hclsyntax.Body, blockType string) error {
	_, provider := p.plugins.Get(blockType)
	for name, a := range body.Attributes {
		for _, traversal := range a.Expr.Variables() {
			if traversal.RootName() == "plonk" {
				if _, err := plonkfile.ReferenceName(traversal); err != nil {
					return fmt.Errorf("%s: %w", traversal.SourceRange(), err)
				}
			}
		}
		for _, n := range plonkNames(a.Expr) {
			p.variableNames[n] = true
		}
		deferred := (blockType == "unit" && name == "vars") ||
			(blockType == "ssh_connect" && name == "identity_file") ||
			((provider || blockType == "plugin") && name != "action" && name != "ensure")
		if !deferred {
			if err := p.requirePreparationVariables(a.Expr); err != nil {
				if _, pending := err.(*PreparationVariables); !pending {
					return err
				}
			}
		}
	}
	for _, b := range body.Blocks {
		if err := p.checkVariableLocations(b.Body, b.Type); err != nil {
			if _, pending := err.(*PreparationVariables); !pending {
				return err
			}
		}
	}
	values := map[string]cty.Value{}
	for name := range p.variableNames {
		values[name] = cty.StringVal("[unresolved]")
	}
	if _, err := plonkfile.Object(values); err != nil {
		return err
	}
	missing := []string{}
	for _, name := range slices.Sorted(maps.Keys(p.preparationNames)) {
		if _, ok := p.variables[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return &PreparationVariables{Names: missing, Base: p.base}
	}
	return nil
}

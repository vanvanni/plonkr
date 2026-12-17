package profile

import (
	"fmt"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/zclconf/go-cty/cty"
)

func checkDefinitionLabel(expr hclsyntax.Expression, arguments []Argument) error {
	ctx := unknownArguments(arguments)
	for _, traversal := range expr.Variables() {
		if traversal.RootName() != "args" {
			return fmt.Errorf("%s: definition names may reference only declared args inputs", traversal.SourceRange())
		}
		if _, diags := traversal.TraverseAbs(ctx); diags.HasErrors() {
			return detailedDiagnostics{diags}
		}
	}
	var err error
	hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		if _, ok := n.(*hclsyntax.FunctionCallExpr); ok {
			err = fmt.Errorf("%s: definition names do not permit function calls", expr.Range())
		}
		return nil
	})
	return err
}

// Resolve every name after includes have their own effective arguments, before
// selecting active work or configuring any provider. Keep the Program reusable.
func (p *Program) bindDefinitionNames(bindings map[string]cty.Value) (map[string]map[string]pluginBlock, error) {
	definitions := map[string]map[string]pluginBlock{}
	for _, entry := range p.definitions {
		name := entry.block.Labels[0]
		if entry.label != nil {
			v, diags := entry.label.Value(argumentContext(bindings[entry.file].AsValueMap()))
			if diags.HasErrors() {
				return nil, fmt.Errorf("resolve %s definition name: %w", entry.provider, detailedDiagnostics{diags})
			}
			if !isType(v, cty.String) || !plugin.Label.MatchString(v.AsString()) {
				return nil, fmt.Errorf("%s: resolved definition name must match %s", entry.label.Range(), plugin.Label.String())
			}
			name = v.AsString()
		}
		if definitions[entry.provider] == nil {
			definitions[entry.provider] = map[string]pluginBlock{}
		}
		if previous, exists := definitions[entry.provider][name]; exists {
			return nil, fmt.Errorf("%s: duplicate %s definition %q (first at %s)",
				entry.block.DefRange(), entry.provider, name, previous.block.DefRange())
		}
		definitions[entry.provider][name] = entry
	}
	return definitions, nil
}

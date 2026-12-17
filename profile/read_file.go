package profile

import (
	"fmt"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/vanvanni/plonkr/plonkfile"
	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

// A nil redactor checks expressions without opening their file targets. Active
// plugin binding supplies the plan redactor and registers every file value.
func (p *Program) pluginContext(ctx *hcl.EvalContext, redactor *secret.Redactor) *hcl.EvalContext {
	child := p.variableContext(ctx)
	child.Functions = map[string]function.Function{
		"read_file": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "path", Type: cty.String}},
			Type:   function.StaticReturnType(cty.String),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				if redactor == nil {
					return cty.UnknownVal(cty.String), nil
				}
				path := args[0].AsString()
				text, err := plonkfile.ReadTextFile(p.base, path)
				if err != nil {
					target := fmt.Sprintf("read_file(%q)", redactor.Text(path))
					if !filepath.IsAbs(path) {
						target += fmt.Sprintf(" relative to setup root %q", redactor.Text(p.base))
					}
					return cty.NilVal, fmt.Errorf("%s: %s", target, redactor.Text(err.Error()))
				}
				redactor.AddForms(secret.New(text))
				return cty.StringVal(text), nil
			},
		}),
	}
	return child
}

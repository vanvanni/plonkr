package profile

import (
	"fmt"
	"maps"

	"github.com/hashicorp/hcl/v2"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/zclconf/go-cty/cty"
)

// Inline calls carry typed values until plugin binding; evaluating HCL never
// executes SQL. The ordinary plugin executor owns all remote work.
type pluginCall struct {
	action string
	values map[string]cty.Value
}

func mariaDBStep(operation string, values map[string]cty.Value) Step {
	return Step{
		Op: OpPlugin, Plugin: "mariadb", Phase: PhaseSetup, RequiresTarget: true,
		Text: "mariadb " + operation,
		call: &pluginCall{action: operation, values: values},
	}
}

func addMariaDBFunctions(ctx *hcl.EvalContext, phase Phase) {
	ctx.Functions["mariadb_create_database"] = actionFunction(1, false, func(args []cty.Value) (action, error) {
		v := args[0]
		if v.IsNull() || !v.Type().IsObjectType() {
			return action{}, fmt.Errorf("mariadb_create_database requires an object with name and optional charset/collation")
		}
		values := v.AsValueMap()
		if _, ok := values["name"]; !ok {
			return action{}, fmt.Errorf("mariadb_create_database requires name")
		}
		for key := range values {
			if key != "name" && key != "charset" && key != "collation" {
				return action{}, fmt.Errorf("mariadb_create_database has an unsupported attribute")
			}
		}
		values["database"] = values["name"]
		delete(values, "name")
		return action{step: mariaDBStep("database", values)}, nil
	})
	ctx.Functions["mariadb_create_users"] = actionFunction(0, false, func([]cty.Value) (action, error) {
		return action{step: mariaDBStep("users", map[string]cty.Value{})}, nil
	})
	ctx.Functions["mariadb_create_user"] = actionFunction(1, true, func(args []cty.Value) (action, error) {
		if len(args) > 2 || !isType(args[0], cty.String) {
			return action{}, fmt.Errorf("mariadb_create_user requires a user name and optional host")
		}
		values := map[string]cty.Value{"user": args[0]}
		if len(args) == 2 {
			if !isType(args[1], cty.String) {
				return action{}, fmt.Errorf("mariadb_create_user host must be a string")
			}
			values["host"] = args[1]
		}
		return action{step: mariaDBStep("users", values)}, nil
	})
	if phase != PhaseScript {
		for _, name := range []string{"mariadb_create_database", "mariadb_create_users", "mariadb_create_user"} {
			ctx.Functions[name] = wrongPhase(name, PhaseScript, phase)
		}
	}
}

func (p *Program) bindMariaDBCall(plan *Plan, step *Step, settings map[string]cty.Value, task, index int) error {
	if plan.PluginSessions["mariadb"] == nil {
		return fmt.Errorf("add plugin \"mariadb\" { … } to load this plugin")
	}
	spec, _ := p.plugins.Get("mariadb")
	info, ok := spec.Action(step.call.action)
	if !ok {
		return fmt.Errorf("MariaDB inline operation is unavailable")
	}
	values := maps.Clone(step.call.values)
	if step.call.action == "users" {
		users, ok := settings["users"]
		if !ok {
			return fmt.Errorf("declare users in plugin \"mariadb\" before calling mariadb_create_user(s)")
		}
		values["users"] = users
	}
	for name, value := range values {
		registerSecret(plan.Secrets, info.Attributes, name, value)
	}
	value, err := info.Decode(plugin.NewDecoder("mariadb", values, info.Attributes, plan.Secrets))
	if err != nil {
		return fmt.Errorf("MariaDB %s: %w", info.Name, err)
	}
	if plan.Definitions["mariadb"] == nil {
		plan.Definitions["mariadb"] = map[string]Definition{}
	}
	step.Resource = fmt.Sprintf("@inline-%d-%d", task, index)
	plan.Definitions["mariadb"][step.Resource] = Definition{Action: info.Name, Value: value}
	step.Text = "mariadb " + info.Name
	// Drop the unredacted input object once the provider has decoded it.
	step.call = nil
	return nil
}

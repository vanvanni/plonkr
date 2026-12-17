package profile

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/vanvanni/plonkr/plonkfile"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

// Definition is a bound plugin call. Value never appears in plans or journals.
type Definition struct {
	Sensitive []string
	Action    string
	Absent    bool
	Value     any
	Range     hcl.Range
}
type pluginBlock struct {
	block    *hclsyntax.Block
	file     string
	provider string
	label    hclsyntax.Expression
	action   plugin.ActionInfo
	absent   bool
}

func (p *Program) phase(phase Phase) *hcl.EvalContext {
	base := phaseContext(phase)
	base.Functions = maps.Clone(base.Functions)
	for _, name := range p.plugins.Names() {
		spec, _ := p.plugins.Get(name)
		if phase != PhaseSetup {
			base.Functions[name] = wrongPhase(name, PhaseSetup, phase)
			continue
		}
		base.Functions[name] = actionFunction(1, true, func(values []cty.Value) (action, error) {
			children := []cty.Value{}
			for _, v := range values {
				if !isType(v, cty.String) || !plugin.Label.MatchString(v.AsString()) {
					return action{}, fmt.Errorf("%s requires definition names", name)
				}
				a := action{step: Step{Op: OpPlugin, Plugin: name, Resource: v.AsString(), Text: name + " " + v.AsString(), RequiresTarget: spec.RequiresTarget}}
				children = append(children, cty.CapsuleVal(actionType, &a))
			}
			return action{children: children}, nil
		})
	}
	if _, ok := p.plugins.Get("mariadb"); ok {
		addMariaDBFunctions(base, phase)
	}
	return base
}

func (p *Program) checkPlugins() error {
	loaded := map[string]bool{}
	p.definitions = []pluginBlock{}
	staticNames := map[string]map[string]pluginBlock{}
	for _, file := range slices.Sorted(maps.Keys(p.documents)) {
		doc := p.documents[file]
		for _, b := range doc.pluginBlocks {
			name := b.Type
			settings := name == "plugin"
			if len(b.Labels) != 1 {
				return fmt.Errorf("%s: plugin blocks need one label", b.DefRange())
			}
			if settings {
				name = b.Labels[0]
			}
			spec, ok := p.plugins.Get(name)
			if !ok {
				return fmt.Errorf("%s: unknown plugin %q (compiled in: %v)", b.DefRange(), name, p.plugins.Names())
			}
			attrs := spec.Settings
			entry := pluginBlock{block: b, file: file, provider: name}
			if settings {
				loaded[name] = true
			} else {
				entry.label = doc.definitionLabels[b.LabelRanges[0].Start.Byte]
				label := b.Labels[0]
				if entry.label != nil {
					if err := checkDefinitionLabel(entry.label, doc.arguments); err != nil {
						return err
					}
					v, diags := entry.label.Value(unknownArguments(doc.arguments))
					if diags.HasErrors() {
						return fmt.Errorf("invalid %s definition name template: %w", name, detailedDiagnostics{diags})
					}
					label = ""
					if v.IsKnown() && !v.IsNull() && v.Type() == cty.String {
						label = v.AsString()
						if !plugin.Label.MatchString(label) {
							return fmt.Errorf("%s: invalid definition name", entry.label.Range())
						}
					}
				} else if !plugin.Label.MatchString(label) {
					return fmt.Errorf("%s: invalid definition name", b.DefRange())
				}
				action, err := staticPluginString(b, "action", "")
				if err != nil {
					return err
				}
				info, ok := spec.Action(action)
				if !ok {
					return fmt.Errorf("%s: unknown %s action %q (valid: %v)", b.DefRange(), name, action, spec.ActionNames())
				}
				entry.action = info
				attrs = info.Attributes
				ensure, err := staticPluginString(b, "ensure", "present")
				if err != nil {
					return err
				}
				if (b.Body.Attributes["ensure"] != nil && !info.Object) || (ensure != "present" && ensure != "absent") {
					return fmt.Errorf("%s: ensure must be present or absent on an object", b.DefRange())
				}
				entry.absent = ensure == "absent"
				if staticNames[name] == nil {
					staticNames[name] = map[string]pluginBlock{}
				}
				if label != "" {
					if previous, exists := staticNames[name][label]; exists {
						return fmt.Errorf("%s: duplicate %s definition %q (first at %s)", b.DefRange(), name, label, previous.block.DefRange())
					}
					staticNames[name][label] = entry
				}
				p.definitions = append(p.definitions, entry)
			}
			schema := hcl.BodySchema{}
			for _, a := range attrs {
				schema.Attributes = append(schema.Attributes, hcl.AttributeSchema{Name: a.Name, Required: a.Required && !settings})
			}
			if !settings {
				schema.Attributes = append(schema.Attributes, hcl.AttributeSchema{Name: "action", Required: true}, hcl.AttributeSchema{Name: "ensure"})
			}
			if _, diags := b.Body.Content(&schema); diags.HasErrors() {
				return fmt.Errorf("invalid %s block: %w", name, detailedDiagnostics{diags})
			}
			for _, a := range attrs {
				attr := b.Body.Attributes[a.Name]
				if attr == nil {
					continue
				}
				if a.Static {
					if _, diags := attr.Expr.Value(nil); diags.HasErrors() {
						return fmt.Errorf("%s must be static: %w", a.Name, detailedDiagnostics{diags})
					}
				}
				invalidCall := false
				hclsyntax.VisitAll(attr.Expr, func(n hclsyntax.Node) hcl.Diagnostics {
					if call, ok := n.(*hclsyntax.FunctionCallExpr); ok && call.Name != "shellquote" && call.Name != "read_file" {
						invalidCall = true
					}
					return nil
				})
				if invalidCall {
					return fmt.Errorf("%s: plugin attributes permit only shellquote() and read_file()", attr.Range())
				}
				ctx := p.pluginContext(unknownArguments(doc.arguments), nil)
				unknown := map[string]cty.Value{}
				for name := range p.variableNames {
					unknown[name] = cty.DynamicVal
				}
				object, err := plonkfile.Object(unknown)
				if err != nil {
					return err
				}
				ctx.Variables["plonk"] = object
				if err := p.checkExpression(nil, attr.Expr, ctx, nil); err != nil {
					return fmt.Errorf("%s: invalid plugin attribute %s: %w", attr.Range(), a.Name, err)
				}
				if _, diags := attr.Expr.Value(ctx); diags.HasErrors() {
					return fmt.Errorf("%s: invalid plugin attribute %s: %s", attr.Range(), a.Name, pluginDiagnostic(diags))
				}
			}
		}
	}
	for _, entry := range p.definitions {
		name := entry.provider
		if !loaded[name] {
			return fmt.Errorf("%s: %s definitions need plugin %q loaded with plugin %q { … }", entry.block.DefRange(), name, name, name)
		}
	}
	var callErr error
	checkCall := func(n hclsyntax.Node) hcl.Diagnostics {
		if call, ok := n.(*hclsyntax.FunctionCallExpr); ok {
			name := call.Name
			if name == "mariadb_create_database" || name == "mariadb_create_users" || name == "mariadb_create_user" {
				name = "mariadb"
			}
			if _, known := p.plugins.Get(name); known && !loaded[name] && callErr == nil {
				callErr = fmt.Errorf("%s: call needs plugin %q loaded with plugin %q { … }", call.Range(), name, name)
			}
		}
		if b, ok := n.(*hclsyntax.Block); ok && b.Type == "mariadb_connect" && !loaded["mariadb"] && callErr == nil {
			callErr = fmt.Errorf("%s: mariadb_connect needs plugin \"mariadb\" loaded", b.DefRange())
		}
		return nil
	}
	for _, file := range slices.Sorted(maps.Keys(p.documents)) {
		hclsyntax.VisitAll(p.documents[file].stripped(), checkCall)
		if callErr != nil {
			return callErr
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.snippets)) {
		hclsyntax.VisitAll(p.snippets[name].expression.(hclsyntax.Expression), checkCall)
		if callErr != nil {
			return callErr
		}
	}
	return nil
}
func staticPluginString(b *hclsyntax.Block, name, fallback string) (string, error) {
	a := b.Body.Attributes[name]
	if a == nil {
		if name == "action" {
			return "", fmt.Errorf("%s: action is required", b.DefRange())
		}
		return fallback, nil
	}
	v, diags := a.Expr.Value(nil)
	if diags.HasErrors() || !isType(v, cty.String) {
		return "", fmt.Errorf("%s: %s must be a static string", a.Range(), name)
	}
	return v.AsString(), nil
}

func (p *Program) bindPlugins(plan *Plan, bindings map[string]cty.Value) (result error) {
	plan.Definitions = map[string]map[string]Definition{}
	plan.PluginSessions = map[string]*plugin.Session{}
	if plan.Secrets == nil {
		plan.Secrets = &secret.Redactor{}
	}
	for _, v := range p.variables {
		plan.Secrets.AddForms(secret.New(variableText(v)))
	}
	p.addDerivedSecrets(plan.Secrets, bindings)
	// Register inline sensitive values even in inactive work: they may also occur
	// in profile labels or summaries, without configuring an unused provider.
	for file, doc := range p.documents {
		for _, b := range doc.pluginBlocks {
			name := b.Type
			var attrs []plugin.Attribute
			if name == "plugin" {
				name = b.Labels[0]
				spec, _ := p.plugins.Get(name)
				attrs = spec.Settings
			} else {
				action, _ := staticPluginString(b, "action", "")
				spec, _ := p.plugins.Get(name)
				info, _ := spec.Action(action)
				attrs = info.Attributes
			}
			for n, a := range b.Body.Attributes {
				v, diags := a.Expr.Value(p.pluginContext(argumentContext(bindings[file].AsValueMap()), nil))
				if !diags.HasErrors() {
					registerSecret(plan.Secrets, attrs, n, v)
				}
			}
		}
	}
	fail := true
	defer func() {
		if fail {
			if result != nil {
				result = variableError{result, plan.Secrets.Text(result.Error())}
			}
			plan.ClosePlugins()
		}
	}()
	active := map[string]bool{}
	for _, t := range plan.Tasks {
		if t.Bypass || p.selectedBypass[t.Name] {
			continue
		}
		for _, s := range t.Steps {
			if len(s.MissingFlags(p.selectedFlags)) > 0 {
				continue
			}
			if s.Plugin != "" {
				active[s.Plugin] = true
			}
			if s.Op == OpSSHConnect && s.Connection.Source != "" {
				n, _, _ := strings.Cut(s.Connection.Source, ".")
				active[n] = true
			}
		}
	}
	// Settings are merged after every document's effective arguments are known.
	settings := map[string]map[string]cty.Value{}
	for _, file := range slices.Sorted(maps.Keys(p.documents)) {
		for _, b := range p.documents[file].pluginBlocks {
			if b.Type != "plugin" {
				continue
			}
			name := b.Labels[0]
			if !active[name] {
				continue
			}
			if settings[name] == nil {
				settings[name] = map[string]cty.Value{}
			}
			spec, _ := p.plugins.Get(name)
			for n, a := range b.Body.Attributes {
				v, diags := a.Expr.Value(p.pluginContext(argumentContext(bindings[file].AsValueMap()), plan.Secrets))
				if err := pluginValueError(v, diags); err != nil {
					return fmt.Errorf("%s: invalid plugin %s setting %s: %w", a.Range(), name, n, err)
				}
				if prev, ok := settings[name][n]; ok && !prev.RawEquals(v) {
					return fmt.Errorf("%s: conflicting plugin %s setting %s", a.Range(), name, n)
				}
				settings[name][n] = v
				registerSecret(plan.Secrets, spec.Settings, n, v)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		spec, _ := p.plugins.Get(name)
		for _, a := range spec.Settings {
			if _, ok := settings[name][a.Name]; a.Required && !ok {
				return fmt.Errorf("plugin %s setting %s is required; set it in plugin %q", name, a.Name, name)
			}
		}
		session, err := spec.Configure(plugin.NewDecoder(name, settings[name], spec.Settings, plan.Secrets))
		if err != nil {
			return fmt.Errorf("configure plugin %s: %s", name, plan.Secrets.Text(err.Error()))
		}
		plan.PluginSessions[name] = session
	}
	for ti := range plan.Tasks {
		if plan.Tasks[ti].Bypass || p.selectedBypass[plan.Tasks[ti].Name] {
			continue
		}
		for si := range plan.Tasks[ti].Steps {
			step := &plan.Tasks[ti].Steps[si]
			if len(step.MissingFlags(p.selectedFlags)) > 0 {
				continue
			}
			if step.Op != OpPlugin && !(step.Op == OpSSHConnect && step.Connection.Source != "") {
				continue
			}
			if step.call != nil {
				if err := p.bindMariaDBCall(plan, step, settings["mariadb"], ti, si); err != nil {
					return err
				}
				continue
			}
			if step.Op == OpSSHConnect {
				step.Plugin, step.Resource, _ = strings.Cut(step.Connection.Source, ".")
				entry, ok := plan.definitionBlocks[step.Plugin][step.Resource]
				if !ok || !entry.action.SSH {
					return fmt.Errorf("SSH source %q must name a definition that supports SSH discovery", step.Connection.Source)
				}
				if entry.absent {
					return fmt.Errorf("SSH source %q is marked absent", step.Connection.Source)
				}
			}
			entry, ok := plan.definitionBlocks[step.Plugin][step.Resource]
			if !ok {
				return fmt.Errorf("unknown %s definition %q (valid: %v)", step.Plugin, step.Resource, slices.Sorted(maps.Keys(plan.definitionBlocks[step.Plugin])))
			}
			if plan.PluginSessions[step.Plugin] == nil {
				return fmt.Errorf("add plugin %q { … } to load this plugin", step.Plugin)
			}
			if plan.Definitions[step.Plugin] == nil {
				plan.Definitions[step.Plugin] = map[string]Definition{}
			}
			if step.Op == OpPlugin {
				step.Text = step.Plugin + " " + step.Resource + " (" + entry.action.Name + ")"
			}
			if _, ok := plan.Definitions[step.Plugin][step.Resource]; ok {
				continue
			}
			values := map[string]cty.Value{}
			for n, a := range entry.block.Body.Attributes {
				if n == "action" || n == "ensure" {
					continue
				}
				v, diags := a.Expr.Value(p.pluginContext(argumentContext(bindings[entry.file].AsValueMap()), plan.Secrets))
				if err := pluginValueError(v, diags); err != nil {
					return fmt.Errorf("%s: invalid plugin attribute %s: %w", a.Range(), n, err)
				}
				values[n] = v
				registerSecret(plan.Secrets, entry.action.Attributes, n, v)
			}
			v, err := entry.action.Decode(plugin.NewDecoder(step.Resource, values, entry.action.Attributes, plan.Secrets))
			if err != nil {
				return fmt.Errorf("%s: invalid %s definition %q for %s: %s", entry.block.DefRange(), step.Plugin, step.Resource, entry.action.Name, plan.Secrets.Text(err.Error()))
			}
			plan.Definitions[step.Plugin][step.Resource] = Definition{Action: entry.action.Name, Absent: entry.absent, Value: v, Range: entry.block.DefRange(), Sensitive: sensitivePluginAttributes(entry.block)}
		}
	}
	fail = false
	return nil
}
func pluginValueError(value cty.Value, diags hcl.Diagnostics) error {
	if diags.HasErrors() {
		return errors.New(pluginDiagnostic(diags))
	}
	if !value.IsWhollyKnown() {
		return errors.New("expression could not be fully resolved")
	}
	if value.IsNull() {
		return errors.New("expression resolved to null")
	}
	return nil
}

func pluginDiagnostic(diags hcl.Diagnostics) string {
	for _, diag := range diags {
		if diag.Severity != hcl.DiagError {
			continue
		}
		if call, ok := hcl.DiagnosticExtra[hclsyntax.FunctionCallDiagExtra](diag); ok && call.CalledFunctionName() == "read_file" {
			if err := call.FunctionCallError(); err != nil {
				message := err.Error()
				if diag.Expression != nil {
					if names := plonkNames(diag.Expression); len(names) > 0 {
						message += ". Check plonk." + strings.Join(names, ", plonk.")
					}
				}
				return message
			}
		}
	}
	return detailedDiagnostics{diags}.Error()
}

func registerSecret(r *secret.Redactor, attrs []plugin.Attribute, name string, v cty.Value) {
	for _, a := range attrs {
		if a.Name != name {
			continue
		}
		if a.Sensitive && isType(v, cty.String) {
			r.AddForms(secret.New(v.AsString()))
		}
		if len(a.Members) > 0 && v.IsKnown() && !v.IsNull() && v.CanIterateElements() {
			for it := v.ElementIterator(); it.Next(); {
				_, item := it.Element()
				if item.IsKnown() && !item.IsNull() && item.Type().IsObjectType() {
					for member, value := range item.AsValueMap() {
						registerSecret(r, a.Members, member, value)
					}
				}
			}
		}
	}
}
func (p *Plan) ClosePlugins() error {
	if p == nil {
		return nil
	}
	err := p.CloseConnections()
	for _, v := range p.Variables {
		v.Clear()
	}
	p.Secrets.Clear()
	return err
}

// CloseConnections leaves redaction active until final summaries are written.
func (p *Plan) CloseConnections() error {
	if p == nil {
		return nil
	}
	var err error
	for _, n := range slices.Sorted(maps.Keys(p.PluginSessions)) {
		err = errors.Join(err, p.PluginSessions[n].Close())
	}
	if err != nil {
		err = errors.New(p.Secrets.Text(err.Error()))
	}
	return err
}

// NeedsTarget includes disabled work: adding flags later must not change grammar.
func (p *Plan) NeedsTarget() bool {
	if p.HasSSHConnect() {
		return false
	}
	for _, t := range p.Tasks {
		if taskNeedsSSH(t) {
			return true
		}
	}
	return false
}

package profile

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/vanvanni/plonkr/plonkfile"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

// Program is a parsed, structurally checked profile graph. Bind resolves its inputs
// into a fully validated Plan. Sources are read once per preparation.
type Program struct {
	source           []byte
	preparationNames map[string]bool
	layout           assetLayout
	scripts          map[string]string
	variableNames    map[string]bool
	selectedFlags    map[string]bool
	selectedBypass   map[string]bool
	variables        map[string]cty.Value
	plugins          plugin.Set
	definitions      []pluginBlock
	base             string
	entry            string
	entryName        string
	documents        map[string]*profileDocument
	profileFiles     map[string]string
	snippets         map[string]snippet
	flags            map[string]bool
	snippetDepth     map[string]int
}

type profileDocument struct {
	locals           *localVariables
	definitionLabels map[int]hclsyntax.Expression
	pluginBlocks     []*hclsyntax.Block
	body             *hclsyntax.Body
	arguments        []Argument
	includes         []profileInclude
}

type profileInclude struct {
	name      string
	arguments hcl.Expression
}

// Arguments returns the selected profile's inputs in declaration order.
func (p *Program) Arguments() []Argument { return slices.Clone(p.documents[p.entry].arguments) }

// FlagNames returns the static flags discovered across the referenced graph.
func (p *Program) FlagNames() []string { return slices.Sorted(maps.Keys(p.flags)) }

// Prepare parses a profile and checks all referenced argument contracts without
// requiring answers. File references remain confined beneath base.
func Prepare(source []byte, filename, base string, sets ...plugin.Set) (*Program, error) {
	return PrepareWithVariables(source, filename, base, nil, sets...)
}

// PrepareWithVariables resolves values needed to discover the profile graph and
// its argument and flag contracts. It performs no external operations.
func PrepareWithVariables(
	source []byte, filename, base string, values map[string]cty.Value, sets ...plugin.Set,
) (_ *Program, err error) {
	var p *Program
	r := variableRedactor(values)
	defer r.Clear()
	defer func() {
		if err != nil {
			if p != nil {
				p.addDerivedSecrets(r, nil)
			}
			err = variableError{err, r.Text(err.Error())}
		}
	}()
	filename = filepath.Clean(filename)
	if protectedMetadata(filepath.Base(filename)) {
		return nil, fmt.Errorf("refusing Syncthing metadata path")
	}
	p = &Program{
		variableNames: map[string]bool{}, base: base, entry: filename,
		documents: map[string]*profileDocument{}, profileFiles: map[string]string{},
		flags: map[string]bool{}, snippetDepth: map[string]int{},
	}
	p.source = slices.Clone(source)
	p.variables = maps.Clone(values)
	p.preparationNames = map[string]bool{}
	if len(sets) > 0 {
		p.plugins = sets[0]
	}
	p.layout = defaultLayout()
	p.scripts = map[string]string{}
	l := profileLoader{base: base, program: p}
	defer l.close()
	if err := p.readDocument(&l, source, filename, nil); err != nil {
		return nil, err
	}
	if err := p.checkPlugins(); err != nil {
		return nil, err
	}
	return p, nil
}

func protectedMetadata(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, ".stfolder") || strings.HasPrefix(name, ".stignore") ||
		strings.HasPrefix(name, ".stversions") || strings.HasPrefix(name, ".syncthing") ||
		strings.HasPrefix(name, "~syncthing~") || strings.Contains(name, ".sync-conflict-")
}

// PrepareProfile reads a named profile under base, then prepares its graph.
func PrepareProfile(name, base string, sets ...plugin.Set) (*Program, error) {
	return PrepareProfileWithVariables(name, base, nil, sets...)
}

// PrepareProfileWithVariables prepares a named profile with controller values.
func PrepareProfileWithVariables(
	name, base string, values map[string]cty.Value, sets ...plugin.Set,
) (*Program, error) {
	ext := filepath.Ext(name)
	if isProfileExtension(ext) {
		name = strings.TrimSuffix(name, ext)
	}
	if !validProfileReference(name) {
		return nil, fmt.Errorf("invalid profile reference %q: use a profile name", name)
	}
	l := profileLoader{base: base}
	defer l.close()
	root, err := l.directory()
	if err != nil {
		return nil, err
	}
	file := name + ext
	if ext == "" {
		file, err = resolveProfileFile(root, name)
		if err != nil {
			return nil, fmt.Errorf("read profile %q in %q: %w\nUse ./ to specify a file relative to the working directory.", name, base, err)
		}
	}
	source, err := readRegularFile(root, file, maxSourceSize)
	if err != nil {
		return nil, fmt.Errorf("read profile %q in %q: %w", file, base, err)
	}
	p, err := PrepareWithVariables(source, filepath.Join(base, file), base, values, sets...)
	if err != nil {
		return nil, err
	}
	p.entryName = name
	return p, nil
}

func (p *Program) readDocument(l *profileLoader, source []byte, filename string, stack []string) error {
	if slices.Contains(stack, filename) {
		names := []string{}
		for _, file := range append(stack, filename) {
			rel, err := filepath.Rel(p.base, file)
			if err != nil {
				rel = file
			}
			names = append(names, trimProfileExtension(filepath.ToSlash(rel)))
		}
		return fmt.Errorf("profile include cycle: %s", strings.Join(names, " -> "))
	}
	if len(stack) >= maxDepth {
		return fmt.Errorf("profile include nesting exceeds %d levels", maxDepth)
	}
	if _, ok := p.documents[filename]; ok {
		return nil
	}
	if len(p.documents) >= maxSteps {
		return fmt.Errorf("profile graph exceeds %d files", maxSteps)
	}
	body, labels, err := parseDefinitionBody(source, filename, p.plugins.Names())
	if err != nil {
		return err
	}
	locals, err := readLocals(body)
	if err != nil {
		return err
	}
	if err := locals.scopeBody(body, false); err != nil {
		return err
	}
	for offset, expr := range labels {
		labels[offset], err = locals.scope(expr)
		if err != nil {
			return err
		}
	}
	p.documents[filename] = &profileDocument{body: body}
	if err := p.checkVariableLocations(body, ""); err != nil {
		return err
	}
	p.scopeVariables(body)
	if err := p.readLayout(body, filename == p.entry); err != nil {
		return err
	}
	arguments, err := decodeArguments(body, false)
	if err != nil {
		return err
	}
	if _, diags := locals.context(unknownArguments(arguments), locals.order); diags.HasErrors() {
		return detailedDiagnostics{diags}
	}
	doc := &profileDocument{
		body: body, arguments: arguments, includes: []profileInclude{},
		definitionLabels: labels, locals: locals,
	}
	for _, b := range body.Blocks {
		_, known := p.plugins.Get(b.Type)
		if b.Type == "plugin" || known {
			doc.pluginBlocks = append(doc.pluginBlocks, b)
		}
	}
	if attr := body.Attributes["include"]; attr != nil {
		fields, err := evaluateLiterals(hcl.Attributes{"include": attr.AsHCLAttribute()}, "include")
		if err != nil {
			return err
		}
		for _, name := range fields.strings("include") {
			doc.includes = append(doc.includes, profileInclude{name: name})
		}
		if fields.err != nil {
			return fields.err
		}
	}
	for _, block := range body.Blocks {
		if block.Type != "include" {
			continue
		}
		if body.Attributes["include"] != nil {
			return fmt.Errorf("%s: use include blocks or the include list, not both", block.DefRange())
		}
		if len(block.Labels) != 1 {
			return fmt.Errorf("%s: include requires one profile name", block.DefRange())
		}
		attrs, err := blockAttributes(block.Body, "arguments")
		if err != nil {
			return err
		}
		call := profileInclude{name: block.Labels[0]}
		if attr := attrs["arguments"]; attr != nil {
			call.arguments = attr.Expr
		}
		doc.includes = append(doc.includes, call)
	}
	p.documents[filename] = doc
	seen := map[string]bool{}
	for _, include := range doc.includes {
		if !validProfileReference(include.name) {
			return fmt.Errorf("%s: invalid include profile reference %q; use a profile name relative to the setup root", filename, include.name)
		}
		if seen[include.name] {
			return fmt.Errorf("%s: include lists profile %q more than once", filename, include.name)
		}
		seen[include.name] = true
		root, err := l.directory()
		if err != nil {
			return err
		}
		file, err := resolveProfileFile(root, include.name)
		if err != nil {
			return fmt.Errorf("%s: read profile %q included from setup root %q: %w", filename, include.name, p.base, err)
		}
		childFile := filepath.Join(p.base, file)
		p.profileFiles[include.name] = childFile
		if _, exists := p.documents[childFile]; !exists || slices.Contains(append(stack, filename), childFile) {
			child, err := readRegularFile(root, file, maxSourceSize)
			if err != nil {
				return fmt.Errorf("%s: read included profile %q: %w", filename, childFile, err)
			}
			if err := p.readDocument(l, child, childFile, append(stack, filename)); err != nil {
				return err
			}
		}
		ctx := p.variableContext(unknownArguments(arguments))
		values, err := evaluateArgumentMap(include.arguments, ctx)
		if err != nil {
			return err
		}
		if _, err := bindArguments(p.documents[childFile].arguments, values, true); err != nil {
			return fmt.Errorf("%s: include %q: %w", filename, include.name, err)
		}
	}
	stripped := doc.stripped()
	for _, block := range stripped.Blocks {
		if slices.Contains([]string{"script", "scripts", "account"}, block.Type) {
			return fmt.Errorf("%s: legacy %q block is not supported in Plonkr v0.1.0; use configuration and tasks", block.DefRange(), block.Type)
		}
	}
	if _, diags := stripped.Content(&profileSchema); diags.HasErrors() {
		return detailedDiagnostics{diags}
	}
	return p.checkBody(l, stripped, unknownArguments(arguments), nil)
}

func unknownArguments(arguments []Argument) *hcl.EvalContext {
	values := map[string]cty.Value{}
	for _, a := range arguments {
		values[a.Name] = cty.UnknownVal(a.valueType())
	}
	return argumentContext(values)
}

func evaluateArgumentMap(expr hcl.Expression, ctx *hcl.EvalContext) (map[string]cty.Value, error) {
	if expr == nil {
		return map[string]cty.Value{}, nil
	}
	value, diags := expr.Value(ctx)
	if diags.HasErrors() {
		return nil, detailedDiagnostics{diags}
	}
	if !value.IsKnown() || value.IsNull() || !value.Type().IsObjectType() {
		return nil, fmt.Errorf("%s: arguments must be an object with statically known keys", expr.Range())
	}
	return value.AsValueMap(), nil
}

func (p *Program) checkBody(l *profileLoader, body *hclsyntax.Body, ctx *hcl.EvalContext, stack []string) error {
	ctx = p.variableContext(ctx)
	for _, attr := range body.Attributes {
		if attr.Name == "setup" {
			var wrong bool
			hclsyntax.VisitAll(attr.Expr, func(node hclsyntax.Node) hcl.Diagnostics {
				if call, ok := node.(*hclsyntax.FunctionCallExpr); ok && call.Name == "run" {
					wrong = true
				}
				return nil
			})
			if wrong {
				return fmt.Errorf("%s: run() is only allowed in script, not setup", attr.Range())
			}
		}
		if err := p.checkExpression(l, attr.Expr, ctx, stack); err != nil {
			return err
		}
		eval := ctx.NewChild()
		switch attr.Name {
		case "setup":
			eval.Functions = p.phase(PhaseSetup).Functions
		case "script", "commands":
			eval.Functions = p.phase(PhaseScript).Functions
		}
		if _, diags := attr.Expr.Value(eval); diags.HasErrors() {
			return detailedDiagnostics{diags}
		}
	}
	for _, block := range body.Blocks {
		if block.Type == "arguments" {
			continue
		}
		if err := checkBlockStructure(block); err != nil {
			return err
		}
		if block.Type == "unit" {
			if attr := block.Body.Attributes["source"]; attr != nil {
				if _, diags := attr.Expr.Value(p.variableContext(nil)); diags.HasErrors() {
					return fmt.Errorf("unit source must resolve from literals or .plonkr values: %w", detailedDiagnostics{diags})
				}
			}
		}
		if err := p.checkBody(l, block.Body, ctx, stack); err != nil {
			return err
		}
	}
	return nil
}

func (p *Program) checkExpression(l *profileLoader, expr hclsyntax.Expression, ctx *hcl.EvalContext, stack []string) error {
	for _, traversal := range expr.Variables() {
		if traversal.RootName() == "plonk" {
			if _, err := plonkfile.ReferenceName(traversal); err != nil {
				return fmt.Errorf("%s: %w", traversal.SourceRange(), err)
			}
		}
		if traversal.RootName() != "args" && traversal.RootName() != "plonk" {
			return fmt.Errorf("%s: Variables may not be used except declared args inputs", traversal.SourceRange())
		}
		if _, diags := traversal.TraverseAbs(ctx); diags.HasErrors() {
			return detailedDiagnostics{diags}
		}
	}
	var checkErr error
	hclsyntax.VisitAll(expr, func(node hclsyntax.Node) hcl.Diagnostics {
		if checkErr != nil {
			return nil
		}
		call, ok := node.(*hclsyntax.FunctionCallExpr)
		if !ok {
			return nil
		}
		switch call.Name {
		case "flag":
			if len(call.Args) == 0 {
				checkErr = fmt.Errorf("%s: flag requires a name", call.Range())
				break
			}
			value, diags := call.Args[0].Value(p.variableContext(nil))
			if diags.HasErrors() || !isType(value, cty.String) {
				checkErr = fmt.Errorf("%s: flag name must be a string literal", call.Range())
				break
			}
			_, checkErr = flagAction([]cty.Value{value})
			p.flags[value.AsString()] = true
		case "run":
			checkErr = p.checkRun(l, call, ctx, stack)
		case "script":
			checkErr = p.checkScript(l, call)
		}
		return nil
	})
	return checkErr
}

func (p *Program) checkRun(l *profileLoader, call *hclsyntax.FunctionCallExpr, ctx *hcl.EvalContext, stack []string) error {
	if len(call.Args) == 0 {
		return fmt.Errorf("%s: Not enough function arguments: run requires snippet names", call.Range())
	}
	if call.ExpandFinal {
		return fmt.Errorf("%s: run requires literal snippet names", call.Range())
	}
	// A final object is the argument map; the legacy variadic string form remains valid.
	count := len(call.Args)
	values := map[string]cty.Value{}
	if count == 2 {
		value, diags := call.Args[1].Value(ctx)
		if !diags.HasErrors() && value.Type().IsObjectType() {
			var err error
			values, err = evaluateArgumentMap(call.Args[1], ctx)
			if err != nil {
				return err
			}
			count = 1
		}
	}
	for _, expr := range call.Args[:count] {
		value, diags := expr.Value(p.variableContext(nil))
		if diags.HasErrors() || !isType(value, cty.String) {
			return fmt.Errorf("%s: snippet name must be a literal string", expr.Range())
		}
		name := value.AsString()
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%s: run() requires non-empty string snippet names", call.Range())
		}
		if slices.Contains(stack, name) {
			return fmt.Errorf("snippet cycle: %s", strings.Join(append(stack, name), " -> "))
		}
		if len(stack) >= maxDepth {
			return fmt.Errorf("snippet nesting exceeds %d levels", maxDepth)
		}
		if l.snippets == nil {
			if err := l.loadSnippets(); err != nil {
				return err
			}
			p.snippets = l.snippets
		}
		definition, ok := l.snippets[name]
		if !ok {
			return fmt.Errorf("%s: unknown snippet %q", call.Range(), name)
		}
		if _, err := bindArguments(definition.arguments, values, false); err != nil {
			return fmt.Errorf("%s: snippet %q (call path %s): %w", call.Range(), name, strings.Join(append(stack, name), " -> "), err)
		}
		if depth, ok := p.snippetDepth[name]; ok {
			if len(stack)+depth > maxDepth {
				return fmt.Errorf("snippet nesting exceeds %d levels", maxDepth)
			}
			continue
		}
		if err := p.requirePreparationVariables(definition.expression); err != nil {
			return err
		}
		snippetContext := p.variableContext(unknownArguments(definition.arguments))
		if err := p.checkExpression(l, definition.expression.(hclsyntax.Expression), snippetContext, append(stack, name)); err != nil {
			return err
		}
		eval := snippetContext.NewChild()
		eval.Functions = p.phase(PhaseScript).Functions
		if _, diags := definition.expression.Value(eval); diags.HasErrors() {
			return detailedDiagnostics{diags}
		}
		depth := 1
		hclsyntax.VisitAll(definition.expression.(hclsyntax.Expression), func(node hclsyntax.Node) hcl.Diagnostics {
			if nested, ok := node.(*hclsyntax.FunctionCallExpr); ok && nested.Name == "run" {
				for _, arg := range nested.Args {
					v, _ := arg.Value(p.variableContext(nil))
					if isType(v, cty.String) {
						depth = max(depth, 1+p.snippetDepth[v.AsString()])
					}
				}
			}
			return nil
		})
		p.snippetDepth[name] = depth
	}
	return nil
}

func checkBlockStructure(block *hclsyntax.Block) error {
	var schema hcl.BodySchema
	switch block.Type {
	case "configuration":
		for _, name := range []string{"groups", "users", "timezone"} {
			schema.Attributes = append(schema.Attributes, hcl.AttributeSchema{Name: name})
		}
	case "repository":
		for _, name := range []string{"url", "path", "user", "key", "ref", "known_hosts"} {
			schema.Attributes = append(schema.Attributes, hcl.AttributeSchema{Name: name})
		}
	case "unit":
		for _, name := range []string{"source", "vars"} {
			schema.Attributes = append(schema.Attributes, hcl.AttributeSchema{Name: name})
		}
	case "tasks":
		schema.Blocks = []hcl.BlockHeaderSchema{{Type: "task", LabelNames: []string{"name"}}}
	case "task":
		schema = taskSchema
	case "lock":
		schema = lockSchema
	case "ssh_connect":
		schema = sshConnectSchema
	case "mariadb_connect":
		schema = hcl.BodySchema{}
	default:
		return fmt.Errorf("%s: unsupported block %q", block.DefRange(), block.Type)
	}
	_, diags := block.Body.Content(&schema)
	if diags.HasErrors() {
		return detailedDiagnostics{diags}
	}
	return nil
}

func (d *profileDocument) stripped() *hclsyntax.Body {
	body := *d.body
	body.Attributes = maps.Clone(d.body.Attributes)
	body.Blocks = hclsyntax.Blocks{}
	for _, block := range d.body.Blocks {
		if block.Type != "arguments" && block.Type != "include" && block.Type != "plonkr" && block.Type != "vars" &&
			!slices.Contains(d.pluginBlocks, block) {
			body.Blocks = append(body.Blocks, block)
		}
	}
	names := []cty.Value{}
	for _, call := range d.includes {
		names = append(names, cty.StringVal(call.name))
	}
	if len(names) > 0 {
		body.Attributes["include"] = &hclsyntax.Attribute{Name: "include", Expr: &hclsyntax.LiteralValueExpr{Val: cty.TupleVal(names), SrcRange: d.body.Range()}}
	}
	return &body
}

// Bind fills root defaults, checks all effective values and compiles every call.
func (p *Program) Bind(supplied map[string]cty.Value) (*Plan, error) { return p.bind(supplied, true) }
func (p *Program) bind(supplied map[string]cty.Value, plugins bool) (_ *Plan, result error) {
	r := p.Redactor()
	keep := false
	defer func() {
		if result != nil {
			result = variableError{result, r.Text(result.Error())}
		}
		if !keep {
			r.Clear()
		}
	}()
	values, err := bindArguments(p.Arguments(), supplied, true)
	if err != nil {
		return nil, err
	}
	l := profileLoader{base: p.base, program: p, snippets: p.snippets, bindings: map[string]cty.Value{}, secrets: r}
	defer l.close()
	l.bindings[p.entry] = cty.ObjectVal(values)
	name := trimProfileExtension(filepath.Base(p.entry))
	if p.entryName != "" {
		name = p.entryName
	}
	loaded, err := l.compile(p.entry, []string{name})
	plan, err := validatePlan(loaded, err)
	if err != nil {
		return nil, err
	}
	plan.ProtectCommands = len(p.preparationNames) > 0
	plan.definitionBlocks, err = p.bindDefinitionNames(l.bindings)
	if err != nil {
		return nil, err
	}
	if !plugins {
		return plan, nil
	}
	plan.Secrets = r
	want, _, err := p.variableNeeds(plan, p.selectedFlags, p.selectedBypass)
	if err != nil {
		return nil, err
	}
	for _, name := range want {
		if _, ok := p.variables[name]; !ok {
			return nil, fmt.Errorf("missing variable %q", name)
		}
	}
	if err = p.bindPlugins(plan, l.bindings); err != nil {
		return nil, err
	}
	if err = plan.arrangeConnection(); err != nil {
		err = variableError{err, r.Text(err.Error())}
		plan.ClosePlugins()
		return nil, err
	}
	plan.Variables = map[string]secret.Value{}
	for name, value := range p.variables {
		plan.Variables[name] = secret.New(variableText(value))
	}
	keep = true
	return plan, nil
}

// scopedBody supplies args to existing decoders without changing their strict
// type checks. The parsed syntax tree stays immutable and reusable across binds.
type scopedBody struct {
	hcl.Body
	context *hcl.EvalContext
}

func (b scopedBody) Content(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Diagnostics) {
	content, diags := b.Body.Content(schema)
	return b.scope(content), diags
}

func (b scopedBody) PartialContent(schema *hcl.BodySchema) (*hcl.BodyContent, hcl.Body, hcl.Diagnostics) {
	content, rest, diags := b.Body.PartialContent(schema)
	return b.scope(content), scopedBody{Body: rest, context: b.context}, diags
}

func (b scopedBody) scope(content *hcl.BodyContent) *hcl.BodyContent {
	if content == nil {
		return nil
	}
	for name, attr := range content.Attributes {
		copy := *attr
		copy.Expr = scopedExpression{Expression: attr.Expr, context: b.context}
		content.Attributes[name] = &copy
	}
	for i, block := range content.Blocks {
		copy := *block
		copy.Body = scopedBody{Body: block.Body, context: b.context}
		content.Blocks[i] = &copy
	}
	return content
}

type scopedExpression struct {
	hcl.Expression
	context *hcl.EvalContext
}

func (e scopedExpression) Value(ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	child := e.context.NewChild()
	if ctx != nil {
		child.Functions = ctx.Functions
	}
	return e.Expression.Value(child)
}

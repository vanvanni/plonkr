package profile

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

type snippet struct {
	arguments  []Argument
	expression hcl.Expression
	location   hcl.Range
}

type compiledSnippet struct {
	steps []Step
	depth int
}

func (l *profileLoader) loadSnippets() error {
	root, err := l.directory()
	if err != nil {
		return err
	}
	snippets, err := root.OpenRoot(l.layout().snippets)
	if err != nil {
		if os.IsNotExist(err) {
			l.snippets = map[string]snippet{}
			return nil
		}
		return fmt.Errorf("open snippets directory: %w", err)
	}
	defer snippets.Close()
	entries, err := fs.ReadDir(snippets.FS(), ".")
	if err != nil {
		return fmt.Errorf("read snippets directory: %w", err)
	}
	definitions := make(map[string]snippet)
	for _, entry := range entries {
		if entry.IsDir() || !isProfileExtension(filepath.Ext(entry.Name())) || protectedMetadata(entry.Name()) {
			continue
		}
		source, err := readRegularFile(snippets, entry.Name(), maxSourceSize)
		if err != nil {
			return fmt.Errorf("read snippet file %q: %w", entry.Name(), err)
		}
		body, err := parseBody(source, filepath.Join(l.base, l.layout().snippets, entry.Name()))
		if err != nil {
			return err
		}
		content, diagnostics := body.Content(&hcl.BodySchema{
			Blocks: []hcl.BlockHeaderSchema{{Type: "snippet", LabelNames: []string{"name"}}},
		})
		if diagnostics.HasErrors() {
			return detailedDiagnostics{diagnostics}
		}
		for _, block := range content.Blocks {
			name := block.Labels[0]
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("%s: snippet name must not be empty", block.DefRange)
			}
			if previous, exists := definitions[name]; exists {
				return fmt.Errorf("%s: duplicate snippet %q (first defined at %s)", block.DefRange, name, previous.location)
			}
			arguments, err := decodeArguments(block.Body.(*hclsyntax.Body), true)
			if err != nil {
				return err
			}
			fields, diagnostics := block.Body.Content(&hcl.BodySchema{
				Attributes: []hcl.AttributeSchema{{Name: "commands"}},
				Blocks:     []hcl.BlockHeaderSchema{{Type: "arguments"}},
			})
			if diagnostics.HasErrors() {
				return detailedDiagnostics{diagnostics}
			}
			attributes := fields.Attributes
			commands := attributes["commands"]
			if commands == nil {
				return fmt.Errorf("%s: snippet %q requires commands", block.DefRange, name)
			}
			definitions[name] = snippet{arguments: arguments, expression: commands.Expr, location: block.DefRange}
		}
	}
	l.snippets = definitions
	return nil
}

func (l *profileLoader) expandSnippet(name string, stack []string, supplied map[string]cty.Value) (compiledSnippet, error) {
	if slices.Contains(stack, name) {
		return compiledSnippet{}, fmt.Errorf("snippet cycle: %s", strings.Join(append(stack, name), " -> "))
	}
	if cached, ok := l.expansions[name]; ok && len(supplied) == 0 {
		if len(stack)+cached.depth > maxDepth {
			return compiledSnippet{}, fmt.Errorf("snippet nesting exceeds %d levels", maxDepth)
		}
		return cached, nil
	}
	if len(stack) >= maxDepth {
		return compiledSnippet{}, fmt.Errorf("snippet nesting exceeds %d levels", maxDepth)
	}
	if l.snippets == nil {
		if err := l.loadSnippets(); err != nil {
			return compiledSnippet{}, err
		}
	}
	definition, ok := l.snippets[name]
	if !ok {
		return compiledSnippet{}, fmt.Errorf("unknown snippet %q", name)
	}
	values, err := bindArguments(definition.arguments, supplied, false)
	if err != nil {
		return compiledSnippet{}, fmt.Errorf("snippet %q: %w", name, err)
	}
	ctx := l.program.variableContext(argumentContext(values))
	if len(l.program.preparationNames) > 0 {
		eval := ctx.NewChild()
		eval.Functions = l.program.phase(PhaseScript).Functions
		recordExpressionSecrets(l.secrets, definition.expression.(hclsyntax.Expression), eval)
	}
	expr := scopedExpression{Expression: definition.expression, context: ctx}
	value, diagnostics := expr.Value(l.program.phase(PhaseScript))
	if diagnostics.HasErrors() {
		return compiledSnippet{}, detailedDiagnostics{diagnostics}
	}
	steps, depth, err := l.decodeScriptSteps(value, append(stack, name), maxSteps)
	if err != nil {
		return compiledSnippet{}, fmt.Errorf("%s: snippet %q: %w", definition.location, name, err)
	}
	result := compiledSnippet{steps: steps, depth: depth + 1}
	if l.expansions == nil {
		l.expansions = make(map[string]compiledSnippet)
	}
	if len(supplied) == 0 {
		l.expansions[name] = result
	}
	return result, nil
}

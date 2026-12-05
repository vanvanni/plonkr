package profile

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func scriptAction(args []cty.Value) (action, error) {
	if !isType(args[0], cty.String) || args[0].AsString() == "." {
		return action{}, fmt.Errorf("script() requires a relative script filename")
	}
	if _, err := assetPath(args[0].AsString()); err != nil {
		return action{}, err
	}
	return action{script: args[0].AsString()}, nil
}

func (p *Program) checkScript(l *profileLoader, call *hclsyntax.FunctionCallExpr) error {
	if len(call.Args) != 1 || call.ExpandFinal {
		return fmt.Errorf("%s: script() requires one literal filename", call.Range())
	}
	value, diags := call.Args[0].Value(p.variableContext(nil))
	if diags.HasErrors() {
		return fmt.Errorf("%s: script() filename must be literal", call.Range())
	}
	a, err := scriptAction([]cty.Value{value})
	if err != nil {
		return err
	}
	if _, ok := p.scripts[a.script]; ok {
		return nil
	}
	root, err := l.directory()
	if err != nil {
		return err
	}
	scripts, err := root.OpenRoot(p.layout.scripts)
	if err != nil {
		return fmt.Errorf("open scripts directory: %w", err)
	}
	defer scripts.Close()
	data, err := readRegularFile(scripts, filepath.FromSlash(a.script), maxSourceSize)
	if err != nil {
		return fmt.Errorf("read script %q: %w", a.script, err)
	}
	text := string(normalizeNewlines(data))
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
		return fmt.Errorf("script %q must be non-empty UTF-8 without NUL bytes", a.script)
	}
	p.scripts[a.script] = text
	return nil
}

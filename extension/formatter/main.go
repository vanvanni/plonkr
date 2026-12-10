//go:build js && wasm

package main

import (
	"bytes"
	"syscall/js"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
)

func formatSource(_ js.Value, args []js.Value) any {
	source := []byte(args[0].String())
	if len(source) > 1<<20 {
		return map[string]any{"error": "Formatting is limited to 1 MiB, matching Plonkr profiles."}
	}
	source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	tokens, diags := hclsyntax.LexConfig(source, "document.pnk", hcl.InitialPos)
	if diags.HasErrors() {
		return map[string]any{"error": "Fix HCL syntax errors before formatting."}
	}
	// Match Plonkr's optional anonymous outer envelope without changing offsets.
	body := bytes.Clone(source)
	first, last := -1, -1
	for i, token := range tokens {
		switch token.Type {
		case hclsyntax.TokenComment, hclsyntax.TokenNewline, hclsyntax.TokenEOF:
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
	}
	if first >= 0 && tokens[first].Type == hclsyntax.TokenOBrace && tokens[last].Type == hclsyntax.TokenCBrace {
		body[tokens[first].Range.Start.Byte] = ' '
		body[tokens[last].Range.Start.Byte] = ' '
	}
	if _, _, diags := ParseConfig(body, "document.pnk", []string{"proxmox", "mariadb"}); diags.HasErrors() {
		return map[string]any{"error": "Fix HCL syntax errors before formatting."}
	}
	return map[string]any{"text": string(hclwrite.Format(source))}
}

func main() {
	js.Global().Set("formatHCL", js.FuncOf(formatSource))
	select {}
}

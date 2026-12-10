// Package syntax parses Plonkr's HCL dialect, including plugin label templates.
package syntax

import (
	"bytes"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// ParseConfig accepts quoted templates only in top-level definition labels for
// the supplied providers. Expressions are keyed by the label's starting byte.
// Neither expressions nor attribute values are evaluated here.
func ParseConfig(source []byte, filename string, providers []string) (*hcl.File, map[int]hclsyntax.Expression, hcl.Diagnostics) {
	labels := map[int]hclsyntax.Expression{}
	tokens, diags := hclsyntax.LexConfig(source, filename, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, labels, diags
	}
	masked := bytes.Clone(source)
	depth := 0
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		switch token.Type {
		case hclsyntax.TokenOQuote, hclsyntax.TokenOHeredoc:
			i = stringEnd(tokens, i)
		case hclsyntax.TokenOBrace:
			depth++
		case hclsyntax.TokenCBrace:
			depth--
		case hclsyntax.TokenIdent:
			if depth != 0 || !slices.Contains(providers, string(token.Bytes)) {
				continue
			}
			j := i + 1
			for j < len(tokens) && tokens[j].Type == hclsyntax.TokenComment {
				j++
			}
			if j >= len(tokens) || tokens[j].Type != hclsyntax.TokenOQuote {
				continue
			}
			end := stringEnd(tokens, j)
			if tokens[end].Type != hclsyntax.TokenCQuote {
				continue // Let the HCL parser diagnose an unterminated string.
			}
			r := hcl.RangeBetween(tokens[j].Range, tokens[end].Range)
			expr, exprDiags := hclsyntax.ParseExpression(r.SliceBytes(source), filename, r.Start)
			diags = append(diags, exprDiags...)
			if diags.HasErrors() {
				return nil, labels, diags
			}
			labels[r.Start.Byte] = expr
			// Preserve byte offsets, Unicode column widths and line breaks. Inner
			// quotes and template punctuation must not reach HCL's literal-label parser.
			for k := r.Start.Byte + 1; k < r.End.Byte-1; k++ {
				if masked[k] < 128 && masked[k] != '\n' && masked[k] != '\r' {
					masked[k] = 'x'
				}
			}
			i = end
		}
	}
	if diags.HasErrors() {
		return nil, labels, diags
	}
	file, parseDiags := hclsyntax.ParseConfig(masked, filename, hcl.InitialPos)
	return file, labels, append(diags, parseDiags...)
}

func stringEnd(tokens hclsyntax.Tokens, start int) int {
	depth := 0
	for i := start; i < len(tokens); i++ {
		switch tokens[i].Type {
		case hclsyntax.TokenOQuote, hclsyntax.TokenOHeredoc:
			depth++
		case hclsyntax.TokenCQuote, hclsyntax.TokenCHeredoc:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(tokens) - 1
}

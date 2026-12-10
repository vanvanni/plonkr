package syntax

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func TestDefinitionLabelParsing(t *testing.T) {
	for _, label := range []string{`"${args.name}-db"`, `"${args.ok ? "yes" : "no"}-db"`, `"caf\u00e9"`} {
		source := []byte("# fake \"${ignored}\" {}\nname = \"fake ${args.title}\"\nfake /*comment*/ " + label + " {\n value = \"unchanged\"\n}\n")
		before := string(source)
		file, labels, diags := ParseConfig(source, "test.pnk", []string{"fake"})
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		body := file.Body.(*hclsyntax.Body)
		r := body.Blocks[0].LabelRanges[0]
		expr := labels[r.Start.Byte]
		if len(labels) != 1 || string(expr.Range().SliceBytes(source)) != label || string(r.SliceBytes(source)) != label {
			t.Fatal("label expression or range changed")
		}
		v, diags := body.Blocks[0].Body.Attributes["value"].Expr.Value(nil)
		if diags.HasErrors() || !v.RawEquals(cty.StringVal("unchanged")) || before != string(source) {
			t.Fatal("source or attribute changed")
		}
	}
}

func TestOtherLabelsRemainLiteral(t *testing.T) {
	for _, source := range []string{
		`plugin "${args.name}" {}`,
		`repository "${args.name}" {}`,
		`tasks { task "${args.name}" {} }`,
		`configuration { fake "${args.name}" {} }`,
		`unknown "${args.name}" {}`,
		`fake "${args.name" {}`,
		`fake "${args.name}" { value = }`,
	} {
		if _, _, diags := ParseConfig([]byte(source), "bad.pnk", []string{"fake"}); !diags.HasErrors() {
			t.Fatalf("accepted invalid syntax: %s", source)
		}
	}
}

func FuzzDefinitionLabels(f *testing.F) {
	for _, s := range []string{
		`fake "${args.name}" {}`,
		`fake "${args.ok ? "yes" : "no"}" {}`,
		"name = <<EOF\nfake \"${args.name}\" {}\nEOF\n",
		`fake "${ { name = "x" }.name }" {}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, source string) {
		file, labels, diags := ParseConfig([]byte(source), "fuzz.pnk", []string{"fake"})
		if !diags.HasErrors() && file == nil {
			t.Fatal("successful parse without a file")
		}
		for _, expr := range labels {
			if expr == nil || !strings.HasPrefix(string(expr.Range().SliceBytes([]byte(source))), `"`) {
				t.Fatal("invalid label range")
			}
		}
	})
}

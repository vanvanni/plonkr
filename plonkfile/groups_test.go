package plonkfile

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestGroupsAndForwardReferences(t *testing.T) {
	base := t.TempDir()
	writeFixture(t, filepath.Join(base, "token"), "private-token\n")
	values, err := parse([]byte(`proxmox {
 endpoint = "https://pve.lan:8006"
 id = "plonkr@pve!deploy"
 secret = plonk.proxmox_token
 tuning {
  retries = 3
  secure = true
 }
}
alias = plonk.proxmox.secret
retry = plonk.proxmox.tuning.retries
proxmox_token = file("token")
`), filepath.Join(base, ".plonkr"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "proxmox.secret", "proxmox_token"} {
		if values[name].AsString() != "private-token" {
			t.Fatal("reference value changed")
		}
	}
	if values["retry"].Type() != cty.Number || !values["proxmox.tuning.secure"].True() {
		t.Fatal("scalar types lost")
	}
	obj, err := Object(values)
	if err != nil || obj.GetAttr("proxmox").GetAttr("secret").AsString() != "private-token" {
		t.Fatal("namespace construction failed", err)
	}
}

func TestInvalidGroupsAndReferences(t *testing.T) {
	for _, source := range []string{
		"x = plonk.x", "x = plonk.y\ny = plonk.x", "x = plonk.missing",
		"x = plonk.group\ngroup { a = 1 }", `x = plonk["a"]`, `x = plonk.a[0]`,
		"x = plonk", "x = plonk.Bad", "x = plonk.bad-name",
		"a = 1\na { b = 2 }", "a {}\na {}", "a { b {}\nb {} }",
		`a "label" { b = 1 }`, "Bad { a = 1 }",
		strings.Repeat("a {\n", maxDepth) + "value = 1\n" + strings.Repeat("}\n", maxDepth),
	} {
		t.Run(source, func(t *testing.T) {
			// Diagnostics must never include an unrelated credential value.
			_, err := parse([]byte("credential = \"private-sentinel\"\n"+source), "test.plonkr")
			if err == nil || strings.Contains(err.Error(), "private-sentinel") {
				t.Fatal("invalid input accepted or secret exposed", err)
			}
		})
	}
	var many strings.Builder
	many.WriteString("group {\n")
	for i := range maxValues {
		fmt.Fprintf(&many, "v%d = true\n", i)
	}
	many.WriteString("}\n")
	if _, err := parse([]byte(many.String()), "test.plonkr"); err == nil {
		t.Fatal("group bypassed node limit")
	}
}

func TestGroupedFilePrecedence(t *testing.T) {
	t.Setenv("PLONK_FILE", "")
	t.Setenv("PLONK_FILE_DISCOVERY", "")
	base := t.TempDir()
	writeFixture(t, filepath.Join(base, ".plonkr"), "proxmox {\nsecret = \"first-secret\"\nendpoint = \"first-endpoint\"\n}")
	last := filepath.Join(base, "last.plonkr")
	writeFixture(t, last, `proxmox { secret = "last-secret" }`)
	set, err := Load(t.Context(), Options{Base: base, Files: []string{last}}, []string{"proxmox.secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	v, source, _ := set.Lookup("proxmox.secret")
	if v.Reveal() != "last-secret" || source.Path != last {
		t.Fatal("group leaf precedence failed")
	}
	if _, _, ok := set.Lookup("proxmox.endpoint"); !ok {
		t.Fatal("overriding one leaf removed its siblings")
	}
	writeFixture(t, last, `proxmox = "conflict"`)
	if _, err := Load(t.Context(), Options{Base: base, Files: []string{last}}, []string{"proxmox.secret"}); err == nil {
		t.Fatal("cross-file scalar/group conflict accepted")
	}
	writeFixture(t, last, `alias = plonk.proxmox.secret`)
	if _, err := Load(t.Context(), Options{Base: base, Files: []string{last}}, []string{"alias"}); err == nil {
		t.Fatal("cross-file reference accepted")
	}
}

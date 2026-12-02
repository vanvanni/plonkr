package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPNKProfileGraph(t *testing.T) {
	base := t.TempDir()
	writeFixture(t, base, "main.pnk", "include = [\"shared/base\"]\n"+oneTask("Main"))
	writeFixture(t, base, "shared/base.hcl", "include = [\"shared/leaf\"]\n"+oneTask("Base"))
	writeFixture(t, base, "shared/leaf.pnk", "include = [\"shared/common\"]\n")
	writeFixture(t, base, "shared/common.pnk", taskSource("Common", "order = 0\nscript = [run(\"check\")]"))
	writeFixture(t, base, "snippets/check.pnk", "snippet \"check\" { commands = [\"id\"] }")
	for _, ref := range []string{"main", "main.pnk"} {
		plan, err := LoadProfile(ref, base)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Name != "main" || len(plan.Tasks) != 3 {
			t.Fatalf("%s: unexpected plan: %+v", ref, plan)
		}
	}
	writeFixture(t, base, "shared/common.pnk", "include = [\"main\"]\n")
	if _, err := LoadProfile("main", base); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("mixed-extension cycle not rejected: %v", err)
	}
}

func TestProfileExtensionPrecedence(t *testing.T) {
	base := t.TempDir()
	writeFixture(t, base, "web.hcl", "name = \"HCL\"\n"+oneTask("HCL"))
	writeFixture(t, base, "web.pnk", "name = \"PNK\"\n"+oneTask("PNK"))
	for ref, want := range map[string]string{"web": "HCL", "web.hcl": "HCL", "web.pnk": "PNK"} {
		plan, err := LoadProfile(ref, base)
		if err != nil || plan.Name != want {
			t.Fatalf("%s: got %+v, %v; want %s", ref, plan, err, want)
		}
	}
	writeFixture(t, base, "web.hcl", "not valid HCL")
	if _, err := LoadProfile("web", base); err == nil {
		t.Fatal("invalid HCL silently fell back to PNK")
	}
	if err := os.Remove(filepath.Join(base, "web.hcl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "web.hcl"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfile("web", base); err == nil {
		t.Fatal("directory silently fell back to PNK")
	}
}

func TestPNKDuplicateSnippet(t *testing.T) {
	base := t.TempDir()
	writeFixture(t, base, "main.pnk", taskSource("Main", "order = 0\nscript = [run(\"check\")]"))
	for _, ext := range []string{".hcl", ".pnk"} {
		writeFixture(t, base, "snippets/check"+ext, "snippet \"check\" { commands = [\"id\"] }")
	}
	if _, err := LoadProfile("main", base); err == nil || !strings.Contains(err.Error(), "duplicate snippet") {
		t.Fatalf("duplicate snippet not rejected: %v", err)
	}
}

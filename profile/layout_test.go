package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestCustomLayoutAndScriptSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "main.hcl", `
plonkr {
  snippets_dir = "assets/steps"
  scripts_dir = "assets/shell"
  files_dir = "assets/templates"
}
include = ["elsewhere/base"]
unit "example.service" { source = "example.service" }
tasks {
  task "Check" {
    order = 10
    setup = [flag("install", unit("example.service"))]
    script = [flag("inspect", run("inspect"))]
  }
}`)
	writeFixture(t, dir, "elsewhere/base.hcl", "tasks {\n task \"Base\" {\n order = 0\n script = [script(\"inspect.sh\")]\n }\n}")
	writeFixture(t, dir, "assets/steps/inspect.hcl", `snippet "inspect" { commands = [script("inspect.sh")] }`)
	writeFixture(t, dir, "assets/shell/inspect.sh", "#!/bin/sh\r\nprintf '%s' \"$PLONK_PASSWORD\"\r\n")
	writeFixture(t, dir, "assets/templates/example.service", "[Service]\nExecStart=/bin/true\n")
	p, err := PrepareProfile("main", dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "assets/shell/inspect.sh")); err != nil {
		t.Fatal(err)
	}
	needs, _, err := p.VariableNeeds(nil, map[string]bool{"inspect": true}, nil)
	if err != nil || len(needs) != 1 || needs[0] != "password" {
		t.Fatalf("script variables: %v %v", needs, err)
	}
	p.variables = map[string]cty.Value{"password": cty.StringVal("placeholder-value")}
	plan, err := p.Bind(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Tasks) != 2 || !strings.Contains(plan.Tasks[0].Steps[0].Text, "$PLONK_PASSWORD") {
		t.Fatalf("script not expanded: %+v", plan.Tasks)
	}
	if strings.ContainsRune(plan.Tasks[0].Steps[0].Text, '\r') {
		t.Fatal("CRLF not normalized")
	}
	if !strings.Contains(plan.Units["example.service"].Content, "ExecStart=/bin/true") {
		t.Fatal("custom template directory ignored")
	}
}

func TestLayoutAndScriptFailures(t *testing.T) {
	for _, source := range []string{
		`plonkr { scripts_dir = "../outside" }`,
		`plonkr { files_dir = "/absolute" }`,
		`plonkr { snippets_dir = "" }`,
		`plonkr { scripts_dir = ".syncthing-data" }`,
		`plonkr { snippets_dir = "a/.stignore-backup" }`,
		`plonkr { unknown = "x" }`,
		"plonkr {}\nplonkr {}",
		`plonkr "label" {}`,
		`plonkr { scripts_dir = args.directory }`,
		"tasks {\n task \"bad\" { script = [script(\"../escape.sh\")] }\n}",
		"tasks {\n task \"bad\" { script = [script(\".stignore\")] }\n}",
		"tasks {\n task \"bad\" { script = [script(\"missing.sh\")] }\n}",
		"tasks {\n task \"bad\" { script = [script(\"inspect.sh\", \"extra\")] }\n}",
		"tasks {\n task \"bad\" { setup = [script(\"inspect.sh\")] }\n}",
		"tasks {\n task \"bad\" { script = [script(args.filename)] }\n}",
	} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			writeFixture(t, dir, "scripts/inspect.sh", "uname -s\n")
			if _, err := ParseWithBase([]byte(source), filepath.Join(dir, "main.hcl"), dir); err == nil {
				t.Fatal("accepted invalid layout or script")
			}
		})
	}
}

func TestIncludedLayoutRejected(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "main.hcl", `include = ["base"]`)
	writeFixture(t, dir, "base.hcl", "plonkr {}\ntasks {\n task \"check\" { script = [\"id\"] }\n}")
	if _, err := PrepareProfile("main", dir); err == nil || !strings.Contains(err.Error(), "selected profile only") {
		t.Fatalf("included layout: %v", err)
	}
}

func TestScriptContentAndConfinement(t *testing.T) {
	for _, content := range []string{"", "\x00", "\xff", strings.Repeat("x", maxSourceSize+1)} {
		dir := t.TempDir()
		writeFixture(t, dir, "scripts/check.sh", content)
		_, err := ParseWithBase([]byte("tasks {\n task \"check\" { script = [script(\"check.sh\")] }\n}"),
			filepath.Join(dir, "main.hcl"), dir)
		if err == nil {
			t.Fatal("accepted invalid script content")
		}
	}
	dir, outside := t.TempDir(), t.TempDir()
	writeFixture(t, outside, "check.sh", "id\n")
	if err := os.Symlink(outside, filepath.Join(dir, "scripts")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := ParseWithBase([]byte("tasks {\n task \"check\" { script = [script(\"check.sh\")] }\n}"),
		filepath.Join(dir, "main.hcl"), dir)
	if err == nil {
		t.Fatal("script escaped setup root")
	}
}

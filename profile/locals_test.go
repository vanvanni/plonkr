package profile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

const localDefinition = `arguments {
 argument "name" { type = string }
 argument "env" {
  type = string
  default = "test"
 }
}
vars {
 resource = "${vars.prefix}-mariadb"
 prefix = "${args.name}-${args.env}"
 port = 3306
 enabled = true
 title = "Database server"
 snippet = "configure"
 file = "inspect.sh"
}
name = vars.title
fake "${vars.resource}" {
 action = "ping"
 value = vars.prefix
}
tasks {
 task "Create" {
  order = 0
  setup = [fake(vars.resource)]
 }
 task "Configure" {
  order = 1
  script = [run(vars.snippet, { name = vars.resource, port = vars.port, enabled = vars.enabled }), script(vars.file)]
 }
}
`

const localSnippet = `snippet "configure" {
 arguments {
  argument "name" { type = string }
  argument "port" { type = integer }
  argument "enabled" { type = bool }
 }
 commands = ["printf '%s %s %s' ${shellquote(args.name)} ${args.port} ${args.enabled}"]
}
`

func TestLocalVariablesBindingsAndForwarding(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "snippets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snippets/configure.pnk"), []byte(localSnippet), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts/inspect.sh"), []byte("printf local-file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{
		pluginSettings + localDefinition,
		strings.ReplaceAll("{\n"+pluginSettings+localDefinition+"}\n", "\n", "\r\n"),
	} {
		state := &fakeState{}
		p, err := profile.Prepare([]byte(source), "main.pnk", dir, fakeSet(t, state))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"ogp", "other", "ogp"} {
			plan, err := p.Bind(map[string]cty.Value{"name": cty.StringVal(name)})
			if err != nil {
				t.Fatal(err)
			}
			if plan.Name != "Database server" || plan.Tasks[0].Steps[0].Resource != name+"-test-mariadb" {
				t.Fatal("local profile/definition name did not bind")
			}
			if !strings.Contains(plan.Tasks[1].Steps[0].Text, "'"+name+"-test-mariadb' 3306 true") {
				t.Fatal("snippet map lost local scope, scalar types or quoting")
			}
			if !strings.Contains(plan.Tasks[1].Steps[1].Text, "printf local-file") {
				t.Fatal("constant local filename was blocked by unrelated input-based locals")
			}
			plan.ClosePlugins()
		}
		if state.connect != 0 {
			t.Fatal("binding connected a provider")
		}
	}
}

func TestLocalVariablesPrivateDefault(t *testing.T) {
	source := `arguments {
 argument "name" {
  type = string
  default = plonk.name
 }
}
vars { name = "${args.name}-private" }
tasks {
 task "Work" {
  order = 0
  script = ["printf '%s' ${shellquote(vars.name)}"]
 }
}
`
	p, err := profile.PrepareWithVariables(
		[]byte(source), "private.pnk", t.TempDir(),
		map[string]cty.Value{"name": cty.StringVal("sentinel-secret")},
	)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if !plan.ProtectCommands || strings.Contains(plan.Secrets.Text(plan.Tasks[0].Steps[0].Text), "sentinel-secret") {
		t.Fatal("local expression lost private-default transport or redaction")
	}
	if err := plan.CheckVariables(nil, nil, true); err == nil {
		t.Fatal("private-derived local allowed unprotected TTY transport")
	}
}

func TestLocalVariablesIncludeScope(t *testing.T) {
	dir := t.TempDir()
	child := `arguments {
 argument "name" { type = string }
}
vars { name = "${args.name}-child" }
tasks {
 task "Child" {
  order = 0
  script = ["echo ${vars.name}"]
 }
}
`
	if err := os.WriteFile(filepath.Join(dir, "child.pnk"), []byte(child), 0600); err != nil {
		t.Fatal(err)
	}
	source := `arguments {
 argument "name" { type = string }
}
vars { name = "${args.name}-parent" }
include "child" { arguments = { name = vars.name } }
tasks {
 task "Parent" {
  order = 1
  script = ["echo ${vars.name}"]
 }
}
`
	p, err := profile.Prepare([]byte(source), filepath.Join(dir, "main.pnk"), dir)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(map[string]cty.Value{"name": cty.StringVal("ogp")})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if plan.Tasks[0].Steps[0].Text != "echo ogp-parent-child" || plan.Tasks[1].Steps[0].Text != "echo ogp-parent" {
		t.Fatal("included local values leaked across profiles")
	}
}

func TestLocalVariablesInvalidBeforeConfigure(t *testing.T) {
	for _, source := range []string{
		`vars { name = vars.name }`,
		"vars {\n name = vars.other\n other = vars.name\n}",
		`vars { name = vars.missing }`,
		`vars { name = args.missing }`,
		`vars { name = plonk.secret }`,
		`vars { name = read_file("must-not-be-opened") }`,
		`vars { name = run("must-not-be-loaded") }`,
		`vars { name = null }`,
		`vars { name = [] }`,
		`vars { name = {} }`,
		`vars { name = vars }`,
		`vars { name = vars["other"] }`,
		`vars { Name = "bad" }`,
		`vars "label" { name = "bad" }`,
		"vars {\n nested {}\n}",
		"vars {}\nvars {}",
		"vars { name = \"a\"\n name = \"b\" }",
		`name = vars.missing`,
		"vars { name = \"default\" }\narguments {\n argument \"name\" {\n type = string\n default = vars.name\n }\n}",
	} {
		t.Run(source, func(t *testing.T) {
			state := &fakeState{}
			source += "\n" + pluginSettings + pluginDefinitions + pluginTasks
			p, err := profile.Prepare([]byte(source), "invalid.pnk", t.TempDir(), fakeSet(t, state))
			if err == nil {
				_, err = p.Bind(nil)
			}
			if err == nil || state.configure != 0 {
				t.Fatalf("error = %v, Configure calls = %d", err, state.configure)
			}
		})
	}
}

func TestLocalVariablesBoundsAndUnusedRuntimeValues(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"vars {\n v0 = \"x\"\n" + doublingLocals(18) + "}\n", "64 KiB"},
		{"vars {\n v0 = \"x\"\n" + doublingLocals(65) + "}\n", "depth exceeds"},
		{"arguments {\n argument \"enabled\" { type = bool }\n}\nvars { unused = args.enabled ? null : \"ok\" }\n", "non-null"},
	} {
		state := &fakeState{}
		p, err := profile.Prepare([]byte(tc.source+pluginSettings+pluginDefinitions+pluginTasks),
			"invalid.pnk", t.TempDir(), fakeSet(t, state))
		if err == nil {
			_, err = p.Bind(map[string]cty.Value{"enabled": cty.True})
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || state.configure != 0 {
			t.Fatalf("unbounded or invalid local value: %v", err)
		}
	}
}

func doublingLocals(count int) string {
	var source strings.Builder
	for i := 1; i < count; i++ {
		fmt.Fprintf(&source, " v%d = \"${vars.v%d}${vars.v%d}\"\n", i, i-1, i-1)
	}
	return source.String()
}

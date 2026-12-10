package profile_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

const namedDefinition = `arguments {
 argument "name" { type = string }
}
fake "${args.name}-db" {
 action = "ping"
 value = "${args.name}-value"
}
`

const namedTask = `tasks {
 task "Create" {
  order = 0
  setup = [fake("${args.name}-db")]
 }
}
`

func TestDefinitionNamesReusableProgram(t *testing.T) {
	state := &fakeState{}
	p, err := profile.Prepare([]byte(pluginSettings+namedDefinition+namedTask), "main.pnk", t.TempDir(), fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test", "production", "test"} {
		plan, err := p.Bind(map[string]cty.Value{"name": cty.StringVal(name)})
		if err != nil {
			t.Fatal(err)
		}
		if got := plan.Definitions["fake"][name+"-db"].Value; got != name+"-value" {
			t.Fatalf("definition bound to %v", got)
		}
		if plan.Tasks[0].Steps[0].Resource != name+"-db" {
			t.Fatal("call and definition did not resolve to the same name")
		}
		plan.ClosePlugins()
	}
	if state.connect != 0 {
		t.Fatal("binding connected a provider")
	}
}

func TestDefinitionNamesIncludeBindingsAndVariableNeeds(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".pnk"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("left", strings.Replace(namedDefinition, `"${args.name}-value"`, `plonk.database_password`, 1))
	write("right", namedDefinition)
	source := pluginSettings + `include "left" { arguments = { name = "first" } }
include "right" { arguments = { name = "second" } }
tasks {
 task "Create" {
  order = 0
  setup = [fake("first-db", "second-db")]
 }
}
`
	state := &fakeState{}
	p, err := profile.Prepare([]byte(source), filepath.Join(dir, "main.pnk"), dir, fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	needs, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !slices.Equal(needs, []string{"database_password"}) {
		t.Fatalf("needs = %v, error = %v", needs, err)
	}
	needs, _, err = p.VariableNeeds(nil, nil, map[string]bool{"Create": true})
	if err != nil || len(needs) != 0 {
		t.Fatalf("bypassed needs = %v, error = %v", needs, err)
	}
	plan, err := p.BindVariables(nil, map[string]cty.Value{"database_password": cty.StringVal("private-value")})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if len(plan.Definitions["fake"]) != 2 || plan.Definitions["fake"]["first-db"].Value != "private-value" {
		t.Fatal("included definition used the wrong argument scope")
	}
	// Identical source templates can resolve differently, but resolved collisions
	// across files must fail before even Configure is called.
	state.configure = 0
	write("right", strings.Replace(namedDefinition, `"${args.name}-db"`, `"first-db"`, 1))
	p, err = profile.Prepare([]byte(source), filepath.Join(dir, "main.pnk"), dir, fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.BindVariables(nil, map[string]cty.Value{"database_password": cty.StringVal("private-value")})
	if err == nil || !strings.Contains(err.Error(), "duplicate fake definition") || state.configure != 0 {
		t.Fatalf("collision: %v, configure = %d", err, state.configure)
	}
}

func TestDefinitionNameFailuresBeforeConfigure(t *testing.T) {
	for _, tc := range []struct{ label, name, want string }{
		{`${args.name}-db`, "bad/name", "resolved definition name"},
		{`${args.name}-db`, "bad name", "resolved definition name"},
		{`${args.name}-db`, "bad;command", "resolved definition name"},
		{`${args.missing}-db`, "test", "Unsupported attribute"},
		{`${plonk.secret}-db`, "test", "only declared args"},
		{`${read_file("private-key")}`, "test", "function calls"},
		{`${args.name`, "test", ""},
		{`bad/name`, "test", "invalid definition name"},
	} {
		t.Run(tc.label+tc.name, func(t *testing.T) {
			state := &fakeState{}
			task := strings.ReplaceAll(namedTask, `fake("${args.name}-db")`, `log("unused")`)
			source := pluginSettings + strings.Replace(namedDefinition, `${args.name}-db`, tc.label, 1) + task
			p, err := profile.Prepare([]byte(source), "main.pnk", t.TempDir(), fakeSet(t, state))
			if err == nil {
				_, err = p.Bind(map[string]cty.Value{"name": cty.StringVal(tc.name)})
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || state.configure != 0 {
				t.Fatalf("error = %v, configure = %d", err, state.configure)
			}
		})
	}
	state := &fakeState{}
	source := pluginSettings + namedDefinition + "fake \"test-db\" {\n action = \"ping\"\n value = \"unused\"\n}\n" + namedTask
	p, err := profile.Prepare([]byte(source), "main.pnk", t.TempDir(), fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Bind(map[string]cty.Value{"name": cty.StringVal("test")})
	if err == nil || !strings.Contains(err.Error(), "duplicate fake definition") || state.configure != 0 {
		t.Fatalf("static/dynamic collision: %v", err)
	}
}

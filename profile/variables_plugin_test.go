package profile_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

func TestPlonkPluginBindingAndUnusedCredentials(t *testing.T) {
	source := `plugin "fake" {
 endpoint=plonk.endpoint
 token=plonk.token
}
fake "unused" {
 action="ping"
 value=plonk.unused
}
fake "active" {
 action="ping"
 value=plonk.value
}
tasks {
 task "Create" {
 order=10
 setup=[fake("active")]
 }
}`
	state := &fakeState{}
	p, err := profile.Prepare([]byte(source), "test.hcl", t.TempDir(), fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !reflect.DeepEqual(names, []string{"endpoint", "token", "value"}) {
		t.Fatal(names, err)
	}
	if state.configure != 0 {
		t.Fatal("configured plugin during collection")
	}
	if _, err := p.Bind(nil); err == nil {
		t.Fatal("bound missing credentials")
	}
	values := map[string]cty.Value{"endpoint": cty.StringVal("private-endpoint"), "token": cty.StringVal("private-token"), "value": cty.StringVal("42")}
	plan, err := p.BindVariables(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if state.configure != 1 || state.connect != 0 {
		t.Fatal("binding network or duplicate configuration")
	}
	if plan.Definitions["fake"]["active"].Value != "42" {
		t.Fatal("lost short controller value")
	}
	if !reflect.DeepEqual(plan.Definitions["fake"]["active"].Sensitive, []string{"value"}) {
		t.Fatal("short variable not marked sensitive for plugin plans")
	}
	if strings.Contains(plan.Secrets.Text("private-endpoint private-token"), "private-") {
		t.Fatal("non-sensitive attribute leaked plonk value")
	}
	bypass := map[string]bool{"Create": true}
	names, _, err = p.VariableNeeds(nil, nil, bypass)
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	inactive, err := p.BindVariables(nil, nil, map[string]bool{}, bypass)
	if err != nil {
		t.Fatal(err)
	}
	defer inactive.ClosePlugins()
	if state.configure != 1 {
		t.Fatal("configured bypassed provider")
	}
}

func TestGroupedPlonkPluginBindingAndUnusedCredentials(t *testing.T) {
	source := `plugin "fake" {
 endpoint=plonk.proxmox.endpoint
 token=plonk.proxmox.secret
}
fake "unused" {
 action="ping"
 value=plonk.unused
}
fake "active" {
 action="ping"
 value=plonk.proxmox.tuning.value
}
tasks {
 task "Create" {
 order=10
 setup=[fake("active")]
 }
}`
	state := &fakeState{}
	p, err := profile.Prepare([]byte(source), "test.hcl", t.TempDir(), fakeSet(t, state))
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !reflect.DeepEqual(names, []string{"proxmox.endpoint", "proxmox.secret", "proxmox.tuning.value"}) {
		t.Fatal(names, err)
	}
	if state.configure != 0 {
		t.Fatal("configured plugin during collection")
	}
	if _, err := p.Bind(nil); err == nil {
		t.Fatal("bound missing credentials")
	}
	values := map[string]cty.Value{"proxmox.endpoint": cty.StringVal("private-endpoint"), "proxmox.secret": cty.StringVal("private-token"), "proxmox.tuning.value": cty.StringVal("42")}
	plan, err := p.BindVariables(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if state.configure != 1 || state.connect != 0 {
		t.Fatal("binding network or duplicate configuration")
	}
	if plan.Definitions["fake"]["active"].Value != "42" {
		t.Fatal("lost short controller value")
	}
	if !reflect.DeepEqual(plan.Definitions["fake"]["active"].Sensitive, []string{"value"}) {
		t.Fatal("short variable not marked sensitive for plugin plans")
	}
	if strings.Contains(plan.Secrets.Text("private-endpoint private-token"), "private-") {
		t.Fatal("non-sensitive attribute leaked plonk value")
	}
	bypass := map[string]bool{"Create": true}
	names, _, err = p.VariableNeeds(nil, nil, bypass)
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	inactive, err := p.BindVariables(nil, nil, map[string]bool{}, bypass)
	if err != nil {
		t.Fatal(err)
	}
	defer inactive.ClosePlugins()
	if state.configure != 1 {
		t.Fatal("configured bypassed provider")
	}
}

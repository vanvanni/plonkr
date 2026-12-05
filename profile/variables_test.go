package profile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestPlonkValuesRequireResolutionBeforePreparation(t *testing.T) {
	for _, source := range []string{
		`name=plonk.password`,
		`configuration { timezone=plonk.password }`,
		`repository "a" { url=plonk.password }`,
		`tasks { task "a" { script=[plonk.password] } }`,
		`tasks { task "a" { script=[run("a", {password=plonk.password})] } }`,
		`tasks { task "a" { bypass=plonk.password } }`,
		`tasks { task "a" { lock { eval=[plonk.password] } } }`,
	} {
		source = strings.ReplaceAll(source, " { ", " {\n")
		source = strings.ReplaceAll(source, " }", "\n}")
		_, err := Prepare([]byte(source), "test.hcl", t.TempDir())
		var pending *PreparationVariables
		if !errors.As(err, &pending) || !reflect.DeepEqual(pending.Names, []string{"password"}) {
			t.Errorf("%s: %v", source, err)
		}
	}
}

func TestEnvironmentTokens(t *testing.T) {
	tests := map[string][]string{
		`echo "$PLONK_DB" '$PLONK_DB' # ${PLONK_OTHER}`: {"db", "other"},
		`echo $PLONK_DB_SUFFIX ${PLONK_DB:-fallback}`:   {"db", "db_suffix"},
		`echo $OTHER PLONK_DB`:                          nil,
		`echo $PLONK_db`:                                {"invalid token $PLONK_db"},
	}
	for text, want := range tests {
		got := EnvironmentNames(text)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v != %v", text, got, want)
		}
	}
}

func TestVariableNeedsSelectionAndLocks(t *testing.T) {
	p, err := Prepare([]byte(`tasks {
 task "active" {
 order=10
  script=["echo $PLONK_ACTIVE", flag("extra", "echo $PLONK_EXTRA")]
  lock { eval=["echo $PLONK_STATE"] }
 }
 task "inactive" {
 order=20
  bypass=true
  script=["echo $PLONK_UNUSED"]
 }
}`), "test.hcl", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		flags := map[string]bool{"extra": enabled}
		got, _, err := p.VariableNeeds(nil, flags, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"active", "state"}
		if enabled {
			want = []string{"active", "extra", "state"}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal(got, want)
		}
	}
	got, _, err := p.VariableNeeds(nil, nil, map[string]bool{"active": true})
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestSensitiveUnitVariablesAndReusableBinding(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "files"), 0700)
	os.WriteFile(filepath.Join(dir, "files", "test.service"), []byte("[Service]\nEnvironment=PASSWORD=${password}\n"), 0600)
	p, err := Prepare([]byte(`unit "test.service" {
 source="test.service"
 vars={password=plonk.password}
}
tasks {
 task "install" {
 order=10
 setup=[unit("test.service")]
}
}
`), "test.hcl", dir)
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !reflect.DeepEqual(names, []string{"password"}) {
		t.Fatal(names, err)
	}
	for _, value := range []string{"sentinel-first", "sentinel-second"} {
		plan, err := p.BindVariables(nil, map[string]cty.Value{"password": cty.StringVal(value)})
		if err != nil {
			t.Fatal(err)
		}
		u := plan.Units["test.service"]
		if !u.Sensitive || !strings.Contains(u.Content, value) {
			t.Fatal("unit not bound privately")
		}
		plan.ClosePlugins()
	}
}

func FuzzEnvironmentNames(f *testing.F) {
	f.Add(`echo ${PLONK_PASSWORD} $PLONK_db`)
	f.Fuzz(func(t *testing.T, s string) {
		names := EnvironmentNames(s)
		for _, n := range names {
			if !variableName.MatchString(n) && !strings.HasPrefix(n, "invalid token $") {
				t.Fatal(n)
			}
		}
	})
}

func TestSensitiveGroupedUnitVariablesAndReusableBinding(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "files"), 0700)
	os.WriteFile(filepath.Join(dir, "files", "test.service"), []byte("[Service]\nEnvironment=PASSWORD=${password}\n"), 0600)
	p, err := Prepare([]byte(`unit "test.service" {
 source="test.service"
 vars={password=plonk.database.password}
}
tasks {
 task "install" {
 order=10
 setup=[unit("test.service")]
}
}
`), "test.hcl", dir)
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !reflect.DeepEqual(names, []string{"database.password"}) {
		t.Fatal(names, err)
	}
	for _, value := range []string{"sentinel-first", "sentinel-second"} {
		plan, err := p.BindVariables(nil, map[string]cty.Value{"database.password": cty.StringVal(value)})
		if err != nil {
			t.Fatal(err)
		}
		u := plan.Units["test.service"]
		if !u.Sensitive || !strings.Contains(u.Content, value) {
			t.Fatal("unit not bound privately")
		}
		plan.ClosePlugins()
	}
}

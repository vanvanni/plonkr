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

func TestProfileValuesEverywhere(t *testing.T) {
	dir := t.TempDir()
	for _, folder := range []string{"shared", "libraries", "local", "templates"} {
		if err := os.Mkdir(filepath.Join(dir, folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, dir, "shared/base.hcl", `tasks {
 task "Included" {
  order=90
  script=["echo included"]
 }
}`)
	writeFixture(t, dir, "libraries/library.pnk", `snippet "greet" {
 arguments {
  argument "greeting" { type=string }
 }
 commands=["printf '%s' ${shellquote(args.greeting)}", "echo ${plonk.suffix}"]
}`)
	writeFixture(t, dir, "local/check.sh", "printf 'local-script'\n")
	writeFixture(t, dir, "templates/example.service", "[Service]\nEnvironment=GREETING=${greeting}\n")
	values := map[string]cty.Value{}
	for key, value := range map[string]string{
		"title": "Private machine", "include": "shared/base", "timezone": "Europe/Amsterdam",
		"group": "example", "account": "example", "home": "/home/example", "shell": "/bin/bash",
		"snippets_dir": "libraries", "scripts_dir": "local", "files_dir": "templates",
		"repository": "source", "url": "https://example.com/source.git", "checkout": "/srv/source",
		"ref": "main", "unit": "example.service", "template": "example.service", "greeting": "private-greeting",
		"host": "target", "user": "root", "timeout": "1m", "snippet": "greet", "suffix": "private-suffix",
		"script": "check.sh", "command": "printf private-command", "flag": "extra", "message": "private-message",
		"prompt": "Private prompt", "type": "integer",
	} {
		values[key] = cty.StringVal(value)
	}
	values["gid"] = cty.NumberIntVal(1200)
	values["order"] = cty.NumberIntVal(30)
	values["port"] = cty.NumberIntVal(8080)
	values["min_port"] = cty.NumberIntVal(1024)
	values["bypass"] = cty.False
	values["create"] = cty.False
	values["service"] = cty.False
	source := []byte(`name=plonk.title
include=[plonk.include]
plonkr {
 snippets_dir=plonk.snippets_dir
 scripts_dir=plonk.scripts_dir
 files_dir=plonk.files_dir
}
arguments {
 argument "port" {
  type=plonk.type
  prompt=plonk.prompt
  default=plonk.port
  validation { min=plonk.min_port }
 }
}
configuration {
 timezone=plonk.timezone
 groups=[{name=plonk.group, gid=plonk.gid, create=plonk.create}]
 users=[{name=plonk.account, home=plonk.home, shell=plonk.shell,
         groups=[plonk.group], service=plonk.service, create=plonk.create}]
}
repository "source" {
 url=plonk.url
 path=plonk.checkout
 user=plonk.account
 ref=plonk.ref
}
unit "example.service" {
 source=plonk.template
 vars={greeting=plonk.greeting}
}
tasks {
 task "Connect" {
  order=10
  ssh_connect {
   host=plonk.host
   user=plonk.user
   timeout=plonk.timeout
  }
 }
 task "Configure" {
  order=20
  setup=[group(plonk.group), user(plonk.account), repo(plonk.repository), unit(plonk.unit)]
 }
 task "Commands" {
  order=plonk.order
  bypass=plonk.bypass
  script=[run(plonk.snippet, {greeting=plonk.greeting}), script(plonk.script),
          plonk.command, flag(plonk.flag, "echo extra"), log(plonk.message), "echo ${args.port}"]
  lock {
   exists=["/tmp/${plonk.account}"]
   eval=["echo ${plonk.suffix}"]
  }
 }
}`)
	p, err := PrepareWithVariables(source, filepath.Join(dir, "main.pnk"), dir, values)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.FlagNames(), []string{"extra"}) || p.Arguments()[0].Default.AsBigFloat().String() != "8080" {
		t.Fatal("dynamic contracts were not resolved")
	}
	plan, err := p.BindVariables(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if plan.Name != "Private machine" || plan.Timezone != "Europe/Amsterdam" || *plan.Groups["example"].GID != 1200 {
		t.Fatal("configuration values were not bound")
	}
	if plan.Users["example"].Home != "/home/example" || plan.Repositories["source"].Ref != "main" {
		t.Fatal("resource values were not bound")
	}
	if !plan.ProtectCommands || !plan.Units["example.service"].Sensitive {
		t.Fatal("interpolated values lost private transport or unit mode")
	}
	var commands []string
	for _, task := range plan.Tasks {
		for _, step := range task.Steps {
			commands = append(commands, step.Text)
		}
	}
	for _, text := range []string{"private-greeting", "private-suffix", "local-script", "private-command", "private-message", "8080", "echo included"} {
		if !strings.Contains(strings.Join(commands, "\n"), text) {
			t.Errorf("missing expanded command %q", text)
		}
	}
	if plan.Secrets.Text("private-greeting printf private-command") != "[sensitive] [sensitive]" {
		t.Fatal("interpolated values were not masked")
	}
}

func TestProfileValueTypesAndPreparationErrors(t *testing.T) {
	for _, tc := range []struct {
		field, expression string
		value             cty.Value
		want              string
	}{
		{"timezone", "plonk.value", cty.True, "must be a string"},
		{"groups", "[{name=\"app\", gid=plonk.value}]", cty.StringVal("1200"), "must be an integer"},
		{"users", "[{name=\"app\", create=plonk.value}]", cty.StringVal("true"), "must be a bool"},
		{"users", "[{name=plonk.value}]", cty.StringVal("private;invalid"), "invalid Linux user"},
	} {
		t.Run(tc.field+tc.want, func(t *testing.T) {
			p, err := PrepareWithVariables([]byte("configuration {\n"+tc.field+"="+tc.expression+"\n}\n"+oneTask("Check")), "main.hcl", t.TempDir(), map[string]cty.Value{"value": tc.value})
			if err == nil {
				_, err = p.BindVariables(nil, map[string]cty.Value{"value": tc.value})
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private;invalid") {
				t.Fatalf("unsafe or incorrect diagnostic: %v", err)
			}
		})
	}
	_, err := Prepare([]byte("name=plonk.title\nconfiguration { timezone=plonk.timezone }"), "main.hcl", t.TempDir())
	var pending *PreparationVariables
	if !errors.As(err, &pending) || !reflect.DeepEqual(pending.Names, []string{"timezone", "title"}) {
		t.Fatal("missing preparation dependencies:", err)
	}
}

func TestProfileValuesCannotEscapeSetupOrReadMetadata(t *testing.T) {
	for _, value := range []string{"../outside", ".stignore", ".syncthing-state", "~syncthing~temp", "x.sync-conflict-y"} {
		t.Run(value, func(t *testing.T) {
			source := []byte("plonkr { scripts_dir=plonk.directory }\n" + oneTask("Check"))
			_, err := PrepareWithVariables(source, "main.hcl", t.TempDir(), map[string]cty.Value{"directory": cty.StringVal(value)})
			if err == nil {
				t.Fatal("accepted unsafe variable path")
			}
		})
	}
}

func TestProfileValuesIncludeArgumentsAndRebinding(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "child.hcl", `arguments {
 argument "group" { type=string }
}

configuration { groups=[{name=args.group}] }
`)
	source := []byte(`include "child" { arguments={group=plonk.group} }
tasks {
 task "Check" {
  order=10
  script=["echo ${plonk.group}"]
 }
}`)
	values := map[string]cty.Value{"group": cty.StringVal("first")}
	p, err := PrepareWithVariables(source, filepath.Join(dir, "main.hcl"), dir, values)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"second", "third"} {
		plan, err := p.BindVariables(nil, map[string]cty.Value{"group": cty.StringVal(name)})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Groups[resourceID("child", OpGroup, name)].Name != name {
			t.Fatal("include arguments did not follow new binding")
		}
		plan.ClosePlugins()
	}
}

func TestProfileValuesUnitThroughArgumentRemainsPrivate(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, "files/example.service", "[Service]\nEnvironment=TOKEN=${token}\n")
	source := []byte(`arguments {
 argument "token" {
  type=string
  default=plonk.token
 }
}
unit "example.service" {
 source="example.service"
 vars={token=args.token}
}
tasks {
 task "Install" {
  order=10
  setup=[unit("example.service")]
 }
}`)
	values := map[string]cty.Value{"token": cty.StringVal("private-default-token")}
	p, err := PrepareWithVariables(source, "main.pnk", dir, values)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.BindVariables(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	unit := plan.Units["example.service"]
	if !unit.Sensitive || !strings.Contains(unit.Content, "private-default-token") {
		t.Fatal("argument forwarding lost private unit mode or content")
	}
}

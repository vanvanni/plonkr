package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zclconf/go-cty/cty"
)

func TestSSHConnectIdentityFile(t *testing.T) {
	base := t.TempDir()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, want string }{
		{"keys/deploy key", filepath.Join(base, "keys", "deploy key")},
		{"~/.ssh/id_ed25519", filepath.Join(home, ".ssh", "id_ed25519")},
		{filepath.ToSlash(filepath.Join(base, "absolute key")), filepath.Join(base, "absolute key")},
	} {
		source := taskSource("Connect", "order = 0\nssh_connect {\n host = \"web\"\n identity_file = "+strconv.Quote(tc.path)+"\n}")
		plan, err := ParseWithBase([]byte(source), "test.hcl", base)
		if err != nil {
			t.Fatal(err)
		}
		if got := plan.Tasks[0].Steps[0].Connection.IdentityFile; got != tc.want {
			t.Fatalf("identity_file = %q, want %q", got, tc.want)
		}
	}
	for _, value := range []string{`""`, `"   "`, `"bad\npath"`, `"bad\u0000path"`, `true`, `[]`} {
		source := taskSource("Connect", "order = 0\nssh_connect {\n host = \"web\"\n identity_file = "+value+"\n}")
		if _, err := ParseWithBase([]byte(source), "test.hcl", base); err == nil {
			t.Fatalf("accepted identity_file = %s", value)
		}
	}
}

func TestSSHConnectIdentityVariables(t *testing.T) {
	base := t.TempDir()
	source := taskSource("Connect", `order = 0
ssh_connect {
 host = "web"
 identity_file = "${plonk.ssh_dir}/id_ed25519"
}`)
	p, err := Prepare([]byte(source), "test.hcl", base)
	if err != nil {
		t.Fatal(err)
	}
	needs, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !slices.Equal(needs, []string{"ssh_dir"}) {
		t.Fatalf("needs = %v, error = %v", needs, err)
	}
	if _, err := p.Bind(nil); err == nil || !strings.Contains(err.Error(), "missing variable") {
		t.Fatalf("missing identity variable: %v", err)
	}
	needs, _, err = p.VariableNeeds(nil, nil, map[string]bool{"Connect": true})
	if err != nil || len(needs) != 0 {
		t.Fatalf("bypassed needs = %v, error = %v", needs, err)
	}
	plan, err := p.BindVariables(nil, map[string]cty.Value{"ssh_dir": cty.StringVal(filepath.ToSlash(base))})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Tasks[0].Steps[0].Connection.IdentityFile; got != filepath.Join(base, "id_ed25519") {
		t.Fatal(got)
	}
}

func TestSSHConnectOrdering(t *testing.T) {
	plan := parseOK(t, `configuration { users = [{name = "app"}] }
tasks {
 task "Prepare" {
  order = 0
  setup = [log("prepare"), wait("1s")]
 }
 task "Connect" {
  order = 1
  ssh_connect {
   host = "web"
   user = "ubuntu"
  }
 }
 task "Work" {
  order = 2
  script = ["id"]
 }
}`)
	for i, name := range []string{"Prepare", "Connect", "Configuration", "Work"} {
		if plan.Tasks[i].Name != name {
			t.Fatalf("task %d: %+v", i, plan.Tasks)
		}
	}
	if plan.NeedsTarget() || plan.Tasks[1].Steps[0].Duration != 3*time.Minute {
		t.Fatal("runtime target or default timeout not applied")
	}
	if err := plan.ValidateConnection(nil, map[string]bool{"Connect": true}); err == nil {
		t.Fatal("accepted bypassed connection with automatic configuration")
	}
}

func TestSSHConnectInvalid(t *testing.T) {
	for _, body := range []string{
		`ssh_connect {}`, `ssh_connect { host = "" }`,
		"ssh_connect {\n host = \"web\"\n source = \"fake.web\"\n}",
		`ssh_connect { host = "-oProxyCommand=bad" }`,
		"ssh_connect {\n host = \"web\"\n user = \"bad user\"\n}",
		"ssh_connect {\n host = \"root@web\"\n user = \"ubuntu\"\n}",
		"ssh_connect {\n host = \"web\"\n timeout = \"auto\"\n}",
		`ssh_connect { source = "fake" }`, `ssh_connect { source = "fake.missing" }`,
		"ssh_connect { host = \"web\" }\nssh_connect { host = \"other\" }",
		"ssh_connect { host = \"web\" }\nscript = [\"id\"]",
		"ssh_connect { host = \"web\" }\nlock { exists = [\"/tmp/a\"] }",
	} {
		t.Run(body, func(t *testing.T) {
			if _, err := Parse([]byte(taskSource("Connect", "order = 0\n"+body)), "bad.hcl"); err == nil {
				t.Fatal("accepted invalid connection")
			}
		})
	}
	for _, source := range []string{
		"tasks {\n task \"Early\" {\n order = 0\n script = [\"id\"]\n }\n task \"Connect\" {\n order = 1\n ssh_connect { host = \"web\" }\n }\n}",
		"tasks {\n task \"First\" {\n order = 0\n ssh_connect { host = \"web\" }\n }\n task \"Second\" {\n order = 1\n ssh_connect { host = \"other\" }\n }\n}",
	} {
		if _, err := Parse([]byte(source), "bad.hcl"); err == nil {
			t.Fatal("accepted invalid connection order")
		}
	}
}

func TestSSHConnectArgumentsAndIncludes(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "base.hcl", "configuration { groups = [{name = \"app\"}] }\n")
	source := `include = ["base"]
arguments {
 argument "host" { type = string }
}

configuration { users = [{name = "app"}] }
tasks {
 task "Connect" {
  order = 0
  ssh_connect {
   host = args.host
   timeout = "1s"
  }
 }
}`
	p, err := Prepare([]byte(source), dir+"/root.hcl", dir)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(map[string]cty.Value{"host": cty.StringVal("web")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Tasks) != 3 || plan.Tasks[0].Name != "Connect" || !plan.Tasks[1].Baseline || !plan.Tasks[2].Baseline {
		t.Fatalf("included configuration not deferred: %+v", plan.Tasks)
	}
	if _, err := p.Bind(map[string]cty.Value{"host": cty.StringVal("bad host")}); err == nil {
		t.Fatal("accepted invalid bound host")
	}
}

func TestSSHConnectDefersIncludedTasks(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "base.pnk", `configuration { groups = [{name = "app"}] }
tasks {
 task "Install" {
  order = 0
  script = ["apt-get update"]
  lock { exists = ["/tmp/installed"] }
 }
}`)
	writeFixture(t, dir, "left.hcl", "include = [\"base\"]\n"+oneTask("Left"))
	writeFixture(t, dir, "right.hcl", `include = ["base"]
tasks {
 task "Included controller work" {
  order = 0
  setup = [log("included")]
 }
}`)
	source := `include = ["left", "right"]
configuration { timezone = "UTC" }
tasks {
 task "Prepare machine" {
  order = 10
  setup = [log("prepare")]
 }
 task "Connect" {
  order = 20
  ssh_connect { host = "web" }
 }
 task "Root work" {
  order = 30
  script = ["id"]
 }
}`
	plan, err := ParseWithBase([]byte(source), dir+"/root.pnk", dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Prepare machine", "Connect", "Configuration", "Configuration", "Install", "Left", "Included controller work", "Root work"}
	if got := taskNames(plan); !slices.Equal(got, want) {
		t.Fatalf("tasks = %v, want %v", got, want)
	}
	if plan.Tasks[2].Source != "base" || plan.Tasks[3].Source != "" ||
		plan.Tasks[4].Source != "base" || plan.Tasks[5].Source != "left" || plan.Tasks[6].Source != "right" {
		t.Fatalf("include provenance lost: %+v", plan.Tasks)
	}
	if plan.Tasks[4].Lock.IsZero() {
		t.Fatal("included lock lost")
	}
	if err := plan.ValidateConnection(nil, map[string]bool{"Connect": true}); err == nil {
		t.Fatal("accepted bypassed connection with included SSH work")
	}
	// Bypassing an include must not move any work ahead of connection.
	if err := plan.ValidateConnection(nil, map[string]bool{"Install": true}); err != nil {
		t.Fatal(err)
	}
}

func TestSSHConnectMustBeInSelectedProfile(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "connect.hcl", taskSource("Connect", "order = 0\nssh_connect { host = \"web\" }"))
	_, err := ParseWithBase([]byte(`include = ["connect"]`), dir+"/root.hcl", dir)
	if err == nil || !strings.Contains(err.Error(), "ssh_connect must be in the selected profile") {
		t.Fatalf("included connection: %v", err)
	}
}

func TestSSHDestination(t *testing.T) {
	for _, tc := range []struct{ host, user, want string }{
		{"web", "ubuntu", "ubuntu@web"}, {"root@web", "", "root@web"},
		{"[::1]", "root", "root@[::1]"}, {"web", "bad\nuser", ""},
		{"-oOption", "", ""}, {"root@web", "other", ""},
	} {
		got, err := SSHDestination(tc.host, tc.user)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("%+v: %s %v", tc, got, err)
		}
	}
	if _, err := Parse([]byte(taskSource("Old wait", "order = 0\n"+`script = [wait_until("true", "1m")]`)), "old.hcl"); err == nil || !strings.Contains(err.Error(), "unknown") && !strings.Contains(err.Error(), "Unknown") {
		t.Fatalf("removed function accepted: %v", err)
	}
}

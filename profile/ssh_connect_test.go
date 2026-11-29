package profile

import (
	"strings"
	"testing"
	"time"

	"github.com/zclconf/go-cty/cty"
)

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

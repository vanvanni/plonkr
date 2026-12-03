package provision

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/runner"
)

func TestProviderSSHDiscovery(t *testing.T) {
	capture := installFakeSSH(t)
	connected, closed, discovered, created := 0, 0, 0, false
	provider := plugin.New(plugin.Spec[struct{}]{
		Name:      "fake",
		Configure: func(d *plugin.Decoder) (struct{}, error) { return struct{}{}, d.Err() },
		Connect:   func(context.Context, struct{}) error { connected++; return nil },
		Close:     func(struct{}) error { closed++; return nil },
		Objects: []plugin.Object[struct{}]{plugin.NewObject(plugin.ObjectSpec[struct{}, string]{
			Name: "vm", Decode: func(d *plugin.Decoder) (string, error) { return d.Label(), d.Err() },
			Read: func(_ context.Context, _ plugin.Run[struct{}], want string) (string, bool, error) {
				return want, created, nil
			},
			Create: func(context.Context, plugin.Run[struct{}], string) error { created = true; return nil },
			Delete: func(context.Context, plugin.Run[struct{}], string) error { return nil },
			Diff:   func(string, string) []plugin.Change { return nil },
			SSH: func(ctx context.Context, _ struct{}, name string) (plugin.SSHConfig, error) {
				discovered++
				if _, ok := ctx.Deadline(); !ok || !created || name != "web" {
					return plugin.SSHConfig{}, errors.New("invalid discovery context")
				}
				return plugin.SSHConfig{Host: "discovered-web", User: "ubuntu"}, nil
			},
		})},
	})
	set, err := plugin.NewSet(provider)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	identity := filepath.Join(dir, "deploy key")
	if err := os.WriteFile(identity, []byte("fixture key; must never be sent to the target"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base.pnk"), []byte(`tasks {
 task "Included work" {
  order = 0
  script = ["echo included"]
 }
}`), 0600); err != nil {
		t.Fatal(err)
	}
	source := `include = ["base"]
plugin "fake" {}
fake "web" { action = "vm" }
tasks {
 task "Create" {
  order = 0
  setup = [fake("web")]
 }
 task "Connect" {
  order = 1
  ssh_connect {
   source = "fake.web"
   identity_file = "deploy key"
   timeout = "15s"
  }
 }
 task "Work" {
  order = 2
  script = ["id"]
 }
}`
	p, err := profile.Prepare([]byte(source), "runtime.hcl", dir, set)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	e := Executor{Plan: plan, SSH: runner.SSH{Host: "must-not-use"}}
	if err := e.Execute(t.Context(), plan.Tasks[2].Steps[0], io.Discard, io.Discard); err == nil {
		t.Fatal("SSH allowed before connection")
	}
	if err := e.Preview(t.Context(), plan.Tasks[0].Steps[0], io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if discovered != 0 || created {
		t.Fatal("dry-run discovered or created machine")
	}
	var scripts []string
	_, err = runner.Run(t.Context(), plan, runner.Options{}, func(ctx context.Context, step profile.Step, stdout, stderr io.Writer) error {
		if step.Op == profile.OpShell {
			if !created || discovered != 1 || e.SSH.Host != "ubuntu@discovered-web" {
				t.Fatal("script ran before machine creation and connection")
			}
			scripts = append(scripts, step.Text)
		}
		if err := e.Execute(ctx, step, stdout, stderr); err != nil {
			return err
		}
		if step.Op == profile.OpSSHConnect || step.Op == profile.OpShell {
			inv := readCapture(t, capture)
			i := slices.Index(inv.Args, "-i")
			if i < 0 || i+1 >= len(inv.Args) || inv.Args[i+1] != identity ||
				!slices.Contains(inv.Args, "IdentitiesOnly=yes") || strings.Contains(inv.Stdin, "fixture key") {
				t.Fatalf("identity not preserved for %s: %+v", step.Op, inv)
			}
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(scripts, []string{"echo included", "id"}) {
		t.Fatalf("script order: %v", scripts)
	}
	if discovered != 1 || connected != 1 || !created || e.SSH.Host != "ubuntu@discovered-web" {
		t.Fatalf("discovered=%d connected=%d created=%t SSH=%+v", discovered, connected, created, e.SSH)
	}
	inv := readCapture(t, capture)
	if !strings.Contains(strings.Join(inv.Args, " "), "ubuntu@discovered-web") {
		t.Fatal(inv)
	}
	if err := plan.CloseConnections(); err != nil || closed != 1 {
		t.Fatalf("close: %v %d", err, closed)
	}
}

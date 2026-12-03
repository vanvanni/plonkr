package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestE2ESSHIdentityFile(t *testing.T) {
	for _, mode := range []string{"run", "validate", "dry-run", "missing-variable"} {
		t.Run(mode, func(t *testing.T) {
			env := newE2E(t)
			path := env.profile(`tasks {
 task "Connect" {
  order = 0
  ssh_connect {
   host = "runtime-web"
   identity_file = "${plonk.ssh_dir}/identity key"
   timeout = "15s"
  }
 }
 task "Work" {
  order = 1
  script = ["id"]
 }
}`)
			base := filepath.Dir(path)
			key := filepath.Join(base, "identity key")
			if mode != "missing-variable" {
				content := `ssh_dir = "` + filepath.ToSlash(base) + `"`
				if err := os.WriteFile(filepath.Join(base, ".plonkr"), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Only execution needs a key file; offline modes must never open it.
			if mode == "run" {
				if err := os.WriteFile(key, []byte("fixture private key contents"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"run", path, "--no-tui"}
			if mode == "validate" {
				args = []string{"validate", path}
			} else if mode == "dry-run" {
				args = append(args, "--dry-run")
			}
			out, errOut, err := runWith(t.Context(), args...)
			if mode == "missing-variable" {
				if err == nil || !strings.Contains(err.Error(), "ssh_dir") {
					t.Fatalf("expected missing identity variable: %v", err)
				}
			} else if err != nil {
				t.Fatalf("%v: %s %s", err, out, errOut)
			}
			if mode != "run" {
				env.noConnections()
				return
			}
			calls := env.calls()
			if len(calls) < 2 {
				t.Fatalf("missing connection or work: %+v", calls)
			}
			for _, call := range calls {
				i := slices.Index(call.Args, "-i")
				if i < 0 || i+1 >= len(call.Args) || call.Args[i+1] != key ||
					!slices.Contains(call.Args, "IdentitiesOnly=yes") || strings.Contains(call.Stdin, "fixture private key") {
					t.Fatalf("unexpected SSH invocation: %+v", call)
				}
			}
		})
	}
}

func TestE2ESSHConnect(t *testing.T) {
	for _, mode := range []string{"run", "dry-run", "bypass"} {
		t.Run(mode, func(t *testing.T) {
			env := newE2E(t)
			path := env.profile(`configuration { users = [{name = "app"}] }
tasks {
 task "Connect" {
  order = 0
  ssh_connect {
   host = "runtime-web"
   user = "ubuntu"
   timeout = "15s"
  }
 }
 task "Work" {
  order = 1
  script = ["echo connected"]
 }
}`)
			args := []string{"run", path, "--no-tui"}
			if mode == "dry-run" {
				args = append(args, "--dry-run")
			}
			if mode == "bypass" {
				args = append(args, "--bypass", "Connect")
			}
			out, _, err := runWith(t.Context(), args...)
			if mode == "bypass" {
				if err == nil || !strings.Contains(err.Error(), "cannot be bypassed") {
					t.Fatal(err)
				}
				env.noConnections()
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if mode == "dry-run" {
				env.noConnections()
				return
			}
			calls := env.calls()
			if len(calls) != 3 {
				t.Fatalf("expected probe, baseline, script: %+v", calls)
			}
			for _, call := range calls {
				if !strings.Contains(strings.Join(call.Args, " "), "ubuntu@runtime-web") {
					t.Fatal(call)
				}
			}
			if !strings.Contains(calls[0].Args[len(calls[0].Args)-1], "true") || !strings.Contains(out, "SSH target: ubuntu@runtime-web") {
				t.Fatal(out)
			}
		})
	}
}

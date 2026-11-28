package cmd

import (
	"strings"
	"testing"
)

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

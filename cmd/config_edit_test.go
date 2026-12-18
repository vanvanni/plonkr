package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigEditCLI(t *testing.T) {
	env := newE2E(t)
	snippets := filepath.Join(env.dir, "snippets")
	if err := os.Mkdir(snippets, 0700); err != nil {
		t.Fatal(err)
	}
	snippet := `snippet "configure-agent" {
  arguments {
    argument "spool_directory" { type = string }
  }
  commands = [config_edit("/etc/metrics-agent/agent.ini", {
    section = "collector"
    set = { spool_directory = args.spool_directory, batch_size = 250 }
    replace = [{ from = "# old line", to = "# config-edit-test-value" }]
  })]
}`
	if err := os.WriteFile(filepath.Join(snippets, "agent.pnk"), []byte(snippet), 0600); err != nil {
		t.Fatal(err)
	}
	file := env.profile(`arguments {
  argument "spool_directory" {
    type = string
    default = "/var/lib/metrics-agent/spool"
  }
}
tasks {
  task "Configure the metrics agent" {
    order = 10
    script = [run("configure-agent", { spool_directory = args.spool_directory })]
  }
}`)
	for _, args := range [][]string{
		{"validate", file},
		{"run", "example.invalid", file, "--dry-run", "--no-tui"},
	} {
		out, stderr, err := runWith(t.Context(), args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, stderr)
		}
		if strings.Contains(out+stderr, "config-edit-test-value") {
			t.Fatal("preview exposed replacement text")
		}
	}
	_, _, err := runWith(t.Context(), "run", "example.invalid", file, "--no-tui", "--arg", "spool_directory=/tmp\ninvalid")
	if err == nil || !strings.Contains(err.Error(), "single-line") {
		t.Fatalf("invalid bound value: %v", err)
	}
	env.noConnections()
	out, stderr, err := runWith(t.Context(), "run", "example.invalid", file, "--no-tui")
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, out, stderr)
	}
	count := 0
	for _, call := range env.calls() {
		if strings.Contains(strings.Join(call.Args, " "), "config-edit-test-value") {
			t.Fatal("replacement text appeared in SSH argv")
		}
		if strings.Contains(call.Stdin, `"batch_size":"250"`) &&
			strings.Contains(call.Stdin, `"spool_directory":"/var/lib/metrics-agent/spool"`) &&
			strings.Contains(call.Stdin, "config-edit-test-value") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d config edit payloads, want 1", count)
	}
}

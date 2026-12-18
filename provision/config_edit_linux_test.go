package provision

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/profile"
)

func TestRemoteConfigEditor(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	path := filepath.Join(t.TempDir(), "agent.ini")
	original := "# Local buffering\r\n[collector]\r\n#spool_directory = /var/cache/metrics # default\r\ninterval_seconds  =  60\r\n\r\n[exporter]\r\ninterval_seconds = 120"
	want := "# Local buffering\r\n# Keep the spool on persistent storage.\r\n[collector]\r\nspool_directory = /var/lib/metrics-agent/spool\r\ninterval_seconds  =  30\r\nbatch_size = 250\r\n\r\n[exporter]\r\ninterval_seconds = 120"
	if err := os.WriteFile(path, []byte(original), 0640); err != nil {
		t.Fatal(err)
	}
	edit := profile.ConfigEdit{
		Path: path, Section: "collector",
		Set:     map[string]string{"spool_directory": "/var/lib/metrics-agent/spool", "interval_seconds": "30", "batch_size": "250"},
		Replace: []profile.LineReplacement{{From: "# Local buffering", To: "# Local buffering\n# Keep the spool on persistent storage."}},
	}
	run := func() (string, error) {
		t.Helper()
		data, err := json.Marshal(edit)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), python, "-I", "-c", configEditor)
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	check := func(want string) os.FileInfo {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("target content = %q, err = %v, want %q", data, err, want)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0640 {
			t.Fatalf("mode = %o, want 640", info.Mode().Perm())
		}
		return info
	}
	if out, err := run(); err != nil || !strings.Contains(out, "Updated config") {
		t.Fatalf("first edit: %v: %s", err, out)
	}
	first := check(want)
	if out, err := run(); err != nil || !strings.Contains(out, "already up to date") {
		t.Fatalf("repeat edit: %v: %s", err, out)
	}
	if !os.SameFile(first, check(want)) {
		t.Fatal("repeat edit replaced an unchanged file")
	}

	ambiguous := original + "\n[collector]\n"
	if err := os.WriteFile(path, []byte(ambiguous), 0640); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "exactly one matching INI section") {
		t.Fatalf("ambiguous section: %v: %s", err, out)
	}
	check(ambiguous)

	missing := strings.Replace(original, "# Local buffering", "# Different comment", 1)
	if err := os.WriteFile(path, []byte(missing), 0640); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "exactly one old or desired match") {
		t.Fatalf("missing match: %v: %s", err, out)
	}
	check(missing)

	edit.Path = filepath.Join(filepath.Dir(path), "link.ini")
	if err := os.Symlink(path, edit.Path); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil {
		t.Fatalf("symlink edit succeeded: %s", out)
	}
	check(missing)
}

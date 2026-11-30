package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInitStarter(t *testing.T) {
	for _, cwd := range []bool{false, true} {
		t.Run(map[bool]string{false: "directory", true: "cwd"}[cwd], func(t *testing.T) {
			dir := t.TempDir()
			args := []string{"init", dir}
			if cwd {
				t.Chdir(dir)
				args = []string{"init"}
			}
			out, _, err := runCLI(t, args...)
			if err != nil || !strings.Contains(out, "Setup ready") {
				t.Fatalf("init: %v\n%s", err, out)
			}
			for _, name := range []string{
				".plonkr", ".plonkr.example", ".gitignore", "README.md", "main.hcl",
				"shared/base.hcl", "snippets/inspect.hcl", "scripts/inspect.sh", "files/units/example.service",
			} {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(filepath.Join(dir, ".plonkr"))
				if err != nil || info.Mode().Perm() != 0600 {
					t.Fatalf("variables permissions: %v %v", info, err)
				}
			}
			out, _, err = runCLI(t, "validate", "main", "--profiles-dir", dir)
			if err != nil || !strings.Contains(out, "uname -n") || !strings.Contains(out, "uname -s") {
				t.Fatalf("validate starter: %v\n%s", err, out)
			}
			out, _, err = runCLI(t, "run", "example.invalid", "main", "--profiles-dir", dir, "--dry-run")
			if err != nil {
				t.Fatalf("dry run: %v\n%s", err, out)
			}
			_, _, err = runCLI(t, args...)
			if err == nil {
				t.Fatal("second init must report conflicts")
			}
		})
	}
}

func TestInitConflictPreservesFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.hcl")
	if err := os.WriteFile(path, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	_, _, err := runCLI(t, "init", dir)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict: %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep me" {
		t.Fatal("existing file modified")
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("wrote starter before checking conflicts: %v", err)
	}
}

func TestInitRejectsSymlinkDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "scripts")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, _, err := runCLI(t, "init", dir)
	if err == nil {
		t.Fatal("accepted symlink directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside modified: %v %v", entries, err)
	}
}

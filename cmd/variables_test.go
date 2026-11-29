package cmd

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const variableProfile = `tasks {
 task "Secrets" {
  order=10
  script=["printf '%s' \"$PLONK_PASSWORD\""]
 }
}`

func TestVariablesPreflightCLI(t *testing.T) {
	env := newE2E(t)
	p := env.profile(variableProfile)
	for _, mode := range []string{"run", "validate", "preview", "bypass"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"run", "h", p}
			if mode == "validate" {
				args = []string{"validate", p}
			}
			if mode == "preview" {
				args = append(args, "--dry-run")
			}
			if mode == "bypass" {
				args = append(args, "--bypass", "Secrets", "--dry-run")
			}
			out, _, err := runWith(t.Context(), args...)
			if mode == "run" {
				if err == nil || !strings.Contains(err.Error(), "password") {
					t.Fatal(err)
				}
				if len(env.logs()) != 0 {
					t.Fatal("opened log before missing variable error")
				}
			} else if err != nil {
				t.Fatal(out, err)
			}
			if mode == "validate" || mode == "preview" {
				if !strings.Contains(out, "Unresolved variables: password") {
					t.Fatal(out)
				}
			}
			env.noConnections()
		})
	}
}

func TestVariablesNoLeakCLI(t *testing.T) {
	sentinel := "SENTINEL-private-'quotes'-7f3a"
	encoded := base64.StdEncoding.EncodeToString([]byte(sentinel))
	env := newE2E(t, fakeRule{Contains: "$PLONK_PASSWORD", Stdout: sentinel + "\n" + encoded + "\n", Stderr: sentinel, Exit: 7})
	p := env.profile(variableProfile)
	variables := filepath.Join(filepath.Dir(p), ".plonkr")
	if err := os.WriteFile(variables, []byte(fmt.Sprintf("password=%q\n", sentinel)), 0600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runWith(t.Context(), "run", "h", p, "--no-tui")
	if ExitCode(err) != 7 {
		t.Fatalf("lost exit code: %v", err)
	}
	texts := []string{out, errOut, ErrorText(err)}
	for _, path := range env.logs() {
		data, _ := os.ReadFile(path)
		texts = append(texts, string(data))
	}
	for _, text := range texts {
		if strings.Contains(text, sentinel) || strings.Contains(text, encoded) {
			t.Fatal("secret leaked")
		}
	}
	if !strings.Contains(out, "[sensitive]") {
		t.Fatal("missing redacted output")
	}
}

func TestVariablesTTYPrecedesJournal(t *testing.T) {
	env := newE2E(t)
	p := env.profile(variableProfile)
	file := filepath.Join(filepath.Dir(p), ".plonkr")
	os.WriteFile(file, []byte("password=\"private-value\"\n"), 0600)
	_, _, err := runWith(t.Context(), "run", "h", p, "--tty")
	if err == nil || !strings.Contains(err.Error(), "--tty") {
		t.Fatal(err)
	}
	env.noConnections()
	if len(env.logs()) != 0 {
		t.Fatal("TTY error opened log")
	}
}

func TestVariableSizePrecedesJournal(t *testing.T) {
	env := newE2E(t)
	p := env.profile(strings.Replace(variableProfile, "$PLONK_PASSWORD", "$PLONK_A$PLONK_B$PLONK_C", 1))
	var source strings.Builder
	for _, n := range []string{"a", "b", "c"} {
		fmt.Fprintf(&source, "%s=%q\n", n, strings.Repeat(n, 64<<10))
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(p), ".plonkr"), []byte(source.String()), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := runWith(t.Context(), "run", "h", p)
	if err == nil || !strings.Contains(err.Error(), "128 KiB") {
		t.Fatal(err)
	}
	env.noConnections()
	if len(env.logs()) != 0 {
		t.Fatal("size error opened journal")
	}
}

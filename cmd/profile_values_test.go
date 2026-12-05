package cmd

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileValuesCLI(t *testing.T) {
	for _, mode := range []string{"validate", "preview", "run"} {
		t.Run(mode, func(t *testing.T) {
			env := newE2E(t, fakeRule{Contains: "plonkr_script", Stdout: "private-user-token"})
			p := env.profile(`name=plonk.title
configuration {
 timezone=plonk.timezone
 groups=[{name=plonk.account, gid=plonk.gid}]
 users=[{name=plonk.account, groups=[plonk.account]}]
}
tasks {
 task "Check" {
  order=plonk.order
  bypass=plonk.bypass
  script=["printf '%s' ${shellquote(plonk.token)}", "echo $PLONK_ENVIRONMENT"]
 }
}`)
			variables := filepath.Join(env.dir, "custom.plonkr")
			if err := os.WriteFile(variables, []byte(`title="private-title"
timezone="Europe/Amsterdam"
account="privateaccount"
gid=1200
order=10
bypass=false
token="private-user-token"
environment="private-environment-token"
`), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"validate", p, "--plonk-file", variables}
			if mode != "validate" {
				args = []string{"run", "host", p, "--plonk-file=" + variables, "--no-tui"}
			}
			if mode == "preview" {
				args = append(args, "--dry-run")
			}
			out, errOut, err := runWith(t.Context(), args...)
			if err != nil {
				t.Fatal(out, errOut, err)
			}
			texts := []string{out, errOut}
			for _, log := range env.logs() {
				data, err := os.ReadFile(log)
				if err != nil {
					t.Fatal(err)
				}
				texts = append(texts, string(data))
			}
			for _, text := range texts {
				for _, sentinel := range []string{"private-title", "privateaccount", "private-user-token", "private-environment-token"} {
					if strings.Contains(text, sentinel) {
						t.Fatal("profile value leaked to output or logs")
					}
				}
			}
			if mode != "run" {
				env.noConnections()
				return
			}
			calls := env.calls()
			if len(calls) != 5 {
				t.Fatalf("expected groups, users, timezone and two commands, got %d", len(calls))
			}
			for _, call := range calls {
				argv := strings.Join(call.Args, " ")
				for _, sentinel := range []string{"privateaccount", "private-user-token", "private-environment-token"} {
					if strings.Contains(argv, sentinel) || strings.Contains(argv, base64.StdEncoding.EncodeToString([]byte(sentinel))) {
						t.Fatal("interpolated value leaked to SSH argv")
					}
				}
				if !strings.Contains(argv, "plonkr_script") {
					t.Fatal("managed operation bypassed protected command transport")
				}
			}
		})
	}
}

func TestProfileValuesMissingInvalidAndTTYStopBeforeSSH(t *testing.T) {
	for _, mode := range []string{"missing", "invalid", "tty", "preview", "validate"} {
		t.Run(mode, func(t *testing.T) {
			env := newE2E(t)
			p := env.profile(`configuration { users=[{name=plonk.account}] }`)
			if mode == "invalid" || mode == "tty" {
				value := "invalid;private-account"
				if mode == "tty" {
					value = "example"
				}
				if err := os.WriteFile(filepath.Join(env.dir, ".plonkr"), []byte(fmt.Sprintf("account=%q", value)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"run", "host", p}
			if mode == "preview" {
				args = append(args, "--dry-run")
			}
			if mode == "tty" {
				args = append(args, "--tty")
			}
			if mode == "validate" {
				args = []string{"validate", p}
			}
			out, _, err := runWith(t.Context(), args...)
			if mode == "preview" || mode == "validate" {
				if err != nil || !strings.Contains(out, "Unresolved variables: account") {
					t.Fatal(out, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "invalid;private-account") {
				t.Fatal("missing or unsafe preflight failure:", err)
			}
			env.noConnections()
			if len(env.logs()) != 0 {
				t.Fatal("opened journal before preflight finished")
			}
		})
	}
}

func TestProfileValuesDynamicFlagHelpAndDefaults(t *testing.T) {
	env := newE2E(t)
	p := env.profile(`arguments {
 argument "port" {
  type=integer
  default=plonk.port
 }
}
tasks {
 task "Check" {
  order=10
  script=[flag(plonk.flag, "echo ${args.port}")]
 }
}`)
	if err := os.WriteFile(filepath.Join(env.dir, ".plonkr"), []byte("port=8080\nflag=\"private-feature\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"run", "host", p, "--help"},
		{"run", "host", p, "--private-feature", "--dry-run"},
		{"validate", p},
	} {
		out, errOut, err := runWith(t.Context(), args...)
		if err != nil || strings.Contains(out+errOut, "private-feature") || strings.Contains(out+errOut, "8080") {
			t.Fatal("dynamic contracts failed or leaked:", out, errOut, err)
		}
	}
	env.noConnections()
}

func TestProfileValuesDerivedErrorsAreMasked(t *testing.T) {
	for _, source := range []string{
		`include=[plonk.choose ? "invalid-private-path/../escape" : "base"]`,
		`configuration { users=[{name=plonk.choose ? "invalid;private-account" : "valid"}] }`,
		`tasks {
 task "Check" {
  order=10
  script=[log("message", plonk.choose ? "invalid-private-color" : "red")]
 }
}`,
	} {
		env := newE2E(t)
		p := env.profile(source)
		if err := os.WriteFile(filepath.Join(env.dir, ".plonkr"), []byte("choose=true\n"), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, err := runWith(t.Context(), "validate", p)
		if err == nil || strings.Contains(err.Error(), "private-path") || strings.Contains(err.Error(), "private-account") || strings.Contains(err.Error(), "private-color") {
			t.Fatal("derived value leaked or error was lost:", err)
		}
		env.noConnections()
	}
}

func TestProfileValuesDerivedThroughNestedSnippets(t *testing.T) {
	const derived = "private-computed-snippet-value"
	env := newE2E(t, fakeRule{Contains: "plonkr_script", Stdout: derived})
	if err := os.Mkdir(filepath.Join(env.dir, "snippets"), 0700); err != nil {
		t.Fatal(err)
	}
	snippets := `snippet "first" {
 arguments { argument "choose" { type=bool } }
 commands=[run("second", {choose=args.choose})]
}
snippet "second" {
 arguments { argument "choose" { type=bool } }
 commands=["printf '%s' ${shellquote(args.choose ? "private-computed-snippet-value" : "safe")}"]
}`
	snippets = strings.ReplaceAll(snippets, "arguments { argument", "arguments {\n argument")
	snippets = strings.ReplaceAll(snippets, "type=bool } }", "type=bool }\n }")
	if err := os.WriteFile(filepath.Join(env.dir, "snippets", "values.pnk"), []byte(snippets), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.dir, ".plonkr"), []byte("choose=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := env.profile(`tasks {
 task "Check" {
  order=10
  script=[run("first", {choose=plonk.choose})]
 }
}`)
	out, errOut, err := runWith(t.Context(), "run", "host", p, "--no-tui")
	if err != nil || strings.Contains(out+errOut, derived) || !strings.Contains(out, "[sensitive]") {
		t.Fatal("computed snippet value leaked or binding failed:", out, errOut, err)
	}
	for _, log := range env.logs() {
		data, err := os.ReadFile(log)
		if err != nil || strings.Contains(string(data), derived) {
			t.Fatal("computed snippet value leaked to journal:", err)
		}
	}
}

package cmd

import (
	"os"
	"strings"
	"testing"
)

const mariaDBSimpleProfile = `plugin "mariadb" {
 users = [{ name = "ogp", password = "cli-sentinel-'\\;$()", host = "%",
 grants = [{ database = "app_data", privileges = ["SELECT", "INSERT"] }] }]
}
tasks {
 task "Socket" {
  order = 1
  mariadb_connect {}
 }
 task "Database" {
  order = 2
  script = [mariadb_create_database({ name = "app_data" }), mariadb_create_users(), "echo finished"]
 }
}
`

func TestMariaDBSimpleCLITransport(t *testing.T) {
	env := newE2E(t)
	file := env.profile(mariaDBSimpleProfile)
	for _, args := range [][]string{
		{"validate", file},
		{"run", "example.invalid", file, "--dry-run", "--no-tui"},
	} {
		out, stderr, err := runWith(t.Context(), args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, stderr)
		}
		if strings.Contains(out+stderr, "cli-sentinel") {
			t.Fatal("offline output disclosed password")
		}
	}
	env.noConnections()
	out, stderr, err := runWith(t.Context(), "run", "example.invalid", file, "--no-tui")
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, out, stderr)
	}
	want := []string{"SELECT 1;", "CREATE DATABASE IF NOT EXISTS `app_data`", "CREATE USER IF NOT EXISTS 'ogp'@'%'", "GRANT INSERT, SELECT ON `app\\_data`.* TO 'ogp'@'%'"}
	index := 0
	for _, call := range env.calls() {
		args := strings.Join(call.Args, " ")
		if strings.Contains(args, "cli-sentinel") || strings.Contains(args, "CREATE USER") {
			t.Fatal("SQL or password entered SSH argv")
		}
		if strings.Contains(call.Stdin, "SET SESSION sql_mode") {
			if index >= len(want) || !strings.Contains(call.Stdin, want[index]) {
				t.Fatalf("SQL order changed at operation %d", index)
			}
			index++
		}
	}
	if index != len(want) {
		t.Fatalf("got %d SQL payloads, want %d", index, len(want))
	}
	for _, log := range env.logs() {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		out += string(data)
	}
	if strings.Contains(out+stderr, "cli-sentinel") {
		t.Fatal("output or journal disclosed password")
	}
}

func TestMariaDBCLIInvalidBeforeSSH(t *testing.T) {
	for _, replacement := range []struct{ from, to string }{
		{`privileges = ["SELECT", "INSERT"]`, `privileges = ["SUPER"]`},
		{`name = "ogp"`, `name = "root"`},
		{`mariadb_create_users()`, `mariadb_create_user("missing")`},
		{`password = "cli-sentinel-'\\;$()"`, `password = ""`},
		{`name = "app_data"`, `name = "mysql"`},
	} {
		t.Run(replacement.to, func(t *testing.T) {
			env := newE2E(t)
			file := env.profile(strings.ReplaceAll(mariaDBSimpleProfile, replacement.from, replacement.to))
			_, _, err := runWith(t.Context(), "run", "example.invalid", file, "--no-tui")
			if err == nil {
				t.Fatal("invalid configuration executed")
			}
			env.noConnections()
			if len(env.logs()) != 0 {
				t.Fatal("invalid configuration opened a run journal")
			}
		})
	}
}

func TestMariaDBCLIFailureStopsLaterSteps(t *testing.T) {
	env := newE2E(t, fakeRule{Contains: "command -v mariadb", Exit: 1})
	file := env.profile(mariaDBSimpleProfile)
	_, _, err := runWith(t.Context(), "run", "example.invalid", file, "--no-tui")
	if err == nil {
		t.Fatal("failed connection accepted")
	}
	for _, call := range env.calls() {
		if strings.Contains(call.Stdin, "CREATE DATABASE") || strings.Contains(strings.Join(call.Args, " "), "echo finished") {
			t.Fatal("continued after failed MariaDB connection")
		}
	}
}

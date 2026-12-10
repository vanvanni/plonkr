package profile_test

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugins"
	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

func TestDatabaseServerWorkflow(t *testing.T) {
	base, err := filepath.Abs("../examples/database-server")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(base, "main.pnk"))
	if err != nil {
		t.Fatal(err)
	}
	keyDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(keyDir, "key.d"), 0700); err != nil {
		t.Fatal(err)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIC+GM0WIGi0SlsxPPcAtHYNB5cypqd7bB6ieb6JgS4Q+ test-only\n"
	if err := os.WriteFile(filepath.Join(keyDir, "key.d/pve_lxc.pub"), []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	values := map[string]cty.Value{}
	for name, text := range map[string]string{
		"proxmox.endpoint": "https://example.invalid:8006", "proxmox.id": "plonkr@pve!deploy",
		"proxmox.secret": "api-secret", "root_pass": "root-secret", "ssh_dir": filepath.ToSlash(keyDir),
		"database.jdevries": "database-secret-one", "database.mvanbuijtene": "database-secret-two",
	} {
		values[name] = cty.StringVal(text)
	}
	p, err := profile.PrepareWithVariables(source, filepath.Join(base, "main.pnk"), base, values, plugins.All())
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]cty.Value{"bind_address": cty.StringVal("10.20.0.61")}
	plan, err := p.Bind(args)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	names := []string{}
	for _, task := range plan.Tasks {
		names = append(names, task.Name)
	}
	want := []string{
		"Create container", "Connect to container", "Configuration", "Refresh package index",
		"Install MariaDB", "Configure MariaDB", "Restart MariaDB", "Persist MariaDB",
		"Connect MariaDB", "Create Databases", "Create Users",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("task order = %v", names)
	}
	if plan.Tasks[0].Steps[0].Resource != "ogp-test-mariadb" ||
		plan.Tasks[1].Steps[0].Connection.Source != "proxmox.ogp-test-mariadb" {
		t.Fatal("definition, creation and SSH source disagree")
	}
	if !strings.Contains(plan.Tasks[5].Steps[0].Text, "'10.20.0.61'") {
		t.Fatal("snippet argument was not forwarded/quoted")
	}
	remote := &mariaDBTarget{}
	for _, task := range plan.Tasks {
		for _, step := range task.Steps {
			if step.Plugin != "mariadb" {
				continue
			}
			d := plan.Definitions["mariadb"][step.Resource]
			err := plan.PluginSessions["mariadb"].Execute(
				t.Context(), d.Action, d.Value, false, false,
				io.Discard, remote, nil, plugin.Approval{},
			)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(remote.sql) != 6 || !strings.Contains(remote.sql[1], "CREATE DATABASE IF NOT EXISTS `ogp_test`") {
		t.Fatalf("unexpected database provisioning: %d payloads", len(remote.sql))
	}
	for _, user := range []string{"jdevries", "mvanbuijtene"} {
		if !strings.Contains(strings.Join(remote.sql, "\n"), "ON `ogp\\_test`.* TO '"+user+"'@'%'") {
			t.Fatalf("missing literal database grant for %s", user)
		}
	}
	args["bind_address"] = cty.StringVal("10.999.0.61")
	if _, err := p.Bind(args); err == nil || !strings.Contains(err.Error(), "usable IPv4") {
		t.Fatalf("provider did not reject invalid IPv4 before execution: %v", err)
	}
}

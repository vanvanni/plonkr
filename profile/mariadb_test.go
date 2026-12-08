package profile_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugins"
	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

const mariaDBCatalog = `plugin "mariadb" {
 users = [{ name = "ogp", password = "catalog-secret-'\\;$()", host = "%",
 grants = [{ database = "app_data", privileges = ["ALL PRIVILEGES"] }] }]
}
`

func mariaDBTask(body string) string {
	return "tasks {\n task \"Database\" {\n order = 10\n" + body + "\n }\n}\n"
}

func mariaDBProgram(t *testing.T, source string, files map[string]string) (*profile.Program, error) {
	t.Helper()
	base := t.TempDir()
	for name, text := range files {
		path := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return profile.Prepare([]byte(source), filepath.Join(base, "main.pnk"), base, plugins.All())
}

type mariaDBTarget struct {
	sql, commands []string
}

func (r *mariaDBTarget) Run(_ context.Context, command string, input io.Reader) error {
	b, err := io.ReadAll(input)
	r.commands = append(r.commands, command)
	r.sql = append(r.sql, string(b))
	return err
}

func (*mariaDBTarget) Output(context.Context, string, int) ([]byte, error) {
	return nil, fmt.Errorf("unexpected target read")
}

func executeMariaDBPlan(t *testing.T, plan *profile.Plan, dry bool) *mariaDBTarget {
	t.Helper()
	remote := &mariaDBTarget{}
	var output bytes.Buffer
	for _, task := range plan.Tasks {
		if task.Bypass {
			continue
		}
		for _, step := range task.Steps {
			if step.Op != profile.OpPlugin {
				continue
			}
			definition := plan.Definitions[step.Plugin][step.Resource]
			err := plan.PluginSessions[step.Plugin].Execute(
				t.Context(), definition.Action, definition.Value, false, dry,
				&output, remote, nil, plugin.Approval{},
			)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if strings.Contains(output.String(), "catalog-secret") {
		t.Fatal("plugin output disclosed credentials")
	}
	return remote
}

func TestMariaDBIncludesSnippetsArgumentsAndLegacy(t *testing.T) {
	source := `include "shared" { arguments = { account = "ogp" } }
plugin "mariadb" { socket = "/run/mysql/custom socket" }
mariadb "legacy" {
 action = "database"
 database = "legacy_db"
}
tasks {
 task "Socket" {
  order = 1
  mariadb_connect {}
 }
 task "Mixed" {
  order = 2
  setup = [mariadb("legacy")]
  script = ["echo before", run("db", { database = "app_data" }), mariadb_create_user("ogp"), "echo after"]
  lock { exists = ["/tmp/db-marker"] }
 }
}`
	files := map[string]string{
		"shared.pnk": `arguments {
 argument "account" { type = string }
}
plugin "mariadb" {
 users = [{ name = args.account, password = "catalog-secret-'\\;$()", host = "%",
 grants = [{ database = "app_data", privileges = ["SELECT", "INSERT"] }] }]
}`,
		"snippets/db.pnk": `snippet "db" {
 arguments {
  argument "database" { type = string }
 }
 commands = [mariadb_create_database({ name = args.database, charset = "utf8mb4" })]
}`,
	}
	p, err := mariaDBProgram(t, source, files)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if !plan.NeedsTarget() || len(plan.Tasks[1].Steps) != 5 {
		t.Fatal("missing SSH requirement or mixed steps")
	}
	if remote := executeMariaDBPlan(t, plan, true); len(remote.sql) != 0 {
		t.Fatal("preview performed remote work")
	}
	remote := executeMariaDBPlan(t, plan, false)
	want := []string{"SELECT 1;", "CREATE DATABASE IF NOT EXISTS `legacy_db`", "CREATE DATABASE IF NOT EXISTS `app_data`", "CREATE USER IF NOT EXISTS 'ogp'@'%'", "GRANT INSERT, SELECT ON `app\\_data`.* TO 'ogp'@'%'"}
	if len(remote.sql) != len(want) {
		t.Fatalf("SQL operations: %d, want %d", len(remote.sql), len(want))
	}
	for i, text := range want {
		if !strings.Contains(remote.sql[i], text) || !strings.Contains(remote.commands[i], "custom socket") {
			t.Fatalf("operation %d lost order, target socket or scope", i)
		}
	}
}

func TestMariaDBInvalidConfigurations(t *testing.T) {
	for name, body := range map[string]string{
		"missing users":          `script = [mariadb_create_users()]`,
		"missing user":           `script = [mariadb_create_user("missing")]`,
		"wrong host":             `script = [mariadb_create_user("ogp", "localhost")]`,
		"null selector":          `script = [mariadb_create_user(null)]`,
		"number selector":        `script = [mariadb_create_user(2)]`,
		"too many selectors":     `script = [mariadb_create_user("ogp", "%", true)]`,
		"null database":          `script = [mariadb_create_database(null)]`,
		"database list":          `script = [mariadb_create_database(["db"])]`,
		"missing database name":  `script = [mariadb_create_database({})]`,
		"number name":            `script = [mariadb_create_database({ name = 3 })]`,
		"unknown database field": `script = [mariadb_create_database({ name = "db", typo = true })]`,
		"injected database":      "script = [mariadb_create_database({ name = \"app`; DROP USER root; --\" })]",
		"wildcard database":      `script = [mariadb_create_database({ name = "*" })]`,
		"system database":        `script = [mariadb_create_database({ name = "mysql" })]`,
		"injected charset":       `script = [mariadb_create_database({ name = "app", charset = "utf8; DROP DATABASE mysql" })]`,
		"wrong phase":            `setup = [mariadb_create_users()]`,
		"nonempty connect":       `mariadb_connect { host = "remote" }`,
		"connect plus script":    "mariadb_connect {}\nscript = [\"true\"]",
		"connect plus setup":     "mariadb_connect {}\nsetup = [log(\"hello\")]",
		"connect plus lock":      "mariadb_connect {}\nlock { exists = [\"/tmp/x\"] }",
		"duplicate connect":      "mariadb_connect {}\nmariadb_connect {}",
		"both connections":       "mariadb_connect {}\nssh_connect { host = \"server\" }",
	} {
		t.Run(name, func(t *testing.T) {
			catalog := mariaDBCatalog
			if name == "missing users" {
				catalog = "plugin \"mariadb\" {}\n"
			}
			p, err := mariaDBProgram(t, catalog+mariaDBTask(body), nil)
			if err == nil {
				var plan *profile.Plan
				plan, err = p.Bind(nil)
				if plan != nil {
					plan.ClosePlugins()
				}
			}
			if err == nil {
				t.Fatal("accepted invalid configuration")
			}
			if strings.Contains(err.Error(), "catalog-secret") {
				t.Fatal("error disclosed password")
			}
		})
	}
}

func TestMariaDBInvalidCatalogs(t *testing.T) {
	for _, users := range []string{
		`null`, `{}`, `[null]`, `["ogp"]`,
		`[{ name = "root", password = "secret" }]`,
		`[{ name = "ogp" }]`,
		`[{ name = "ogp", password = "" }]`,
		`[{ name = "ogp", password = 42 }]`,
		`[{ name = "ogp", password = "line\nbreak" }]`,
		`[{ name = "ogp", password = "secret", host = null }]`,
		`[{ name = "ogp", password = "secret", host = "'; DROP USER root; --" }]`,
		`[{ name = "ogp", password = "secret", unknown = true }]`,
		`[{ name = "ogp", password = "secret" }, { name = "ogp", host = "localhost", password = "other" }]`,
		`[{ name = "ogp", password = "secret" }, { name = "ogp", host = "LOCALHOST", password = "other" }]`,
		`[{ name = "ogp", password = "secret", grants = null }]`,
		`[{ name = "ogp", password = "secret", grants = [null] }]`,
		`[{ name = "ogp", password = "secret", grants = ["ALL"] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ privileges = ["SELECT"] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = [] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "*", privileges = ["ALL"] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "mysql", privileges = ["ALL"] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = ["SUPER"] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = ["ALL", "SELECT"] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = [3] }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = ["SELECT"], grant_option = "true" }] }]`,
		`[{ name = "ogp", password = "secret", grants = [{ database = "app", privileges = ["SELECT"], typo = true }] }]`,
	} {
		t.Run(users, func(t *testing.T) {
			source := "plugin \"mariadb\" { users = " + users + " }\n" + mariaDBTask(`script = [mariadb_create_database({ name = "valid_before_users" }), mariadb_create_users()]`)
			p, err := mariaDBProgram(t, source, nil)
			if err == nil {
				var plan *profile.Plan
				plan, err = p.Bind(nil)
				if plan != nil {
					plan.ClosePlugins()
				}
			}
			if err == nil {
				t.Fatal("accepted invalid user catalog")
			}
		})
	}
}

func TestMariaDBConnectionAndSelection(t *testing.T) {
	for _, call := range []string{`mariadb_create_users()`, `mariadb_create_database({ name = "app" })`} {
		for _, bypass := range []bool{false, true} {
			p, err := mariaDBProgram(t, mariaDBCatalog+`tasks {
 task "SSH" {
  order = 0
  ssh_connect { host = "db" }
 }
 task "Work" {
  order = 1
  script = [`+call+`]
 }
}`, nil)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := p.Bind(nil)
			if err != nil {
				t.Fatal(err)
			}
			if plan.NeedsTarget() {
				t.Fatal("runtime SSH profile required a positional host")
			}
			err = plan.ValidateConnection(nil, map[string]bool{"SSH": bypass})
			plan.ClosePlugins()
			if (err != nil) != bypass {
				t.Fatal("SSH bypass did not protect MariaDB work")
			}
		}
	}
	for _, body := range []string{`mariadb_connect {}`, `script = [mariadb_create_users()]`} {
		if _, err := mariaDBProgram(t, mariaDBTask(body), nil); err == nil {
			t.Fatal("unloaded MariaDB plugin accepted")
		}
	}
	for _, before := range []string{"mariadb_connect {}", `script = [mariadb_create_database({ name = "early" })]`} {
		source := mariaDBCatalog + "tasks {\n task \"Early\" {\n order = 0\n" + before + "\n}\n task \"SSH\" {\n order = 1\n ssh_connect { host = \"db\" }\n}\n}"
		p, err := mariaDBProgram(t, source, nil)
		if err != nil {
			t.Fatal(err)
		}
		if plan, err := p.Bind(nil); err == nil {
			plan.ClosePlugins()
			t.Fatal("MariaDB work before runtime SSH accepted")
		}
	}
}

// Reproducible configuration exploration: vary accounts, host scopes, grants,
// call selection, optional connect and database order, then inspect actual SQL.
func TestMariaDBRandomConfigurations(t *testing.T) {
	random := rand.New(rand.NewPCG(20261208, 13))
	base := t.TempDir()
	for iteration := range 160 {
		t.Run(fmt.Sprint(iteration), func(t *testing.T) {
			count := 1 + random.IntN(4)
			selected := random.IntN(count)
			all := random.IntN(2) == 0
			connect := random.IntN(2) == 0
			catalog := []string{}
			wantSQL := []string{}
			if connect {
				wantSQL = append(wantSQL, "SELECT 1;")
			}
			for i := range count {
				name := fmt.Sprintf("account_%d", i)
				host := []string{"localhost", "%", "10.20.%"}[random.IntN(3)]
				password := fmt.Sprintf("catalog-secret-%d-%d-'\\;$()/*payload*/", iteration, i)
				grants := []string{}
				grantSQL := []string{}
				for j := range random.IntN(4) {
					database := fmt.Sprintf("future_%d_%d", i, j)
					privileges := []string{"SELECT", "INSERT", "ALL PRIVILEGES"}[random.IntN(3)]
					grants = append(grants, fmt.Sprintf(`{ database = %q, privileges = [%q] }`, database, privileges))
					grantSQL = append(grantSQL, "GRANT "+privileges+" ON `"+strings.ReplaceAll(database, "_", `\_`)+"`.* TO '"+name+"'@'"+host+"'")
				}
				catalog = append(catalog, fmt.Sprintf(`{ name = %q, host = %q, password = %s, grants = [%s] }`, name, host, strconv.Quote(password), strings.Join(grants, ",")))
				if all || i == selected {
					wantSQL = append(wantSQL, "CREATE USER IF NOT EXISTS '"+name+"'@'"+host+"'")
					wantSQL = append(wantSQL, grantSQL...)
				}
			}
			call := "mariadb_create_users()"
			if !all {
				call = fmt.Sprintf(`mariadb_create_user("account_%d")`, selected)
			}
			source := "plugin \"mariadb\" {\n users = [" + strings.Join(catalog, ",") + "]\n}\ntasks {\n"
			if connect {
				source += "task \"Connect\" {\n order = 1\n mariadb_connect {}\n}\n"
			}
			source += "task \"Users\" {\n order = 2\n script = [" + call + "]\n}\n"
			dbSteps := []string{}
			for _, i := range random.Perm(3) {
				dbSteps = append(dbSteps, fmt.Sprintf(`mariadb_create_database({ name = "db_%d" })`, i))
				wantSQL = append(wantSQL, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `db_%d`", i))
			}
			source += "task \"Databases\" {\n order = 3\n script = [" + strings.Join(dbSteps, ",") + "]\n}\n}"
			p, err := profile.Prepare([]byte(source), filepath.Join(base, "random.pnk"), base, plugins.All())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := p.Bind(nil)
			if err != nil {
				t.Fatal(err)
			}
			defer plan.ClosePlugins()
			if got := executeMariaDBPlan(t, plan, true); len(got.sql) != 0 {
				t.Fatal("dry run contacted target")
			}
			got := executeMariaDBPlan(t, plan, false)
			if len(got.sql) != len(wantSQL) {
				t.Fatalf("got %d SQL operations, want %d", len(got.sql), len(wantSQL))
			}
			for i, want := range wantSQL {
				if !strings.Contains(got.sql[i], want) {
					t.Fatalf("operation %d has wrong account, order or scope; want %s", i, want)
				}
			}
			if strings.Contains(strings.Join(got.commands, "\n"), "catalog-secret") {
				t.Fatal("password entered command arguments")
			}
		})
	}
}

func TestMariaDBInactiveAndAmbiguousUsers(t *testing.T) {
	for _, body := range []string{"bypass = true\nscript = [mariadb_create_user(\"missing\")]", `script = [flag("optional", mariadb_create_users())]`} {
		p, err := mariaDBProgram(t, mariaDBCatalog+mariaDBTask(body), nil)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := p.BindVariables(nil, nil, map[string]bool{}, map[string]bool{})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.PluginSessions) != 0 {
			t.Fatal("inactive work configured a plugin")
		}
		plan.ClosePlugins()
	}
	catalog := `plugin "mariadb" {
 users = [{ name = "ogp", password = "a", host = "%" }, { name = "ogp", password = "b" }]
}
`
	for _, call := range []string{`mariadb_create_user("ogp")`, `mariadb_create_user("ogp", "%")`} {
		p, err := mariaDBProgram(t, catalog+mariaDBTask("script = ["+call+"]"), nil)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := p.Bind(map[string]cty.Value{})
		if call == `mariadb_create_user("ogp")` {
			if err == nil {
				plan.ClosePlugins()
				t.Fatal("ambiguous account accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		remote := executeMariaDBPlan(t, plan, false)
		plan.ClosePlugins()
		if len(remote.sql) != 1 || !strings.Contains(remote.sql[0], "'ogp'@'%'") {
			t.Fatal("host selector changed other accounts")
		}
	}
}

func TestMariaDBCatalogFilesVariablesAndIncludeConflicts(t *testing.T) {
	catalog := `plugin "mariadb" {
 users = [{ name = "ogp", password = read_file("password.txt") }]
}
`
	for _, active := range []bool{false, true} {
		p, err := mariaDBProgram(t, catalog+mariaDBTask(`script = [flag("accounts", mariadb_create_users())]`), nil)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := p.BindVariables(nil, nil, map[string]bool{"accounts": active}, map[string]bool{})
		if (err != nil) != active {
			t.Fatalf("credential file read selection: active=%v, error=%v", active, err)
		}
		if plan != nil {
			plan.ClosePlugins()
		}
	}
	p, err := mariaDBProgram(t, catalog+mariaDBTask(`script = [mariadb_create_users()]`), map[string]string{"password.txt": "file-secret-'\\;$()"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.Bind(nil)
	if err != nil {
		t.Fatal(err)
	}
	remote := executeMariaDBPlan(t, plan, false)
	if !strings.Contains(remote.sql[0], "file-secret-''") || strings.Contains(plan.Secrets.Text("file-secret-'\\;$()"), "file-secret") {
		t.Fatal("file-backed password changed or was not masked")
	}
	plan.ClosePlugins()

	catalog = `plugin "mariadb" {
 users = [{ name = "ogp", password = plonk.database.password }]
}
`
	p, err = mariaDBProgram(t, catalog+mariaDBTask(`script = [flag("accounts", mariadb_create_users())]`), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{false, true} {
		plan, err = p.BindVariables(nil, nil, map[string]bool{"accounts": active}, map[string]bool{})
		if (err != nil) != active {
			t.Fatalf("private variable selection: active=%v, error=%v", active, err)
		}
		if plan != nil {
			plan.ClosePlugins()
		}
	}
	plan, err = p.BindVariables(nil, map[string]cty.Value{"database.password": cty.StringVal("variable-secret")}, map[string]bool{"accounts": true}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if len(executeMariaDBPlan(t, plan, false).sql) != 1 {
		t.Fatal("active flag did not enable users")
	}
	plan.ClosePlugins()

	for _, conflict := range []bool{false, true} {
		other := mariaDBCatalog
		if conflict {
			other = strings.ReplaceAll(other, `name = "ogp"`, `name = "other"`)
		}
		p, err = mariaDBProgram(t, "include = [\"left\", \"right\"]\n"+mariaDBTask(`script = [mariadb_create_users()]`), map[string]string{"left.pnk": mariaDBCatalog, "right.pnk": other})
		if err != nil {
			t.Fatal(err)
		}
		plan, err = p.Bind(nil)
		if (err != nil) != conflict {
			t.Fatalf("include catalog merge: conflict=%v, error=%v", conflict, err)
		}
		if plan != nil {
			plan.ClosePlugins()
		}
	}
}

func TestMariaDBNestedPasswordsMaskPreparationErrors(t *testing.T) {
	source := mariaDBCatalog + `tasks {
 task "catalog-secret-'\\;$()" {
  order = 1
  script = ["true"]
 }
 task "same-order" {
  order = 1
  script = ["true"]
 }
}`
	p, err := mariaDBProgram(t, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Bind(nil)
	if err == nil || strings.Contains(err.Error(), "catalog-secret") {
		t.Fatalf("compilation error disclosed nested password: %v", err)
	}
}

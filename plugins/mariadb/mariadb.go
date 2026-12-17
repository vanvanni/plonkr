// Package mariadb provisions databases, accounts and additive database grants
// through the target's MariaDB client, authenticated as root over a Unix socket.
package mariadb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/posix"
	"github.com/vanvanni/plonkr/secret"
)

type settings struct{ socket string }

type operation struct {
	database, user, host, charset, collation string
	password                                 secret.Value
	privileges                               []string
	grantOption                              bool
}

var (
	namePattern    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_$-]{0,63}$`)
	accountPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,79}$`)
	hostPattern    = regexp.MustCompile(`^[a-zA-Z0-9_.:%/-]{1,255}$`)
	charsetPattern = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)
)

var privileges = []string{
	"ALL PRIVILEGES", "ALTER", "ALTER ROUTINE", "CREATE", "CREATE ROUTINE",
	"CREATE TEMPORARY TABLES", "CREATE VIEW", "DELETE", "DELETE HISTORY", "DROP",
	"EVENT", "EXECUTE", "INDEX", "INSERT", "LOCK TABLES", "REFERENCES", "SELECT",
	"SHOW VIEW", "TRIGGER", "UPDATE",
}

// Plugin registers setup-only, repeatable provisioning actions. Deletion and
// revocation are deliberately absent; grants only add explicitly listed rights.
func Plugin() plugin.Plugin {
	return plugin.New(plugin.Spec[settings]{
		Name: "mariadb", Summary: "Provision MariaDB databases, users and database grants over SSH.",
		RequiresTarget: true,
		Settings:       []plugin.Attribute{{Name: "socket"}, catalogAttribute},
		Configure: func(d *plugin.Decoder) (settings, error) {
			s := settings{socket: d.OptionalString("socket", "")}
			if s.socket != "" && !posix.SafePath(s.socket) {
				return s, errors.New("socket must be a clean absolute target path")
			}
			if d.Has("users") {
				if _, err := decodeCatalog(d); err != nil {
					return s, err
				}
			}
			return s, d.Err()
		},
		Actions: []plugin.Action[settings]{
			plugin.NewAction(plugin.ActionSpec[settings, struct{}]{
				Name:   "connect",
				Decode: func(d *plugin.Decoder) (struct{}, error) { return struct{}{}, d.Err() },
				Do: func(ctx context.Context, r plugin.Run[settings], _ struct{}) error {
					return execute(ctx, r, "SELECT 1;\n")
				},
			}),
			plugin.NewAction(plugin.ActionSpec[settings, []accountProvision]{
				Name:       "users",
				Attributes: []plugin.Attribute{catalogAttribute, {Name: "user"}, {Name: "host"}},
				Decode:     decodeSelectedUsers, Do: applyUsers,
			}),
			plugin.NewAction(plugin.ActionSpec[settings, operation]{
				Name: "database",
				Attributes: []plugin.Attribute{
					{Name: "database", Required: true}, {Name: "charset"}, {Name: "collation"},
				},
				Decode: decodeDatabase, Do: applyDatabase,
			}),
			plugin.NewAction(plugin.ActionSpec[settings, operation]{
				Name: "user",
				Attributes: []plugin.Attribute{
					{Name: "user", Required: true}, {Name: "host"},
					{Name: "password", Required: true, Sensitive: true},
				},
				Decode: decodeUser, Do: applyUser,
			}),
			plugin.NewAction(plugin.ActionSpec[settings, operation]{
				Name:       "grant",
				Attributes: grantAttributes,
				Decode:     decodeGrant, Do: applyGrant,
			}),
		},
	})
}

func decodeDatabase(d *plugin.Decoder) (operation, error) {
	o := operation{
		database: d.String("database"), charset: d.OptionalString("charset", ""),
		collation: d.OptionalString("collation", ""),
	}
	if err := d.Err(); err != nil {
		return o, err
	}
	if err := validateDatabase(o.database); err != nil {
		return o, err
	}
	if o.charset != "" && !charsetPattern.MatchString(o.charset) {
		return o, errors.New("charset must contain 1 to 64 letters, digits or underscores")
	}
	if o.collation != "" && !charsetPattern.MatchString(o.collation) {
		return o, errors.New("collation must contain 1 to 64 letters, digits or underscores")
	}
	return o, nil
}

func decodeAccount(d *plugin.Decoder) (operation, error) {
	o := operation{user: d.String("user"), host: d.OptionalString("host", "localhost")}
	if err := d.Err(); err != nil {
		return o, err
	}
	return o, validateAccount(o)
}

func validateAccount(o operation) error {
	if !accountPattern.MatchString(o.user) {
		return errors.New("user must start with a letter, digit or underscore and contain at most 80 letters, digits, underscores, dots or hyphens")
	}
	if !hostPattern.MatchString(o.host) {
		return errors.New("host must contain 1 to 255 letters, digits, underscores, dots, colons, percent signs, slashes or hyphens")
	}
	if slices.Contains([]string{"root", "mysql", "mariadb.sys"}, strings.ToLower(o.user)) {
		return errors.New("built-in MariaDB accounts cannot be managed")
	}
	return nil
}

func decodeUser(d *plugin.Decoder) (operation, error) {
	o, err := decodeAccount(d)
	if err != nil {
		return o, err
	}
	o.password = d.Secret("password")
	if err := d.Err(); err != nil {
		return o, err
	}
	return o, validatePassword(o.password)
}

func validatePassword(password secret.Value) error {
	p := password.Reveal()
	invalidLength := p == "" || len(p) > 4096
	invalidText := !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl)
	if invalidLength || invalidText {
		return errors.New("password must be non-empty UTF-8, at most 4096 bytes, without control characters")
	}
	return nil
}

func decodeGrant(d *plugin.Decoder) (operation, error) {
	o, err := decodeAccount(d)
	if err != nil {
		return o, err
	}
	o.database = d.String("database")
	o.privileges = d.Strings("privileges")
	o.grantOption = d.Bool("grant_option", false)
	if err := d.Err(); err != nil {
		return o, err
	}
	if err := validateDatabase(o.database); err != nil {
		return o, err
	}
	if len(o.privileges) == 0 {
		return o, errors.New("privileges must be a non-empty list")
	}
	for i, p := range o.privileges {
		p = strings.ToUpper(strings.Join(strings.Fields(p), " "))
		if p == "ALL" {
			p = "ALL PRIVILEGES"
		}
		if !slices.Contains(privileges, p) {
			return o, errors.New("unsupported database privilege")
		}
		o.privileges[i] = p
	}
	slices.Sort(o.privileges)
	o.privileges = slices.Compact(o.privileges)
	if len(o.privileges) > 1 && slices.Contains(o.privileges, "ALL PRIVILEGES") {
		return o, errors.New("ALL PRIVILEGES cannot be combined with other privileges")
	}
	return o, nil
}

func validateDatabase(name string) error {
	if !namePattern.MatchString(name) || strings.HasSuffix(name, "$") {
		return errors.New("database must be 1–64 ASCII letters, digits, underscores, dollar signs or hyphens")
	}
	if slices.Contains([]string{"mysql", "information_schema", "performance_schema", "sys"}, strings.ToLower(name)) {
		return errors.New("system databases cannot be managed")
	}
	return nil
}

func applyDatabase(ctx context.Context, r plugin.Run[settings], o operation) error {
	sql := "CREATE DATABASE IF NOT EXISTS `" + o.database + "`"
	if o.charset != "" {
		sql += " CHARACTER SET " + o.charset
	}
	if o.collation != "" {
		sql += " COLLATE " + o.collation
	}
	return execute(ctx, r, sql+";\n")
}

func account(o operation) string { return literal(o.user) + "@" + literal(o.host) }

func applyUser(ctx context.Context, r plugin.Run[settings], o operation) error {
	// SQL literals use a fixed session mode. Password bytes travel only as stdin,
	// never shell text, argv, a temporary file or plugin output.
	auth := " IDENTIFIED BY " + literal(o.password.Reveal())
	sql := "CREATE USER IF NOT EXISTS " + account(o) + auth + ";\n"
	sql += "ALTER USER " + account(o) + auth + ";\n"
	return execute(ctx, r, sql)
}

func applyGrant(ctx context.Context, r plugin.Run[settings], o operation) error {
	// Database-level GRANT treats underscores as wildcards even in backticks.
	// Escape them so a grant on app_data cannot also authorize appXdata.
	database := strings.ReplaceAll(o.database, "_", `\_`)
	sql := "GRANT " + strings.Join(o.privileges, ", ") + " ON `" + database + "`.* TO " + account(o)
	if o.grantOption {
		sql += " WITH GRANT OPTION"
	}
	return execute(ctx, r, sql+";\n")
}

func literal(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

func execute(ctx context.Context, r plugin.Run[settings], sql string) error {
	command := `command -v mariadb >/dev/null 2>&1 || { echo 'MariaDB client is required on the SSH target' >&2; exit 1; }
if ! mariadb --no-defaults --protocol=socket --user=root --default-character-set=utf8mb4 \
  --batch --binary-mode --silent --skip-reconnect`
	if r.Client.socket != "" {
		command += " --socket=" + posix.Quote(r.Client.socket)
	}
	// Client diagnostics may echo a statement (including credentials). Keep the
	// failure useful without forwarding SQL text or account hashes to the journal.
	command += ` >/dev/null 2>/dev/null; then
  echo 'MariaDB provisioning failed: check server availability, root socket authentication, names and privileges' >&2
  exit 1
fi`
	payload := "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES,NO_AUTO_CREATE_USER';\n" + sql
	if err := r.Target.Run(ctx, posix.AsRoot(command), strings.NewReader(payload)); err != nil {
		return fmt.Errorf("MariaDB provisioning: %w", err)
	}
	_, err := fmt.Fprintln(r.Out, "MariaDB operation completed")
	return err
}

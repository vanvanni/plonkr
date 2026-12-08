# MariaDB provisioning

## Simple task syntax (unreleased)

The current source implements [`simple.pnk`](simple.pnk). This syntax is not in
beta.13; build the current source to use it. The original [`main.pnk`](main.pnk)
remains compatible with beta.13 and newer.

Declare users once in `plugin "mariadb"`, then provision them explicitly:

```hcl
plugin "mariadb" {
  users = [{
    name     = "ogp"
    password = plonk.database.password
    host     = "%"
    grants = [
      { database = "application", privileges = ["ALL PRIVILEGES"] },
      { database = "application_archive", privileges = ["SELECT", "INSERT"] }
    ]
  }]
}

tasks {
  task "Connect MariaDB" {
    order = 10
    mariadb_connect {}
  }
  task "Database" {
    order = 20
    script = [mariadb_create_database({ name = "application" })]
  }
  task "Users" {
    order  = 30
    script = [mariadb_create_users()]
  }
}
```

`mariadb_connect {}` is an optional standalone task that checks root socket access
on the current SSH target using `SELECT 1`. It takes no attributes and cannot
share a task with `setup`, `script`, `lock` or `ssh_connect`. It does not create a
persistent SQL session or change the SSH host. Without it, each operation uses
the same socket defaults. Install, configure and start MariaDB in earlier tasks.
Supply HOST or complete `ssh_connect` before any MariaDB step.

`mariadb_create_database({ name = "...", charset = "...", collation = "..." })`
creates a missing database; charset/collation are optional and creation-only.
`mariadb_create_users()` provisions all declared accounts in list order, each
followed by its grants. `mariadb_create_user("ogp")` selects one declared account;
use `mariadb_create_user("ogp", "%")` if several hosts share that name. Unknown
or ambiguous selections and duplicate user/host pairs fail before execution.
An empty or missing catalog cannot be passed to either user call.

These three functions belong in `script` and snippet `commands`. They can mix
with shell commands, `run()`, `flag()`, task locks and bypasses. Operations run
in list order; a failure stops subsequent work. User declarations alone perform
no SQL. Active MariaDB settings validate the entire catalog before any tasks,
including database-scoped grant names, privileges and passwords. Invalid late
entries cannot leave earlier database tasks applied. Bypassed and flag-disabled
work does not configure the provider or read credential files.

`host` defaults to `localhost`. `grants` is optional (no privileges are granted
when omitted); each entry requires `database` and a nonempty `privileges` list.
`grant_option` defaults to false. The database may be created later. Users are
created or have their password authentication set; grants only add rights.
Repeated runs preserve existing databases and tables. No deletion, revocation
or global/table grants are added. A batch stops on its first failed account or
grant; earlier SQL changes remain applied. A catalog is limited to 10,000 user
and grant operations.

Plugin settings retain the existing include rules: attributes merge, identical
values are accepted and conflicting values fail. `users` is one list-valued
setting, so different lists in included profiles conflict rather than concatenate.
Catalog fields accept profile `args.*` and private `plonk.*` values; snippet
inputs must still be forwarded explicitly. Password fields, including literal
nested passwords, are masked in plans, errors and journals. SQL and passwords
use the existing SSH stdin transport. Validation and dry runs never contact
MariaDB; a planned connection does not verify availability.

## Original definition syntax (beta.13+)

Requires CLI **2026.12.0-beta.13+**, a running MariaDB server and the `mariadb`
client on the Linux SSH target. The target's OS root account must authenticate
to MariaDB as `root` through its local Unix socket. Plonkr uses noninteractive
sudo when connecting as another OS account. Installation, server configuration
and TCP/admin-password authentication are outside this integration.

Copy `main.pnk` into your setup. Add this to your private `.plonkr`:

```hcl
database {
  password = "replace-with-a-private-password"
}
```

Keep `.plonkr` out of Git and mode 0600 on Unix. Preview and run:

```sh
plonk validate main
plonk run my-host main --dry-run
plonk run my-host main
```

`database` creates a missing database; an existing database, its tables and its
charset/collation remain intact. Those options apply only at creation.
`user` creates a missing account or sets the password on an existing account.
It manages password authentication, replacing any existing authentication methods
for that exact `user`/`host` pair. Built-in accounts and system databases are refused.

`grant` adds database-level permissions for an existing account. Run the `user`
action first when it needs creating; omit that action when only granting an
existing account access. The database may already exist or be created later.
Underscores match literally, rather than MariaDB's database-name wildcard.
Grants do not create databases or passwordless users. Repeated runs are safe;
removing a privilege from the profile does not revoke it. `grant_option = true`
explicitly permits delegation; it defaults to false. There is no global/table
grant, deletion or revocation action in this version.

`host` defaults to `localhost`; use an explicit value such as `%` only if you
intend broader login access. Database names accept up to 64 ASCII characters
(letters, digits, underscore, hyphen, dollar sign; no trailing dollar sign).
Account names accept up to 80 ASCII letters, digits, underscores, dots and hyphens.
Passwords must be non-empty UTF-8 without control characters, at most 4096 bytes.

An optional `plugin "mariadb" { socket = "/run/mysqld/mysqld.sock" }` selects
another absolute target socket path. Client option files are ignored.
Passwords and SQL travel over SSH stdin, not command arguments or temporary
files. MariaDB client diagnostics are suppressed because they may echo SQL;
failures report a generic provisioning error. Server-side audit/general logging
is governed by your MariaDB configuration. Work stops at the first failure;
earlier SQL changes are not rolled back. Dry runs are offline plans and do not
inspect live state.

Supported privileges: `ALL`/`ALL PRIVILEGES`, `ALTER`, `ALTER ROUTINE`, `CREATE`,
`CREATE ROUTINE`, `CREATE TEMPORARY TABLES`, `CREATE VIEW`, `DELETE`, `DELETE HISTORY`,
`DROP`, `EVENT`, `EXECUTE`, `INDEX`, `INSERT`, `LOCK TABLES`, `REFERENCES`, `SELECT`,
`SHOW VIEW`, `TRIGGER`, `UPDATE`. Availability depends on your MariaDB version.

# MariaDB provisioning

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

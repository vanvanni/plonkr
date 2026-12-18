# Plonkr CLI (`plonk`) — v2026.12.0-beta.10

This guide covers the `plonk` command in detail: commands and options, profile
syntax beyond the basics, execution behavior and edge cases. The
[profile reference](https://plonkr.dev/guide/reference.html) lists every profile key.
The CLI is written in Go (`go 1.26.0` module floor).

## Package layout

- `main.go`: CLI entry point wiring signal cancellation and exit-code mapping.
- `cmd/`: Cobra commands (`run`, `validate`, `version`), dynamic profile flag discovery, argument collection, approval prompts and cross-platform deploy-key preflight (`ReadKeySource`).
- `profile/`: HCL v2 parser, `configuration` (`groups`, `users`, `timezone`), strict `setup`/`script` task phase separation, `include` chaining, snippet expansion, arguments, task locks, waiting steps, plugin blocks, `os.Root`-confined unit template rendering, and default profile/log path resolution.
- `runner/`: Sequential execution engine, unified step/task/run status model (`pending`, `running`, `completed`, `failed`, `skipped`, `bypassed`, `planned`, `cancelled`), and OpenSSH subprocess transport.
- `provision/`: Target Linux POSIX shell generators for groups, users, timezone, direct deploy-key installation (`~/.ssh/plonkr-<name>.key`), managed SSH config aliases, repository checkout/verification, systemd unit installation, lock state and waits.
- `plugin/`: Framework for compiled-in provider plugins (descriptors, typed HCL decoding, object lifecycle, approvals); `plugin/plugintest` holds test helpers for providers.
- `plugins/`: Registry of compiled-in providers (`plugins.All()`); Proxmox LXC and MariaDB provisioning.
- `secret/`: Sensitive value type and output redaction for plans, errors and journals, including a streaming writer that handles credentials split across writes.
- `posix/`: Shared Linux name, path, shell-quoting and privilege-wrapping primitives.
- `runlog/`: Private append-only run journal with streaming ANSI/control sanitization and durable summary output.
- `ui/`: Bubble Tea live terminal screen using the Pegs palette and unified status indicators.
- `examples/`: Validated sample profiles (`minimal.hcl`, `app-machine.hcl`, `arguments.hcl`), snippets, and systemd unit template.

## Usage

Beta.3 supports profiles and snippet libraries ending in `.hcl`
or `.pnk`; both use the same HCL syntax. Extensionless profile names and
includes try `.hcl` first, then `.pnk` only if the HCL file is missing.
An invalid or unreadable HCL file remains an error. Includes still use names
without extensions. Explicit paths (including bare `web.pnk`) select the
specified file. The default display name strips either extension.
`plonk init` continues to generate `.hcl` files; they can be renamed.
See the [VS Code extension](extension/README.md) for editor support.

Build and run checks from the repository root:

```sh
go build -o plonk .
go vet ./...
go test -count=1 ./...
```

Commands:

- `plonk init [DIRECTORY]` — create an editable starter setup, defaulting to CWD. See [initialise a setup](#initialise-a-setup).
- `plonk version` — print the CLI build version.
- `plonk validate PROFILE [--profiles-dir DIR] [--arg NAME=VALUE ...]` — parse, validate, and preview the expanded plan without SSH. Fully offline, including plugin steps.
  With unresolved required arguments, checks argument contracts and lists missing inputs instead of printing a resolved plan. Supply repeatable `--arg name=value` to resolve them. Never prompts.
- `plonk run HOST PROFILE [flags]` — execute a profile over OpenSSH. `HOST` is an SSH alias or `user@host`.
- `plonk run PROFILE [flags]` — execute a controller-only profile or let `ssh_connect` select its host at runtime. See [Plugins](#plugins-framework).

`plonk run` flags:

- `--dry-run` — preview planned, skipped, and bypassed steps without SSH or reading deploy keys. Plugin object steps may read their provider API to show differences, but never change objects.
- `--arg NAME=VALUE` — supply a typed profile input (repeatable). Otherwise a terminal run asks all profile questions before execution; unattended runs use defaults or fail for missing inputs. `--auto-approve` does not answer argument questions.
- `--bypass NAME` — bypass a named task (repeatable, case-sensitive exact match; validated against the loaded plan).
- `--force` — run tasks even when their `lock` would bypass them; their lock state is still recorded afterwards. An explicit bypass still wins.
- `--profiles-dir DIR` — override the profiles base directory.
- `--no-tui` — force plain streaming output instead of the Bubble Tea screen.
- `--auto-approve` — approve differing target deploy keys and destructive plugin actions (delete, replace) without a prompt. Key warnings are still printed. Without this flag, they require `y`/`yes` in a terminal; declining or running unattended leaves the old key or object untouched. Plugin, deploy-key and runtime SSH profiles retain the live UI. Approval prompts temporarily release the terminal, then the same view resumes.
- `--tty` — allocate a remote PTY for interactive prompts (disables TUI; managed actions still use noninteractive `sudo`/`runuser`; wait probes never use a PTY).
- Dynamic profile flags discovered from `flag("name", ...)` are registered automatically; inspect them with `plonk run HOST PROFILE --help`.

Step functions, by task phase:

- `setup`: `group("NAME")`, `user("NAME")`, `repo("LABEL")`, `unit("NAME")` and plugin calls such as `provider("label", ...)`.
- `script` (and snippet `commands`): shell command strings, `script("file.sh")`, `run("snippet", ...)` and the [simple MariaDB calls](#mariadb) (beta.14+).
- Both: `flag("NAME", STEP, ...)`, `log("MESSAGE", "COLOR")`, `wait()`. Use a dedicated task with `ssh_connect { ... }` to select an SSH target.

`log()` prints a local message as its own step; the optional color is one of
`default`, `black`, `red`, `green`, `yellow`, `blue`, `magenta`, `cyan`, `white`
or `gray`. `shellquote(value)` quotes a value as one complete POSIX shell argument
anywhere a value expression is allowed.

## Arguments

Profiles can declare inputs in one `arguments` block. Inputs are private to the
declaring profile or snippet. Argument names match `[a-z][a-z0-9_]*` and are
referenced as `args.NAME`. Unknown names, duplicate declarations, nulls and wrong
types are errors; configuration values are not coerced between types.

```hcl
arguments {
  argument "app_name" {
    type   = string
    prompt = "Application name"
    validation {
      pattern = "^[a-z][a-z0-9-]{0,31}$"
      message = "Use a lowercase application name, at most 32 characters."
    }
  }
  argument "port" {
    type    = integer
    prompt  = "Application port"
    default = 8080
    validation {
      min = 1024
      max = 65535
    }
  }
}

tasks {
  task "Show inputs" {
    order = 10
    script = [run("show-app-inputs", {name = args.app_name, port = args.port})]
  }
}
```

The [complete example](examples/arguments.hcl) includes defaults and a
[snippet](examples/snippets/arguments.hcl). A snippet uses the same declaration
syntax, but cannot set `prompt` or `default`: every declared input must be passed
explicitly at each call, even if a same-named input exists in the caller. Nested
snippet calls must forward inputs again. `run("name", {input = value})` calls one
snippet; existing `run("one", "two")` calls remain valid for snippets with no
arguments. Two calls with different values render independently.

| Type | Accepted values | Validation rules |
| --- | --- | --- |
| `string` | Non-blank UTF-8 text, no NUL, at most 64 KiB | `pattern`, `choices`, `min_length`, `max_length` |
| `integer` | Signed 64-bit whole number | `min`, `max`, `choices` |
| `bool` | `true` or `false` | Type check only |

Multiple `validation` blocks are allowed; every rule must pass. `message` overrides
the error for its block. Patterns use Go regular-expression syntax and match a
substring unless anchored with `^` and `$`. Length counts Unicode code points.
Choices must be a non-empty list of the declared type; ranges are inclusive.
Malformed patterns, incompatible rules, reversed ranges and invalid defaults fail
preflight. Rules run locally and perform no network, filesystem or command probes.

At a terminal, Plonkr asks unanswered root-profile arguments in declaration order,
including those with defaults (Enter accepts the displayed default). Invalid
answers are requested again; EOF or cancellation aborts before SSH. Inputs supplied
with `--arg` skip their questions. Without a terminal, defaults apply and missing
required inputs fail. Repeated or unknown `--arg` names are errors. Values may
contain `=`; only the first `=` separates the name. Booleans use `true`/`false`.

```sh
plonk validate ./examples/arguments.hcl --arg app_name=api --arg port=9000
plonk run my-host ./examples/arguments.hcl --arg app_name=api --dry-run
```

The selected profile's full include/snippet graph is parsed and its argument
contracts checked before questions. Declared snippet inputs must be forwarded
even in bypassed or flag-disabled tasks. After input collection, all values,
forwarded snippet rules, resources, locks and rendered templates are validated
before deploy keys are read, a run journal is opened or SSH begins. `validate`
never prompts: unresolved inputs mean only argument contracts are checked, not
that the profile is ready to execute. `run --dry-run` resolves inputs just like a
real run, but makes no SSH connection.

Run `plonk validate PROFILE` with the same `--arg`, `--plonk-file`, and
`--profiles-dir` values as your run to check profile inputs offline. Profile
diagnostics identify the source location and report each parser or schema error
available for that check. If a `read_file()` path comes from a private variable,
the error identifies the variable and masks its value. A run checks the paths
of active `ssh_connect` identity files before executing any tasks. After
execution starts, check the failing task and step in the summary and open the
run log for OpenSSH, command, or provider output.

Argument references work in configuration values, repository fields, unit `vars`
and task bodies (including locks). Unit `source`, include names, snippet names,
flag names and block labels remain static, except for the beta.15 plugin
definition label templates described below. Use `shellquote(args.name)` for a
complete POSIX shell argument, without adding quotes around its result. Direct
`${args.name}` interpolation is raw text: validation alone does not provide shell
quoting. Values may appear in rendered commands, previews, logs and target output;
arguments are not a secret store.

HCL preserves the type of a single-value interpolation: `"${args.port}"` is still
a number when `port` is an integer. Unit `vars` require strings; interpolate a
numeric input into a complete string, for example
`exec_start = "/usr/bin/server --port ${args.port}"`.

Parameterized includes use blocks instead of the legacy list:

```hcl
include "base" {
  arguments = { environment = args.environment }
}
```

Included profiles use their own defaults or explicit inputs and never ask their
own questions. Do not mix include blocks with `include = [...]` in one profile.
Duplicate include names are rejected. A shared included profile is merged once
when its effective inputs match; conflicting inputs fail before SSH.

Verified on Ubuntu 24.04 with Go 1.26.0 by the Multipass suite and Linux
race tests, including real terminal retries/defaults/cancellation, TUI
startup after questions and literal shell quoting. Native Windows console
interaction and SSH transport remain unverified.

## Computed local values

**Available in 2026.12.0-beta.15+.** Each profile may declare
one unlabelled `vars` block to compute reusable values from literals, its declared
`args.*` inputs and other `vars.*` values:

```hcl
vars {
  name     = "${args.name}-${args.env}-mariadb"
  database = "${args.name}_${args.env}"
}

proxmox "${vars.name}" {
  action   = "lxc_create"
  hostname = vars.name
  # Remaining required provider attributes go here.
}

# Inside a setup task:
# setup = [proxmox(vars.name)]
# Inside ssh_connect:
# source = "proxmox.${vars.name}"
```

Use `vars.name` directly or `"${vars.name}"` inside an expression. Bare `$name`
is shell syntax and is not accepted in HCL expressions. Local values retain
their string, number or boolean type; they must not be null. Names use lowercase
letters, digits and underscores, beginning with a letter. Forward references
work; unknown names and dependency cycles fail during preparation. Every local
is validated with the declaring profile's effective arguments before execution,
including unused values. Limits: 1000 declarations per profile, 64 dependency
levels and 64 KiB per computed string.

Values belong to their declaring profile. Includes have independent local
scopes; forward values through `include "NAME" { arguments = { ... } }`.
Snippets receive them through `run("NAME", { ... })` argument maps and use
`args.*` inside the snippet. Locals are available in profile value expressions
and plugin definition labels. Existing field types, static-name requirements
and path confinement still apply. Argument declarations cannot reference locals:
inputs are resolved first. This initial implementation permits no function calls
or `plonk.*` references inside `vars`; provider credentials continue to use the
private `.plonkr` interface. Local values can appear in plans and commands and
are not a secret store. Use `shellquote(vars.name)` for a POSIX shell argument.
See the complete [database-server example](examples/database-server/README.md).

## Task locks

A task may carry an optional `lock` block with `exists` (absolute target paths) and/or `eval` (commands run on the target over SSH as the login user). The task is bypassed only when every directive set holds, and the run continues with the next task. It is then reported as `bypassed` with the reason `bypassed by lock: …`.

```hcl
task "Install Go" {
  order  = 10
  script = ["./install-go.sh"]
  lock {
    exists = ["/usr/local/go/bin/go"]
    eval   = ["/usr/local/go/bin/go version"]
  }
}
```

- `exists` holds when every path exists. It stores nothing and needs no privileges.
- `eval` holds when each command's result (a SHA-256 over exit status and stdout; stderr is ignored) equals the result recorded after the task last completed. No record means the task runs. A failing command is a result, not an error.
- State is recorded after the task succeeds, by running the `eval` commands again, so it reflects the machine the task produced. A failed task records nothing. A bypassed task (profile, `--bypass`, or lock) records nothing, and a task whose steps are all disabled by flags is neither probed nor recorded.
- State lives on the target in `/etc/plonkr/.states/<id>.json` (directory `0700`, files `0600`, root-owned), one file per profile name, written atomically as root or through passwordless `sudo -n`. `<id>` is the first 16 hex digits of the SHA-256 of the profile name; the file records the name and, per task name, the lock-definition digest, the result hashes and a timestamp. Editing a `lock` block changes its digest and so invalidates the saved result.
- Locked task names must be unique across the expanded plan because they key the state. A run per target and profile at a time is assumed; concurrent runs may overwrite each other's state.
- `--dry-run` never connects, so planned steps only note that the lock is evaluated when the task runs.
- A probe or state-write failure fails the task and stops the run, like any other step failure.

## Waiting steps

Beta.6 connection syntax supersedes the beta.5 waiting functions.

Use `wait("30s")` for a controller-side pause. It checks no condition and works
in setup, script, flags and snippets. Durations use s, m and h and must total
whole seconds from 1 second to 1 hour.

Use a dedicated connection task to select the SSH target during execution:

```hcl
tasks {
  task "Connect" {
    order = 10
    ssh_connect {
      host    = "web"
      user    = "ubuntu"
      timeout = "3m"
    }
  }
  task "Configure" {
    order  = 20
    script = ["id"]
  }
}
```

Run it with `plonk run PROFILE`; no HOST placeholder is needed.
`host` accepts an SSH alias, hostname or address. `user` is optional and
otherwise follows OpenSSH configuration; do not also put a user in `host`.
OpenSSH configuration supplies identity files, ports and host-key policy.
Settings may use `args.*` and are checked before execution.

**Added in 2026.12.0-beta.11:** set `identity_file` to a
private-key file on the controller, without reading its contents into the profile:

```hcl
ssh_connect {
  source        = "proxmox.lxc_chub"
  user          = "root"
  identity_file = "${plonk.ssh_dir}/id_ed25519"
  timeout       = "1m"
}
```

Define `ssh_dir` in your private `.plonkr`, for example `"C:/Users/alice/.ssh"`
on Windows or `"/home/alice/.ssh"` on Linux. A literal path or `args.*` is also
accepted. Relative paths resolve from the setup root; `~/` uses the controller's
home directory. Empty paths and NUL/newline characters are rejected. The file
must exist and be regular when connecting; validation and dry runs do not read
the key. OpenSSH receives `-i PATH -o IdentitiesOnly=yes` for all connection
probes and subsequent SSH operations. Configured identity files can still be
considered by OpenSSH; unrelated agent identities are excluded. Omitting the
field preserves existing OpenSSH authentication behavior. Passphrase-protected
keys must be loaded into `ssh-agent` first because probes use `BatchMode=yes`.
The matching public key must already be authorized on the target (for Proxmox,
set `public_keys` during creation).

Exactly one of `host` or `source` is required. `source = "provider.definition"`
asks that provider to discover the named machine's SSH address at runtime.
The optional `user` overrides a discovered login user. Discovery is read-only
and shares the connection timeout; creation/start operations belong in earlier
plugin tasks. Since 2026.12.0-beta.2, the Proxmox provider supports LXC discovery with
`source = "proxmox.LABEL"`. There is no implicit selection
of the previous plugin's machine.

`timeout` defaults to `"3m"`, using the same 1s–1h limits as wait. It is a
maximum retry time, not a fixed delay; the step completes as soon as login
succeeds. Attempts start immediately, then every 5 seconds (or the timeout
when shorter), without overlapping. Each probe is bounded by the remaining
time, with SSH ConnectTimeout at most 10 seconds. Probes always disable PTYs
and use BatchMode=yes, even with `--tty`. Connection, discovery and
authentication failures retry. In a controller terminal, an unknown or changed
target host key prompts for approval with its SHA-256 fingerprint. A refusal stops
the connection. Without a terminal, host-key verification failures stop immediately.
Verify identities before using `StrictHostKeyChecking accept-new` for trusted
new lab addresses or removing a verified stale key with `ssh-keygen -R HOST`.
Plonkr preserves the existing host-key policy.

Only one `ssh_connect` is allowed per expanded run, in the selected profile.
Its task cannot contain setup, script or a lock. That profile's controller
waits, logs and plugin calls may precede it; SSH work and locks before it are
validation errors. After connection, all automatic Configuration tasks run,
then every included profile's tasks, then the selected profile's remaining
tasks. Includes retain their depth-first, listed order and run once; `order`
sorts tasks within each profile. Put machine creation and connection in the
selected profile, and shared machine configuration in includes. Subsequent
SSH operations and locks use the selected target.
Bypassing the connection while SSH work is enabled fails before external work.
If HOST is also supplied, the explicit block selects the target; HOST is not
used before it. Existing HOST-based profiles without this block keep their
execution behavior.

Output and the journal report changed failure reasons, the success summary and
the selected target. Timeouts include the last reason. The TUI shows elapsed
time. Ctrl+C cancels waits and probes. Dry runs show the connection as planned
without discovery or SSH; plugin steps may still perform their normal read-only
API preview.

**Compatibility change:** `wait_ssh()` and `wait_until()` have been removed.
Replace `wait_ssh()` with an explicit `ssh_connect` task. Remote readiness
checks can be written as ordinary shell scripts when needed.

## Plugins (framework)

Beta.5 adds the internal framework for first-party, compiled-in integrations.
2026.12.0-beta.2 includes the first provider, Proxmox LXC. See
[the example](examples/proxmox/README.md) and [provider reference](#proxmox-lxc).

Providers register a typed descriptor in `plugins.All()`. Profiles load them
with `plugin "provider" { ... }`, declare `provider "label" { action = "object" ... }`,
and call `provider("label", ...)` in `setup`. Settings merge attribute by
attribute across the include graph; conflicting values fail. Definitions have
run-wide names per provider, while shared includes are still loaded once.
Arguments may supply non-static attributes. Inline sensitive string attributes
are hidden in plans, diffs, errors and journals. Uncalled definitions are checked
structurally but not decoded. Beta.6 introduced variables in plugin settings
and unit vars; beta.11 added `ssh_connect.identity_file`. Beta.12
extends `plonk.NAME` references to all profile value expressions; see below.

**Available in 2026.12.0-beta.15+:** plugin definition labels accept declared `args.*`
inputs and [computed local values](#computed-local-values), for example
`proxmox "${args.name}-${args.env}-mariadb" { ... }` or `proxmox "${vars.name}" { ... }`.
Use the same expression in `proxmox("${args.name}-${args.env}-mariadb")` and
`ssh_connect { source = "proxmox.${args.name}-${args.env}-mariadb" }`.
Names resolve from the declaring file's effective arguments after include
binding. Every resolved name must match `^[a-zA-Z0-9][a-zA-Z0-9._-]*$`
and be unique within its provider across the run, including unused definitions.
Invalid names and collisions fail before provider configuration or execution.
Labels permit no function calls or `plonk.*` references; other block labels stay
literal. Parent arguments must be declared in the selected profile, not merely
in an included base. Changing a Proxmox definition name changes its identity;
it does not rename or adopt an existing VMID. See the complete
[database-server example](examples/database-server/README.md). Beta.14 and older
require literal definition labels.

**Added in 2026.12.0-beta.7:** plugin settings and non-static definition attributes also
accept `read_file(path)` to read a local controller file:

```hcl
# .plonkr (private, ignored by Git)
ssh_dir = "/home/alice/.ssh" # Windows: "C:/Users/alice/.ssh"
```

```hcl
# Inside a proxmox definition
public_keys = [read_file("${plonk.ssh_dir}/id_rsa.pub")]
```

`ssh_dir` is a user-defined variable. HCL joins strings with interpolation;
`+` performs numeric addition. Relative file paths resolve from the setup root,
including in included profiles, and cannot escape it. Absolute paths are allowed;
`~` and environment variables are not expanded. Files use the existing credential
checks: regular UTF-8 text without NUL, at most 64 KiB, NFC-normalized, and safe
ownership/permissions (on Unix, owned by the current user or root and not writable
by group/others). Syncthing metadata paths are refused. Contents, including trailing
newlines, are preserved and registered for redaction. Reads happen during active
plugin binding, including validation and dry runs; unused definitions and bypassed
or disabled tasks do not read their files. This function is not available in
`.plonkr` itself, account fields, unit vars or commands; `.plonkr` retains `file()`.

Object actions read by identity, create absent objects, accept matching objects,
update mutable differences, or replace when an immutable attribute changes.
`ensure = "absent"` explicitly deletes an object; removing a definition does
nothing. Deletion, replacement and destructive operations require default-no
terminal approval or `--auto-approve`. Identity mismatches fail without changes.
A replacement deletes before creating; a failed creation leaves the object absent.
There is no state file, orphan cleanup or rollback.

`validate` stays fully offline. `--dry-run` may connect to a provider API to
read objects and compare them, but never mutates objects, prompts for destructive
approval or uses target SSH. Operation actions are only planned. Bypassed or
flag-disabled steps do not connect. Successfully connected clients close even
on failure or cancellation. Plugin runs retain the live UI. Approvals briefly
release the terminal, then the same view resumes. Plugin calls buffer up to 1 MiB of output before redaction (and flush
their sanitized diff before approval). Core SSH output streams through a
redactor that handles credentials split across writes.

`plonk run PROFILE [flags]` is accepted for controller-only profiles and profiles
with `ssh_connect`. Other SSH operations or locks require HOST when no connection
block exists, including disabled work. Before an explicit connection succeeds,
a plugin target handle refuses SSH; dry-run target handles always refuse SSH.

The offline plugin tests exercise lifecycle branches with a fake HTTP API;
separate live Proxmox checks are described below. `plugin/plugintest` provides HCL
decoding, target recording and approval recording helpers for future providers.

## MariaDB

**Simple syntax (2026.12.0-beta.14+):** declare `users = [{ name = "...", password =
plonk.database.password, host = "localhost", grants = [{ database = "app",
privileges = ["SELECT"] }] }]` in `plugin "mariadb"`. Use
`mariadb_create_database({ name = "app" })`, `mariadb_create_users()` or
`mariadb_create_user("name", "host")` in task `script` or snippet `commands`.
The optional host selector disambiguates accounts sharing a name. An optional
standalone `mariadb_connect {}` task checks root socket access on the current
SSH target; it takes no attributes and cannot contain setup, script or a lock.
All MariaDB operations need HOST or a completed `ssh_connect`.
Calls execute in list order, support flags/bypasses/locks, and preserve the
original SQL, validation and credential transport behavior. User calls set
password authentication and then add their database-scoped grants. Active
settings validate the whole catalog before tasks execute; invalid or ambiguous
accounts fail locally. Include settings merge by attribute: distinct `users`
lists conflict. Removing a declaration never deletes accounts or revokes rights.
See the [simple example and complete behavior](examples/mariadb/README.md#simple-task-syntax-beta14).
Beta.13 does not support this syntax; upgrade to beta.14 or newer.

Added in **2026.12.0-beta.13**. Load `plugin "mariadb" {}` and declare
`mariadb "LABEL"` blocks with `action = "database"`, `"user"` or `"grant"`.
Call `mariadb("LABEL", ...)` from task `setup` in the required order.
See the [complete example and reference](examples/mariadb/README.md).

| Action | Required attributes | Optional attributes | Behavior |
| --- | --- | --- | --- |
| `database` | `database` | `charset`, `collation` | Create if missing; preserve existing databases and data. Charset/collation only apply at creation. |
| `user` | `user`, sensitive `password` | `host` (default `localhost`) | Create or set existing password authentication for the exact account. |
| `grant` | `database`, `user`, `privileges` (string list) | `host` (default `localhost`), `grant_option` (default false) | Add database permissions to an existing account, including on a database that does not exist yet. |

Requires a running MariaDB server and `mariadb` client on the Linux SSH target,
with local OS root able to authenticate as MariaDB root over its Unix socket.
Other SSH accounts need noninteractive sudo. Optional plugin setting `socket`
selects an absolute target socket path; client option files are ignored.
Install/start the server in an earlier script task when needed. This integration
does not install MariaDB or configure remote TCP administration.

Use `password = plonk.database.password` from a private `.plonkr`. The user action
manages password authentication, including replacement of existing authentication
methods. Built-in accounts and system databases are refused. Grants never create
passwordless accounts; create users first or grant existing users access without a
user action. Grants match database underscores literally, are additive, and do
not revoke rights removed from the profile. No global/table grants or destructive
delete/revoke actions are provided. SQL and passwords use SSH stdin, with no
temporary credential files. Client diagnostics are suppressed to avoid echoing SQL;
server-side logging remains governed by MariaDB configuration. Preview is offline,
does not inspect live state, and cannot verify SQL compatibility or authentication.
Failures stop execution without rollback of earlier SQL changes.

## Proxmox LXC

**Introduced in 2026.12.0-beta.2.** Live creation, static/DHCP discovery, repeat runs, updates and SSH have
been exercised on Proxmox VE 9.2.21 with Ubuntu 26.04 from a Windows controller.
Other Proxmox/guest versions remain unverified.
Use 2026.12.0-beta.2 or newer. Start with [the example](examples/proxmox/web.hcl)
and [setup instructions](examples/proxmox/README.md).

```hcl
plugin "proxmox" {
  endpoint     = "https://pve.lan:8006"
  token_id     = "plonkr@pve!deploy"
  token_secret = plonk.proxmox_token
}
```

Plugin settings:

| Attribute | Required/default | Meaning |
| --- | --- | --- |
| `endpoint` | required | HTTPS origin, optionally ending in `/api2/json`. No embedded credentials, query or fragment. |
| `token_id` | required | Full `USER@REALM!TOKEN` ID. |
| `token_secret` | required, sensitive | API token secret, preferably from `.plonkr`. |
| `tls_fingerprint` | system CA validation | Optional SHA-256 leaf certificate fingerprint, hex with optional colons. Pins that certificate instead of CA/hostname validation; obtain it through a trusted channel. Cannot be combined with `insecure = true`. |
| `insecure` | `false` | Added in 2026.12.0-beta.10. Set `true` to disable HTTPS certificate and hostname verification without a trust prompt. Traffic is encrypted but server identity is not verified. Cannot be combined with `tls_fingerprint`. |
| `timeout` | `"10m"` | Maximum per read or create/update/delete operation, 1s–1h. Each HTTP request also has a 30s limit. |

Declare `proxmox "LABEL" { action = "lxc_create", ... }` and call
`proxmox("LABEL")` in a task's `setup`. Despite its explicit action name,
`lxc_create` is a managed-object action: matching reruns are safe.

| Attribute | Required/default | Meaning |
| --- | --- | --- |
| `node`, `vmid` | required, static | Node name and cluster-wide ID (100–999999999). A conflicting type/node/identity is refused. |
| `template` | required | Exact existing `STORAGE:vztmpl/FILENAME` archive. No automatic download or latest-version selection. Changing it forces replacement. |
| `hostname` | definition label | Guest hostname. Must contain valid DNS labels. |
| `cores`, `memory` | required | Positive CPU count and RAM in MiB (minimum 16 MiB). |
| `rootfs` | required | `{ storage = "local-lvm", size = 16 }`; size is whole GiB. Storage or size changes force replacement in this first implementation. |
| `network` | required | `{ bridge = "vmbr0", ip = "dhcp" }`, or a static IPv4 CIDR with optional `gateway`. Manages `net0` with optional guest interface `name` (default `"eth0"`) and VLAN `tag` (1–4094). Omit `tag` to leave it unmanaged or set `tag = 0` to clear it. Preserves other net0 settings and additional interfaces. No IPv6 discovery yet. |
| `public_keys` | required | One or more full OpenSSH public keys, without authorized-key options. Installed for root at creation. Key comments/order do not cause changes; changing the keys forces replacement. Private keys remain with your local OpenSSH client/agent. |
| `root_password` | optional, sensitive | Initial guest root password. Use a private `.plonkr` reference such as `plonk.proxmox.root_password`. Only sent on creation, including approved replacement. Does not rotate existing passwords, enable SSH password login, or replace `public_keys`. |
| `unprivileged` | `true` | Privilege mode; changing it forces replacement. |
| `nesting` | `false` | Container nesting feature. A change may require a manual restart. |
| `start` | `true` | Ensure the container is running after creation/reconciliation. `false` leaves its runtime state alone; it does not stop a running container. |
| `start_on_boot` | optional | Whether Proxmox starts the container when the node boots. Omit to use the Proxmox default (off for a new container) and leave existing settings unchanged. Independent of `start`. |
| `ensure` | `"present"` | Set `"absent"` for explicit deletion, with the full definition retained. |

The `network.name`, `network.tag`, `root_password` and `start_on_boot` options
are available since 2026.12.0-beta.5.
VS Code extension 0.1.4 provides completion and hover help for these options,
including the fields inside the `network` object.

Creation waits for the extraction task. When `start` is enabled, it then starts
the container and waits for the start task. A terminal `WARNINGS: N` task result
is successful. Plonkr prints the count and available warning details, except
that a creation task receiving a password reports only the warning count and
leaves details in Proxmox. Other errors still fail.
The Ubuntu 26.04/systemd 259 template warns that nesting may be needed. The
shipped example explicitly enables `nesting = true`.
CPU, RAM, hostname, networking, nesting and boot startup are updated with a
configuration digest guard. If Proxmox queues a change pending restart, Plonkr
fails with an explanation rather than automatically restarting or reporting success.
Delete/replacement requires the usual default-no approval or `--auto-approve`;
running containers get a graceful shutdown with a 60s timeout, without forced
stop. Replacement deletes before creating; there is no rollback.

Plonkr stores a versioned identity marker in the Proxmox container description,
including the definition label, source template and public-key hash. Retain it.
Unmanaged existing containers are not adopted. The source archive/key record is
creation metadata, not verification of guest filesystem contents: changes to
`authorized_keys` made inside the guest are not detected. No controller state file
is created. Concurrent operations against the same container are unsupported.

Connect in a later dedicated task with `ssh_connect { source = "proxmox.LABEL" }`.
The provider defaults its discovered login to root; `ssh_connect.user` can
override it. A static IP has its prefix removed for SSH. DHCP discovery polls
the running container's `/interfaces` endpoint, supports legacy `inet` and newer
`ip-addresses`, selects only usable IPv4 on the configured `network.name`, and
refuses multiple candidates.
It requires no guest agent or hypervisor SSH. Discovery is read-only and shares
the connection timeout with authenticated SSH; it never creates/starts a container.
The controller still needs a route to the guest, a matching SSH private key,
and a template with working sshd/key login. Existing host-key policy is retained.

Use a dedicated API user/token with permissions scoped to the intended IDs,
storage and network. Token permissions are intersected with its user's permissions
when privilege separation is enabled. Required privileges depend on selected fields:
`VM.Audit`, `VM.Allocate`, `VM.PowerMgmt`, the appropriate `VM.Config.CPU`,
`VM.Config.Memory`, `VM.Config.Disk`, `VM.Config.Network`, `VM.Config.Options`,
and `Datastore.AllocateSpace`; template access may also require `Datastore.Audit`.
Bridge/SDN access and privileged containers can require additional permissions
(including `Sys.Modify` at `/` for privileged creation). Check your installed
version's [API viewer](https://pve.proxmox.com/pve-docs/api-viewer/) for exact ACLs.
The plugin never silently escalates permissions or treats HTTP errors as absence.

`validate` is offline. `--dry-run` reads the API to show changes without mutation,
DHCP discovery or SSH. Failed/timeout API calls stop the run; mutations are not
automatically retried, and cancelling a wait may leave a Proxmox task running.
In an interactive terminal, a certificate that fails system CA/hostname validation
shows its SHA-256 fingerprint and asks `Trust this certificate for this run and
continue? [y/N]`. Verify the fingerprint through a trusted channel. Approval pins
that exact certificate for the run before any API credentials or HTTP request are
sent; changed certificates then fail. Profiles and system trust are unchanged.
An explicit `tls_fingerprint` remains authoritative: a mismatch never offers an
override. `--auto-approve` and `--force` do not approve HTTPS identity. Unattended
runs require CA trust, a verified pin, or explicit `insecure = true`. Offline validation does not connect;
API dry-run previews can request certificate approval because they read Proxmox.
Only a failed TLS handshake is retried after approval; sent mutations are never
retried automatically.

Inspect Proxmox before rerunning after a lost response. TLS pins, permissions and
the actual guest template should be verified on a disposable container first.

## Profile names and paths

Profiles load their required `include` profiles, referenced snippets and unit
templates before any remote execution. Names such as `web` and `proxmox/lab`
resolve from `--profiles-dir`, then `PLONK_PROFILES_DIR`, then the current working directory.
Each `/`-separated segment uses letters, digits, `_` and `-`, starting with a
letter, digit or `_`. Names have at most 255 bytes and eight segments; the first
segment cannot be `snippets` or `files`. Empty, hidden and traversal segments and
backslashes are invalid. `.hcl` is tried first, then `.pnk`. The default display name is the full
reference, such as `proxmox/lab`; an explicit `name` still overrides it.

An absolute reference, a reference containing `\`, one ending in `.hcl` or `.pnk`, or one
starting with `./` or `../` is a file path. Paths always load that file, even with
`--profiles-dir`; there is no fallback for a missing `web.hcl`. Use `web` to look
up a named profile. Use `./proxmox/lab` for an extensionless relative file path.
This changes the earlier treatment of slash-containing extensionless references
and bare `.hcl` lookup.

Includes always resolve from the selected profiles root, never the including
file's subfolder: `include = ["shared/base"]` and `include "shared/base" {}` both
load `<profiles>/shared/base.hcl` or, if missing, `<profiles>/shared/base.pnk`.
Snippets stay flat in `snippets/`, and templates
stay in `files/` beneath that root by default; the selected profile's
[`plonkr` block](#asset-directory-overrides) can change asset directories.
Reads remain confined with `os.Root`.
When selecting by explicit path, the file's directory is the default base;
`--profiles-dir` overrides that base for dependencies. Prefer names for subfolder
profiles, or provide `--profiles-dir` alongside a path. Unrelated profiles are
not executed.

## Profile storage & deploy keys

- **Profiles directory**: `PLONK_PROFILES_DIR` when set (must be absolute); otherwise the current working directory on every platform. There is no parent-directory search and no automatic directory creation.
- **Run logs**: `PLONK_LOG_DIR` when set (must be absolute); otherwise user cache (`plonkr\logs`) on Windows and `$XDG_STATE_HOME/plonkr/logs` (or `~/.local/state/plonkr/logs`) on Unix.
- **Repository SSH keys**: Direct local file path only (the PoC key store has been removed). Unencrypted deploy keys are validated locally without modifying file bytes and copied to `$HOME/.ssh/plonkr-<name>.key` (`0600`) with SHA-256 and conflict checks. OpenSSH-format keys must use LF line endings and end with a newline; `plonk` rejects CRLF or newline-less key files locally with a clear message instead of letting the target fail with `error in libcrypto`. The file is never rewritten.
- **Checkout directory**: when the checkout path does not exist and the repository user cannot create it (for example `/srv/app` under a root-owned `/srv`), `plonk` creates the directory for that user first, provided the SSH login is root or has passwordless sudo. An empty existing directory is accepted as a clone target. A non-empty directory that is not the expected repository is still refused.
- **Profile files**: Windows (CRLF) line endings in profiles, snippets and unit templates are normalised to LF, so commands and unit files never carry a carriage return to the target.
- **Plain output**: `--no-tui` and piped runs print `[completed]`, `[failed]`, `[cancelled]`, `[skipped]`, `[bypassed]` and `[planned]` for each step, matching the run log.

Session output (2026.12.0-beta.1): included tasks show their source reference,
for example `shared/base -> [10] Install Dependencies`, in the live screen, plain
output and journal. Transitive includes retain their original reference; the
selected profile's own tasks have no prefix. The live screen shows run and active
task time. The final summary and saved log show task outcomes, task durations,
step totals, total elapsed time, the log path and failure details when present.

In a controller terminal, Plonkr checks the target connection before sending task
commands or variable input. Unknown or changed host keys show their key type and
SHA-256 fingerprint and ask `Trust this key for this run and continue? [y/N]`.
Check the fingerprint through a trusted channel before answering yes. Approval
pins that exact key in a private temporary file for this run; existing
`known_hosts` entries are preserved, so subsequent runs may ask again. Neither
`--force` nor `--auto-approve` grants host identity approval. Unattended runs keep
OpenSSH's configured trust policy and cannot answer this prompt. Runtime
`ssh_connect` profiles retain the live UI. Approvals briefly release the terminal, then the same progress view resumes.

Note: if `ssh` connects as a non-root user different from `repository.user`, stdin passes through `sudo -n -H -u`, so connecting directly as `root` or `repository.user` avoids target sudo input logging.

## Repository SSH aliases and host keys

Keyed repositories get a managed block in the target user's `~/.ssh/config`:

```sshconfig
Host your-repo.github.com
  HostName github.com
  IdentityFile ~/.ssh/plonkr-your-repo.key
  IdentitiesOnly yes
```

The alias uses the repository name and the original SSH host. Explicit SSH URL
ports are retained. Git clones and later pulls use that alias; matching existing
checkouts are migrated to it. Repeated runs update the managed block without
duplicating it or deleting unrelated SSH settings. The key is set to `0600`
immediately when installed, reused or replaced. SSH config is also private (`0600`).

Repository Git connections automatically accept unknown or changed SSH server
keys and bypass host-key verification. Optional `known_hosts` entries remain valid
profile data, but are not used to verify these connections. This behavior also
applies to later pulls through the checkout's saved SSH command. Authentication
and repository permissions are still required. The controller-to-target SSH
connection retains the user's normal OpenSSH policy.

## Decided behavior and edge cases

These behaviors are decided, documented here and pinned by tests (`profile/edge_test.go`, `cmd/e2e_test.go`, `provision/edge_test.go` and the property test in `runner/property_test.go`).

- **Includes merge once.** A profile reached by several include paths (a shared base included by two parents) is merged where it is first reached, depth first in listed order, and counts once against the step limit. With `ssh_connect`, included tasks run after connection and automatic Configuration tasks, before the selected profile's remaining tasks. Listing the same profile twice in one `include` list is a validation error. Locked tasks in a shared profile are therefore valid.
- **Reserved flag names.** `flag("NAME", ...)` rejects the built-in option names `help`, `tty`, `dry-run`, `no-tui`, `profiles-dir`, `bypass`, `version`, `auto-approve`, `force` and `arg` when the profile loads. A test compares this list with the options `plonk run --help` shows, so a new built-in option cannot be added without reserving it.
- **`key` is for SSH URLs only.** A repository with an `https://` URL and a `key` is rejected at load time instead of copying a private key that is never used.
- **Task names.** Names need not be unique, except that locked tasks must be (state is keyed by name). `--bypass NAME` bypasses every task with that exact, case-sensitive name.
- **Lock results.** An `eval` result is the exit status plus standard output with trailing newlines removed; standard error is ignored. Each command runs in its own shell with standard input closed. A state file without a `version` field is read as the current version; a corrupt one fails the run and is never overwritten.
- **Untrusted text.** Remote output, task names, profile names and error messages have terminal control sequences and invalid UTF-8 removed before they reach the screen, the run log or the exit message.
- **Exit codes.** `0` success; the remote command's own status when a step fails (`255` when SSH itself cannot connect); `130` after cancellation; `1` for every validation, argument or local error. Validation, key and log-directory errors happen before any SSH connection.
- **Interrupted SSH config update.** The managed `~/.ssh/config` block is updated under a lock directory, `~/.ssh/.plonkr-config.lock`. A run killed at that moment can leave it behind. The next run refuses to continue and prints the path to remove; Plonkr never removes a lock it does not own.

## Running the edge-case suite

```sh
go test -count=1 ./...                                    # unit, property and end-to-end tests
go test ./profile -run '^$' -fuzz '^FuzzParse$' -fuzztime 60s # explore beyond the seed inputs
go test ./profile -run '^$' -fuzz '^FuzzArgumentForwarding$' -fuzztime 30s
go test ./profile -run '^$' -fuzz '^FuzzParseWithIncludes$' -fuzztime 30s
```

Fuzz targets: `FuzzParse`, `FuzzParseWithIncludes`, `FuzzArgumentForwarding`, `FuzzValidRepositoryURL`, `FuzzValidRepositoryRef`, `FuzzValidKeyPath`, `FuzzValidKnownHostLine`, `FuzzValidPublicKeyLine`, `FuzzProfileReference`, `FuzzPluginGraph` (`profile`), `FuzzQuote` (`provision`), `FuzzCleanerNeverEmitsControlCharacters` (`runlog`) and `FuzzMessageText` (`ui`). Their seeds run as ordinary tests; a failing input is saved under `testdata/fuzz/` beside the package and replays on every later `go test`. `cmd/e2e_test.go` runs the real CLI against a fake `ssh` executable, so exit codes, cancellation and "no connection was made" guarantees are checked without a VM. The shell scripts that run on the target are executed in a real POSIX shell with stubbed system tools.

## Verification status

For the full opt-in suite on a Windows or Linux Multipass host, run from the repository root:

```sh
go test -tags multipass ./acceptance -v -count=1 -timeout 45m
```

It checks the website and native CLI, launches a disposable Ubuntu VM, runs the
Linux race suite, and tests examples and provisioning through real SSH with
generated fixture keys and a private local Git repository. It collects results
and deletes its own VM. Normal `go test ./...` does not launch Multipass.
See [suite usage, coverage and debugging](acceptance/README.md).

- Verified on Windows (`go1.27.0`, `CGO_ENABLED=0`): `go vet ./...`, `go test -count=1 ./...`, and `GOOS=linux GOARCH=amd64 go vet ./...` + Linux cross-build pass.
- Verified by the opt-in suite from Windows: Ubuntu 24.04 guest, Go 1.26.0, Linux vet and the full race suite, and the real-SSH acceptance scenario groups (19 groups at beta.4, 2026-11-28). The VM is deleted after results are collected. The dated record is in [acceptance/README.md](acceptance/README.md); newer runs are recorded there as well.
- Focused live Windows check: native OpenSSH 9.5p2 with an isolated key/config verified Proxmox VE 9.2.21/Ubuntu 26.04 creation, static/DHCP discovery, repeat runs, updates and authenticated SSH. This is narrower than the full SSH suite.
- Pending: suite launch from a Linux development host, the full native Windows SSH acceptance suite, and Windows symlink-escape test (requires symlink privilege). The Linux guest covers symlink confinement through the existing package tests. These checks do not constitute a release or broad platform certification.

## Initialise a setup

`plonk init [DIRECTORY]` creates a complete editable starter, using CWD when no
directory is supplied. It does not connect, install services or initialise Git.

```text
my-setup/
├── .plonkr
├── .plonkr.example
├── .gitignore
├── README.md
├── main.hcl
├── shared/
│   └── base.hcl
├── snippets/
│   └── inspect.hcl
├── scripts/
│   └── inspect.sh
└── files/
    └── units/
        └── example.service
```

Runnable profiles live at the setup root. `shared/` is a convention; includes
may reference profiles anywhere under that root. The starter runs harmless
`uname` and `id` inspections. The unit template is inactive. Delete unused
examples and directories, and add profiles as needed.

Existing files are never overwritten. Conflicts, including symlinked asset
directories, fail before any starter files are written. A subsequent write error
can leave a partial setup. Init creates `.plonkr` as mode `0600` on Unix and
ignores it in the generated `.gitignore`; `.plonkr.example` contains comments
only. An existing `.gitignore` is a conflict too; init does not rewrite it.

From the setup directory, use `plonk validate main`, then
`plonk run my-host main --dry-run` and `plonk run my-host main`.

### Asset directory overrides

The selected profile may declare one unlabelled block:

```hcl
plonkr {
  snippets_dir = "snippets"
  scripts_dir  = "scripts"
  files_dir    = "files"
}
```

These are the defaults even without the block. Each attribute is optional and
must resolve to a portable slash-separated relative path within the setup root;
for example `scripts_dir = "assets/shell"`. `.` is allowed. Traversal, absolute
paths and Syncthing metadata paths are rejected; filesystem reads remain
confined with `os.Root`. Settings apply to the whole dependency graph and are
only allowed in the selected profile, never included profiles. They do not move
files, change the profiles root or affect `.plonkr` discovery. Keep profiles at
the root or select another root with the existing `--profiles-dir` option.

### Local script files

Inside a task's `script` list or a snippet's `commands`, use
`script("inspect.sh")`. The filename is relative to `scripts_dir`;
beta.12 also accepts a `.plonkr` reference such as `script(plonk.inspect_script)`.
nested paths are allowed. It expands to one remote shell command containing the
file's bytes, with CRLF normalised to LF. Files must be regular, non-empty UTF-8,
at most 1 MiB and contain no NUL. Scripts are read and checked during local
preflight and retained for that run, including disabled references.

Scripts run through the existing remote POSIX shell. Their shebang does not
select an interpreter, and adjacent local files are not uploaded. Local execute
permission is unnecessary. Script text is not an HCL template; shell `$NAME`
and `${NAME}` are preserved. `$PLONK_NAME` uses the existing variable transport
and masking. Scripts participate in flags, bypasses, previews and failure handling
like inline commands. `script()` is not allowed in `setup`.

## Edit target configuration files

`config_edit()` is available in 2026.12.0-beta.17 and newer. Use it in a
task's `script` list or a snippet's `commands` list.
Use beta.18 or newer to pass an argument into the edit options, for example
`set = { bind-address = args.bind_address }`.

```hcl
tasks {
  task "Configure the metrics agent" {
    order = 10
    script = [config_edit("/etc/metrics-agent/agent.ini", {
      section = "collector"
      set = {
        interval_seconds = 30
        spool_directory  = "/var/lib/metrics-agent/spool"
        batch_size       = 250
      }
      replace = [
        {
          from = "# Local buffering"
          to   = "# Local buffering\n# Keep the spool on persistent storage."
        },
      ]
    })]
  }
}
```

Use the section name that appears in the target file. `set` handles simple INI
assignments and bare keys. It updates a single active key, enables a single
`#`- or `;`-commented default if there is no active key, or inserts a missing key.
When it changes a managed assignment it replaces its entire value, including any
inline comment. Keys and section names are case-sensitive and use their exact
spelling. Omit `section` for settings before the first section header. A named
section must exist exactly once. Strings, numbers and booleans are written as
literal single-line values, with booleans rendered as `true` or `false`.

`replace` matches whole lines anywhere in the file, including leading and
trailing whitespace. Each entry must find one old line or one copy of the
desired text. Use `\n` inside `to` to replace one line with several, and keep the
old line inside `to` to use it as an insertion anchor. Omit a trailing newline
from `to`; Plonkr preserves the matched line's ending. The desired text already
present counts as a no-op. Use either `set` or `replace`, or both. Replacements
run before settings. Missing or
ambiguous matches, conflicting edits, and invalid input fail the step before
the file is replaced.

The target needs Linux, Python 3.8 or newer and root or noninteractive sudo.
The path must refer to an existing, singly linked UTF-8 regular file, up to 4
MiB. Symlinks in the path are refused. Each call accepts up to 256 settings and
256 replacements and sends at most 1 MiB over SSH stdin. The editor preserves
other lines and their line endings, ownership, permissions and extended
attributes. It replaces the file atomically and skips the write when already
up to date. Dry runs show the planned edit without reading the target file.

The examples use a fictional metrics agent. For YAML or TOML, use `replace`
with the exact line as it appears in the target file. The line must be unique
across the whole file, and YAML indentation is part of the match. Add these
calls to a `script` list for the format your target uses.

```hcl
config_edit("/etc/metrics-agent/agent.yaml", {
  replace = [{ from = "  interval_seconds: 60", to = "  interval_seconds: 30" }]
})
```

```hcl
config_edit("/etc/metrics-agent/agent.toml", {
  replace = [{ from = "interval_seconds = 60", to = "interval_seconds = 30" }]
})
```

## Variables file

Keep local values in an uncommitted `.plonkr` next to your profiles. Every value
is treated as sensitive. **Added in 2026.12.0-beta.12:** use `plonk.NAME` or
`plonk.GROUP.NAME` in any profile value expression, including account fields,
repositories, task order/bypass, locks, SSH settings, argument defaults and
validation rules, include lists and arguments, asset directories, plugin
action/ensure/identity fields, and function arguments. Block labels and function
names remain HCL syntax. This supplies values to supported fields; it does not
add account `uid` or `password` fields.

```hcl
configuration {
  timezone = plonk.timezone
  groups = [{ name = plonk.account, gid = plonk.gid }]
  users = [{ name = plonk.account, groups = [plonk.account] }]
}
tasks {
  task "Inspect" {
    order = plonk.order
    script = ["printf '%s' ${shellquote(plonk.proxmox.secret)}"]
  }
}
```

String, integer and bool values retain their types; `gid` and `order` need
integers, and `bypass` needs a bool. Use `shellquote()` for a complete POSIX
shell argument: raw interpolation does not escape shell syntax. Values are
evaluated as HCL data, never reparsed as profile syntax. Includes and asset
paths retain their setup-root confinement and metadata exclusions.

Values used outside plugin attributes, unit vars and `ssh_connect.identity_file`
are resolved before graph discovery and argument/flag collection, even in
disabled or bypassed work. Missing values stop execution before logs or SSH;
validation/previews report unresolved discovery values without claiming a
fully checked plan. These extensions require CLI 2026.12.0-beta.12 or newer;
beta.11 still has the earlier location restrictions.

`$PLONK_NAME` remains available for per-step shell environments. Each step
receives only environment names it mentions, over SSH stdin. Interpolated
commands and generated managed scripts also travel over stdin with the monitored
session, keeping their text out of SSH argv. Profiles using this interpolation
reject `--tty`. Values used as hostnames, file paths or managed names still
appear where those settings are applied; user commands can also expose values
through their own arguments or files. Units in profiles using the expanded
interpolation are conservatively installed as root with mode 0600, including
values forwarded through argument defaults or includes.

Add files with repeatable `--plonk-file PATH` on run/validate or `PLONK_FILE`
(OS path list). Default discovery uses the profile base directory; disable it
with `PLONK_FILE_DISCOVERY=off`. Later named files override earlier ones. Missing
active values fail before keys, logs or SSH; validate and dry run report them as
unresolved. Runtime-only variables in bypassed work and unused definitions
remain optional; values needed to prepare the profile must be present.

Files contain string, signed integer or bool assignments, with only literal
expressions, `file("path")`, and direct `plonk.NAME` / `plonk.GROUP.NAME` references.
**2026.12.0-beta.4 adds unlabelled groups and references:**

```hcl
# .plonkr — keep out of Git
proxmox_token = file("secrets/proxmox-token")
proxmox {
  endpoint = "https://pve.lan:8006"
  id       = "plonkr@pve!deploy"
  secret   = plonk.proxmox_token
}
```

In a profile, use `endpoint = plonk.proxmox.endpoint`,
`token_id = plonk.proxmox.id` and `token_secret = plonk.proxmox.secret`
inside `plugin "proxmox"`. Groups can nest; every name segment follows
`[a-z][a-z0-9_]{0,63}`, with at most 16 segments. References point to scalar
leaves in the **same variables file**, including forward references; cycles,
missing references, duplicate groups and scalar/group conflicts fail. References
are resolved independently in each file before later files override individual
leaves; overriding a referenced source in a later file does not recompute aliases.
Files allow at most 1024 values and groups; the merged set allows 1024 scalar
leaves. Empty groups contribute no values. Group objects cannot be used as values.
Shell environment references use flat names: declare `proxmox_secret = plonk.proxmox.secret`
in the same variables file, then use `$PLONK_PROXMOX_SECRET`. The beta.12
profile interpolation also accepts grouped references directly, as in the
example above. No automatic underscore mapping is performed. The variables
file itself still permits no interpolation, computed references, labelled
blocks, commands, lists or maps.

Relative credential files are confined to the source directory; one trailing
newline is removed. Credentials that Unicode normalization would change are
refused. See the [full variables guide](docs/guide/variables.html) for permission,
Git and size checks, redaction limits, environment exposure and examples.

Variable steps use a monitored session: framed stdin separates the payload's EOF
from channel closure. A watchdog terminates the step's process group on normal
completion or channel closure, including ordinary descendants. Explicitly detached
sessions can escape; network loss is detected on SSH/TCP timing. Linux targets
need base64, setsid, mkfifo and mktemp. A private temporary FIFO carries input in
kernel memory, without writing secrets or payloads into regular files. It and its
directory are removed afterwards. The command's umask and exit status are preserved.

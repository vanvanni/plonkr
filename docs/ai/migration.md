# Migrating existing automation to Plonkr

Work against the version in the context header. These are translation guidelines,
not an automated importer. Plonkr profiles use HCL syntax (`.hcl` or `.pnk`), but
do not inherit another HCL application's language or resource catalog.

## Choose the representation

| Source operation | Plonkr representation | Preserve or explain |
| --- | --- | --- |
| Linux users/groups | `configuration` plus optional explicit `user()`/`group()` setup | Automatic creation runs before ordinary tasks. Use `create = false` and an explicit call when position matters. Verify existing-account behavior, home, shell, IDs and groups. |
| Shell commands | Task `script` strings | Each item has a separate remote shell as the SSH login user. Use explicit `sudo -n` where required; setup privileges do not carry into scripts. |
| Stateful POSIX script | `script("file.sh")` beneath `scripts/` | One shell step preserves variables, `cd`, traps and functions within that script. Failure detection remains the script's responsibility. |
| Reused commands | `snippet` with `commands`, called by `run()` | Inputs must be declared and passed explicitly at every call. Snippets are command expansion, not shared shell sessions. |
| Git checkout | `repository` and `repo()` | Existing matching checkouts are verified, not pulled automatically. Deploy keys are local controller files. |
| systemd unit template | `unit` and `unit()` with a file beneath `files/` | Installation is separate from application readiness. Read the actual unit behavior before adding enable/start/restart commands. |
| Ansible apt/service/file/copy modules | Explicit shell scripts or an existing documented managed operation | There is no generic `package`, `service`, `copy` or `template` resource syntax. Preserve module-specific state and metadata deliberately. |
| Jinja expressions and variables | Typed `arguments`, explicit includes/snippets, unit vars | Do not copy Jinja syntax into HCL. Quote shell arguments with `shellquote()`, not raw interpolation. |
| Vault or credentials | Ignored `.plonkr` values or local credential files | No Ansible Vault importer. Since 2026.12.0-beta.12, `plonk.*` can supply any supported profile value, including commands. Quote complete shell arguments with `shellquote()`. Flat `$PLONK_NAME` per-step environments remain supported; grouped values need a flat alias only for that environment syntax. |
| Inventory/multiple hosts | Separate explicit invocations or external orchestration | One expanded Plonkr run selects one SSH target. Do not imply inventory, parallel hosts, delegation or rolling deployment support. |
| Handlers/notify/changed_when | Explicit logic based on the actual desired condition | There is no automatic handler queue or general changed-result variable. An unconditional restart changes semantics. |
| creates/checks | Task locks only if the condition matches the intent | `exists` checks existence, not content. `eval` compares status/stdout with the last completed run, not with a desired literal value. First run executes. |
| Ansible check mode | Offline validation plus plan preview | Plonkr does not simulate arbitrary shell commands or prove what an Ansible module would change. |

Plonkr stops on the first failure without rollback. All setup steps precede all
script steps within a task. Tasks are ordered within each profile, while included
profiles expand according to include order; do not assume one global numeric
sort across files. Resource declarations are private to the declaring profile.
Only one `ssh_connect` may occur in an expanded run, in its own task; automatic
Configuration work moves immediately after it.

## Worked shell conversion

Repository fixture: `examples/ai/shell/`. The original is
`scripts/configure.sh`: it creates a target directory, sets a variable, changes
directory and prints a message. The translated `main.pnk` calls that same file
with `script("configure.sh")`. Keeping the script intact preserves its shell
state; copying its lines into separate list items would break the `cd` and
variable dependency. No target files are transferred besides the script contents.

From that setup directory:

```sh
plonk validate main
plonk run my-host main --dry-run
# Applying it requires a Linux host and noninteractive sudo:
plonk run my-host main
```

The script uses POSIX syntax; a Bash or Python script needs a deliberate
interpreter/invocation strategy and its dependencies. Do not claim `script()`
selects Bash from a shebang. This inspection-oriented fixture makes no claim
about arbitrary script idempotence; the directory creation is safe to repeat.

## Worked Ansible conversion

Repository fixture: `examples/ai/ansible/`. `before.yml` installs nginx with apt
and ensures its service is enabled and started on an existing Debian/Ubuntu
system. `main.pnk` calls a reusable snippet, which loads `scripts/install-nginx.sh`.

| Original task | Generated operation | Difference |
| --- | --- | --- |
| apt with `update_cache: true`, nginx `state: present` | `apt-get update` then noninteractive `apt-get install -y nginx` | Explicit root/sudo handling; refresh/install commands execute on every run. No Ansible changed report, module locking/retries or exact resolver equivalence is promised. |
| service nginx `state: started`, `enabled: true` | `systemctl enable --now nginx` | Requires systemd. Enables and starts without an unconditional restart; package maintainer scripts may also affect service state. |
| `hosts: web`, `become: true` | Explicit `plonk run my-host main`; `sudo -n` inside the script when needed | No inventory import or implicit privilege escalation for shell steps. |

From that setup directory, use the same validate/preview commands as above.
Do not add an existence lock on `/usr/sbin/nginx`: that would also skip ensuring
the service state and would not detect a disabled or stopped service. Additional
source handlers, templates, tags, facts, loops, error recovery or platform branches
need their own mapping; this fixture does not implement them.

## Verify the result

1. Inventory source operations, dependencies, target assumptions and secrets.
2. Produce every referenced file. List untranslatable behavior explicitly.
3. Validate with concrete nonsecret arguments. Check unresolved inputs and values.
4. Preview the plan. Provider previews can read APIs, so prefer offline validation
   when credentials/network access are outside the requested scope.
5. Test first run, unchanged rerun and relevant drift on a disposable target when
   execution is authorized. Check resulting state, not just successful exit codes.

The repository's AI recipe checks cover offline parsing, expansion and dry-run
previews for shell-only recipes. Live migration equivalence, Ansible execution
and cross-client skill selection remain unverified. Separate those claims in any
generated answer.

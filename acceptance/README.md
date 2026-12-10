# Opt-in Multipass acceptance suite

Unreleased computed local values were verified on 2026-12-10: all 26 groups
passed in 593 seconds, including Linux vet/race, real SSH and MariaDB. The
Proxmox fixture now computes `vars.name` from an argument and reuses it in
the definition label, setup call and SSH source, preserving identity and
refusing adoption when the name changes for an existing VMID. All 17 changed
Go/Python/PNK source hashes matched the VM snapshot; the VM was removed.
The combined database-server recipe uses `vars.name` and `vars.database` and
remains checked offline against synthetic values, not live Proxmox/Ubuntu 26.04.

Unreleased argument-based plugin label support was verified on 2026-12-10:
all 26 groups passed in 607 seconds, including Linux vet/race, real SSH and
MariaDB scenarios. The Proxmox fixture now resolves a definition, setup call and
SSH source from the same argument, verifies unchanged managed identity and
authenticated SSH, then refuses adoption when the label changes for the same
VMID. All 14 changed Go/Python/PNK source hashes matched the VM snapshot; the
disposable VM was removed. The combined database-server recipe is checked
offline; this does not verify its exact Ubuntu 26.04 template on live Proxmox.

The beta.14 simple MariaDB syntax adds a separate real-server group for the
shipped `simple.pnk`, multiple users with distinct grants, optional socket checks,
repeat provisioning, existing data/charset preservation, literal future database
grants, selective password rotation, invalid-catalog refusal before earlier tasks,
flags, locks/force, connection failure and credential masking.
Local verification on 2026-12-08 passed all 26 groups in 629 seconds, including
native checks, Linux Go 1.26.0 vet/race tests and MariaDB 10.11.14 on Ubuntu 24.04.
All 18 changed source/test/example hashes matched the VM; it was removed. The
new syntax requires beta.14+. Native Windows live SSH, other MariaDB versions
and Linux arm64 runtime remain unverified.

Beta.13 adds a real MariaDB scenario on the disposable Ubuntu target. It covers
the shipped example, missing and existing databases/users, password quoting and
rotation, preservation of existing tables/charset, repeated runs, grants before
database creation, literal underscores, limited permissions, existing-account
grants without password changes, missing-account refusal and output/journal
masking. The harness installs MariaDB server/client only inside its own VM.
The scenario has been developed against MariaDB 10.11.14 on Ubuntu 24.04;
other versions and native Windows live SSH remain unverified.

The beta.12 profile-values group exercises `.plonkr` values in graph discovery,
typed account/GID fields, includes, snippets, argument defaults, flags, locks and
commands. It checks real SSH execution, output/journal masking and process argv
while an interpolated command is running. Protected-command shell tests also
verify payload bytes, per-step environments, umask and exit status.
The final local verification passed all 24 groups in 581 seconds on Ubuntu 24.04
with Go 1.26.0, plus native checks and Linux race testing. A final privacy patch
for unit values forwarded through arguments passed an additional profile race
run before the integration binary was built. All 25 changed Go/Python source
hashes matched the VM; it was removed. Native Windows live SSH remains unverified.

Beta.11 adds explicit `ssh_connect.identity_file` coverage to the waiting/runtime
group: real authentication with a controller key path containing spaces, private
`.plonkr` interpolation, a configured wrong key, subsequent remote work, unchanged
source bytes and missing-key refusal. Offline validation and previews accept a
missing key without reading it. This fixture uses only disposable VM keys.

Grouped variables verification (2026-12-02, beta.4 preparation): the full suite
passed in 564 seconds with native Windows vet/package checks, Linux Go 1.26.0
vet/race tests and all 23/23 real-SSH scenario groups. The simulated Proxmox API
scenario now authenticates with `plonk.proxmox.secret`, resolved through a
same-file forward reference, and retains token-redaction checks through creation,
repeat runs, static/DHCP discovery and real SSH. All 11 changed CLI source, test
and fixture hashes matched the guest. The disposable VM was removed.
Separate local checks passed: parser fuzzing, 13 extension tests, isolated
installed-VS-Code completion/formatting tests (including cross-file and unsaved
variables), VSIX packaging and website check/build. Go 1.27.4 vulnerability
scanning found no reachable vulnerabilities. Native Windows full SSH acceptance
and Linux arm64 execution remain unverified.

Separate live provider check (2026-12-01, unreleased): Proxmox VE 9.2.21 with
Ubuntu 26.04 LXC, Windows amd64/Go 1.27.0/native OpenSSH 9.5p2. Verified actual
creation/start, static/DHCP discovery and authenticated SSH, unchanged reruns,
memory update, identity and unapproved-delete refusal, graceful approved deletion,
warning-only task completion, network changes, static persistence after reboot,
and fresh static creation. TLS and guest SSH keys were pinned; controller SSH
configuration and keys were isolated. All disposable containers/disks and
temporary credentials were removed, with existing guest inventory unchanged.
The check found and fixed `WARNINGS: N` being treated as failure. The example
enables nesting for Ubuntu 26.04/systemd 259; the provider default remains false.
This focused live check is narrower than a full native Windows acceptance suite.

The post-fix full Multipass rerun passed in 527 seconds: native vet/package
checks, Linux vet/race checks and 23/23 SSH scenario groups. The simulated
Proxmox creation returns a warning-only result; the scenario requires its
warning details to be visible while creation/start and SSH complete normally.
All 10 final changed source/test/example hashes matched the guest before the
acceptance binary was built. The disposable VM was removed. Website check/build
passed (10 pages, 303 local links/assets).

Proxmox provider verification (2026-12-01, unreleased): the final suite passed
all 23 scenario groups in 572 seconds on Ubuntu 24.04/Go 1.26.0, including native
checks, Linux vet/race checks and website validation. The new group runs the
shipped Proxmox example through a simulated HTTPS API and actual SSH, covering
create/start, delayed DHCP discovery, repeat-run idempotence, a static network
update and token redaction. The first pass exposed a cancellation-fixture counter
race; the corrected tests passed the full rerun. Both disposable VMs were removed.
Live Proxmox/Ubuntu 26.04 LXC and native Windows SSH remain unverified.

Session improvements verification (2026-12-01, 2026.12.0-beta.1): all 22 scenario
groups passed in 552 seconds on Ubuntu 24.04/Go 1.26.0, with native checks,
Linux vet/race checks and website validation. The new real-terminal scenario
refuses and approves unknown and changed target keys, verifies fingerprints,
preserves existing trust files, checks that `--force`/`--auto-approve` cannot
approve host identity, and checks final duration output. The disposable VM was
removed. Native Windows SSH remains unverified.

Run from the `plonkr/` repository root (where `go.mod` lives) on Windows (PowerShell) or Linux:

```sh
go test -tags multipass ./acceptance -v -count=1 -timeout 45m
```

This is the single slow check before a release or after significant changes.
It is excluded from ordinary `go test ./...` by the `multipass` build tag;
`-count=1` prevents a cached result from standing in for a fresh VM run.

Beta.7 verification (2026-11-30): the full suite passed in 586 seconds on
Ubuntu 24.04 with Go 1.26.0: Linux vet/race checks and all 21 real-SSH scenario
groups, plus native Windows checks and website validation. The init scenario
executes the generated starter, preserves it on repeated init and runs again
with renamed asset directories. The final provider-name reservation also passed
focused native and Linux race tests before the SSH binary was built. All 26
changed source/test/template hashes matched the VM, including that final update.
The disposable VM was removed. Native Windows OpenSSH transport and Linux arm64
runtime remain unverified.

Requirements: Go at the module's declared version or newer, Node.js 24 or newer,
and a working Multipass installation with permission to launch instances. The
default VM is Ubuntu 24.04 with 2 CPUs, 3 GiB RAM and 12 GiB disk. Network access
is needed for the Ubuntu image, Ubuntu packages, Go and Go modules. Repository
acceptance tests use a private Git fixture inside the VM, without GitHub accounts
or personal credentials.

The suite:

1. Checks the website, runs host vet/unit tests, builds the native CLI and validates
   every top-level shipped example.
2. Creates a unique `plonkr-suite-*` instance. It copies CLI source, tests and
   examples through an archive; it does not mount the workspace or copy your SSH
   directory, environment files, Git metadata or Syncthing metadata.
3. Installs the exact Go version declared in `go.mod`, verifying the archive against
   the official Go download SHA-256. Runs Linux vet, all package tests with the
   race detector, builds the CLI, then runs real SSH acceptance scenarios.
4. Collects logs/results and deletes only the instance created by this invocation.
   Existing instances are not stopped or deleted; no global purge is used.

## Debugging and alternate images

```sh
go test -tags multipass ./acceptance -v -count=1 -timeout 45m -args -keep
go test -tags multipass ./acceptance -v -count=1 -timeout 45m -args -image 24.04 -artifacts ./suite-results
```

`-artifacts` must name a new directory. By default the suite prints a newly created
OS temporary directory. `suite.log` records host and Multipass commands and output;
`guest-checks.log` records Linux checks; `acceptance-results.json` records guest
scenario results. Guest artifacts may be absent if launch/bootstrap fails.
Use a directory outside the checkout for local results.

Failures normally remove the VM too. `-keep` retains it, including its disposable
fixture credentials, and prints the exact cleanup command. To inspect it, use
`multipass shell <printed-instance-name>`. Remove it with
`multipass delete --purge <printed-instance-name>` when finished.

Ctrl+C requests cancellation and cleanup. Force-killing the test process, shutting
down the host, or the outer Go timeout can prevent deferred cleanup. The VM name
is printed before launch; inspect and remove that exact instance in such cases.
The internal 40-minute deadline leaves time before the documented outer timeout.

## Coverage and limits

For the argument configuration and input edge cases without a VM:

```sh
go test ./profile ./cmd -count=1
go test ./profile -run '^$' -fuzz '^FuzzArgumentForwarding$' -fuzztime 30s
go test ./profile -run '^$' -fuzz '^FuzzParseWithIncludes$' -fuzztime 30s
```

The argument tests cover invalid declaration/rule combinations, signed integer
limits, UTF-8 and byte limits, intersecting rules, include defaults/conflicts,
parameterized snippet depth and expansion limits, independent concurrent parser
bindings, default/explicit-value equivalence, prompt editing and I/O failures,
CR/LF/CRLF handoff (including subprocess-style `io.Copy`), and validation failures
before any SSH call or journal. Concurrent parser binding tests do not imply
support for concurrent provisioning runs against one target.

Package tests cover parser validation, ordering, include/snippet expansion,
template confinement, environment paths, terminal rendering, cancellation and
error paths. The guest scenarios exercise actual CLI processes and OpenSSH against
the disposable VM, including managed accounts, repository authentication, units,
timezone and result reporting. The application example is copied into scratch
and its external repository/key/host-trust placeholders are replaced with fixture
values; the checked-in example stays unchanged.

The 25 guest scenario groups cover:

- MariaDB provisioning: the shipped database/user/grant example through real SSH
  to the local MariaDB server, including existing data and future database rights.

- Proxmox LXC provider: the shipped nested example against a simulated, pinned
  HTTPS API, read-only preview, create/start, idempotent rerun, delayed DHCP
  discovery, static network updates, token redaction and actual authenticated
  SSH into the disposable VM. This does not verify a live Proxmox host or an
  Ubuntu 26.04 LXC template. Provider Go tests cover identity conflicts,
  destructive approval, task failures/cancellation, TLS boundaries and pending
  restart changes and successful warning-only task results.

- Target host trust: default-no approval for unknown and changed keys in a real
  terminal, approval continuing into the TUI, refusal before task execution,
  fingerprint display and preservation of existing `known_hosts` entries.

- Init: generated root profile and dependencies, private variables file, repeat-run
  conflict preservation, local scripts over real SSH and renamed asset directories.

- Variables files: non-root per-step environments, argv inspection, exact multiline bytes, output/journal masking, preflight rejection, locks and private units. Watchdog scenarios kill both SSH and the controller, check sensitive process cleanup, and verify private FIFO modes and removal.

- Nested profile names: real SSH execution, root-based includes, shared includes merged once, explicit path/base behavior, cross-folder cycles and escaping symlinks.

- Waiting and runtime SSH: recovery after sshd restarts, runtime target selection,
  automatic configuration after connection, locks on the selected target, bypass
  rejection, timeout diagnostics, dry runs, noninteractive probes with `--tty`,
  journal summaries and rejection of removed wait functions.

- All shipped example profiles: validation, preview and execution (external
  placeholders are replaced in the application example). Adding another example
  requires adding an execution scenario; validation alone does not satisfy the suite.
- Minimal example over SSH, plus isolated working-directory setups, environment override and explicit
  directory precedence.
- Application setup: automatic users/groups, explicit GID, public login key,
  service-account defaults, timezone, rendered unit contents/ownership/mode.
- Deferred creation and explicit creation of users/groups.
- Repeat setup and a subsequent `git pull` as the application user.
- Branch, tag and full commit repository references.
- Exact private-key bytes, target ownership/mode, unchanged source, missing and
  encrypted-key preflight, dry-run isolation, declined/interactive/automatic key
  replacement, and automatic acceptance of unknown or changed repository host keys.
- Nested flags, configured/CLI bypass, dynamic help, unknown options, sanitized
  output, private logs and absence of private key material in logs.
- Arguments example over SSH, explicit forwarding, invalid and missing inputs,
  literal shell quoting, plus real terminal questions, validation retries,
  defaults, cancellation and transition into the TUI.
- Argument edge configurations: invalid disabled/bypassed calls stop earlier tasks,
  shared include defaults merge once, conflicting values leave the target untouched,
  zero/false and signed integer limits survive SSH, and argument-driven accounts,
  groups, repositories and unit templates apply correctly and can be repeated.
- Task locks: `exists` and `eval` directives alone and combined, state recorded
  after the task, changed results rerunning, `--force`, dry-run, explicit bypass
  precedence, root-owned private state written through sudo by the non-root
  login, exists-only locks keeping no state, and a failed task recording nothing.
- Chained profiles/nested snippets, fail-fast exit codes and pending work.
- Edge cases over real SSH: a diamond include merging a shared profile once (and a
  locked task in it running once across runs), a duplicate include rejected, `force`
  rejected as a profile flag name without a crash, an `https://` repository with a
  `key` rejected, lock paths containing quotes and `$()` staying inert, lock state for
  a task named with quotes and unicode, a CRLF profile with a heredoc leaving no
  carriage returns on the target, 3 MB of command output, an unreachable host exiting
  255, and a stale SSH config lock being diagnosed and left alone.
- Invalid phase/include-cycle rejection before any remote action.
- Real PTY terminal UI, remote `--tty` allocation and cancellation after a remote
  readiness marker confirms execution has started.

The Linux CLI performs guest SSH acceptance. Host-native checks validate/build the
Windows or Linux controller, but this suite does not yet prove native Windows
OpenSSH transport, Windows ACL enforcement, interactive password authentication,
every Linux distribution, or network-failure recovery. The terminal cases are
automated PTY checks rather than visual or accessibility certification. Passing
this suite is broad regression evidence, not proof of every possible profile.

Multipass lifecycle references:
[launch](https://canonical.com/multipass/docs/latest/reference/command-line-interface/launch/)
and [remove a named instance](https://canonical.com/multipass/docs/latest/how-to-guides/manage-instances/remove-an-instance/).

## Verification record

2026-11-26: passed from Windows with Multipass 1.17.0, an Ubuntu 24.04 amd64
guest, and Go 1.26.0 inside the guest. Website/native checks, Linux vet/race tests
and all 13 guest scenario groups passed. Artifact collection and automatic VM
removal were verified. A run launched from a Linux host remains to be performed.

2026-11-27: re-verified after the canonical module-path update and SSH key-policy
changes. All 13 groups and Linux race checks passed, including actual PTY yes/no
approval, automatic key replacement and unknown/mismatched repository host keys.

2026-11-27: added the task-lock scenario group. All 14 groups and Linux race checks
passed from Windows on Ubuntu 24.04, with the repository SSH alias work
included in the archive. The VM was removed.

2026-11-27: full suite re-run on the committed `prerelease` tree before the first
beta tag. All 14 groups and Linux race checks passed on Ubuntu 24.04 (about 3.5
minutes) and the VM was removed.

2026-11-27: edge-case hardening. Added the edge-case scenario group (15 groups) and
the expanded package, property, fuzz-seed and end-to-end tests. All 15 groups and the
Linux race run of every package passed from Windows on Ubuntu 24.04 (about 7 minutes,
mostly the race-instrumented `provision` tests) and the VM was removed.

2026-11-27: argument configuration edge pass. All 17 groups, native checks and
Linux vet/race tests passed on Ubuntu 24.04 with Go 1.26.0. The new group covers
disabled/bypassed call contracts, shared include defaults/conflicts, signed numeric
limits, zero/false, and repeatable argument-driven accounts, repositories and units.
The first pass rejected a numeric unit variable as intended; the valid fixture now
interpolates the port into a complete command string, and the numeric-only case
has explicit rejection tests. Both disposable VMs were removed. Local forwarding
and include fuzz campaigns passed more than 3.7 million inputs combined.

2026-11-27: waiting steps passed the full 18-group Multipass suite on Ubuntu
24.04 with Go 1.26.0, including all Linux race tests. The restart fixture uses
an explicit systemd timer accuracy so sshd resumes within the test timeout.
Native vet/tests and website validation passed with Go 1.27.2; parser fuzzing
exercised more than 600,000 inputs. The release build uses Go 1.27.2 and updated
crypto/text dependencies; govulncheck reports no reachable vulnerabilities with
that toolchain. The disposable VM was removed. Native Windows SSH and Linux
arm64 execution remain unverified.

Beta.4 verification (2026-11-28): the full suite passed all 19 groups on Ubuntu
24.04 with Go 1.26.0, including Linux race tests and nested-profile SSH scenarios.
Windows native checks and website validation passed; the VM was removed. Name
validation and include parsing also passed over 2.2 million fuzz inputs. Native
Windows SSH transport and Linux arm64 runtime remain unverified.

Variables verification (2026-11-29): the full 20-group suite passed on Ubuntu
24.04 with Go 1.26.0, including Linux vet/race checks, launched from a Windows
host. The variables group verified exact environments and argv isolation, output
and journal redaction, normal completion, killed SSH and killed controller
cleanup, FIFO type/modes/removal, preflight rejection, locks and private units.
Real dash/bash tests also cover binary payloads, truncated/corrupt frames,
closed output channels, TERM-ignoring descendants, command SIGPIPE semantics,
umask and exit status. More than 6.7 million combined fuzz inputs passed across
file parsing, headers, framing, token scanning and redaction. This does not
extend the evidence to native Windows OpenSSH transport or concurrent runs.

Working-directory setups (2026-11-29): native vet/tests and the full Multipass
suite passed on Ubuntu 24.04 with Go 1.26.0, including all Linux race tests and
20/20 real-SSH groups. Discovery now runs identical profile references in two
independent working directories, each with root-based includes and local snippets,
checks missing-profile isolation and no implicit setup creation, and retains
environment/flag precedence coverage. CLI tests also verify each setup uses its
own unit templates and dynamic flags. The disposable VM was removed. Website
checks/build passed. Native Windows SSH transport remains unverified.

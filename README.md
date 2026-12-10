<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/design/assets/identity/plonkr-lockup-4x.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/design/assets/identity/plonkr-lockup-4x-on-light.svg" />
    <img src="docs/design/assets/identity/plonkr-lockup-4x-on-light.svg" alt="Plonkr" width="420" height="128" />
  </picture>
</p>

<p align="center">
  <strong>Make every new machine yours.</strong><br />
  Configure existing machines over SSH, with a little less ceremony.
</p>

<p align="center">
  <a href="https://github.com/vanvanni/plonkr/actions/workflows/checks.yml?query=branch%3Aprerelease"><img src="https://github.com/vanvanni/plonkr/actions/workflows/checks.yml/badge.svg?branch=prerelease" alt="Checks on prerelease" /></a>
  <a href="https://github.com/vanvanni/plonkr/releases"><img src="https://img.shields.io/badge/status-beta-B5A0FF?style=flat&amp;labelColor=17181F" alt="Status: beta" /></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-8A74E0?style=flat&amp;labelColor=17181F&amp;logo=go&amp;logoColor=white" alt="Go 1.26 or newer" /></a>
  <a href="BRANCHES.md"><img src="https://img.shields.io/badge/versioning-CalVer-B5A0FF?style=flat&amp;labelColor=17181F" alt="Versioning: CalVer" /></a>
</p>

<p align="center">
  <a href="https://plonkr.dev">Website</a> ·
  <a href="CLI.md">CLI guide</a> ·
  <a href="examples/">Examples</a> ·
  <a href="https://github.com/vanvanni/plonkr/issues">Report an issue</a>
</p>

# Plonkr

Plonkr automates the setup work that comes after creating a machine. Describe users, groups, repositories and ordered tasks in a profile, then run it against a host you can already reach over SSH. The command is **plonk**.

**Beta — no stable release yet.** The current candidate is **2026.12.0-beta.14**. Install it with the scripts below or build from source. Interfaces and behavior may change before stable.

## What you can do

- Create users and groups automatically, or defer creation to an explicit task.
- Since beta.13: provision MariaDB databases, password-authenticated users and database grants, including future databases. See the [MariaDB example](examples/mariadb/README.md).
- Since beta.14: declare MariaDB users once and provision them with simple script calls, plus an optional socket connection check. See the [simple syntax](examples/mariadb/README.md#simple-task-syntax-beta14).
- Unreleased source features: compute reusable profile-local values in `vars { ... }` and use them in plugin labels, calls and SSH sources. See the complete [MariaDB container recipe](examples/database-server/README.md).
- Combine managed setup operations with ordered shell scripts and reusable snippets.
- Collect and validate profile arguments before connecting, then forward them explicitly to snippets.
- Group local `.plonkr` values and reference scalars as `plonk.proxmox.secret`, including same-file aliases and forward references (beta.4+).
- Since beta.12: use `.plonkr` scalar references throughout profile values, including accounts, repositories, task controls, includes and commands; see [value binding and limits](CLI.md#variables-file).
- Clone repositories as the intended user using an existing local deploy-key file, copied byte-for-byte.
- Render and install systemd units and configure the target timezone.
- Preview a plan before connecting, enable profile-defined flags, or bypass selected tasks.
- Add a `lock` to a task so it is bypassed when a path already exists or a command's result is unchanged since the last completed run (`--force` overrides).
- Follow completed, failed, skipped and bypassed work in terminal output and saved logs.
- Pause on the controller and select an SSH target at runtime with bounded, cancellable connection retries.

Beta.6 includes the internal [plugin framework](CLI.md#plugins-framework).
The current source adds the first provider, [Proxmox LXC](CLI.md#proxmox-lxc),
with `action = "lxc_create"` and static/DHCP SSH discovery, introduced in 2026.12.0-beta.2;
creation, static/DHCP discovery and SSH have been exercised on Proxmox VE 9.2.21
with Ubuntu 26.04 from a Windows controller. See the
[example and setup instructions](examples/proxmox/README.md). 2026.12.0-beta.5 adds an interface name, VLAN tag, initial root password and independent boot startup to the LXC provider. Beta.6
also implements the [`.plonkr` variables file](docs/guide/variables.html).
Controller-only profiles can use `plonk run PROFILE` without an SSH host.
Beta.6 includes the `ssh_connect` interface for runtime
targets; see [connection syntax and migration](CLI.md#waiting-steps).

Plonkr runs through your OpenSSH client and requires no agent on the target. Managed operations target Linux; systemd operations require systemd. Linux and Windows controller builds ship as release archives and can also be built from source. The full SSH acceptance suite runs with a Linux controller in a disposable Ubuntu 24.04 VM. A focused Windows/OpenSSH 9.5p2 live check has also exercised the Proxmox provider against Ubuntu 26.04; the full native Windows SSH acceptance suite remains pending.

## Install

Linux (amd64, arm64):

```sh
curl -fsSL https://plonkr.dev/install.sh | sh
```

Windows (amd64), in PowerShell:

```powershell
irm https://plonkr.dev/install.ps1 | iex
```

The scripts install the newest GitHub release, prereleases included, after checking its SHA-256 checksum, and change nothing else. Linux installs to `/usr/local/bin` as root and `~/.local/bin` otherwise; Windows installs for the current user and adds the folder to your user `PATH`. Pass `--version`, `--dir` or `--uninstall` to `install.sh` (after `sh -s --`), or set `PLONK_VERSION`, `PLONK_INSTALL_DIR` or `PLONK_UNINSTALL` before running `install.ps1`. Their sources are [docs/install.sh](docs/install.sh) and [docs/install.ps1](docs/install.ps1). They were tested against a local copy of the release layout, not yet against a published release.

## Build from source

Requires **Go 1.26+** and **OpenSSH**. Target account and system changes require root or the appropriate noninteractive sudo permissions.

```sh
git clone --branch prerelease https://github.com/vanvanni/plonkr.git
cd plonkr
go build -o plonk .
```

On Windows, use `go build -o plonk.exe .`. Run `./plonk` on Linux or `.\plonk.exe` in PowerShell; the commands below use `go run .` so they work from the repository root on either platform.

## Try a profile

Create your own editable setup with root-level profiles:

```sh
plonk init my-setup
cd my-setup
plonk validate main
plonk run my-host main --dry-run
```

`plonk init` without a directory uses CWD. It creates `main.hcl`, `shared/`,
`snippets/`, `scripts/`, `files/units/`, a local Git-ignored `.plonkr`, a variable
example and a README. Existing files are never replaced; conflicts fail before
starter files are written. The starter only inspects the target. Keep or remove
examples as needed. The selected profile's `plonkr` block can override
`snippets_dir`, `scripts_dir` and `files_dir` with paths inside the setup root.
Use `script("inspect.sh")` to send a local POSIX shell script as one remote step.
See [setup details](CLI.md#initialise-a-setup).

Validate the included minimal example, then preview it without connecting:

```sh
go run . validate ./examples/minimal.hcl
go run . run my-host ./examples/minimal.hcl --dry-run
```

The example sets the timezone to UTC and runs two inspection commands:

```hcl
name = "Minimal machine check"

configuration {
  timezone = "UTC"
}

tasks {
  task "Inspect host" {
    order = 10
    script = ["uname -a", "id"]
  }
}
```

When ready to apply it, replace `my-host` with your SSH alias or `user@host`:

```sh
go run . run my-host ./examples/minimal.hcl
```

For accounts, repository access and unit templates, see [the application example](examples/app-machine.hcl). Replace its sample repository, key and host values before running it. The [CLI guide](CLI.md) explains prerequisites and execution behavior.

For typed inputs and validation, see [the arguments example](examples/arguments.hcl)
and [argument syntax](CLI.md#arguments). Supply values with repeatable
`--arg name=value` options, or answer the profile's questions in a terminal before
execution starts.

## Profiles and repository keys

Profiles and snippets accept both `.hcl` and `.pnk`, using identical HCL
syntax in beta.3 and newer. Named profiles and extensionless
includes prefer `.hcl`, falling back to `.pnk` only when it is missing.
Explicit paths select either extension directly; `plonk init` still generates
`.hcl` files. Try `go run . validate ./examples/minimal.pnk`.
The development [VS Code extension](extension/README.md) provides highlighting,
completion, snippets, hover help, outlines and bundled HCL formatting, with a locally installable VSIX.
Extension 0.1.3 adds `.plonkr` highlighting and variable-name completion across
files, including grouped names and unsaved edits; credential values stay hidden.
Extension 0.1.5 adds a `read_file(path)` function hint. CLI beta.7 can read local
controller text in plugin settings and definitions, for example
`public_keys = [read_file("${plonk.ssh_dir}/id_rsa.pub")]`, with `ssh_dir` defined
in your private `.plonkr`. See [file-read rules](CLI.md#plugins-framework).
Extension 0.1.4 adds completion and hover help for Proxmox LXC networking,
initial root passwords and startup settings.

Named profiles load from your current working directory on Linux and Windows. Keep separate setups in separate directories and run `plonk` from the one you want. Set `PLONK_PROFILES_DIR` or pass `--profiles-dir` to use another directory. Includes, snippets and templates load with the selected profile. Every profile key is listed in the [profile reference](https://plonkr.dev/guide/reference.html).

Repository keys reference an absolute file path on your controller. Plonkr preserves that file's bytes and installs a private copy directly as `~/.ssh/plonkr-REPOSITORY.key` for the target user. A different existing key triggers a warning and an approval prompt. `--auto-approve` allows unattended replacement; identical keys do not prompt. The beta requires unencrypted keys.

Repository Git connections automatically accept unknown or changed SSH host keys, without verifying server identity against `known_hosts`. The controller-to-target connection follows your existing OpenSSH policy. Terminal runs offer explicit, default-no approval for unknown or changed target keys, displaying the fingerprint and pinning the approved key for that run without replacing existing trust files.

Each keyed repository gets its own SSH alias, such as `your-repo.github.com`, in
the target user's `~/.ssh/config`. The alias selects its deploy key; Git uses it
for cloning and subsequent pulls. Existing unrelated SSH configuration is preserved.

## Execution behavior

Work runs sequentially and stops at the first failure. There is no automatic rollback. Shell state does not carry between separate script items. Matching existing checkouts are verified; they are not automatically updated. Logs contain commands and output, so avoid printing secrets from profiles.

## Use Plonkr with an AI assistant

The [AI documentation pack](docs/ai/index.md) provides a complete context file,
a companion skill and worked shell/Ansible migrations. Give the context to an
assistant to request examples or convert existing automation. The pack documents
version compatibility and validation limits; it does not train a model or execute
generated setups. Build the downloadable files with `npm run build`, or use the
AI documentation link in the deployed guide once these changes are published.
Maintainers can check the recipe profiles offline with `npm run check:ai`.

## Development and testing

Run from the repository root:

```sh
go vet ./...
go test -count=1 ./...
```

For the optional full suite, install Multipass and Node.js 24+, then run:

```sh
go test -tags multipass ./acceptance -v -count=1 -timeout 45m
```

The suite runs native checks, website validation, Linux race tests and real SSH scenarios in a disposable Ubuntu VM. It uses generated fixture credentials, saves results and removes its own VM. It is excluded from ordinary Go tests. See [coverage and debugging](acceptance/README.md).

The website and public docs live in `docs/`. Use `npm run check` to validate them and `npm run build` to generate `dist/`. [Pages setup](PAGES.md) covers the custom domain.

## Releases

Plonkr uses CalVer: `YYYY.MM.PATCH`, with candidate versions such as `2026.12.0-beta.2`. Development happens on `develop`, candidates on `prerelease`, and stable releases on `main`. See [branches and release rules](BRANCHES.md).

## License

Plonkr is free software, licensed under the [GNU General Public License v3.0](LICENSE) (`GPL-3.0-only`).
You may use, study, change and share it; if you distribute a modified version, it must be under the same license with its source available.

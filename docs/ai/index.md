# Plonkr for AI assistants

Use this documentation to write examples, explain a setup, or translate shell
scripts and Ansible playbooks into Plonkr. Product: **Plonkr**. Executable: **plonk**.
This is context for an assistant, not a trained model or an automatic converter.

## Give an assistant the context

Download [the complete context](plonkr/references/plonkr-full.txt) and attach it
to your conversation, or ask a browsing assistant to read that file. It combines
the CLI manual, public profile reference, execution and variables guides, migration
guidance and complete recipe files from the same source checkout. Its header
identifies the documented version. Compare it with `plonk version`; for older
versions, use the documentation from the matching Git tag. The website tracks its
deployed branch and is not an immutable version archive.

For assistants supporting folder-based skills, create a `plonkr` folder in the
client's documented skills directory. Save [SKILL.md](plonkr/SKILL.md) there and
save [plonkr-full.txt](plonkr/references/plonkr-full.txt) in its `references/`
subfolder. Keep both files together. Ask the assistant to use the Plonkr skill.
Discovery and installation locations depend on the client; this does not install
or configure one automatically. You can also use the context without skills.

## Prompts to try

> Read the attached Plonkr context. Make a minimal setup that creates an application
> service account, clones my repository and installs a systemd unit. Ask for the
> missing repository and target details. Show every file and how to validate it.

> Convert this POSIX shell script into a Plonkr setup. Preserve command ordering,
> privileges and shell state. Reuse the script where appropriate. Explain rerun
> behavior and any assumptions. Validate offline if the CLI is available.

> Convert this Ansible playbook to Plonkr for the version in the context. Give a
> mapping of each task, identify unsupported semantics, and include all scripts,
> snippets and templates. Do not execute it against a host.

> Review my Plonkr setup for invented syntax, unsafe input interpolation, missing
> snippet arguments and differences between the first and subsequent runs.

## What a useful answer contains

- The documented/installed version, target OS and assumptions.
- A file tree and complete contents, with placeholders explicitly identified.
- A mapping from the original operations to generated tasks, including gaps.
- Exact validation and preview commands, with all required nonsecret inputs.
- Evidence separated into static validation, preview and actual target testing.

Successful validation does not prove command correctness, privilege availability,
service readiness or equivalence to an Ansible module. Missing arguments can
produce only a contract check, and missing variables may be reported as unresolved
without failing validation. Do not describe that as a fully resolved setup.

## Recipes and migration

See [migration guidance](migration.md). The full context includes the shipped
minimal profile, application account/repository/unit recipe, typed arguments and
snippets, Proxmox LXC and MariaDB examples, and shell/Ansible migration fixtures. Copy a whole
setup with its dependencies rather than a profile alone.

The new migration fixtures are checked offline and previewed without SSH; they
have not been applied to a live target or compared by running Ansible. They are
worked translations with stated limits, not a general equivalence guarantee.

## Maintenance

Maintainers: run `npm run check:ai` with Node.js 24+ and the repository's Go
toolchain available. It builds a temporary CLI and checks the recipe profiles with
credential discovery disabled, supplying a temporary synthetic token for offline
Proxmox validation and a synthetic password for MariaDB validation/preview. MariaDB actions require CLI beta.13+ and target root socket authentication; grants are additive and support future databases. The included `simple.pnk` syntax requires beta.14+; do not generate its calls for beta.13 binaries. The check does not preview the Proxmox API. `npm run check` checks website packaging;
`npm run build` writes the published context and skill under `dist/`.
The context is generated from an explicit public-file list in
`scripts/ai-docs.mjs`; it never crawls a user's setup or workspace. Update that
list and the validation cases when adding a recipe. Change the reviewed pack
version when updating the CLI version, and review behavior changes before doing so.
Do not edit generated context in `dist/`.

Computed vars values, argument-based plugin definition labels and the complete
database-server recipe require CLI beta.15 or newer. Use vars.name or
"${vars.name}" references; beta.14 does not accept a vars block. The combined
recipe is validated offline with synthetic controller values and a public key.

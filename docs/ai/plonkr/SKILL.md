---
name: plonkr
description: Write, explain, review and migrate Plonkr setups using the plonk CLI, including conversions from POSIX shell scripts and Ansible playbooks. Use for .pnk or Plonkr HCL profiles, snippets and local variables; not for unrelated HCL tools.
---

# Plonkr

Read [the bundled context](references/plonkr-full.txt) before generating syntax.
Its source headings let you find the full profile reference, variables guide,
execution rules and complete examples without guessing. For migration, read its
migration guide and the relevant before/after recipe files.

Compare the context version with `plonk version` when available. Resolve version
differences using matching release documentation and local help; label any
unverified compatibility. Do not assume Plonkr implements Terraform expressions,
Ansible modules, handlers, inventory or a package/service resource DSL.

For a new example, choose the nearest shipped recipe, identify target OS, login
and required tools, then produce complete files. Use typed arguments for public
inputs, explicit snippet forwarding, and `shellquote()` for a complete POSIX shell
argument. Credentials belong in ignored local `.plonkr` files, not argument
defaults or command lines. Show placeholder variable names without asking users
to paste credential values into chat.

For conversion, map each source operation to managed setup, an inline command,
snippet, local script or an explicit unsupported item. Preserve ordering, shell
state, privilege context, file dependencies and rerun behavior. `script()` sends
one POSIX script's contents; it neither uploads adjacent files nor honors a
shebang as interpreter selection. Do not split stateful scripts into independent
commands. Translate Ansible's module semantics explicitly; locks are not handlers
or desired-state reconciliation.

Validate generated files with `plonk validate PROFILE` and explicit nonsecret
`--arg` values. Check the output for unresolved arguments/variables, even on exit
zero. If the CLI is unavailable, state that validation was not run. Preview using
`plonk run HOST PROFILE --dry-run` when appropriate to the user's scope; plugin
previews can contact provider APIs. Validation is offline. Neither proves live
target behavior. Do not execute generated infrastructure changes merely because
the user asked for an example or migration.

Deliver all files, exact commands, operation mappings, assumptions and unresolved
gaps. Report what was actually checked. Never invent passing tests or silently
substitute unsupported behavior. `--force` bypasses task locks; `--auto-approve`
permits destructive provider changes and key replacement. Neither is a normal
validation flag or approval of an SSH host's identity.

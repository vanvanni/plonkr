# Plonkr for Visual Studio Code

Development preview, version 0.1.12. Open-source under GPL-3.0-only, matching
Plonkr. It is not published to the Marketplace. Source builds use the shared
CLI dialect parser in `../syntax/config.go`.

Version 0.1.12 adds completion and hover help for `config_edit()` in CLI beta.17.

Version 0.1.8 adds MariaDB block/function highlighting, completion and hover help
for database, user and grant definitions (CLI 2026.12.0-beta.13+).
Version 0.1.9 adds hints for the simple MariaDB user catalog, script functions
and standalone `mariadb_connect` task (CLI 2026.12.0-beta.14+).

Version 0.1.10 adds formatter support for plugin definition label templates such as
`proxmox "${args.name}-${args.env}-mariadb"`. These require CLI 2026.12.0-beta.15+; installing editor support does not update the CLI.
Version 0.1.10 also highlights and suggests `vars { ... }` and `vars.`
for profile-local computed values, including `proxmox "${vars.name}"` labels.

Version 0.1.7 adds completion and hover help for `ssh_connect.identity_file` (CLI 2026.12.0-beta.11+).

Version 0.1.6 adds completion and hover help for the Proxmox `insecure` setting
(CLI 2026.12.0-beta.10+), defaulting to false.

Version 0.1.5 adds completion and hover help for `read_file(path)` in plugin
settings and definitions (CLI 2026.12.0-beta.7 or later). Editor hints do not read
the referenced file. Version 0.1.4 added help inside Proxmox LXC definitions for
`start`, `start_on_boot`, `root_password`, and the fields inside `network`.
The password completion uses a private `.plonkr` reference and does not reveal
credentials. The new CLI options require Plonkr 2026.12.0-beta.5 or later.

## Install locally

To build from source, install Node.js 24+ and Go 1.26+ (the build script selects
Go 1.27.5 and may download that toolchain), then run from this folder:

```sh
npm ci
npm test
npm run package
code --install-extension plonkr-0.1.12.vsix
```

Or choose **Extensions: Install from VSIX…** in VS Code and select that file.
Reload the window after reinstalling. No Marketplace account or CLI installation
is needed. To develop, open this folder in VS Code and press F5; the included
launch configuration opens an Extension Development Host.

The VSIX includes its formatter. Installing it requires no Go, Terraform or
Plonkr executable. Source builds compile WebAssembly from `formatter/` and
copy its matching Go runtime and third-party licence notices into `wasm/`;
this generated folder is included in the VSIX.

## Files and features

- `.pnk`, `.plonkr`, `*.plonkr` and `.plonkr.example` files automatically use the **Plonkr** language.
- For a Plonkr `.hcl` file, select **Plonkr** from the status-bar language picker.
  For a dedicated setup workspace, use this workspace setting:

  ```json
  {
    "files.associations": {
      "*.hcl": "plonkr"
    }
  }
  ```

- HCL highlighting covers blocks, attributes, strings, escapes, interpolation,
  comments, numbers and heredocs.
- Ctrl+Space offers block and attribute completions based on the enclosing block,
  plus function templates and typed input values. Type `pnk-` for profile, task,
  snippet, argument and SSH connection templates.
- Hover help describes built-in functions; the Outline lists blocks.
- Format Document uses the bundled HCL formatter for the Plonkr language.
- Comment toggling, bracket matching, automatic closing and indentation are included.
- A bundled Pegs file icon has light and dark variants. VS Code uses it for the
  Plonkr language when the active file-icon theme allows language default icons
  and does not provide a more specific icon. This includes `.pnk` files and
  `.hcl` files associated with Plonkr, subject to the theme's filename/extension
  overrides.

You can keep Fluent Icons enabled. Product icon themes (toolbar/sidebar icons)
are separate from file-icon themes. A file-icon theme can override or suppress
the bundled icon; this extension does not switch or modify your theme.
See [VS Code's language icon rules](https://code.visualstudio.com/api/extension-guides/file-icon-theme#language-default-icons).

The SVGs in `icons/` are unchanged copies of the approved Pegs exports. In the
Plonkr repository, refresh them from the repository root with:

```powershell
Copy-Item docs/design/assets/identity/plonkr-mark.svg extension/icons/plonkr-dark.svg
Copy-Item docs/design/assets/identity/plonkr-mark-on-light.svg extension/icons/plonkr-light.svg
```

The installed extension loads its bundled formatter and inspects variable declaration
names for completion. In trusted local filesystem workspaces it reads the nearest
`.plonkr` from the profile directory up to the workspace root, plus optional
workspace-relative files in `plonkr.variablesFiles`. It reads at most 1 MiB per
file, skips Syncthing metadata and symlinks outside the workspace, never follows
`file()`, and never displays variable values. Unsaved open documents take
precedence over disk. In untrusted workspaces only already-open documents supply
names; outside a workspace, variables files complete their own declarations.
It launches no external commands and contacts no services.

Type `plonk.` or `plonk.proxmox.` in a profile for variable-name completion.
References inside `.plonkr` use that file's own declarations. Groups and direct
references require Plonkr 2026.12.0-beta.4 or newer. These editor discovery hints
cannot infer CLI `--profiles-dir`, `--plonk-file` or environment overrides;
configure the editor's `plonkr.variablesFiles` separately when needed.

## Formatting

Use **Format Document** (Shift+Alt+F on Windows/Linux, Shift+Option+F on macOS).
For Plonkr `.hcl` files, first select the Plonkr language mode. The extension
provides the default formatter for that language; an explicit user/workspace
setting can override it.

For automatic formatting when saving, add this to VS Code settings:

```json
{
  "[plonkr]": {
    "editor.defaultFormatter": "vanvanni.plonkr",
    "editor.formatOnSave": true
  }
}
```

Formatting uses HashiCorp HCL v2.24.0's `hclwrite.Format`, compiled to
WebAssembly and run locally in memory. It applies canonical HCL indentation
(two spaces) and assignment alignment, regardless of tab settings. Comments,
quoted values, heredoc content and Plonkr's optional outer braces are retained;
CRLF documents retain CRLF. It applies no Terraform-specific expression or
type rewrites. Invalid HCL produces a warning with no edits. Documents above
1 MiB are refused, matching Plonkr's profile limit. Formatting is syntax-only;
use `plonk validate` for profile semantics. Format Selection is not provided.

## Language contract and limits

`.pnk` contains the same HCL v2 syntax as `.hcl`, including Plonkr's optional
anonymous outer braces. It is a filename extension, not a second language.
Profiles and snippet libraries can use either extension in the updated Plonkr
source. Named profiles and extensionless includes try `.hcl` first, then
`.pnk` only if the HCL file is missing. Includes remain extensionless.
Explicit paths select the specified file. Use Plonkr 2026.12.0-beta.3 or newer
for PNK named-profile and snippet discovery.

`language.cjs` holds the editor vocabulary, `syntaxes/` the TextMate grammar,
and `snippets/` the templates. The Go parser is authoritative. Completion uses
a tolerant lexical block scan, not a full HCL type checker: it does not resolve
includes, resource names, argument names or plugins dynamically. Variable-name
completion reads declarations lexically, without evaluating expressions. Suggestions
are hints and may need editing for the current phase or value type.
There is no language server, semantic validation or automatic CLI
execution in this preview. Use `plonk validate PROFILE` for validation.
HCL template interpolation is highlighted; completion inside strings/heredocs
is deliberately suppressed.

## Test checklist

`npm test` exercises completion contexts, incomplete documents, outline ranges
actual TextMate tokenization and the bundled formatter. After installing, open a `.pnk` file and a
Plonkr `.hcl` file, select Plonkr for the latter, and check highlighting,
Ctrl+Space inside a task/lock, a `pnk-profile` template, hover, Outline and Format Document.
An interactive VS Code check is separate from the automated tests.

An installed VS Code can also run the provider smoke test in an isolated host:

```sh
code --wait --user-data-dir <temporary-user-directory> --extensions-dir <temporary-extensions-directory> --disable-extensions --extensionDevelopmentPath=<absolute-extension-folder> --extensionTestsPath=<absolute-extension-folder>/test/host.cjs
```

Use fresh temporary directories to keep your normal VS Code profile untouched.
The host test checks activation, completion, hover, document symbols, formatting
and variables-file association. Set `PLONKR_EXTENSION_TEST_WORKSPACE` to a fresh
temporary folder and launch that folder to also check cross-file variable
completion, replacement ranges and unsaved edits; a successful run writes
`host-success.txt` there.

Packaging follows the [VS Code extension packaging guide](https://code.visualstudio.com/api/working-with-extensions/publishing-extension).
Providers use the [VS Code language APIs](https://code.visualstudio.com/api/language-extensions/programmatic-language-features).

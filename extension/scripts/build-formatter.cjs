'use strict';
const {execFileSync} = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
function copySource(source, target) {
  // Go's module cache is read-only; generated copies must remain rebuildable.
  if (fs.existsSync(target)) fs.chmodSync(target, 0o644);
  fs.writeFileSync(target, fs.readFileSync(source));
}
const env = {...process.env, GOTOOLCHAIN: 'go1.27.4', GOOS: 'js', GOARCH: 'wasm', CGO_ENABLED: '0'};
const options = {cwd: path.join(root, 'formatter'), env, windowsHide: true};
const goroot = execFileSync('go', ['env', 'GOROOT'], options).toString().trim();
fs.mkdirSync(path.join(root, 'wasm'), {recursive: true});
execFileSync('go', ['build', '-trimpath', '-ldflags=-s -w', '-o', '../wasm/formatter.wasm', '.'], {...options, stdio: 'inherit'});
copySource(path.join(goroot, 'lib/wasm/wasm_exec.js'), path.join(root, 'wasm/wasm_exec.js'));
copySource(path.join(goroot, 'LICENSE'), path.join(root, 'wasm/GO-LICENSE'));
const modules = execFileSync('go', ['list', '-m', '-f', '{{.Path}}|{{.Version}}|{{.Dir}}', 'all'], options).toString().trim().split(/\r?\n/);
const notices = ['Bundled formatter: HashiCorp HCL v2.24.0, built with Go 1.27.4.', 'Corresponding wrapper source and build instructions: formatter/ and README.md in the extension source.', 'Go source: https://go.dev/dl/#go1.27.4', 'Module source versions:'];
for (const line of modules) {
  const [name, version, directory] = line.split('|');
  if (!version) continue;
  notices.push(name + ' ' + version + ' — https://pkg.go.dev/' + name + '@' + version);
  if (!directory) continue;
  const target = path.join(root, 'wasm/licenses', name.replaceAll('/', '_'));
  fs.mkdirSync(target, {recursive: true});
  for (const filename of ['LICENSE', 'LICENSE.txt', 'LICENSE.md', 'NOTICE', 'NOTICE.txt', 'COPYING', 'AUTHORS', 'PATENTS']) {
    const source = path.join(directory, filename);
    if (fs.existsSync(source)) copySource(source, path.join(target, filename));
  }
}
fs.writeFileSync(path.join(root, 'wasm/THIRD-PARTY.txt'), notices.join('\n') + '\n');

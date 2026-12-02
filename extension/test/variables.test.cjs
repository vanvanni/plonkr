'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const os = require('node:os');
const path = require('node:path');
const {isVariablesFile, variableNames, candidates, readNames, referenceCompletions, protectedPath} = require('../variables.cjs');

test('extracts declaration names without values, comments, strings or heredoc impostors', () => {
  const source = `# fake = "secret"
proxmox_token = file("secrets/token")
proxmox {
 endpoint = "https://private-host"
 secret = plonk.proxmox_token
 tuning { retries = 3 }
}
text = <<EOF
fake { password = "secret" }
EOF
invalid_object = { hidden = "secret" }
`;
  const names = variableNames(source);
  assert.deepEqual(names, ['invalid_object', 'proxmox.endpoint', 'proxmox.secret', 'proxmox.tuning.retries', 'proxmox_token', 'text']);
  assert.ok(!JSON.stringify(names).includes('private-host'));
  assert.deepEqual(variableNames('x = "' + 'x'.repeat(1024 * 1024) + '"'), []);
  assert.deepEqual(variableNames('group { secret = '), ['group.secret']);
});

test('completes full dotted references and provides the precise replacement start', () => {
  const names = ['proxmox.secret', 'proxmox.endpoint', 'proxmox_token'];
  const prefix = 'plugin "proxmox" { token_secret = plonk.proxmox.s';
  const result = referenceCompletions(prefix, names);
  assert.equal(result.length, 1);
  assert.equal(result[0].insert, 'plonk.proxmox.secret');
  assert.equal(prefix.slice(result[0].start), 'plonk.proxmox.s');
  assert.equal(referenceCompletions('x = plonk.', names).length, 3);
  for (const text of ['# plonk.', 'x = "plonk.', 'x = <<EOF\nplonk.', '/* plonk.']) {
    assert.deepEqual(referenceCompletions(text, names), []);
  }
});

test('discovery stays within the workspace and skips protected metadata', () => {
  const root = path.resolve('workspace');
  const result = candidates(path.join(root, 'profiles', 'main.pnk'), root, ['extra.plonkr', '../outside', '.stignore']);
  assert.deepEqual(result.defaults, [path.join(root, 'profiles', '.plonkr'), path.join(root, '.plonkr')]);
  assert.deepEqual(result.explicit, [path.join(root, 'extra.plonkr')]);
  for (const file of ['.stfolder/x', '.stignore', '.syncthing-temp', '~syncthing~file', 'file.sync-conflict-1']) {
    assert.ok(protectedPath(file));
  }
});

test('disk indexing returns names only, ignores oversized files and never reads file() targets', async t => {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), 'plonkr-names-'));
  t.after(() => fs.rm(root, {recursive: true, force: true}));
  const file = path.join(root, '.plonkr');
  await fs.writeFile(file, 'proxmox { secret = file("nonexistent-credential") }');
  assert.deepEqual(await readNames(file, root), ['proxmox.secret']);
  await fs.writeFile(file, 'x'.repeat(1024 * 1024 + 1));
  assert.equal(await readNames(file, root), undefined);
  assert.equal(await readNames(root, root), undefined);
  assert.equal(await readNames(path.join(root, '.stignore'), root), undefined);
  assert.equal(await readNames(file, path.join(root, 'other')), undefined);
});

test('the language automatically associates variables files', () => {
  const manifest = require('../package.json');
  assert.ok(manifest.contributes.languages[0].filenames.includes('.plonkr'));
  assert.ok(manifest.contributes.languages[0].filenames.includes('.plonkr.example'));
  assert.ok(manifest.contributes.languages[0].extensions.includes('.plonkr'));
  assert.ok(isVariablesFile('/workspace/custom.plonkr'));
  assert.ok(isVariablesFile('/workspace/.plonkr'));
  assert.ok(!isVariablesFile('/workspace/main.pnk'));
});

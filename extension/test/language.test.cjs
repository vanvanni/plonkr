'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const {scan, suggestions} = require('../language.cjs');

test('completes MariaDB definitions and setup calls', () => {
  assert.ok(suggestions('').some(x => x.name === 'mariadb' && x.kind === 'block'));
  const entries = suggestions('mariadb "access" {\n');
  for (const name of ['action', 'database', 'user', 'host', 'password', 'privileges', 'grant_option']) {
    assert.ok(entries.some(x => x.name === name), name);
  }
  assert.match(entries.find(x => x.name === 'password').detail, /private .plonkr/);
  assert.ok(suggestions('tasks { task "Database" { setup = [').some(x => x.name === 'mariadb' && x.kind === 'function'));
});

test('completes SSH identity files with controller path help', () => {
  const entry = suggestions('tasks { task "Connect" { ssh_connect {\n').find(x => x.name === 'identity_file');
  assert.ok(entry);
  assert.equal(entry.insert, 'identity_file = ${1:""}');
  const {helpFor} = require('../language.cjs');
  assert.match(helpFor('ssh_connect', 'identity_file'), /ssh-agent/);
});

test('completes opt-in Proxmox certificate bypass with a secure default', () => {
  const entry = suggestions('plugin "proxmox" {\n').find(x => x.name === 'insecure');
  assert.ok(entry);
  assert.equal(entry.insert, 'insecure = ${1:false}');
  const {helpFor} = require('../language.cjs');
  assert.match(helpFor('plugin', 'insecure'), /cannot be combined with tls_fingerprint/);
});

test('completes the actual enclosing block in incomplete profiles', () => {
  for (const [source, wanted, absent] of [
    ['', 'configuration', 'order'],
    ['tasks { ', 'task', 'timezone'],
    ['tasks { task "x" { ', 'script', 'timezone'],
    ['tasks { task "x" { lock { ', 'exists', 'order'],
    ['arguments { argument "port" { validation { ', 'min', 'task'],
    ['{ configuration { ', 'timezone', 'order']
  ]) {
    const names = suggestions(source).map(x => x.name);
    assert.ok(names.includes(wanted), source);
    assert.ok(!names.includes(absent), source);
  }
  assert.ok(suggestions('tasks { task "x" { script = [').some(x => x.insert === 'run("${1:snippet}")'));
});

test('comments, escaped strings and heredocs do not change structural context', () => {
  for (const body of [
    '# }\n', '// }\n', '/* } */', 'script = ["echo \\"}\\"]"]\n',
    'script = [<<-SHELL\necho "} # {"\n  SHELL\n]\n'
  ]) assert.equal(scan('tasks { task "x" { ' + body).context, 'task', body);
  for (const body of ['# unfinished', '// unfinished', '/* unfinished', '/* unfinished\n', 'script = ["unfinished', 'script = [<<EOF\n}']) {
    assert.deepEqual(suggestions('tasks { task "x" { ' + body), [], body);
  }
});

test('completes Proxmox LXC options and keeps network fields in their object', () => {
  const lxc = 'proxmox "web" {\n';
  const names = source => suggestions(source).filter(entry => entry.kind === 'field').map(entry => entry.name);
  for (const field of ['root_password', 'start', 'start_on_boot']) assert.ok(names(lxc).includes(field));
  assert.equal(suggestions(lxc).find(x => x.name === 'root_password').insert,
    'root_password = ${1:plonk.proxmox.root_password}');
  assert.deepEqual(names(lxc + 'network = {\n'), ['name', 'bridge', 'ip', 'gateway', 'tag']);
  assert.ok(names(lxc + 'network = { name = "lan0" }\n').includes('root_password'));
  assert.ok(!names(lxc + 'rootfs = {\n').includes('tag'));
  assert.ok(!names('unit "web" { vars = { network = {\n').includes('tag'));
  assert.deepEqual(scan(lxc + 'network = { name = "lan0" }\n}').symbols.map(x => x.type), ['proxmox']);
});

test('outline spans blocks and ignores fake blocks inside commands', () => {
  const text = 'tasks { task "real" { script = ["task fake { }"] } }';
  const symbols = scan(text).symbols;
  assert.deepEqual(symbols.map(x => x.type), ['tasks', 'task']);
  assert.equal(symbols[1].label, 'real');
  assert.equal(text.slice(symbols[1].start, symbols[1].end), 'task "real" { script = ["task fake { }"] }');
});

test('offers MariaDB connection and simple script calls with beta.14 compatibility', () => {
  assert.ok(suggestions('tasks { task "x" {\n').some(x => x.name === 'mariadb_connect' && x.kind === 'block'));
  const calls = suggestions('tasks { task "x" { script = [');
  for (const name of ['mariadb_create_database', 'mariadb_create_users', 'mariadb_create_user']) {
    assert.ok(calls.some(x => x.name === name && x.detail.startsWith('CLI beta.14+:')));
  }
  assert.equal(calls.find(x => x.name === 'mariadb_create_users').insert, 'mariadb_create_users()');
  assert.ok(suggestions('plugin "mariadb" {\n').some(x => x.name === 'users' && /sensitive password/.test(x.detail)));
});

test('offers profile-local vars blocks and references', () => {
  assert.ok(suggestions('').some(x => x.name === 'vars' && x.kind === 'block'));
  const hint = suggestions('tasks { task "Run" { setup = [').find(x => x.name === 'vars.');
  assert.match(hint.detail, /profile-local computed/);
  assert.ok(scan('vars {\n name = "${args.name}-db"\n}').symbols.some(x => x.type === 'vars'));
});

test('TextMate grammar tokenizes strings, comments, interpolation and heredocs', async () => {
  const tm = require('vscode-textmate');
  const onig = require('vscode-oniguruma');
  const wasm = await fs.readFile(require.resolve('vscode-oniguruma/release/onig.wasm'));
  await onig.loadWASM(wasm.buffer.slice(wasm.byteOffset, wasm.byteOffset + wasm.byteLength));
  const grammarPath = path.join(__dirname, '../syntaxes/plonkr.tmLanguage.json');
  const registry = new tm.Registry({
    onigLib: Promise.resolve({createOnigScanner: p => new onig.OnigScanner(p), createOnigString: s => new onig.OnigString(s)}),
    loadGrammar: async () => tm.parseRawGrammar(await fs.readFile(grammarPath, 'utf8'), grammarPath)
  });
  const grammar = await registry.loadGrammar('source.plonkr');
  let state = tm.INITIAL;
  const lines = [
    ['# note', 'comment.line.number-sign'],
    ['database {', 'entity.name.type.group'],
    ['secret = plonk.database.password', 'variable.language'],
    ['name = vars.name', 'variable.language'],
    ['name = "hello ${args.name}"', 'meta.interpolation'],
    ['script = [<<-EOF', 'string.unquoted.heredoc'],
    ['echo "hello"', 'string.unquoted.heredoc'],
    ['EOF', 'string.unquoted.heredoc'],
    [']', 'punctuation.section']
  ];
  for (const [line, scope] of lines) {
    const result = grammar.tokenizeLine(line, state);
    assert.ok(result.tokens.some(t => t.scopes.some(s => s.startsWith(scope))), line);
    state = result.ruleStack;
  }
  assert.equal(state.depth, 1, 'heredoc must close');
  registry.dispose();
});

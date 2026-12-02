'use strict';

// Editor hints for the current CLI grammar; the Go parser remains authoritative.
const blocks = {
  root: ['plonkr', 'configuration', 'repository', 'unit', 'arguments', 'include', 'tasks', 'snippet', 'plugin', 'proxmox'],
  tasks: ['task'], task: ['lock', 'ssh_connect'],
  arguments: ['argument'], argument: ['validation']
};
const fields = {
  root: {name: '""', include: '[]'},
  plonkr: {snippets_dir: '"snippets"', scripts_dir: '"scripts"', files_dir: '"files"'},
  configuration: {timezone: '"UTC"', groups: '[]', users: '[]'},
  repository: {url: '""', path: '""', user: '""', key: '""', ref: '""', known_hosts: '[]'},
  unit: {source: '""', vars: '{}'},
  task: {order: '10', bypass: 'false', setup: '[]', script: '[]'},
  lock: {exists: '[]', eval: '[]'},
  ssh_connect: {host: '""', source: '""', user: '""', timeout: '"3m"'},
  include: {arguments: '{}'}, snippet: {commands: '[]'},
  argument: {type: 'string', prompt: '""', default: '""'},
  validation: {pattern: '""', message: '""', choices: '[]', min: '0', max: '100', min_length: '1', max_length: '64'},
  plugin: {endpoint: '""', token_id: '""', token_secret: 'plonk.proxmox_token', tls_fingerprint: '""', timeout: '"3m"'},
  proxmox: {action: '"lxc_create"', node: '""', vmid: '100', hostname: '""', template: '""', cores: '2', memory: '1024', rootfs: '{}', network: '{}', public_keys: '[]', unprivileged: 'true', start: 'true', nesting: 'true'}
};
const functions = {
  group: ['"${1:name}"', 'Create a declared group. Setup only.'],
  user: ['"${1:name}"', 'Create a declared user. Setup only.'],
  repo: ['"${1:label}"', 'Set up a declared repository. Setup only.'],
  unit: ['"${1:name.service}"', 'Install a declared systemd unit. Setup only.'],
  run: ['"${1:snippet}"', 'Expand a snippet; pass its inputs explicitly as a second object. Script only.'],
  script: ['"${1:inspect.sh}"', 'Run a local script from scripts_dir on the target. Script only.'],
  flag: ['"${1:name}", ${2:step}', 'Gate steps behind a profile-defined CLI flag.'],
  log: ['"${1:message}"', 'Print a controller-side message; an optional second argument selects its color.'],
  wait: ['"${1:5s}"', 'Pause on the controller for a bounded duration.'],
  shellquote: ['${1:value}', 'Quote a value as one POSIX shell argument.'],
  proxmox: ['"${1:label}"', 'Reconcile a declared Proxmox LXC. Setup only.']
};
const labelled = new Set(['repository', 'unit', 'task', 'argument', 'include', 'snippet', 'plugin', 'proxmox']);

// A tolerant lexer for incomplete documents. It ignores delimiters in comments,
// quoted strings and heredocs, so shell bodies cannot corrupt the block stack.
function scan(text) {
  const tokens = [];
  let blocked = false;
  const re = /\s+|#[^\n]*|\/\/[^\n]*|\/\*[\s\S]*?(?:\*\/|$)|<<-?\s*([A-Za-z_][A-Za-z0-9_]*)[^\n]*\n|"(?:\\[\s\S]|[^"\\])*"?|[A-Za-z_][\w-]*|./gy;
  let match;
  while ((match = re.exec(text))) {
    let value = match[0];
    if (match[1]) {
      const end = new RegExp('^\\s*' + match[1] + '\\s*$', 'gm');
      end.lastIndex = re.lastIndex;
      const close = end.exec(text);
      if (!close) { blocked = true; break; }
      re.lastIndex = close.index + close[0].length;
      continue;
    }
    if (/^\s+$/.test(value)) continue;
    if (/^(#|\/\/|\/\*)/.test(value)) {
      if (value.startsWith('/*') ? !value.endsWith('*/') : re.lastIndex === text.length && !text.endsWith('\n')) blocked = true;
      continue;
    }
    if (value.startsWith('"') && (value.length === 1 || !value.endsWith('"') || /(?:^|[^\\])(?:\\\\)*\\"$/.test(value))) blocked = true;
    tokens.push({value, start: match.index, end: re.lastIndex});
  }
  const stack = [];
  const symbols = [];
  tokens.forEach((token, i) => {
    if (token.value === '{') {
      let j = i - 1;
      const labels = [];
      while (tokens[j]?.value.startsWith('"')) { labels.unshift(tokens[j].value.slice(1, -1)); j--; }
      const word = tokens[j]?.value;
      const isBlock = /^[A-Za-z_][\w-]*$/.test(word || '') && tokens[j - 1]?.value !== '=';
      const type = isBlock ? word : (i === 0 ? 'root' : 'object');
      const symbol = isBlock ? {type, label: labels.join(' '), start: tokens[j].start, end: text.length} : undefined;
      if (symbol) symbols.push(symbol);
      stack.push({type, symbol});
    } else if (token.value === '}') {
      const frame = stack.pop();
      if (frame?.symbol) frame.symbol.end = token.end;
    }
  });
  return {context: stack.at(-1)?.type || 'root', blocked, tokens, symbols};
}

function suggestions(text) {
  const state = scan(text);
  if (state.blocked) return [];
  const result = [];
  for (const name of blocks[state.context] || []) {
    result.push({name, kind: 'block', insert: name + (labelled.has(name) ? ' "${1:name}"' : '') + ' {\n\t$0\n}', detail: name + ' block'});
  }
  for (const [name, value] of Object.entries(fields[state.context] || {})) {
    result.push({name, kind: 'field', insert: name + ' = ${1:' + value.replaceAll('}', '\\}') + '}', detail: name + ' in ' + state.context});
  }
  // Expressions are offered after an assignment or within a list, never at root.
  if (/=[^\n]*$/.test(text) || state.context === 'task' || state.context === 'snippet' || state.context === 'object') {
    for (const [name, [args, detail]] of Object.entries(functions)) {
      result.push({name, kind: 'function', insert: name + '(' + args + ')', detail});
    }
    for (const name of ['true', 'false', 'string', 'integer', 'bool', 'args.', 'plonk.']) {
      result.push({name, kind: 'value', insert: name, detail: name.startsWith('plonk') ? 'Secret variable (use $PLONK_NAME in commands).' : 'Plonkr value'});
    }
  }
  return result;
}

module.exports = {scan, suggestions, fields, functions};

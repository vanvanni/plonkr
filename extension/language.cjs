'use strict';

// Editor hints for the current CLI grammar; the Go parser remains authoritative.
const blocks = {
  root: ['plonkr', 'configuration', 'repository', 'unit', 'arguments', 'vars', 'include', 'tasks', 'snippet', 'plugin', 'proxmox', 'mariadb'],
  tasks: ['task'], task: ['lock', 'ssh_connect', 'mariadb_connect'],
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
  ssh_connect: {host: '""', source: '""', user: '""', identity_file: '""', timeout: '"3m"'},
  include: {arguments: '{}'}, snippet: {commands: '[]'},
  argument: {type: 'string', prompt: '""', default: '""'},
  validation: {pattern: '""', message: '""', choices: '[]', min: '0', max: '100', min_length: '1', max_length: '64'},
  plugin: {endpoint: '""', token_id: '""', token_secret: 'plonk.proxmox_token', tls_fingerprint: '""', insecure: 'false', timeout: '"3m"', socket: '"/run/mysqld/mysqld.sock"', users: '[]'},
  mariadb: {action: '"database"', database: '"application"', user: '"application"', host: '"localhost"', password: 'plonk.database.password', charset: '"utf8mb4"', collation: '"utf8mb4_unicode_ci"', privileges: '["SELECT"]', grant_option: 'false'},
  proxmox: {
    action: '"lxc_create"', node: '""', vmid: '100', hostname: '""', template: '""',
    cores: '2', memory: '1024', rootfs: '{}', network: '{}', public_keys: '[]',
    root_password: 'plonk.proxmox.root_password', unprivileged: 'true',
    start: 'true', start_on_boot: 'false', nesting: 'true'
  },
  proxmoxNetwork: {name: '"eth0"', bridge: '"vmbr0"', ip: '"dhcp"', gateway: '"192.168.1.1"', tag: '42'}
};
const fieldHelp = {
  mariadb: {
    action: 'CLI beta.13+: database creates missing databases; user creates or updates password authentication; grant adds database permissions for existing users, including future databases.',
    password: 'Sensitive password for the user action. Use a private .plonkr reference. Reconciles existing password authentication.',
    privileges: 'Grant action only. Additive database permissions; does not revoke previous grants. Database underscores match literally.',
    grant_option: 'Grant action only. Explicitly allow delegation of permissions; defaults to false.'
  },
  ssh_connect: {
    identity_file: 'CLI 2026.12.0-beta.11+: controller SSH private-key path, including plonk.* references. Relative to the setup root; ~/ uses your home directory. Passed to OpenSSH with IdentitiesOnly=yes for connection and later tasks. Load passphrase-protected keys into ssh-agent first.'
  },
  plugin: {
    users: 'CLI beta.14+ MariaDB syntax: declare name, sensitive password, optional host (localhost) and database-scoped grants. Provision explicitly with mariadb_create_users() or mariadb_create_user("name", optional_host).',
    insecure: 'CLI 2026.12.0-beta.10+: disable Proxmox HTTPS certificate and hostname verification without a prompt. Defaults to false; cannot be combined with tls_fingerprint.'
  },
  proxmox: {
    root_password: 'Initial root password. Reference a private .plonkr value. Creation only; public_keys are still required.',
    start: 'Start immediately and ensure running on reruns. False does not stop a running container.',
    start_on_boot: 'Start when the Proxmox node boots. Omit to keep the existing setting or use the Proxmox default for a new container.'
  },
  proxmoxNetwork: {
    name: 'Interface name inside the container (default eth0). DHCP discovery uses this name.',
    bridge: 'Proxmox bridge to attach this interface to.',
    ip: 'Use "dhcp" or a static IPv4 address with a CIDR prefix.',
    tag: 'VLAN tag (1–4094). Set 0 to clear it or omit to leave it unmanaged.',
    gateway: 'Optional IPv4 gateway. Use only with a static IPv4 address.'
  }
};
function helpFor(context, name) {
  const help = fieldHelp[context];
  return help && Object.hasOwn(help, name) ? help[name] : undefined;
}
const functions = {
  group: ['"${1:name}"', 'Create a declared group. Setup only.'],
  user: ['"${1:name}"', 'Create a declared user. Setup only.'],
  repo: ['"${1:label}"', 'Set up a declared repository. Setup only.'],
  unit: ['"${1:name.service}"', 'Install a declared systemd unit. Setup only.'],
  run: ['"${1:snippet}"', 'Expand a snippet; pass its inputs explicitly as a second object. Script only.'],
  script: ['"${1:inspect.sh}"', 'Run a local script from scripts_dir on the target. Script only.'],
  config_edit: ['"${1:/etc/example.conf}", { set = { ${2:key} = "${3:value}" } }', 'CLI beta.17+: edit settings or replace exact lines in an existing target file. Script only.'],
  flag: ['"${1:name}", ${2:step}', 'Gate steps behind a profile-defined CLI flag.'],
  log: ['"${1:message}"', 'Print a controller-side message; an optional second argument selects its color.'],
  wait: ['"${1:5s}"', 'Pause on the controller for a bounded duration.'],
  shellquote: ['${1:value}', 'Quote a value as one POSIX shell argument.'],
  read_file: ['"${1:path}"', 'CLI 2026.12.0-beta.7+: read controller UTF-8 text in plugin settings/definitions. Relative paths use the setup root; absolute paths are allowed.'],
  proxmox: ['"${1:label}"', 'Reconcile a declared Proxmox LXC. Setup only.'],
  mariadb: ['"${1:label}"', 'Provision declared MariaDB databases, users or grants over target SSH. Setup only; CLI beta.13+.'],
  mariadb_create_database: ['{ name = "${1:application}" }', 'CLI beta.14+: create a missing MariaDB database, preserving existing data. Script only.'],
  mariadb_create_users: ['', 'CLI beta.14+: provision all users and additive grants declared in plugin "mariadb". Script only.'],
  mariadb_create_user: ['"${1:name}"', 'CLI beta.14+: provision one declared MariaDB account and its grants. Pass an optional second host for ambiguous names. Script only.']
};
const labelled = new Set(['repository', 'unit', 'task', 'argument', 'include', 'snippet', 'plugin', 'proxmox', 'mariadb']);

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
      const isProxmoxNetwork = stack.at(-1)?.type === 'proxmox' &&
        tokens[i - 1]?.value === '=' && tokens[i - 2]?.value === 'network';
      const type = isBlock ? word : (isProxmoxNetwork ? 'proxmoxNetwork' : (i === 0 ? 'root' : 'object'));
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
    const detail = helpFor(state.context, name) || name + ' in ' + (state.context === 'proxmoxNetwork' ? 'Proxmox network' : state.context);
    result.push({name, kind: 'field', insert: name + ' = ${1:' + value.replaceAll('}', '\\}') + '}', detail});
  }
  // Expressions are offered after an assignment or within a list, never at root.
  if (/=[^\n]*$/.test(text) || ['task', 'snippet', 'object', 'proxmoxNetwork'].includes(state.context)) {
    for (const [name, [args, detail]] of Object.entries(functions)) {
      result.push({name, kind: 'function', insert: name + '(' + args + ')', detail});
    }
    for (const name of ['true', 'false', 'string', 'integer', 'bool', 'args.', 'vars.', 'plonk.']) {
      const detail = name === 'vars.' ? 'CLI beta.15+: profile-local computed scalar, declared in vars { ... }.'
        : name.startsWith('plonk') ? 'Secret variable (use $PLONK_NAME in commands).' : 'Plonkr value';
      result.push({name, kind: 'value', insert: name, detail});
    }
  }
  return result;
}

module.exports = {scan, suggestions, fields, functions, helpFor};

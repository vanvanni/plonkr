'use strict';
const fs = require('node:fs/promises');
const path = require('node:path');
const {scan} = require('./language.cjs');
const validName = /^[a-z][a-z0-9_]{0,63}$/;
const limit = 1024 * 1024;

function isVariablesFile(file) {
  return file.endsWith('.plonkr') || path.basename(file) === '.plonkr.example';
}

// Keep declaration names only. Never evaluate expressions or follow file().
function variableNames(source) {
  if (Buffer.byteLength(source, 'utf8') > limit) return [];
  const {tokens} = scan(source);
  const names = new Set();
  const stack = [];
  for (let i = 0; i < tokens.length; i++) {
    const word = tokens[i].value;
    if (word === '{' || word === '[' || word === '(') {
      const previous = tokens[i - 1]?.value;
      const group = word === '{' && validName.test(previous || '') && tokens[i - 2]?.value !== '=';
      stack.push(group ? previous : null);
    } else if (word === '}' || word === ']' || word === ')') {
      stack.pop();
    } else if (tokens[i + 1]?.value === '=' && validName.test(word) && !stack.includes(null)) {
      if (stack.length < 16) names.add([...stack, word].join('.'));
      if (names.size >= 1024) break;
    }
  }
  return [...names].sort();
}

function protectedPath(file) {
  return file.split(/[\\/]/).some(part => /^(?:\.stfolder|\.stignore|\.stversions|\.syncthing|~syncthing~)|\.sync-conflict-/i.test(part));
}

function inside(root, file) {
  const relative = path.relative(root, file);
  return !path.isAbsolute(relative) && relative !== '..' && !relative.startsWith('..' + path.sep);
}

// The nearest .plonkr is the default editor source. Explicit workspace files
// supplement it; the CLI's --profiles-dir/--plonk-file remain authoritative.
function candidates(file, root, extra = []) {
  const result = [];
  let directory = path.dirname(file);
  while (inside(root, directory)) {
    result.push(path.join(directory, '.plonkr'));
    if (directory === root) break;
    directory = path.dirname(directory);
  }
  const explicit = extra.filter(name => typeof name === 'string').map(name => path.resolve(root, name))
    .filter(name => inside(root, name) && !protectedPath(name));
  return {defaults: result.filter(name => !protectedPath(name)), explicit};
}

async function readNames(file, root) {
  if (protectedPath(file)) return undefined;
  try {
    const resolved = await fs.realpath(file);
    const resolvedRoot = await fs.realpath(root);
    if (protectedPath(resolved) || !inside(resolvedRoot, resolved)) return undefined;
    const before = await fs.stat(resolved);
    if (!before.isFile() || before.size > limit) return undefined;
    const handle = await fs.open(resolved, 'r');
    try {
      const stat = await handle.stat();
      if (!stat.isFile() || stat.size > limit) return undefined;
      // One bounded read even if the file grows after stat().
      const buffer = Buffer.alloc(limit + 1);
      try {
        const {bytesRead} = await handle.read(buffer, 0, buffer.length, 0);
        if (bytesRead > limit) return undefined;
        return variableNames(buffer.toString('utf8', 0, bytesRead));
      } finally {
        buffer.fill(0);
      }
    } finally {
      await handle.close();
    }
  } catch {
    return undefined;
  }
}

function referenceCompletions(text, names) {
  if (scan(text).blocked) return [];
  const match = /\bplonk\.([a-z0-9_.]*)$/.exec(text);
  if (!match) return [];
  return names.filter(name => name.startsWith(match[1])).map(name => ({
    name: 'plonk.' + name, insert: 'plonk.' + name, start: match.index,
    detail: 'Plonkr variable name (value hidden)'
  }));
}

module.exports = {isVariablesFile, variableNames, protectedPath, candidates, readNames, referenceCompletions};

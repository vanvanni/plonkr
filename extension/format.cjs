'use strict';
const fs = require('node:fs/promises');
const path = require('node:path');
const vm = require('node:vm');
const {webcrypto} = require('node:crypto');
let loading;

async function loadFormatter() {
  const [runtime, binary] = await Promise.all([
    fs.readFile(path.join(__dirname, 'wasm/wasm_exec.js'), 'utf8'),
    fs.readFile(path.join(__dirname, 'wasm/formatter.wasm'))
  ]);
  // Keep the Go runtime's globals private. No process, filesystem or network
  // APIs are provided to WASM; formatting uses only the supplied document.
  const sandbox = {crypto: webcrypto, performance, TextEncoder, TextDecoder, setTimeout, clearTimeout, console, WebAssembly};
  vm.runInNewContext(runtime, sandbox, {filename: 'plonkr-wasm-runtime.js'});
  const go = new sandbox.Go();
  const {instance} = await WebAssembly.instantiate(binary, go.importObject);
  let runtimeError;
  go.run(instance).catch(error => { runtimeError = error; });
  await Promise.resolve();
  if (runtimeError) throw runtimeError;
  if (typeof sandbox.formatHCL !== 'function') throw new Error('Could not start the bundled HCL formatter.');
  return source => {
    if (runtimeError) throw runtimeError;
    return sandbox.formatHCL(source);
  };
}

async function format(source) {
  if (Buffer.byteLength(source, 'utf8') > 1024 * 1024) throw new Error('Formatting is limited to 1 MiB, matching Plonkr profiles.');
  loading ||= loadFormatter().catch(error => { loading = undefined; throw error; });
  const formatter = await loading;
  const result = formatter(source);
  if (result.error) throw new Error(result.error);
  return source.includes('\r\n') ? result.text.replace(/\r?\n/g, '\r\n') : result.text;
}

// Keep unchanged prefixes and suffixes outside the edit, preserving markers.
function changedSpan(before, after) {
  if (before === after) return;
  let start = 0;
  while (start < before.length && start < after.length && before[start] === after[start]) start++;
  let end = before.length;
  let afterEnd = after.length;
  while (end > start && afterEnd > start && before[end - 1] === after[afterEnd - 1]) { end--; afterEnd--; }
  return {start, end, text: after.slice(start, afterEnd)};
}
module.exports = {format, changedSpan};

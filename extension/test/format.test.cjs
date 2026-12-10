'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const {format, changedSpan} = require('../format.cjs');

test('bundled formatter indents and aligns HCL, and is idempotent', async () => {
  const source = 'name="Machine"\ntasks {\ntask "Inspect" {\norder=10\nscript=["id"]\n}\n}\n';
  const expected = 'name = "Machine"\ntasks {\n  task "Inspect" {\n    order  = 10\n    script = ["id"]\n  }\n}\n';
  const result = await format(source);
  assert.equal(result, expected);
  assert.equal(await format(result), result);
  const edit = changedSpan(source, result);
  assert.equal(source.slice(0, edit.start) + edit.text + source.slice(edit.end), result);
  assert.equal(changedSpan(result, result), undefined);
});

test('retains the anonymous envelope, Unicode, comments and string content', async () => {
  const source = '# before\n{\nname="🦜 café" # after\ntasks {\ntask "Check" {\nscript=["echo ${args.name} $PLONK_TOKEN", "echo  two  spaces", "echo \\u263a"]\n}\n}\n}\n';
  const result = await format(source);
  assert.ok(result.includes('# before\n{\n'));
  assert.ok(result.endsWith('}\n'));
  for (const value of ['"🦜 café"', '# after', '"echo ${args.name} $PLONK_TOKEN"', '"echo  two  spaces"', '"echo \\u263a"']) assert.ok(result.includes(value), value);
  assert.equal(await format(result), result);
});

test('preserves heredoc payload and CRLF documents', async () => {
  const source = 'tasks {\ntask "Script" {\nscript=[<<SHELL\n  echo "keep   spaces"\n\techo ${args.name}\nSHELL\n]\n}\n}\n';
  for (const eol of ['\n', '\r\n']) {
    const result = await format(source.replace(/\n/g, eol));
    assert.ok(result.includes('  echo "keep   spaces"' + eol + '\techo ${args.name}' + eol + 'SHELL'));
    assert.equal(await format(result), result);
    if (eol === '\r\n') assert.ok(!/(?<!\r)\n/.test(result));
  }
});

test('rejects invalid HCL and large documents without returning partial output', async () => {
  for (const source of ['tasks {', 'name = "unterminated', 'name=1\nname=2\n']) {
    await assert.rejects(format(source), /syntax errors/);
  }
  await assert.rejects(format('#' + 'x'.repeat(1024 * 1024)), /1 MiB/);
  assert.equal(await format('name="still works"\n'), 'name = "still works"\n');
});

test('formats definition label templates with the shared CLI dialect parser', async () => {
  const source = 'proxmox "${args.name}-${args.env}-mariadb" {\naction="lxc_create"\nhostname="${args.name}-db"\n}\n';
  for (const input of [source, '{\n' + source + '}\n', source.replace('proxmox', 'mariadb')]) {
    const result = await format(input);
    assert.ok(result.includes('"${args.name}-${args.env}-mariadb"'));
    assert.ok(result.includes('hostname = "${args.name}-db"'));
    assert.equal(await format(result), result);
  }
  await assert.rejects(format('tasks { task "${args.name}" {} }'), /syntax errors/);
});

test('formats computed vars and their references without changing expressions', async () => {
  const source = 'vars {\nname="${args.name}-${args.env}-mariadb"\n}\nproxmox "${vars.name}" {\naction="lxc_create"\n}\ntasks {\ntask "Create" {\nsetup=[proxmox(vars.name)]\n}\n}\n';
  const result = await format(source);
  assert.ok(result.includes('name = "${args.name}-${args.env}-mariadb"'));
  assert.ok(result.includes('proxmox "${vars.name}"'));
  assert.ok(result.includes('proxmox(vars.name)'));
  assert.equal(await format(result), result);
});

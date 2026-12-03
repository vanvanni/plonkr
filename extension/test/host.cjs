'use strict';
const assert = require('node:assert/strict');
const vscode = require('vscode');

async function run() {
  const extension = vscode.extensions.getExtension('vanvanni.plonkr');
  assert.ok(extension);
  await extension.activate();
  const doc = await vscode.workspace.openTextDocument({
    language: 'plonkr',
    content: 'tasks {\n  task "Inspect" {\n    \n    script = ["id"]\n  }\n}\n'
  });
  const completions = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', doc.uri, new vscode.Position(2, 4));
  assert.ok(completions.items.some(item => item.label === 'script'));
  const symbols = await vscode.commands.executeCommand('vscode.executeDocumentSymbolProvider', doc.uri);
  assert.ok(symbols.some(symbol => symbol.name === 'task Inspect'));
  const hover = await vscode.commands.executeCommand('vscode.executeHoverProvider', doc.uri, new vscode.Position(0, 2));
  assert.ok(hover.length);
  const lxc = await vscode.workspace.openTextDocument({
    language: 'plonkr',
    content: 'proxmox "web" {\n  \n  network = {\n    \n    tag = 42\n  }\n}\n'
  });
  const lxcItems = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', lxc.uri, new vscode.Position(1, 2));
  assert.ok(lxcItems.items.some(item => item.label === 'start_on_boot'));
  const passwordHint = lxcItems.items.find(item => item.label === 'root_password');
  assert.match(passwordHint?.insertText.value, /plonk\.proxmox\.root_password/);
  const netItems = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', lxc.uri, new vscode.Position(3, 4));
  assert.ok(netItems.items.some(item => item.label === 'name'));
  assert.ok(netItems.items.some(item => item.label === 'tag'));
  const tagHover = await vscode.commands.executeCommand('vscode.executeHoverProvider', lxc.uri, new vscode.Position(4, 5));
  assert.ok(tagHover.some(hint => hint.contents.some(content =>
    (typeof content === 'string' ? content : content.value)?.includes('VLAN tag'))));
  const fileDoc = await vscode.workspace.openTextDocument({
    language: 'plonkr', content: 'proxmox "web" {\n  public_keys = [read_file("missing.pub")]\n}'
  });
  const fileItems = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', fileDoc.uri, new vscode.Position(1, 17));
  assert.ok(fileItems.items.some(item => item.label === 'read_file'));
  const fileHover = await vscode.commands.executeCommand('vscode.executeHoverProvider', fileDoc.uri, new vscode.Position(1, 20));
  assert.ok(fileHover.some(hint => hint.contents.some(content =>
    (typeof content === 'string' ? content : content.value)?.includes('controller UTF-8 text'))));
  const input = 'name="Machine"\ntasks {\ntask "Inspect" {\nscript=["id"]\n}\n}\n';
  const formattingDoc = await vscode.workspace.openTextDocument(vscode.Uri.parse('untitled:formatter-smoke.pnk'));
  assert.equal(formattingDoc.languageId, 'plonkr', '.pnk must automatically select Plonkr');
  const inputEdit = new vscode.WorkspaceEdit();
  inputEdit.insert(formattingDoc.uri, new vscode.Position(0, 0), input);
  assert.ok(await vscode.workspace.applyEdit(inputEdit));
  const edits = await vscode.commands.executeCommand('vscode.executeFormatDocumentProvider', formattingDoc.uri, {tabSize: 4, insertSpaces: false});
  assert.ok(edits.length, 'Format Document must find the bundled formatter');
  const workspaceEdit = new vscode.WorkspaceEdit();
  workspaceEdit.set(formattingDoc.uri, edits);
  assert.ok(await vscode.workspace.applyEdit(workspaceEdit));
  const expected = 'name = "Machine"\ntasks {\n  task "Inspect" {\n    script = ["id"]\n  }\n}\n';
  assert.equal(formattingDoc.getText(), formattingDoc.eol === vscode.EndOfLine.CRLF ? expected.replace(/\n/g, '\r\n') : expected);
  const secondEdits = await vscode.commands.executeCommand('vscode.executeFormatDocumentProvider', formattingDoc.uri, {tabSize: 2, insertSpaces: true});
  assert.equal(secondEdits?.length || 0, 0, 'formatting must be idempotent');
  const variablesDoc = await vscode.workspace.openTextDocument(vscode.Uri.parse('untitled:.plonkr'));
  assert.equal(variablesDoc.languageId, 'plonkr', '.plonkr must automatically select Plonkr');
  const extraVariablesDoc = await vscode.workspace.openTextDocument(vscode.Uri.parse('untitled:custom.plonkr'));
  assert.equal(extraVariablesDoc.languageId, 'plonkr', '*.plonkr must automatically select Plonkr');
  const variablesEdit = new vscode.WorkspaceEdit();
  variablesEdit.insert(variablesDoc.uri, new vscode.Position(0, 0), 'proxmox { secret = "hidden-sentinel" }\nalias = plonk.proxmox.s');
  assert.ok(await vscode.workspace.applyEdit(variablesEdit));
  const variablesCompletions = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', variablesDoc.uri, variablesDoc.positionAt(variablesDoc.getText().length));
  assert.ok(variablesCompletions.items.some(item => item.label === 'plonk.proxmox.secret'));
  assert.ok(!JSON.stringify(variablesCompletions).includes('hidden-sentinel'));
  if (process.env.PLONKR_EXTENSION_TEST_WORKSPACE) {
    const fs = require('node:fs/promises');
    const path = require('node:path');
    const root = process.env.PLONKR_EXTENSION_TEST_WORKSPACE;
    assert.equal(vscode.workspace.workspaceFolders[0].uri.fsPath, vscode.Uri.file(root).fsPath);
    await fs.writeFile(path.join(root, '.plonkr'), 'proxmox { secret = file("must-not-be-opened") }\n');
    await fs.writeFile(path.join(root, 'main.pnk'), 'plugin "proxmox" {\n token_secret = plonk.proxmox.s');
    const profile = await vscode.workspace.openTextDocument(vscode.Uri.file(path.join(root, 'main.pnk')));
    const position = profile.positionAt(profile.getText().length);
    const found = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', profile.uri, position);
    const secret = found.items.find(item => item.label === 'plonk.proxmox.secret');
    assert.ok(secret, 'profile completion must discover .plonkr names across files');
    assert.equal(secret.insertText, 'plonk.proxmox.secret');
    const range = secret.range.replacing || secret.range;
    assert.equal(profile.getText(range), 'plonk.proxmox.s');
    // Unsaved changes must replace disk declarations on the next completion.
    const openVariables = await vscode.workspace.openTextDocument(vscode.Uri.file(path.join(root, '.plonkr')));
    const change = new vscode.WorkspaceEdit();
    change.replace(openVariables.uri, new vscode.Range(new vscode.Position(0, 0), openVariables.positionAt(openVariables.getText().length)), 'proxmox { second = "never-show-this" }');
    assert.ok(await vscode.workspace.applyEdit(change));
    const updated = await vscode.commands.executeCommand('vscode.executeCompletionItemProvider', profile.uri, position);
    assert.ok(updated.items.some(item => item.label === 'plonk.proxmox.second'));
    assert.ok(!updated.items.some(item => item.label === 'plonk.proxmox.secret'));
    assert.ok(!JSON.stringify(updated).includes('never-show-this'));
    await fs.writeFile(path.join(root, 'host-success.txt'), 'All extension host checks passed, including cross-file and unsaved variable completion.\n');
  }
  console.log('Plonkr extension host: activation, highlighting associations, variable completion, hover, outline and formatting passed.');
}
module.exports = {run};

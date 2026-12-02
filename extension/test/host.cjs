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
  console.log('Plonkr extension host: activation, completion, hover, outline and formatting passed.');
}
module.exports = {run};

'use strict';
const vscode = require('vscode');
const {scan, suggestions, functions, fields, helpFor} = require('./language.cjs');
const {format, changedSpan} = require('./format.cjs');
const {isVariablesFile, variableNames, protectedPath, candidates, readNames, referenceCompletions} = require('./variables.cjs');

async function namesFor(document, token) {
  if (protectedPath(document.uri.path)) return [];
  const names = new Set();
  const workspace = vscode.workspace.getWorkspaceFolder(document.uri);
  const isVariables = isVariablesFile(document.uri.path);
  if (isVariables) return variableNames(document.getText());
  if (!workspace || document.uri.scheme !== 'file') return [...names];
  const extra = vscode.workspace.getConfiguration('plonkr', document.uri).get('variablesFiles', []);
  const files = candidates(document.uri.fsPath, workspace.uri.fsPath, extra);
  async function load(file) {
    if (token.isCancellationRequested) return undefined;
    const open = vscode.workspace.textDocuments.find(doc => doc.uri.scheme === 'file' && doc.uri.fsPath === file);
    if (open) return variableNames(open.getText());
    if (!vscode.workspace.isTrusted) return undefined;
    return readNames(file, workspace.uri.fsPath);
  }
  for (const file of files.defaults) {
    const found = await load(file);
    if (found !== undefined) {
      found.forEach(name => names.add(name));
      break;
    }
  }
  for (const file of files.explicit) {
    (await load(file))?.forEach(name => names.add(name));
  }
  return [...names].sort();
}

function activate(context) {
  const selector = {language: 'plonkr'};
  context.subscriptions.push(
    vscode.languages.registerDocumentFormattingEditProvider(selector, {
      async provideDocumentFormattingEdits(document, options, token) {
        const source = document.getText();
        const version = document.version;
        if (token.isCancellationRequested) return [];
        try {
          const formatted = await format(source);
          if (token.isCancellationRequested || document.version !== version) return [];
          const edit = changedSpan(source, formatted);
          return edit ? [vscode.TextEdit.replace(new vscode.Range(document.positionAt(edit.start), document.positionAt(edit.end)), edit.text)] : [];
        } catch (error) {
          if (!token.isCancellationRequested) vscode.window.showWarningMessage('Plonkr: ' + error.message);
          return [];
        }
      }
    }),
    vscode.languages.registerCompletionItemProvider(selector, {
      async provideCompletionItems(document, position, token) {
        const prefix = document.getText().slice(0, document.offsetAt(position));
        if (/\bplonk\.[a-z0-9_.]*$/.test(prefix) && !scan(prefix).blocked) {
          return referenceCompletions(prefix, await namesFor(document, token)).map(entry => {
            const item = new vscode.CompletionItem(entry.name, vscode.CompletionItemKind.Variable);
            item.insertText = entry.insert;
            item.range = new vscode.Range(document.positionAt(entry.start), position);
            item.detail = entry.detail;
            return item;
          });
        }
        const isVariables = isVariablesFile(document.uri.path);
        const entries = isVariables ? (scan(prefix).blocked ? [] : [
          {name: 'file', kind: 'function', insert: 'file("${1:path}")', detail: 'Read a local credential file when the CLI runs.'},
          {name: 'plonk.', kind: 'value', insert: 'plonk.', detail: 'Reference a scalar in this variables file.'}
        ]) : suggestions(prefix);
        return entries.map(entry => {
          const kinds = {block: vscode.CompletionItemKind.Class, field: vscode.CompletionItemKind.Property, function: vscode.CompletionItemKind.Function, value: vscode.CompletionItemKind.Value};
          const item = new vscode.CompletionItem(entry.name, kinds[entry.kind]);
          item.insertText = new vscode.SnippetString(entry.insert);
          item.detail = entry.detail;
          item.documentation = new vscode.MarkdownString(entry.detail);
          return item;
        });
      }
    }, '.'),
    vscode.languages.registerHoverProvider(selector, {
      provideHover(document, position) {
        const range = document.getWordRangeAtPosition(position, /[A-Za-z_][\w-]*/);
        if (!range) return;
        const word = document.getText(range);
        const prefix = document.getText().slice(0, document.offsetAt(range.start));
        const state = scan(prefix);
        if (state.blocked) return;
        const detail = helpFor(state.context, word) || functions[word]?.[1] ||
          ((Object.hasOwn(fields, word) && word !== 'proxmoxNetwork') || word === 'tasks' || word === 'arguments' ? word + ' block. See the Plonkr profile reference.' : undefined);
        if (detail) return new vscode.Hover(detail, range);
      }
    }),
    vscode.languages.registerDocumentSymbolProvider(selector, {
      provideDocumentSymbols(document) {
        return scan(document.getText()).symbols.map(symbol => {
          const range = new vscode.Range(document.positionAt(symbol.start), document.positionAt(symbol.end));
          return new vscode.DocumentSymbol([symbol.type, symbol.label].filter(Boolean).join(' '), '', vscode.SymbolKind.Object, range, new vscode.Range(range.start, range.start));
        });
      }
    })
  );
}
module.exports = {activate};

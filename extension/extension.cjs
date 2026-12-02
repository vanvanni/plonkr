'use strict';
const vscode = require('vscode');
const {scan, suggestions, functions, fields} = require('./language.cjs');
const {format, changedSpan} = require('./format.cjs');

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
      provideCompletionItems(document, position) {
        return suggestions(document.getText().slice(0, document.offsetAt(position))).map(entry => {
          const kinds = {block: vscode.CompletionItemKind.Class, field: vscode.CompletionItemKind.Property, function: vscode.CompletionItemKind.Function, value: vscode.CompletionItemKind.Value};
          const item = new vscode.CompletionItem(entry.name, kinds[entry.kind]);
          item.insertText = new vscode.SnippetString(entry.insert);
          item.detail = entry.detail;
          item.documentation = new vscode.MarkdownString(entry.detail);
          return item;
        });
      }
    }),
    vscode.languages.registerHoverProvider(selector, {
      provideHover(document, position) {
        const range = document.getWordRangeAtPosition(position, /[A-Za-z_][\w-]*/);
        if (!range) return;
        const word = document.getText(range);
        const prefix = document.getText().slice(0, document.offsetAt(range.start));
        if (scan(prefix).blocked) return;
        const detail = functions[word]?.[1] || (Object.hasOwn(fields, word) || word === 'tasks' || word === 'arguments' ? word + ' block. See the Plonkr profile reference.' : undefined);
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

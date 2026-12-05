'use strict';

import * as vscode from 'vscode';
import {
  Executable,
  LanguageClient,
  LanguageClientOptions,
} from 'vscode-languageclient/node';

/** The running language client, if any. */
let client: LanguageClient | undefined;

/**
 * Build the Executable server options from the current celt settings.
 *
 * The `transport` field is deliberately omitted: vscode-languageclient v9
 * appends `--stdio` to the command line whenever the transport is stdio, but
 * the celt server does not accept that flag (it uses `-lsp` / `lsp`), so the
 * process would exit with "flag provided but not defined: -stdio". With no
 * `transport`, the client still launches the process over stdio but without
 * injecting `--stdio`.
 */
function serverOptions(): Executable {
  const cfg = vscode.workspace.getConfiguration('celt');
  const command = cfg.get<string>('serverCommand', 'celt');
  const args = cfg.get<string[]>('serverArgs', ['lsp']);
  return { command, args };
}

function clientOptions(): LanguageClientOptions {
  return {
    documentSelector: [{ language: 'cel' }],
    outputChannelName: 'celt',
  };
}

function startClient(): void {
  if (client) {
    return;
  }
  client = new LanguageClient(
    'celt',
    'CEL language server (celt)',
    serverOptions(),
    clientOptions()
  );
  client.start();
}

function stopClient(): void {
  if (client) {
    const c = client;
    client = undefined;
    void c.stop();
  }
}

export function activate(context: vscode.ExtensionContext): void {
  if (vscode.workspace.getConfiguration('celt').get<boolean>('enable', true)) {
    startClient();
  }

  // Recreate the client on relevant settings changes so a changed
  // serverCommand/serverArgs takes effect, and honor enable/disable.
  context.subscriptions.push(
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (!e.affectsConfiguration('celt')) {
        return;
      }
      stopClient();
      if (vscode.workspace.getConfiguration('celt').get<boolean>('enable', true)) {
        startClient();
      }
    })
  );
}

export function deactivate(): void {
  stopClient();
}
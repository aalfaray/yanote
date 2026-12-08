/**
 * Desktop bridge: defines `window.yanoteAPI`, the page's way to the Go backend, on top of Wails'
 * single binding `App.Invoke(channel, args)` (channels in channels.go) and its events.
 *
 * Imported first in main.tsx. Does nothing in a plain browser or in tests (no Wails runtime):
 * there the page runs without a backend, or tests set their own window.yanoteAPI.
 */
import type { DesktopAPI } from '../types/desktop';
import type { EditCommand } from './contextMenu';

interface WailsWindow {
  go?: { main?: { App?: { Invoke: (channel: string, args: unknown[]) => Promise<unknown> } } };
  runtime?: {
    EventsOn: (name: string, cb: (...data: unknown[]) => void) => () => void;
    ClipboardGetText?: () => Promise<string>;
  };
  chrome?: { webview?: { postMessageWithAdditionalObjects?: (message: string, objects: unknown[]) => void } };
}

const w = window as unknown as WailsWindow & Window;

/** Reports a bridge failure to the system log (the logger module sits on top of this bridge). */
function report(scope: string, err: unknown, context?: Record<string, unknown>): void {
  try {
    const message = err instanceof Error ? err.message : String(err);
    console.error(`[desktopBridge.${scope}]`, message, context || '');
    void invoke('log:write', { level: 'error', scope: `desktopBridge.${scope}`, message, stack: err instanceof Error ? err.stack : undefined, context })
      .catch((logErr) => console.error('[desktopBridge] could not log', logErr));
  } catch (logErr) {
    console.error('[desktopBridge] report failed', logErr);
  }
}

/** Calls a Go channel; rejects like ipcRenderer.invoke when the handler fails. */
function invoke<T = unknown>(channel: string, ...args: unknown[]): Promise<T> {
  const app = w.go?.main?.App;
  if (!app) return Promise.reject(new Error(`yanote backend not ready (${channel})`));
  // undefined is not valid JSON: send null ("missing" for the Go handlers)
  return app.Invoke(channel, args.map((a) => (a === undefined ? null : a))) as Promise<T>;
}

/** Fire-and-forget channel (ipcRenderer.send): failures are logged, never thrown. */
function send(channel: string, ...args: unknown[]): void {
  invoke(channel, ...args).catch((err) => report('send', err, { channel }));
}

/** Subscribes to a Go event; returns the unsubscribe function. */
function on<T>(event: string, callback: (payload: T) => void): () => void {
  const runtime = w.runtime;
  if (!runtime?.EventsOn) return () => {};
  const off = runtime.EventsOn(event, (payload: unknown) => {
    try {
      callback(payload as T);
    } catch (err) {
      report('on', err, { event });
    }
  });
  return typeof off === 'function' ? off : () => {};
}

/**
 * Editing commands for the app's own right-click menu, run on the focused field. WebView2 has no
 * webContents.undo(): execCommand does the same on inputs, textareas and contenteditable, keeping
 * the undo history. Paste reads the clipboard through Go (execCommand('paste') is blocked).
 */
async function editCommand(command: EditCommand): Promise<boolean> {
  try {
    if (command === 'paste') {
      const text = (await w.runtime?.ClipboardGetText?.()) ?? (await navigator.clipboard?.readText?.()) ?? '';
      if (!text) return true;
      return document.execCommand('insertText', false, text);
    }
    return document.execCommand(command);
  } catch (err) {
    report('editCommand', err, { command });
    return false;
  }
}

/**
 * Real disk path of a dropped file. WebView2 hands File objects to Go through
 * postMessageWithAdditionalObjects; Wails answers with the "wails:file-drop" event.
 */
function getPathForFile(file: File): Promise<string | null> {
  return new Promise((resolve) => {
    try {
      const post = w.chrome?.webview?.postMessageWithAdditionalObjects;
      if (!post) return resolve(null);
      let done = false;
      let unsubscribe: (() => void) | undefined;
      const finish = (path: string | null) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        unsubscribe?.();
        resolve(path);
      };
      const timer = setTimeout(() => finish(null), 3000);
      // Wails emits (x, y, paths)
      const off = w.runtime?.EventsOn('wails:file-drop', (...data: unknown[]) => {
        const paths = Array.isArray(data[2]) ? (data[2] as string[]) : [];
        finish(paths.find((p) => p.split(/[\\/]/).pop() === file.name) || paths[0] || null);
      });
      unsubscribe = typeof off === 'function' ? off : undefined;
      if (done) unsubscribe?.();
      post.call(w.chrome!.webview, 'file:drop:0:0', [file]);
    } catch (err) {
      report('getPathForFile', err, { name: file.name });
      resolve(null);
    }
  });
}

function createApi(): DesktopAPI {
  return {
    // Window controls
    minimize: () => invoke('window:minimize'),
    maximize: () => invoke('window:maximize'),
    close: () => invoke('window:close'),
    isMaximized: () => invoke('window:isMaximized'),
    setOpacity: (opacity) => invoke('window:setOpacity', opacity),

    // File system
    getNotesPath: () => invoke('fs:getNotesPath'),
    setNotesPath: (newPath) => invoke('fs:setNotesPath', newPath),
    selectFolder: () => invoke('fs:selectFolder'),
    openMarkdownFile: () => invoke('fs:openMarkdownFile'),
    listNotes: () => invoke('fs:listNotes'),
    readFile: (filePath) => invoke('fs:readFile', filePath),
    writeFile: (filePath, content) => invoke('fs:writeFile', filePath, content),
    exportPdf: (options) => invoke('export:pdf', options),
    saveTextAs: (options) => invoke('export:saveText', options),
    openPath: (filePath) => invoke('shell:openPath', filePath),
    deleteFile: (filePath) => invoke('fs:deleteFile', filePath),
    renameFile: (oldPath, newPath) => invoke('fs:renameFile', oldPath, newPath),
    getAppConfig: () => invoke('fs:getAppConfig'),
    getLocaleInfo: () => invoke('app:getLocaleInfo'),
    saveAppConfig: (config) => invoke('fs:saveAppConfig', config),
    revealInExplorer: (filePath) => invoke('app:revealInExplorer', filePath),
    getPathForFile,

    // Notifications
    notify: (payload) => invoke('app:notify', payload),
    onFocusTab: (callback) => on<string>('app:focusTab', callback),

    // Right-click menu editing (no spelling suggestions: WebView2 keeps them in its own menu)
    editCommand,

    // System log
    log: (entry) => invoke('log:write', entry),
    revealLog: () => invoke('log:reveal'),

    // "Abrir con yanote"
    takeOpenTarget: () => invoke('app:takeOpenTarget'),
    onOpenTarget: (callback) => on('app:openTarget', callback),

    // File explorer side panel
    treeSelectFolder: (currentFolder) => invoke('tree:selectFolder', currentFolder),
    treeList: (dir) => invoke('tree:list', dir),
    treeGitStatus: (dir) => invoke('tree:gitStatus', dir),
    treeWatch: (root) => invoke('tree:watch', root),
    treeUnwatch: () => invoke('tree:unwatch'),
    onTreeChanged: (callback) => on('tree:changed', callback),
    claudeInstallInfo: () => invoke('claude:installInfo'),

    // Text to speech
    ttsSpeak: (request) => invoke('tts:speak', request),
    ttsStop: () => invoke('tts:stop'),
    onTtsEvent: (callback) => on('tts:event', callback),

    // Terminals
    termCreate: (options) => invoke('term:create', options),
    saveClipboardImage: () => invoke('clipboard:saveImage'),
    termWrite: (id, data) => send('term:write', id, data),
    termResize: (id, cols, rows) => send('term:resize', id, cols, rows),
    termKill: (id) => invoke('term:kill', id),
    onTermEvent: (callback) => on('term:event', callback),

    // Version & updates
    getAppVersion: () => invoke('app:getVersion'),
    newWindow: (folder) => invoke('app:newWindow', folder),
    getUpdateMode: () => invoke('update:getMode'),
    checkForUpdates: () => invoke('update:check'),
    acceptUpdate: () => invoke('update:accept'),
    installUpdate: () => invoke('update:install'),
    onUpdateEvent: (callback) => on('update:event', callback),

    // Claude chat
    claudeStart: (options) => invoke('claude:start', options),
    claudeSend: (id, payload) => invoke('claude:send', id, payload),
    claudeRespondPermission: (id, requestId, decision) => invoke('claude:respondPermission', id, requestId, decision),
    claudeInterrupt: (id) => invoke('claude:interrupt', id),
    claudeSetPermissionMode: (id, mode) => invoke('claude:setPermissionMode', id, mode),
    claudeSetModel: (id, model) => invoke('claude:setModel', id, model),
    claudeSetEffort: (id, level) => invoke('claude:setEffort', id, level),
    claudeStop: (id) => invoke('claude:stop', id),
    claudeUsage: (id) => invoke('claude:usage', id),
    claudeTitle: (id, description) => invoke('claude:title', id, description),
    claudeHistory: (sessionId, accountId) => invoke('claude:history', sessionId, accountId),
    claudeDefaults: (accountId, cwd) => invoke('claude:defaults', accountId, cwd),
    claudeAccounts: {
      list: () => invoke('claudeAccounts:list'),
      status: (id) => invoke('claudeAccounts:status', id),
      usage: (id, force) => invoke('claudeAccounts:usage', id, force),
      logout: (id) => invoke('claudeAccounts:logout', id),
      add: (name) => invoke('claudeAccounts:add', name),
      rename: (id, name) => invoke('claudeAccounts:rename', id, name),
      remove: (id) => invoke('claudeAccounts:remove', id),
      setActive: (id) => invoke('claudeAccounts:setActive', id),
      loginCommand: (id) => invoke('claudeAccounts:loginCommand', id),
      copySession: (sessionId, fromId, toId) => invoke('claudeAccounts:copySession', sessionId, fromId, toId),
    },
    onClaudeEvent: (callback) => on('claude:event', callback),

    // Codex
    codexStart: (options) => invoke('codex:start', options),
    codexSend: (id, payload) => invoke('codex:send', id, payload),
    codexInterrupt: (id) => invoke('codex:interrupt', id),
    codexSetPermissionMode: (id, mode) => invoke('codex:setPermissionMode', id, mode),
    codexSetModel: (id, model) => invoke('codex:setModel', id, model),
    codexSetEffort: (id, level) => invoke('codex:setEffort', id, level),
    codexStop: (id) => invoke('codex:stop', id),
    codexHistory: (sessionId, accountId) => invoke('codex:history', sessionId, accountId),
    codexAccounts: {
      list: () => invoke('codexAccounts:list'),
      status: (id) => invoke('codexAccounts:status', id),
      usage: (id, force) => invoke('codexAccounts:usage', id, force),
      logout: (id) => invoke('codexAccounts:logout', id),
      add: (name) => invoke('codexAccounts:add', name),
      rename: (id, name) => invoke('codexAccounts:rename', id, name),
      remove: (id) => invoke('codexAccounts:remove', id),
      setActive: (id) => invoke('codexAccounts:setActive', id),
      loginCommand: (id) => invoke('codexAccounts:loginCommand', id),
      copySession: (sessionId, fromId, toId) => invoke('codexAccounts:copySession', sessionId, fromId, toId),
    },
    codexLoginCommand: () => invoke('codex:loginCommand'),
    onCodexEvent: (callback) => on('codex:event', callback),

    // Antigravity
    agyStart: (options) => invoke('agy:start', options),
    agySend: (id, payload) => invoke('agy:send', id, payload),
    agyRespondPermission: (id, requestId, decision) => invoke('agy:respondPermission', id, requestId, decision),
    agyInterrupt: (id) => invoke('agy:interrupt', id),
    agySetPermissionMode: (id, mode) => invoke('agy:setPermissionMode', id, mode),
    agySetModel: (id, model) => invoke('agy:setModel', id, model),
    agySetEffort: (id, level) => invoke('agy:setEffort', id, level),
    agyStop: (id) => invoke('agy:stop', id),
    agyUsage: (id, force) => invoke('agy:usage', id, force),
    agyAccounts: {
      list: () => invoke('agyAccounts:list'),
      status: (id) => invoke('agyAccounts:status', id),
      logout: (id) => invoke('agyAccounts:logout', id),
      add: (name) => invoke('agyAccounts:add', name),
      rename: (id, name) => invoke('agyAccounts:rename', id, name),
      remove: (id) => invoke('agyAccounts:remove', id),
      setActive: (id) => invoke('agyAccounts:setActive', id),
      loginCommand: (id, tabId) => invoke('agyAccounts:loginCommand', id, tabId),
      copySession: (sessionId, fromId, toId) => invoke('agyAccounts:copySession', sessionId, fromId, toId),
    },
    onAgyEvent: (callback) => on('agy:event', callback),

    // Orca Mobile
    mobileStatus: () => invoke('mobile:status'),
    mobileSetEnabled: (enabled) => invoke('mobile:setEnabled', enabled),
    mobileCreatePairing: (address) => invoke('mobile:createPairing', address),
    mobileRevokeDevice: (id) => invoke('mobile:revokeDevice', id),
    mobilePublishTabs: (tabs) => send('mobile:publishTabs', tabs),
    mobilePublishChat: (tabId, snapshot) => send('mobile:publishChat', tabId, snapshot),
    mobilePublishNotes: (notes) => send('mobile:publishNotes', notes),
    mobileActionResult: (reqId, result) => send('mobile:actionResult', reqId, result),
    onMobileAction: (callback) => on('mobile:action', callback),
  } as DesktopAPI;
}

/** True inside the Wails window (its runtime script runs before the page's modules). */
export function isWailsRuntime(): boolean {
  return Boolean(w.go?.main?.App || w.runtime?.EventsOn);
}

export function installDesktopBridge(): void {
  try {
    if (window.yanoteAPI || !isWailsRuntime()) return;
    window.yanoteAPI = createApi();
    document.documentElement.dataset.desktop = 'wails';
  } catch (err) {
    console.error('[desktopBridge] install failed', err);
  }
}

installDesktopBridge();

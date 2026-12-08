export interface NoteFile {
  name: string;
  path: string;
  updatedAt: string;
  size: number;
}

export interface AppConfig {
  language?: import('../lib/i18n').LanguagePreference;
  notesPath: string;
  darkMode?: boolean;
  /** Window opacity 0.3–1 */
  opacity?: number;
  /** Notes left open last time; they reopen on the next start */
  openTabs?: SavedTab[];
  activeTabPath?: string | null;
  /** Position of the active tab in openTabs */
  activeTabIndex?: number;
  /** Extra Claude accounts and the one new chats use */
  claudeAccounts?: { id: string; name: string; configDir: string }[];
  activeClaudeAccount?: string;
  /** Extra Codex accounts (one CODEX_HOME each) and the one new Codex chats use */
  codexAccounts?: { id: string; name: string; configDir: string }[];
  activeCodexAccount?: string;
  /** Extra Antigravity accounts and the one new Antigravity chats use */
  agyAccounts?: { id: string; name: string; configDir: string }[];
  activeAgyAccount?: string;
  /** Saved ideas, newest first */
  ideas?: SavedIdea[];
  /** Windows notification when a Claude chat finishes or waits for you (default on) */
  notifyClaude?: boolean;
  /** Orca Mobile can reach the chat tabs over the local network (default off) */
  mobileRemoteEnabled?: boolean;
  /** History of opened files, newest first */
  recentFiles?: RecentFile[];
  /** File explorer side panel: shown, and its width in px */
  explorerOpen?: boolean;
  explorerWidth?: number;
  /** Explicitly browsed folder; null follows the active tab. */
  explorerFolder?: string | null;
}

export interface ExportResult {
  success: boolean;
  path?: string;
  /** The user closed the "Save as" dialog */
  canceled?: boolean;
  error?: string;
}

/** A tab remembered for the next start (entries without `kind` are notes, the old format) */
export type SavedTab =
  | { kind?: 'note'; path: string; title: string; isPinned?: boolean; content?: string; isDirty?: boolean }
  | { kind: 'scratch'; title: string; content: string; isPinned?: boolean }
  | { kind: 'terminal'; title: string; shell: TerminalShell; cwd?: string }
  | { kind: 'claude'; title: string; cwd?: string; sessionId?: string; accountId?: string; pins?: ChatPin[]; provider?: ChatProvider };

/** A text saved with right-click > "Guardar idea" */
export interface SavedIdea {
  id: string;
  text: string;
  /** Where it came from, e.g. the chat or note title */
  source?: string;
  /** Folder of that chat/note: a new chat from the idea starts there */
  cwd?: string;
  createdAt: number;
}

export interface ChatPin {
  id: string;
  text: string;
}

export interface RecentFile {
  path: string;
  name: string;
  /** epoch ms of the last time it was opened */
  openedAt: number;
}

export interface TabItem {
  id: string;
  title: string;
  path: string | null; // null if scratchpad
  content: string;
  isDirty?: boolean;
  isPinned?: boolean;
  /** 'markdown' (default), 'terminal' or 'claude' (chat with Claude Code) */
  kind?: TabKind;
  /** Shell used when kind === 'terminal' */
  shell?: TerminalShell;
  /** Starting folder of a terminal tab (folder of the note that was active when it was opened) */
  cwd?: string;
  /** Command typed into a new terminal right after it starts (e.g. Claude sign-in) */
  initialCommand?: string;
  /** Claude account a chat tab uses (kind === 'claude') */
  accountId?: string;
  /** Text a new chat starts with in its message box (not sent until the user sends it) */
  initialDraft?: string;
  /** Paragraphs pinned on top of a chat */
  chatPins?: ChatPin[];
  /** Claude Code session of a chat tab, to resume it after a restart */
  sessionId?: string;
  /** Agent behind a chat tab (kind === 'claude'); Claude when absent */
  provider?: ChatProvider;
  /** The user renamed the tab: the chat's topic no longer retitles it */
  customTitle?: boolean;
  /** Bumped when the note's text was replaced from outside the editor (saved from the phone) */
  revision?: number;
}

export type TabKind = 'markdown' | 'terminal' | 'claude';

export type ClaudePermissionMode = 'default' | 'acceptEdits' | 'plan' | 'auto' | 'bypassPermissions';

export interface ClaudeImageInput {
  /** base64 without the data: prefix */
  data: string;
  mediaType: string;
}

export interface ClaudeSlashCommand {
  name: string;
  description: string;
  argumentHint?: string;
}

/** A permission mode the agent offers (Antigravity reports its own list) */
export interface ChatModeInfo {
  id: string;
  name: string;
  description?: string;
}

/** Which agent a chat tab talks to */
export type ChatProvider = 'claude' | 'antigravity' | 'codex';

export type ClaudeEffortLevel = 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'ultra';

export interface ClaudeModelInfo {
  value: string;
  /** Wire id an alias resolves to (e.g. 'opus' -> 'claude-opus-5-5') */
  resolvedModel?: string;
  displayName: string;
  description?: string;
  supportsEffort?: boolean;
  supportedEffortLevels?: ClaudeEffortLevel[];
}

export interface ClaudePermissionRequest {
  requestId: string;
  toolName: string;
  input: Record<string, unknown>;
  toolUseId?: string;
  title?: string;
  blockedPath?: string;
  decisionReason?: string;
  canAlwaysAllow?: boolean;
}

export type ClaudeEvent =
  | { id: string; type: 'turn_started' }
  | { id: string; type: 'message'; message: Record<string, unknown> }
  | ({ id: string; type: 'permission' } & ClaudePermissionRequest)
  | { id: string; type: 'permission_cancelled'; requestId: string }
  | { id: string; type: 'capabilities'; commands: ClaudeSlashCommand[]; models: ClaudeModelInfo[]; modes?: ChatModeInfo[] }
  /** A user message replayed while a resumed session loads (Antigravity) */
  | { id: string; type: 'user_message'; text: string }
  | { id: string; type: 'applied_settings'; model: string | null; effort: ClaudeEffortLevel | null }
  | { id: string; type: 'stderr'; data: string }
  | { id: string; type: 'error'; error: string }
  | { id: string; type: 'exit' };

export interface ClaudePermissionDecision {
  behavior: 'allow' | 'deny';
  /** Also remember the CLI's suggested rule for the rest of the session */
  always?: boolean;
  updatedInput?: Record<string, unknown>;
  message?: string;
}

type ClaudeResult = Promise<{ success: boolean; error?: string }>;
export type TerminalShell = 'powershell' | 'cmd';

export type TermEvent =
  | { id: string; type: 'data'; data: string }
  | { id: string; type: 'exit'; exitCode: number };

export interface TreeEntry {
  name: string;
  path: string;
  isDir: boolean;
}

/** M modified · A added · D deleted · R renamed · ? untracked · U conflict */
export type GitFileCode = 'M' | 'A' | 'D' | 'R' | '?' | 'U';

export interface GitTreeStatus {
  success: boolean;
  repo: boolean;
  root?: string;
  branch?: string | null;
  status: Record<string, GitFileCode>;
}

export interface ClaudeInstallInfo {
  /** Executable chats start with */
  used: string | null;
  source: 'user' | 'bundled' | null;
  /** Found on PATH (the user's own install) */
  user: string | null;
  /** Copy shipped with yanote (Agent SDK) */
  bundled: string | null;
  version: string | null;
}

/** Several accounts of one agent (Claude, Codex): each one its own CLI sign-in */
export interface AgentAccountsApi {
    list: () => Promise<{ accounts: ClaudeAccount[]; activeId: string }>;
    status: (id: string) => Promise<ClaudeAccountStatus>;
    usage?: (id: string, force?: boolean) => Promise<ClaudeUsage>;
    /** Claude Code's own `auth logout` for that account (the main one: on the whole PC) */
    logout: (id: string) => Promise<{ success: boolean; error?: string }>;
    add: (name?: string) => Promise<ClaudeAccount>;
    rename: (id: string, name: string) => Promise<boolean>;
    remove: (id: string) => Promise<boolean>;
    setActive: (id: string) => Promise<boolean>;
    /** PowerShell line running Claude Code's own `auth login` for that account */
    /** `tabId`: the chat asking (Antigravity doesn't count it as another open chat) */
    loginCommand: (id: string, tabId?: string) => Promise<string | null>;
    /** Copies a conversation so another account can resume it */
    copySession: (sessionId: string, fromId: string, toId: string) => Promise<{ success: boolean; copied?: boolean; error?: string }>;
}

export interface DesktopAPI {
  getLocaleInfo?: () => Promise<import('../lib/i18n').LocaleInfo>;
  // Window controls
  minimize: () => Promise<void>;
  maximize: () => Promise<boolean>;
  close: () => Promise<void>;
  isMaximized: () => Promise<boolean>;
  /** Window opacity 0.3–1 (clamped by the main process); returns the applied value */
  setOpacity?: (opacity: number) => Promise<number>;

  // File system
  getNotesPath: () => Promise<string>;
  setNotesPath: (newPath: string) => Promise<{ success: boolean; path?: string; error?: string }>;
  selectFolder: () => Promise<string | null>;
  /** Native file picker (multi-select) for .md files; null when the user cancels */
  openMarkdownFile?: () => Promise<{
    files: { path: string; name: string; content: string }[];
    /** One "name: reason" entry per file that couldn't be read */
    errors: string[];
  } | null>;
  listNotes: () => Promise<{ success: boolean; notes: NoteFile[]; error?: string }>;
  readFile: (filePath: string) => Promise<{ success: boolean; content?: string; error?: string }>;
  writeFile: (filePath: string, content: string) => Promise<{ success: boolean; error?: string }>;
  /** Renders a full HTML document to a PDF chosen through "Save as" */
  exportPdf?: (options: { html: string; defaultName: string; defaultDir?: string }) => Promise<ExportResult>;
  /** Saves text through "Save as" (Markdown unless ext says otherwise) */
  saveTextAs?: (options: { content: string; defaultName: string; ext?: string; filterName?: string; defaultDir?: string }) => Promise<ExportResult>;
  /** Opens a file with the system's default app */
  openPath?: (filePath: string) => Promise<string>;
  deleteFile: (filePath: string) => Promise<{ success: boolean; error?: string }>;
  renameFile: (oldPath: string, newPath: string) => Promise<{ success: boolean; error?: string }>;
  getAppConfig: () => Promise<AppConfig>;
  saveAppConfig: (config: Partial<AppConfig>) => Promise<AppConfig>;
  revealInExplorer: (filePath?: string) => Promise<{ success: boolean; error?: string }>;


  // File explorer side panel
  /** Picks a browsing folder without changing the notes save location. */
  treeSelectFolder?: (currentFolder?: string) => Promise<string | null>;
  treeList?: (dir: string) => Promise<{ success: boolean; entries: TreeEntry[]; error?: string }>;
  treeGitStatus?: (dir: string) => Promise<GitTreeStatus>;
  /** Watches `root` recursively (replaces the previous root); changes arrive through onTreeChanged */
  treeWatch?: (root: string) => Promise<{ success: boolean; error?: string }>;
  treeUnwatch?: () => Promise<boolean>;
  onTreeChanged?: (callback: (change: { root: string; dirs: string[]; git: boolean }) => void) => () => void;
  /** Claude Code executable yanote uses, where it is and its version */
  claudeInstallInfo?: () => Promise<ClaudeInstallInfo>;

  // Text to speech (native fallback)
  ttsSpeak?: (request: TtsSpeakRequest) => Promise<{ success: boolean; error?: string }>;
  ttsStop?: () => Promise<boolean>;
  onTtsEvent?: (callback: (event: TtsEvent) => void) => () => void;

  // Integrated terminals
  termCreate?: (options: { id: string; shell: TerminalShell; cols: number; rows: number; cwd?: string; initialCommand?: string }) => Promise<{ success: boolean; reused?: boolean; error?: string }>;
  termWrite?: (id: string, data: string) => void;
  termResize?: (id: string, cols: number, rows: number) => void;
  termKill?: (id: string) => Promise<boolean>;
  onTermEvent?: (callback: (event: TermEvent) => void) => () => void;
  // App version & updates
  getAppVersion?: () => Promise<string>;
  /** Opens another yanote window (another project); `folder` becomes its working folder */
  newWindow?: (folder?: string) => Promise<boolean>;
  getUpdateMode?: () => Promise<UpdateMode>;
  /** Manual check; the result arrives as update events */
  checkForUpdates?: () => Promise<{ success: boolean; mode?: UpdateMode; error?: string }>;
  /** Installed: start the download. Portable: open the download page. */
  acceptUpdate?: () => Promise<{ success: boolean; opened?: boolean; error?: string }>;
  /** Restart into the downloaded version */
  installUpdate?: () => Promise<boolean>;
  onUpdateEvent?: (callback: (event: UpdateEvent) => void) => () => void;
  /** `skipIfFocused`: don't show it if the yanote window has focus (you're already looking at that chat) */
  notify?: (payload: { title: string; body?: string; tabId?: string; skipIfFocused?: boolean }) => Promise<boolean>;
  onFocusTab?: (callback: (tabId: string) => void) => () => void;
  /** Editing command for the app's right-click menu, run on the focused field / page selection */
  editCommand?: (command: import('../lib/contextMenu').EditCommand) => Promise<boolean>;
  replaceMisspelling?: (requestId: number, suggestion: string) => Promise<boolean>;
  onSpellingContext?: (callback: (context: { requestId: number; x: number; y: number; word: string; suggestions: string[] }) => void) => () => void;
  /** Writes an entry to the system log (yanote.log, shared with the main process) */
  log?: (entry: { level: 'error' | 'warn' | 'info'; scope: string; message: string; stack?: string; context?: Record<string, unknown> }) => Promise<boolean>;
  /** Shows yanote.log in Explorer */
  revealLog?: () => Promise<void>;
  /** Disk path of a dropped File, or null when it has none (async in the Go/Wails build) */
  getPathForFile?: (file: File) => string | null | Promise<string | null>;
  // "Abrir con yanote" (Explorer context menu / command line)
  takeOpenTarget?: () => Promise<OpenTarget | null>;
  onOpenTarget?: (callback: (target: OpenTarget) => void) => () => void;

  // Claude chat sessions (Agent SDK)
  claudeStart?: (options: { id: string; cwd?: string; resume?: string; permissionMode?: ClaudePermissionMode; model?: string; accountId?: string }) => Promise<{ success: boolean; reused?: boolean; error?: string; executable?: string; source?: 'user' | 'bundled' | 'sdk'; cwd?: string }>;
  claudeSend?: (id: string, payload: { text: string; images?: ClaudeImageInput[] }) => ClaudeResult;
  claudeRespondPermission?: (id: string, requestId: string, decision: ClaudePermissionDecision) => Promise<boolean>;
  claudeInterrupt?: (id: string) => ClaudeResult;
  claudeSetPermissionMode?: (id: string, mode: ClaudePermissionMode) => ClaudeResult;
  claudeSetModel?: (id: string, model: string | null) => ClaudeResult;
  /** null returns to the model's default effort */
  claudeSetEffort?: (id: string, level: ClaudeEffortLevel | null) => ClaudeResult;
  claudeStop?: (id: string) => Promise<boolean>;
  /** Plan usage (5-hour / weekly windows, like /usage) through a live chat session */
  claudeUsage?: (id?: string) => Promise<ClaudeUsage>;
  /** Short title for the chat's topic, generated by Claude Code (generate_session_title) */
  claudeTitle?: (id: string, description: string) => Promise<string | null>;
  /** Earlier messages of a saved conversation (to show them again after a restart) */
  claudeHistory?: (sessionId: string, accountId?: string) => Promise<Record<string, unknown>[]>;
  /** Model and effort from Claude Code's settings for that account/folder */
  claudeDefaults?: (accountId?: string, cwd?: string) => Promise<import('../lib/claudeChat').ClaudeDefaults>;
  /** Several Claude accounts (each one its own Claude Code sign-in) */
  claudeAccounts?: AgentAccountsApi;
  /** Several Codex accounts (each one its own CODEX_HOME sign-in); same shape as claudeAccounts */
  codexAccounts?: AgentAccountsApi;
  /** Several Antigravity (Google) accounts: one sign-in per PC, swapped when the account changes */
  agyAccounts?: AgentAccountsApi;
  onClaudeEvent?: (callback: (event: ClaudeEvent) => void) => () => void;

  // Codex SDK chat — same renderer events as Claude
  codexStart?: (options: { id: string; cwd?: string; resume?: string; permissionMode?: string; model?: string; accountId?: string }) => Promise<{ success: boolean; reused?: boolean; error?: string; executable?: string; source?: 'user' | 'bundled' | 'sdk'; cwd?: string }>;
  codexSend?: (id: string, payload: { text: string; images?: ClaudeImageInput[] }) => ClaudeResult;
  codexInterrupt?: (id: string) => ClaudeResult;
  codexSetPermissionMode?: (id: string, mode: string) => ClaudeResult;
  codexSetModel?: (id: string, model: string | null) => ClaudeResult;
  codexSetEffort?: (id: string, level: ClaudeEffortLevel | null) => ClaudeResult;
  codexStop?: (id: string) => Promise<boolean>;
  codexHistory?: (sessionId: string, accountId?: string) => Promise<Record<string, unknown>[]>;
  codexLoginCommand?: () => Promise<string>;
  onCodexEvent?: (callback: (event: ClaudeEvent) => void) => () => void;

  // Antigravity CLI (Gemini) chat over ACP — same events as Claude
  agyStart?: (options: { id: string; cwd?: string; resume?: string; permissionMode?: string; model?: string; accountId?: string }) => Promise<{ success: boolean; reused?: boolean; error?: string; executable?: string; source?: 'user' | 'bundled' | 'sdk'; cwd?: string }>;
  agySend?: (id: string, payload: { text: string; images?: ClaudeImageInput[] }) => ClaudeResult;
  agyRespondPermission?: (id: string, requestId: string, decision: ClaudePermissionDecision) => Promise<boolean>;
  agyInterrupt?: (id: string) => ClaudeResult;
  agySetPermissionMode?: (id: string, mode: string) => ClaudeResult;
  agySetModel?: (id: string, model: string | null) => ClaudeResult;
  agySetEffort?: (id: string, level: ClaudeEffortLevel | null) => ClaudeResult;
  agyStop?: (id: string) => Promise<boolean>;
  /** Actual account quotas from Antigravity's built-in /usage command. */
  agyUsage?: (id: string, force?: boolean) => Promise<AntigravityUsage>;
  onAgyEvent?: (callback: (event: ClaudeEvent) => void) => () => void;
  /** Saves the clipboard image as a temp PNG and returns its path; null when there is no image */
  saveClipboardImage?: () => Promise<string | null>;

  /* Orca Mobile: the phone reads and writes the chat tabs */
  mobileStatus?: () => Promise<MobileRemoteStatus>;
  mobileSetEnabled?: (enabled: boolean) => Promise<MobileRemoteStatus>;
  mobileCreatePairing?: (address?: string) => Promise<MobilePairing>;
  mobileRevokeDevice?: (id: string) => Promise<boolean>;
  mobilePublishTabs?: (tabs: MobileChatTab[]) => void;
  mobilePublishChat?: (tabId: string, snapshot: MobileChatSnapshot) => void;
  mobilePublishNotes?: (notes: MobileOpenNote[]) => void;
  mobileActionResult?: (reqId: number, result: { success: boolean; error?: string }) => void;
  onMobileAction?: (callback: (action: MobileAction) => void) => () => void;
}

export interface MobileRemoteDevice {
  id: string;
  name: string;
  createdAt: number;
  lastSeenAt: number | null;
  connected: boolean;
}

export interface MobileRemoteStatus {
  enabled: boolean;
  running: boolean;
  port: number;
  error: string | null;
  addresses: { name: string; address: string; kind: 'lan' | 'tailscale' | 'other' }[];
  devices: MobileRemoteDevice[];
}

export interface MobilePairing {
  success: boolean;
  error?: string;
  url?: string;
  qrDataUrl?: string | null;
  endpoint?: string;
}

export interface MobileChatTab {
  tabId: string;
  title: string;
  provider: ChatProvider;
  active: boolean;
}

/** A chat item trimmed for the phone (no images, long tool output cut) */
export type MobileChatItem =
  | { kind: 'user'; id: string; text: string; imageCount: number }
  | { kind: 'text' | 'thinking'; id: string; text: string; streaming: boolean }
  | { kind: 'tool'; id: string; name: string; summary: string; result?: string; isError?: boolean; done: boolean }
  | { kind: 'permission'; id: string; toolName: string; title?: string; summary: string; status: 'pending' | 'allowed' | 'denied' | 'cancelled' }
  | { kind: 'result'; id: string; isError: boolean; durationMs: number }
  | { kind: 'notice'; id: string; text: string; tone: 'info' | 'error' };

export interface MobileChatSnapshot {
  items: MobileChatItem[];
  meta: { running: boolean; ended: boolean; starting: boolean; model?: string };
}

/** A note tab open in yanote, as the phone sees it */
export interface MobileOpenNote {
  path: string;
  title: string;
  isDirty: boolean;
}

/** A note in the notes folder, as the phone lists it */
export interface MobileNoteFile {
  path: string;
  name: string;
  folder: string;
  mtime: number;
  size: number;
  open: boolean;
  dirty: boolean;
}

export type MobileAction =
  | { reqId: number; type: 'send'; tabId: string; text: string }
  | { reqId: number; type: 'decide'; tabId: string; requestId: string; behavior: 'allow' | 'deny' }
  | { reqId: number; type: 'interrupt'; tabId: string }
  /** A note was saved from the phone: its open tab shows the new text */
  | { reqId: number; type: 'noteSaved'; path: string; content: string };

/** One plan window from /usage: percent used (0-100) and when it resets (ISO) */
export interface ClaudeUsageWindow {
  percent: number;
  resetsAt: string | null;
}

export interface ClaudeUsage {
  success: boolean;
  error?: string;
  /** false for API keys / providers without plan limits */
  available?: boolean;
  plan?: string | null;
  fiveHour?: ClaudeUsageWindow | null;
  weekly?: ClaudeUsageWindow | null;
}

export interface AntigravityUsage extends ClaudeUsage {
  model?: string | null;
  group?: string | null;
  stale?: boolean;
}

export interface ClaudeAccount {
  id: string;
  name: string;
  /** null = Claude Code's normal folder */
  configDir: string | null;
  isDefault: boolean;
}

export interface ClaudeAccountStatus {
  success: boolean;
  error?: string;
  loggedIn?: boolean;
  email?: string | null;
  plan?: string | null;
  method?: string | null;
}

export type UpdateMode = 'auto' | 'portable' | 'disabled';

/** What "Abrir con yanote" asked to open */
export interface OpenTarget {
  type: 'folder' | 'file';
  path: string;
}

export type UpdateEvent =
  | { type: 'available'; mode: UpdateMode; version: string; currentVersion: string; notes: string; url: string }
  | { type: 'none'; currentVersion: string }
  | { type: 'progress'; percent: number; transferred?: number; total?: number }
  | { type: 'downloaded'; version: string }
  | { type: 'error'; error: string };

export interface TtsSpeakRequest {
  language?: import('../lib/i18n').Language;
  id: number;
  segments: string[];
  /** Absolute index of the first segment, echoed back in progress events. */
  start: number;
  rate: number;
}

export type TtsEvent =
  | { id: number; type: 'segment'; index: number }
  | { id: number; type: 'end' }
  | { id: number; type: 'error'; message: string };

declare global {
  interface Window {
    yanoteAPI?: DesktopAPI;
  }
}

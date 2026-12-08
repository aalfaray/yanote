import type { ChatProvider, ClaudeEffortLevel, ClaudePermissionMode } from '../types/desktop';
import { logError } from './logger';

/**
 * Claude chat choices remembered across chats (localStorage): the last permission mode and model,
 * and the effort picked per model. A failure only means the choice isn't remembered: it is logged
 * and the defaults are used.
 */

const PERMISSION_MODES: readonly ClaudePermissionMode[] = ['default', 'acceptEdits', 'plan', 'auto', 'bypassPermissions'];
const EFFORT_STORAGE_KEY = 'yanote.claude.effortByModel';
const PREFS_STORAGE_KEY = 'yanote.claude.chatPrefs';

/**
 * Mode every new chat starts in: full access, the agent works without asking (user decision
 * 2026-12-08). Antigravity's "full-access" is yanote's own mode (internal/agy): its Auto mode
 * plus every remaining permission approved at once. The picker can still lower it per chat.
 */
export const DEFAULT_CHAT_MODE: Record<ChatProvider, string> = {
  claude: 'bypassPermissions',
  codex: 'danger-full-access',
  antigravity: 'full-access',
};

/** Last model picked in a chat (new chats start with it) and other chat choices. */
export interface ChatPrefs {
  mode?: ClaudePermissionMode;
  /** '' = Claude Code's default model */
  model?: string;
  /** When a chat hits its usage limit, continue with another signed-in account that has quota (default off: the user opts in) */
  autoSwitchAccount?: boolean;
}

export const isPermissionMode = (value: unknown): value is ClaudePermissionMode =>
  typeof value === 'string' && (PERMISSION_MODES as readonly string[]).includes(value);

/** Effort chosen per model ('' = the model's default). */
export function loadEffortByModel(): Record<string, ClaudeEffortLevel> {
  try {
    const raw = localStorage.getItem(EFFORT_STORAGE_KEY);
    const parsed = raw ? JSON.parse(raw) : {};
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch (err) {
    logError('claudeChatPrefs.loadEffortByModel', err);
    return {};
  }
}

export function saveEffortByModel(map: Record<string, ClaudeEffortLevel>): void {
  try {
    localStorage.setItem(EFFORT_STORAGE_KEY, JSON.stringify(map));
  } catch (err) {
    logError('claudeChatPrefs.saveEffortByModel', err);
  }
}

export function loadChatPrefs(): ChatPrefs {
  try {
    const parsed = JSON.parse(localStorage.getItem(PREFS_STORAGE_KEY) || '{}');
    const prefs: ChatPrefs = {};
    if (parsed && isPermissionMode(parsed.mode)) prefs.mode = parsed.mode;
    if (parsed && typeof parsed.model === 'string') prefs.model = parsed.model;
    if (parsed && typeof parsed.autoSwitchAccount === 'boolean') prefs.autoSwitchAccount = parsed.autoSwitchAccount;
    return prefs;
  } catch (err) {
    logError('claudeChatPrefs.loadChatPrefs', err);
    return {};
  }
}

export function saveChatPrefs(partial: ChatPrefs): void {
  try {
    localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify({ ...loadChatPrefs(), ...partial }));
  } catch (err) {
    logError('claudeChatPrefs.saveChatPrefs', err, { partial });
  }
}

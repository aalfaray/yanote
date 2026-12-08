import { t } from './i18n';
import type { ChatProvider, ClaudeEffortLevel, ClaudeEvent, ClaudeImageInput, ClaudePermissionDecision, DesktopAPI } from '../types/desktop';

type Result = Promise<{ success: boolean; error?: string }>;

/**
 * What a chat tab needs from its agent. Each backend adapts its provider's SDK or
 * protocol to the same event shapes, so one chat view serves all providers.
 */

export interface ChatBackend {
  provider: ChatProvider;
  /** Name shown to the user */

  label: string;
  /** Product it runs on (for the exported transcript) */

  source: string;
  /** Command that signs in, typed into a terminal tab */

  loginCommand: string;
  start: (options: { id: string; cwd?: string; resume?: string; permissionMode?: string; model?: string; accountId?: string }) => Promise<{ success: boolean; error?: string; executable?: string; source?: 'user' | 'bundled' | 'sdk'; cwd?: string }>;
  send: (id: string, payload: { text: string; images?: ClaudeImageInput[] }) => Result;
  respondPermission: (id: string, requestId: string, decision: ClaudePermissionDecision) => Promise<boolean> | undefined;
  interrupt: (id: string) => Result | undefined;
  setPermissionMode: (id: string, mode: string) => Result | undefined;
  setModel: (id: string, model: string | null) => Result | undefined;
  setEffort: (id: string, level: ClaudeEffortLevel | null) => Result | undefined;
  stop: (id: string) => Promise<boolean> | undefined;
  onEvent: (callback: (event: ClaudeEvent) => void) => (() => void) | undefined;
}

const unsupported = () => Promise.resolve({ success: false, error: t("Esta versión de yanote no permite enviar mensajes a este chat") });

export const PROVIDER_LABELS: Record<ChatProvider, string> = { claude: 'Claude', antigravity: 'Antigravity', codex: 'Codex' };

/** The backend for a provider, or null outside the desktop app / when the build lacks it. */

export function getChatBackend(api: DesktopAPI | undefined, provider: ChatProvider = 'claude'): ChatBackend | null {
  if (!api) return null;
  if (provider === 'codex') {
    if (!api.codexStart) return null;
    return {
      provider,
      label: 'Codex',
      source: 'Codex SDK',
      loginCommand: 'codex login',
      start: (o) => api.codexStart!(o),
      send: (id, p) => api.codexSend ? api.codexSend(id, p) : unsupported(),
      respondPermission: () => undefined,
      interrupt: (id) => api.codexInterrupt?.(id),
      setPermissionMode: (id, m) => api.codexSetPermissionMode?.(id, m),
      setModel: (id, m) => api.codexSetModel?.(id, m),
      setEffort: (id, l) => api.codexSetEffort?.(id, l),
      stop: (id) => api.codexStop?.(id),
      onEvent: (cb) => api.onCodexEvent?.(cb),
    };
  }
  if (provider === 'antigravity') {
    if (!api.agyStart) return null;
    return {
      provider,
      label: 'Antigravity',
      source: 'Antigravity CLI',
      loginCommand: 'agy',
      start: (o) => api.agyStart!(o),
      send: (id, p) => (api.agySend ? api.agySend(id, p) : unsupported()),
      respondPermission: (id, r, d) => api.agyRespondPermission?.(id, r, d),
      interrupt: (id) => api.agyInterrupt?.(id),
      setPermissionMode: (id, m) => api.agySetPermissionMode?.(id, m),
      setModel: (id, m) => api.agySetModel?.(id, m),
      setEffort: (id, l) => api.agySetEffort?.(id, l),
      stop: (id) => api.agyStop?.(id),
      onEvent: (cb) => api.onAgyEvent?.(cb),
    };
  }
  if (!api.claudeStart) return null;
  return {
    provider: 'claude',
    label: 'Claude',
    source: 'Claude Code',
    loginCommand: 'claude auth login',
    start: (o) => api.claudeStart!(o as Parameters<NonNullable<DesktopAPI['claudeStart']>>[0]),
    send: (id, p) => (api.claudeSend ? api.claudeSend(id, p) : unsupported()),
    respondPermission: (id, r, d) => api.claudeRespondPermission?.(id, r, d),
    interrupt: (id) => api.claudeInterrupt?.(id),
    setPermissionMode: (id, m) => api.claudeSetPermissionMode?.(id, m as never),
    setModel: (id, m) => api.claudeSetModel?.(id, m),
    setEffort: (id, l) => api.claudeSetEffort?.(id, l),
    stop: (id) => api.claudeStop?.(id),
    onEvent: (cb) => api.onClaudeEvent?.(cb),
  };
}

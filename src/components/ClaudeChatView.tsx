import { t, useLanguage, getLanguage } from '../lib/i18n';
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import {
  ArrowUp,
  Square,
  ChevronRight,
  Check,
  X,
  ShieldCheck,
  Brain,
  Loader2,
  ImagePlus,
  RotateCcw,
  Volume2,
  Copy,
  CircleAlert,
  ListTodo,
  ClipboardCopy,
  Download,
  UserRound,
  ChevronDown,
} from 'lucide-react';
import { AgentLogo } from './ui/AgentLogo';
import type { ChatPin, ChatProvider, ClaudeEffortLevel, ClaudeImageInput, ClaudePermissionMode, ClaudePermissionRequest } from '../types/desktop';
import { getChatBackend, PROVIDER_LABELS } from '../lib/chatBackends';
import { claudeTitle, topicFromMessage } from '../lib/chatTitle';
import { DEFAULT_CHAT_MODE, loadChatPrefs, saveChatPrefs, loadEffortByModel, saveEffortByModel } from '../lib/claudeChatPrefs';
import { copyText } from '../lib/clipboard';
import { logError } from '../lib/logger';
import { pickAccountWithQuota } from '../lib/claudeUsage';
import {
  chatReducer,
  initialChatState,
  topLevelItems,
  childItems,
  pendingPermissions,
  toolSummary,
  matchCommands,
  formatTokens,
  chatToMarkdown,
  activeModelInfo,
  inheritedEffort,
  modelOptionLabel,
  type ClaudeDefaults,
  effortLevelsFor,
  EFFORT_LABELS,
  modelLabel,
  type ChatItem,
} from '../lib/claudeChat';
import { markdownToSegments } from '../lib/speechText';
import { useReadAloudRequests } from '../hooks/useReadAloudRequests';
import { useSpeech } from '../hooks/useSpeech';
import { SpeechPlayerBar } from './SpeechControls';
import { DismissButton } from './ui/DismissButton';
import { Select } from './ui/Select';
import { ClaudeAccountMenu } from './ClaudeAccountMenu';
import { LoadingSkeleton } from './ui/Skeleton';
import { PinnedStrip } from './ChatPinnedStrip';
import { reportAgent, deriveFileActivity } from '../lib/agentActivity';
import { useDraftHistory } from '../hooks/useDraftHistory';
import { publishMobileChat, registerMobileChat, toMobileItems } from '../lib/mobileMirror';

interface ClaudeChatViewProps {
  tabId: string;
  cwd?: string;
  isActive: boolean;
  /** Called once Claude reports its session id (used to resume after a restart) */

  onSessionId?: (sessionId: string) => void;
  /** Title for the tab from the chat's topic (first message; Claude refines it) */
  onTopic?: (title: string) => void;
  resumeSessionId?: string;
  /** Opens Claude Code's own sign-in (`claude auth login`) for that account */

  onLogin?: (account: { id: string; name: string }) => void;
  /** Claude account this chat uses (see ClaudeAccountMenu); the main one when missing */

  accountId?: string;
  /** The user moved this chat to another account */

  onAccountChange?: (accountId: string) => void;
  /** Text already typed in the message box when the chat opens (e.g. sent from another chat); not sent automatically */

  initialDraft?: string;
  /** Paragraphs pinned on top of this chat (right-click > "Fijar en este chat") */

  pins?: ChatPin[];
  onUnpin?: (pinId: string) => void;
  /** Agent behind this chat: Claude Code (default), Codex SDK or Antigravity CLI */

  provider?: ChatProvider;
}

const getModes = () => [
  { value: 'default', label: t("Preguntar"), hint: t("Pide permiso antes de editar o ejecutar") },
  { value: 'acceptEdits', label: t("Aceptar ediciones"), hint: t("Edita archivos sin preguntar; pide permiso para comandos") },
  { value: 'plan', label: t("Planificar"), hint: t("Solo lee y propone un plan, sin cambiar nada") },
  { value: 'auto', label: 'Auto', hint: t("Un clasificador aprueba o rechaza cada acción") },
  { value: 'bypassPermissions', label: t("Acceso total"), hint: t("Sin ninguna confirmación (peligroso)") },
];

const btn =
  'inline-flex items-center justify-center gap-1 border border-border rounded-md font-semibold text-[11px] shadow-sm active:shadow-none cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed transition';
const card = 'border border-border rounded-md bg-card dark:bg-muted shadow-sm';

/* ---------------------------------- Markdown --------------------------------- */

const Markdown: React.FC<{ text: string }> = React.memo(({ text }) => (
  <div className="claude-md text-[13px] leading-relaxed break-words">
    <ReactMarkdown
      remarkPlugins={[remarkGfm]}
      components={{
        a: ({ href, children }) => (
          <a href={href} target="_blank" rel="noreferrer" className="underline decoration-1 decoration-ring font-medium">
            {children}
          </a>
        ),
        pre: ({ children }) => <CodeBlock>{children}</CodeBlock>,
      }}
    >
      {text}
    </ReactMarkdown>
  </div>
));

const CodeBlock: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  useLanguage();
  const ref = useRef<HTMLPreElement>(null);
  const [copied, setCopied] = useState(false);
  return (
    <div className="relative group my-2">
      <pre ref={ref} className="overflow-x-auto text-[12px] p-2.5 rounded-md border border-border bg-muted dark:bg-background">
        {children}
      </pre>
      <button
        type="button"
        title={t("Copiar código")}
        onClick={() => {
          void copyText(ref.current?.innerText ?? '', 'ClaudeChatView.copyCode');
          setCopied(true);
          setTimeout(() => setCopied(false), 1200);
        }}
        className={`${btn} absolute top-1.5 right-1.5 h-6 w-6 bg-card dark:bg-muted opacity-0 group-hover:opacity-100 focus:opacity-100`}
      >
        {copied ? <Check size={12} strokeWidth={1.75} /> : <Copy size={12} strokeWidth={1.75} />}
      </button>
    </div>
  );
};

/* ---------------------------------- Tools ----------------------------------- */

const Pre: React.FC<{ text: string; tone?: 'plain' | 'error'; max?: number }> = ({ text, tone = 'plain', max = 4000 }) => { useLanguage(); return (
  <pre
    className={`overflow-auto max-h-72 whitespace-pre-wrap break-words text-[11.5px] p-2 rounded-md border border-border/30 dark:border-border ${
      tone === 'error' ? 'bg-destructive/10 text-destructive' : 'bg-muted dark:bg-background'
    }`}
  >
    {text.length > max ? t("{0}\n… ({1} caracteres más)", [text.slice(0, max), text.length - max]) : text}
  </pre>
); };

const Diff: React.FC<{ oldText: string; newText: string }> = ({ oldText, newText }) => { useLanguage(); return (
  <pre className="overflow-auto max-h-72 text-[11.5px] rounded-md border border-border/30 dark:border-border bg-muted dark:bg-background">
    {oldText.split('\n').map((l, i) => (
      <div key={`o${i}`} className="px-2 bg-destructive/10 text-destructive whitespace-pre-wrap break-words">
        - {l}
      </div>
    ))}
    {newText.split('\n').map((l, i) => (
      <div key={`n${i}`} className="px-2 bg-success/15 text-success whitespace-pre-wrap break-words">
        + {l}
      </div>
    ))}
  </pre>
); };

type Todo = { content?: string; activeForm?: string; status?: string };

const TodoList: React.FC<{ todos: Todo[] }> = ({ todos }) => { useLanguage(); return (
  <ul className="space-y-1 text-[12px]">
    {todos.map((t, i) => (
      <li key={i} className="flex items-start gap-1.5">
        <span
          className={`mt-[2px] h-3.5 w-3.5 shrink-0 border border-border dark:border-border rounded-sm flex items-center justify-center ${
            t.status === 'completed' ? 'bg-success/15' : t.status === 'in_progress' ? 'bg-accent' : 'bg-card dark:bg-muted'
          }`}
        >
          {t.status === 'completed' && <Check size={9} strokeWidth={4} className="text-foreground" />}
        </span>
        <span className={t.status === 'completed' ? 'line-through opacity-60' : t.status === 'in_progress' ? 'font-semibold' : ''}>
          {t.status === 'in_progress' ? t.activeForm || t.content : t.content}
        </span>
      </li>
    ))}
  </ul>
); };

/** Body of a tool call, shaped per tool like Claude Code's own renderers. */

const ToolDetails: React.FC<{ name: string; input: Record<string, unknown>; result?: { text: string; isError: boolean } }> = ({ name, input, result }) => {
  useLanguage();
  const s = (k: string) => (typeof input[k] === 'string' ? (input[k] as string) : '');
  let body: React.ReactNode;
  if (name === 'Bash' || name === 'PowerShell') {
    body = <Pre text={`$ ${s('command')}`} />;
  } else if (name === 'Edit') {
    body = <Diff oldText={s('old_string')} newText={s('new_string')} />;
  } else if (name === 'MultiEdit' && Array.isArray(input.edits)) {
    body = (input.edits as { old_string?: string; new_string?: string }[]).map((e, i) => (
      <Diff key={i} oldText={e.old_string || ''} newText={e.new_string || ''} />
    ));
  } else if (name === 'Write') {
    body = <Pre text={s('content')} />;
  } else if (name === 'Read' || name === 'Glob' || name === 'Grep' || name === 'WebFetch' || name === 'WebSearch') {
    body = null;
  } else {
    body = Object.keys(input).length ? <Pre text={JSON.stringify(input, null, 2)} /> : null;
  }
  const path = s('file_path') || s('notebook_path') || s('path');
  return (
    <div className="space-y-1.5">
      {path && <div className="text-[11px] font-mono opacity-70 break-all">{path}</div>}
      {body}
      {result && result.text && name !== 'Edit' && name !== 'Write' && <Pre text={result.text} tone={result.isError ? 'error' : 'plain'} />}
      {result && result.isError && (name === 'Edit' || name === 'Write') && <Pre text={result.text} tone="error" />}
    </div>
  );
};

const ToolCard: React.FC<{ item: Extract<ChatItem, { kind: 'tool' }>; all: ChatItem[]; running: boolean }> = ({ item, all, running }) => {
  useLanguage();
  const [open, setOpen] = useState(false);
  const summary = toolSummary(item.name, item.input);
  const done = Boolean(item.result);
  const failed = item.result?.isError;
  const children = item.name === 'Task' || item.name === 'Agent' ? childItems(all, item.id) : [];

  if (item.name === 'TodoWrite' && Array.isArray(item.input.todos)) {
    return (
      <div className={`${card} p-2`}>
        <div className="flex items-center gap-1.5 text-[11px] font-semibold mb-1.5">
          <ListTodo size={13} strokeWidth={1.75} /> {' '}{t("Tareas")}</div>
        <TodoList todos={item.input.todos as Todo[]} />
      </div>
    );
  }

  return (
    <div className={`${card} overflow-hidden`}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="w-full flex items-center gap-1.5 px-2 py-1.5 text-left hover:bg-accent dark:hover:bg-muted cursor-pointer"
      >
        <span
          className={`h-2.5 w-2.5 shrink-0 rounded-full border border-border ${
            failed ? 'bg-destructive' : done ? 'bg-success/15' : running ? 'bg-accent animate-pulse' : 'bg-zinc-300'
          }`}
        />
        <span className="text-[11px] font-semibold shrink-0">{item.name.replace(/^mcp__/, '')}</span>
        <span className="text-[11px] font-mono opacity-70 truncate min-w-0 flex-1">{summary}</span>
        {children.length > 0 && <span className="text-[10px] font-semibold opacity-60 shrink-0">{children.filter((c) => c.kind === 'tool').length} {' '}{t("pasos")}</span>}
        <ChevronRight size={13} strokeWidth={1.75} className={`shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>
      {open && (
        <div className="px-2 pb-2 pt-0.5 border-t border-border/10 dark:border-border space-y-1.5">
          {children.length > 0 && (
            <ul className="text-[11px] font-mono space-y-0.5 opacity-80">
              {children
                .filter((c): c is Extract<ChatItem, { kind: 'tool' }> => c.kind === 'tool')
                .map((c) => (
                  <li key={c.id} className="truncate">
                    {c.result ? (c.result.isError ? '✗' : '✓') : '…'} {c.name} {toolSummary(c.name, c.input)}
                  </li>
                ))}
            </ul>
          )}
          <ToolDetails name={item.name} input={item.input} result={item.result} />
        </div>
      )}
    </div>
  );
};

/* ------------------------------ Permission prompts ------------------------------ */

type Question = { question: string; header?: string; multiSelect?: boolean; options: { label: string; description?: string }[] };

const QuestionPrompt: React.FC<{ request: ClaudePermissionRequest; onAnswer: (answers: Record<string, string>) => void; onDeny: () => void }> = ({
  request,
  onAnswer,
  onDeny,
}) => {
  useLanguage();
  const questions = (Array.isArray(request.input.questions) ? request.input.questions : []) as Question[];
  const [picked, setPicked] = useState<Record<string, string[]>>({});
  const [other, setOther] = useState<Record<string, string>>({});
  const complete = questions.every((q) => (picked[q.question]?.length ?? 0) > 0 || other[q.question]?.trim());
  return (
    <div className="space-y-3">
      {questions.map((q) => (
        <div key={q.question}>
          {q.header && <div className="text-[10px] font-semibold uppercase opacity-60">{q.header}</div>}
          <div className="text-[12.5px] font-semibold mb-1.5">{q.question}</div>
          <div className="space-y-1">
            {q.options.map((o) => {
              const on = picked[q.question]?.includes(o.label);
              return (
                <button
                  key={o.label}
                  type="button"
                  onClick={() =>
                    setPicked((p) => {
                      const cur = p[q.question] || [];
                      const next = q.multiSelect ? (on ? cur.filter((l) => l !== o.label) : [...cur, o.label]) : [o.label];
                      return { ...p, [q.question]: next };
                    })
                  }
                  className={`w-full text-left px-2 py-1.5 border border-border dark:border-border rounded-md cursor-pointer ${
                    on ? 'bg-accent text-foreground' : 'bg-card dark:bg-muted hover:bg-accent'
                  }`}
                >
                  <div className="text-[12px] font-semibold">{o.label}</div>
                  {o.description && <div className="text-[11px] opacity-70">{o.description}</div>}
                </button>
              );
            })}
            <input
              value={other[q.question] || ''}
              onChange={(e) => setOther((p) => ({ ...p, [q.question]: e.target.value }))}
              placeholder={t("Otra respuesta…")}
              className="w-full px-2 py-1.5 text-[12px] border border-border rounded-md bg-card dark:bg-background outline-none focus:bg-accent dark:focus:bg-accent"
            />
          </div>
        </div>
      ))}
      <div className="flex flex-wrap gap-1.5">
        <button
          type="button"
          disabled={!complete}
          onClick={() =>
            onAnswer(
              Object.fromEntries(
                questions.map((q) => [q.question, other[q.question]?.trim() || (picked[q.question] || []).join(', ')])
              )
            )
          }
          className={`${btn} h-7 px-2.5 bg-success/15 text-foreground`}
        >
          <Check size={12} strokeWidth={1.75} /> {' '}{t("Responder")}</button>
        <button type="button" onClick={onDeny} className={`${btn} h-7 px-2.5 bg-card dark:bg-muted`}>
          {t("Omitir")}</button>
      </div>
    </div>
  );
};

const PermissionCard: React.FC<{
  item: Extract<ChatItem, { kind: 'permission' }>;
  onDecide: (requestId: string, decision: { behavior: 'allow' | 'deny'; always?: boolean; updatedInput?: Record<string, unknown>; message?: string }) => void;
  agentName?: string;
}> = ({ item, onDecide, agentName = 'Claude' }) => {
  useLanguage();
  const { request, status } = item;
  const isQuestion = request.toolName === 'AskUserQuestion';
  const isPlan = request.toolName === 'ExitPlanMode';
  const [reason, setReason] = useState('');

  if (status !== 'pending') {
    const label = isQuestion
      ? status === 'allowed' ? t("Respondido") : t("Pregunta omitida")
      : isPlan
      ? status === 'allowed' ? t("Plan aprobado") : t("Plan rechazado")
      : status === 'allowed' ? t("Permitido") : status === 'denied' ? t("Rechazado") : t("Cancelado");
    return (
      <div className="text-[10.5px] font-semibold opacity-60 flex items-center gap-1 pl-1">
        {status === 'allowed' ? <Check size={11} strokeWidth={1.75} /> : <X size={11} strokeWidth={1.75} />}
        {label}: {request.toolName} {toolSummary(request.toolName, request.input)}
      </div>
    );
  }

  return (
    <div className={`${card} p-2.5 bg-muted border-border space-y-2`} role="alertdialog" aria-label={t("Permiso solicitado")}>
      <div className="flex items-center gap-1.5 text-[12px] font-semibold">
        <ShieldCheck size={14} strokeWidth={1.75} />
        {isQuestion ? t("{0} te pregunta", [agentName]) : isPlan ? t("{0} propone este plan", [agentName]) : request.title || t("{0} quiere usar {1}", [agentName, request.toolName])}
      </div>
      {request.decisionReason && !isQuestion && <div className="text-[11px] opacity-70">{request.decisionReason}</div>}

      {isQuestion ? (
        <QuestionPrompt
          request={request}
          onAnswer={(answers) => onDecide(request.requestId, { behavior: 'allow', updatedInput: { ...request.input, answers } })}
          onDeny={() => onDecide(request.requestId, { behavior: 'deny', message: t("El usuario no quiso responder") })}
        />
      ) : (
        <>
          {isPlan ? (
            <div className="max-h-80 overflow-auto px-2 py-1 rounded-md border border-border/30 bg-card dark:bg-muted">
              <Markdown text={typeof request.input.plan === 'string' ? request.input.plan : ''} />
            </div>
          ) : (
            <ToolDetails name={request.toolName} input={request.input} />
          )}
          {request.blockedPath && <div className="text-[11px] font-mono break-all opacity-70">{t("Ruta:")}{' '}{request.blockedPath}</div>}
          <input
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            placeholder={isPlan ? t("Qué cambiar del plan (opcional)…") : t("Motivo para rechazar / qué hacer en su lugar (opcional)…")}
            className="w-full px-2 py-1 text-[11.5px] border border-border rounded-md bg-card dark:bg-background outline-none"
          />
          <div className="flex flex-wrap gap-1.5">
            <button
              type="button"
              autoFocus
              onClick={() => onDecide(request.requestId, { behavior: 'allow' })}
              className={`${btn} h-7 px-2.5 bg-success/15 text-foreground`}
            >
              <Check size={12} strokeWidth={1.75} /> {isPlan ? t("Aprobar plan") : t("Permitir")}
            </button>
            {request.canAlwaysAllow && !isPlan && (
              <button
                type="button"
                onClick={() => onDecide(request.requestId, { behavior: 'allow', always: true })}
                className={`${btn} h-7 px-2.5 bg-accent text-foreground`}
                title={t("No volver a preguntar por esto en esta sesión")}
              >
                {t("Permitir siempre")}</button>
            )}
            <button
              type="button"
              onClick={() =>
                onDecide(request.requestId, {
                  behavior: 'deny',
                  message: reason.trim() || (isPlan ? t("El usuario quiere seguir planificando") : t("El usuario rechazó esta acción")),
                })
              }
              className={`${btn} h-7 px-2.5 bg-destructive text-destructive-foreground`}
            >
              <X size={12} strokeWidth={1.75} /> {isPlan ? t("Seguir planificando") : t("Rechazar")}
            </button>
          </div>
        </>
      )}
    </div>
  );
};

/* ---------------------------------- Main view ---------------------------------- */

function readImage(file: File): Promise<ClaudeImageInput & { url: string }> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const url = String(reader.result);
      const [, mediaType = 'image/png', data = ''] = /^data:([^;]+);base64,(.*)$/.exec(url) || [];
      resolve({ data, mediaType, url });
    };
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}

export const ClaudeChatView: React.FC<ClaudeChatViewProps> = ({
  tabId,
  cwd,
  isActive,
  onSessionId,
  onTopic,
  resumeSessionId,
  onLogin,
  accountId: initialAccountId,
  onAccountChange,
  initialDraft,
  pins = [],
  onUnpin,
  provider = 'claude',
}) => {
  useLanguage();
  const [state, dispatch] = useReducer(chatReducer, undefined, initialChatState);
  // A sent-over text gets an empty line below it, ready for the user to add their own words
  const { draft, setDraft, resetDraft, inputRef, onDraftChange } = useDraftHistory(initialDraft ? `${initialDraft}

` : '');
  const [images, setImages] = useState<(ClaudeImageInput & { url: string })[]>([]);
  // Every chat starts in full access; Claude's last model carries over to new chats
  const isClaude = provider === 'claude';
  const [mode, setMode] = useState<string>(() => DEFAULT_CHAT_MODE[provider]);
  const [cmdIndex, setCmdIndex] = useState(0);
  const [starting, setStarting] = useState(true);
  const [historyLoading, setHistoryLoading] = useState(Boolean(resumeSessionId && (provider === 'claude' ? window.yanoteAPI?.claudeHistory : provider === 'codex' ? window.yanoteAPI?.codexHistory : false)));
  const [restartKey, setRestartKey] = useState(0);
  const [selectedModel, setSelectedModel] = useState(() => (isClaude ? loadChatPrefs().model : undefined) ?? '');
  // Read by the start effect: a restarted process (Reanudar, other account) keeps the picked model
  const selectedModelRef = useRef(selectedModel);
  selectedModelRef.current = selectedModel;
  const [effortByModel, setEffortByModel] = useState<Record<string, ClaudeEffortLevel>>(loadEffortByModel);
  const appliedEffortRef = useRef<string | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickRef = useRef(true);
  const sessionIdRef = useRef<string | undefined>(resumeSessionId);
  const titledRef = useRef(false);
  // Antigravity: a sign-in is going on in a terminal; the chat waits with the sign-in card
  const awaitingLoginRef = useRef(false);
  const executableRef = useRef<string | undefined>(undefined);
  // Which executable this chat runs, for the file explorer's agent list
  // Folder the backend started the agent in (shown before the agent reports its own)
  const [startCwd, setStartCwd] = useState<string | null>(null);
  const [launch, setLaunch] = useState<{ executable?: string; source?: 'user' | 'bundled' | 'sdk' }>({});
  const [accountId, setAccountId] = useState(initialAccountId || 'default');
  const accountRef = useRef(accountId);
  accountRef.current = accountId;
  const [accountName, setAccountName] = useState(t("Principal"));
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [claudeDefaults, setClaudeDefaults] = useState<ClaudeDefaults | null>(null);
  const [defaultsLoading, setDefaultsLoading] = useState(Boolean(provider === 'claude' && window.yanoteAPI?.claudeDefaults));
  const [accountReadyId, setAccountReadyId] = useState<string | null>(null);
  // Automatic account change when the limit is hit: accounts already tried for the current message,
  // and what to send once the other account's session is up
  const [autoSwitch, setAutoSwitch] = useState<'idle' | 'searching' | 'none'>('idle');
  const autoSwitchingRef = useRef(false);
  const triedAccountsRef = useRef(new Set<string>());
  const pendingResendRef = useRef<string | null>(null);
  const itemsRef = useRef(state.items);
  itemsRef.current = state.items;
  const speech = useSpeech();
  // Right-click > "Leer en voz alta" on a selection of this tab
  useReadAloudRequests(tabId, speech.play);
  const api = window.yanoteAPI;
  // Every agent can switch between several signed-in accounts
  const accountsApi = isClaude ? api?.claudeAccounts : provider === 'codex' ? api?.codexAccounts : api?.agyAccounts;
  const hasAccounts = Boolean(accountsApi);
  const backend = useMemo(() => getChatBackend(api, provider), [api, provider]);
  const agentName = PROVIDER_LABELS[provider];
  // Claude's modes are built in; Antigravity reports its own
  const modes = state.modes?.length && !isClaude
    ? state.modes.map((m) => {
        // Codex's modes and yanote's own "full-access" come in Spanish; Antigravity's own, in English
        const ours = provider === 'codex' || m.id === 'full-access';
        return { value: m.id, label: ours ? t(m.name) : m.name, hint: ours ? t(m.description || m.name) : m.description || m.name };
      })
    : provider === 'codex' ? [{ value: 'danger-full-access', label: t("Acceso total"), hint: '' }] : getModes();

  // Start (or resume) the agent process for this tab
  useEffect(() => {
    if (!backend) {
      dispatch({
        type: 'notice',
        text: api ? t("Esta versión de yanote no incluye el chat con {0}.", [agentName]) : t("El chat con {0} solo está disponible en la app de escritorio.", [agentName]),
        tone: 'error',
      });
      setStarting(false);
      return;
    }
    const off = backend.onEvent((evt) => {
      if (evt.id === tabId) dispatch({ type: 'event', event: evt });
    });
    let cancelled = false;
    setStarting(true);
    backend
      .start({
        id: tabId,
        cwd,
        permissionMode: mode,
        resume: sessionIdRef.current,
        ...(hasAccounts ? { accountId: accountRef.current } : {}),
        ...(selectedModelRef.current ? { model: selectedModelRef.current } : {}),
      })
      .then((res) => {
        if (cancelled) return;
        setStarting(false);
        executableRef.current = res.executable;
        setLaunch({ executable: res.executable, source: res.source });
        if (res.cwd) setStartCwd(res.cwd);
        if (awaitingLoginRef.current) {
          // Expected while the new account isn't signed in yet: keep showing the sign-in card
          pendingResendRef.current = null;
          dispatch({ type: 'auth_required' });
        } else if (!res.success) {
          pendingResendRef.current = null;
          dispatch({ type: 'event', event: { id: tabId, type: 'error', error: t("No se pudo iniciar {0}: {1}", [agentName, res.error]) } });
        } else {
          dispatch({ type: 'auth_retry' });
          // Switched automatically after a usage limit: pick the work up again with this account
          const resend = pendingResendRef.current;
          pendingResendRef.current = null;
          if (resend) {
            dispatch({ type: 'send', text: resend, imageCount: 0 });
            void backend.send(tabId, { text: resend, images: [] }).then((sent) => {
              if (!sent.success) throw new Error(sent.error || t("No se pudo enviar el mensaje"));
            }).catch((err) => {
              logError('ClaudeChatView.autoSwitchResend', err);
              dispatch({ type: 'event', event: { id: tabId, type: 'error', error: err instanceof Error ? err.message : String(err) } });
            });
          }
        }
      })
      .catch((err) => {
        if (cancelled) return;
        setStarting(false);
        dispatch({ type: 'event', event: { id: tabId, type: 'error', error: t("No se pudo iniciar {0}: {1}", [agentName, err instanceof Error ? err.message : String(err)]) } });
      });
    return () => {
      cancelled = true;
      off?.();
      backend.stop(tabId);
    };
    // One process per tab (and per manual restart); mode changes go through setPermissionMode
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tabId, restartKey]);

  // Tell the file explorer what this chat is doing (running, waiting, files it reads / edits)
  const reportCwd = state.cwd || cwd;
  useEffect(() => {
    const files = deriveFileActivity(state.items, reportCwd, state.running);
    reportAgent(tabId, {
      tabId,
      provider,
      cwd: reportCwd,
      starting,
      running: state.running,
      ended: state.ended,
      waiting: pendingPermissions(state.items).length > 0,
      executable: launch.executable,
      source: launch.source,
      ...files,
    });
  }, [tabId, provider, reportCwd, starting, state.items, state.running, state.ended, launch]);
  useEffect(() => () => reportAgent(tabId, null), [tabId]);

  useEffect(() => {
    if (state.sessionId && state.sessionId !== sessionIdRef.current) {
      sessionIdRef.current = state.sessionId;
      onSessionId?.(state.sessionId);
    }
  }, [state.sessionId, onSessionId]);

  // Mirror the mode the CLI reports (e.g. after a plan is approved it leaves "plan")
  useEffect(() => {
    if (state.permissionMode && (provider !== 'claude' || getModes().some((m) => m.value === state.permissionMode))) setMode(state.permissionMode);
  }, [state.permissionMode, provider]);

  // Keep following the conversation unless the user scrolled up
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (el && stickRef.current) el.scrollTop = el.scrollHeight;
  }, [state.items]);

  useEffect(() => {
    if (!isActive) return;
    const id = requestAnimationFrame(() => {
      const el = inputRef.current;
      if (!el) return;
      el.focus();
      // Caret after any text already there (e.g. a selection sent from another chat)
      el.setSelectionRange(el.value.length, el.value.length);
      el.scrollTop = el.scrollHeight;
    });
    return () => cancelAnimationFrame(id);
  }, [isActive, inputRef]);

  // Grow the composer with its content (up to ~8 lines)
  useLayoutEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.style.height = 'auto';
    el.style.height = `${Math.min(el.scrollHeight, 180)}px`;
  }, [draft, inputRef]);

  const suggestions = useMemo(() => matchCommands(state.commands, draft), [state.commands, draft]);
  useEffect(() => setCmdIndex(0), [suggestions.length]);

  // What Claude Code will start with (its settings), shown before the first reply
  useEffect(() => {
    if (!isClaude || !api?.claudeDefaults) return;
    let cancelled = false;
    setDefaultsLoading(true);
    void api?.claudeDefaults?.(accountId, cwd).then((d) => {
      if (!cancelled) setClaudeDefaults(d);
    }).catch((err) => logError('ClaudeChatView.defaults', err)).finally(() => { if (!cancelled) setDefaultsLoading(false); });
    return () => {
      cancelled = true;
    };
  }, [api, isClaude, accountId, cwd]);

  // Show the saved transcript; the SDK resumes the conversation on the next message.
  useEffect(() => {
    if (!resumeSessionId) return;
    const loadHistory = isClaude ? api?.claudeHistory?.(resumeSessionId, accountRef.current) : provider === 'codex' ? api?.codexHistory?.(resumeSessionId, accountRef.current) : undefined;
    if (!loadHistory) return;
    let cancelled = false;
    void loadHistory.then((messages) => {
      if (!cancelled && Array.isArray(messages) && messages.length) dispatch({ type: 'history', messages });
    }).catch((err) => {
      if (!cancelled) dispatch({ type: 'notice', text: t("No se pudo cargar el historial anterior."), tone: 'error' });
      logError('ClaudeChatView.history', err);
    }).finally(() => { if (!cancelled) setHistoryLoading(false); });
    return () => {
      cancelled = true;
    };
    // Only once, for the session the tab was restored with
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // An idea added from the Ideas list goes below what's already typed
  useEffect(() => {
    const onAppend = (e: Event) => {
      const { tabId: target, text } = (e as CustomEvent<{ tabId: string; text: string }>).detail || ({} as { tabId: string; text: string });
      if (target !== tabId || !text) return;
      setDraft((d) => (d.trim() ? `${d.replace(/\s+$/, '')}\n\n${text}` : text));
      requestAnimationFrame(() => {
        const el = inputRef.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      });
    };
    window.addEventListener('yanote:append-draft', onAppend);
    return () => window.removeEventListener('yanote:append-draft', onAppend);
  }, [tabId, setDraft, inputRef]);

  // Name of the account in use, for the header chip
  useEffect(() => {
    if (!accountsApi) return;
    let cancelled = false;
    void accountsApi.list().then(({ accounts }) => {
      if (!cancelled) setAccountName(accounts.find((a) => a.id === accountId)?.name || t("Principal"));
    }).catch((err) => logError('ClaudeChatView.accountName', err)).finally(() => { if (!cancelled) setAccountReadyId(accountId); });
    return () => {
      cancelled = true;
    };
  }, [accountsApi, accountId, accountMenuOpen]);

  /** Continue this conversation with another account: copy it there, then resume it with that sign-in. */

  /** Returns whether the conversation went along (false: the other account starts a fresh one). */
  const switchAccount = async (account: { id: string; name: string }, reason?: { limitedName: string }): Promise<boolean> => {
    setAccountMenuOpen(false);
    if (account.id === accountRef.current) return true;
    if (state.running) await backend?.interrupt(tabId);
    const sid = sessionIdRef.current;
    let carried = Boolean(sid);
    if (sid) {
      const res = await accountsApi?.copySession(sid, accountRef.current, account.id);
      if (res && !res.success) {
        // Nothing to carry over: the other account starts a fresh conversation
        sessionIdRef.current = undefined;
        carried = false;
        dispatch({ type: 'notice', text: t("No se pudo pasar la conversación a {0}: empieza una nueva.", [account.name]), tone: 'error' });
      }
    }
    accountRef.current = account.id;
    setAccountId(account.id);
    setAccountName(account.name);
    void accountsApi?.setActive(account.id);
    onAccountChange?.(account.id);
    dispatch({ type: 'auth_retry' });
    dispatch({
      type: 'notice',
      text: reason
        ? t("{0} llegó a su límite de uso: sigo con la cuenta {1}", [reason.limitedName, account.name])
        : t("Ahora usas la cuenta {0}", [account.name]),
      tone: 'info',
    });
    setRestartKey((k) => k + 1);
    return carried;
  };

  /**
   * The account hit its usage limit: look for another signed-in account with quota left (the one with
   * the most room), move the conversation there and carry on. Each account is tried once per message.
   */

  const autoSwitchAccount = async () => {
    const accountsApi = api?.claudeAccounts;
    if (!accountsApi?.usage || autoSwitchingRef.current) return;
    autoSwitchingRef.current = true;
    setAutoSwitch('searching');
    try {
      const limitedName = accountName;
      triedAccountsRef.current.add(accountRef.current);
      const { accounts } = await accountsApi.list();
      const candidates = accounts.filter((a) => !triedAccountsRef.current.has(a.id));
      const usages = await Promise.all(candidates.map(async (a) => ({
        id: a.id,
        usage: await accountsApi.usage!(a.id, true).catch((err) => {
          logError('ClaudeChatView.autoSwitchUsage', err, { accountId: a.id });
          return null;
        }),
      })));
      const next = candidates.find((a) => a.id === pickAccountWithQuota(usages));
      if (!next) {
        setAutoSwitch('none');
        return;
      }
      const lastPrompt = [...itemsRef.current].reverse().find((i) => i.kind === 'user');
      const carried = await switchAccount(next, { limitedName });
      // With the conversation carried over Claude knows what it was doing; otherwise repeat the request
      pendingResendRef.current = carried
        ? t("Continúa con lo que estabas haciendo: la cuenta anterior llegó a su límite de uso.")
        : lastPrompt && lastPrompt.kind === 'user' ? lastPrompt.text : null;
      setAutoSwitch('idle');
    } catch (err) {
      logError('ClaudeChatView.autoSwitchAccount', err);
      setAutoSwitch('none');
    } finally {
      autoSwitchingRef.current = false;
    }
  };

  useEffect(() => {
    if (!isClaude || !state.rateLimited || state.running || starting) return;
    // Opt-in: only users who turned it on in the account menu
    if (loadChatPrefs().autoSwitchAccount !== true) return;
    void autoSwitchAccount();
    // Only when the limit shows up; autoSwitchAccount reads the latest state through refs
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isClaude, state.rateLimited, state.running, starting]);

  const send = useCallback(async () => {
    const text = draft.trim();
    // The CLI's /login and /logout don't work inside an app: open the account switcher instead
    if (isClaude && /^\/(login|logout|cuenta|account)\s*$/i.test(text)) {
      resetDraft('');
      setAccountMenuOpen(true);
      return;
    }
    if (provider === 'codex' && /^\/login\s*$/i.test(text)) {
      resetDraft('');
      onLogin?.({ id: accountId, name: accountName });
      return;
    }
    if ((!text && images.length === 0) || !backend || starting || state.ended) return;
    const payload = { text, images: images.map(({ data, mediaType }) => ({ data, mediaType })) };
    // A new message from the user: every account may be tried again if a limit shows up
    triedAccountsRef.current.clear();
    setAutoSwitch('idle');
    dispatch({ type: 'send', text, imageCount: images.length });
    resetDraft('');
    setImages([]);
    stickRef.current = true;
    try {
      const res = await backend.send(tabId, payload);
      if (!res.success) throw new Error(res.error || t("No se pudo enviar el mensaje"));
      // The first message of a new chat names the tab after its topic
      if (!titledRef.current && !resumeSessionId && text) {
        titledRef.current = true;
        const quick = topicFromMessage(text);
        if (quick) onTopic?.(quick);
        if (isClaude) void claudeTitle(tabId, text).then((title) => { if (title) onTopic?.(title); });
      }
    } catch (err) {
      dispatch({ type: 'event', event: { id: tabId, type: 'error', error: err instanceof Error ? err.message : String(err) } });
      setDraft((current) => current || text);
      setImages((current) => current.length ? current : images);
    }
  }, [draft, images, backend, tabId, starting, state.ended, isClaude, provider, onLogin, accountId, accountName, setDraft, resetDraft, resumeSessionId, onTopic]);

  /**
   * Antigravity signs in once per PC: this chat moves to that account (its sign-in is put in
   * place), a terminal runs Google's sign-in, and the chat waits until the user retries.
   */
  const loginAntigravity = async (account: { id: string; name: string }) => {
    try {
      awaitingLoginRef.current = true;
      if (account.id !== accountRef.current) await switchAccount(account);
      dispatch({ type: 'auth_required' });
      onLogin?.(account);
    } catch (err) {
      awaitingLoginRef.current = false;
      logError('ClaudeChatView.loginAntigravity', err, { accountId: account.id });
    }
  };
  const login = (account: { id: string; name: string }) => {
    if (provider === 'antigravity') void loginAntigravity(account);
    else onLogin?.(account);
  };

  const openWorkingFolder = async () => {
    try {
      const err = await api?.openPath?.(cwdPath);
      if (err) dispatch({ type: 'notice', text: t("No se pudo abrir la carpeta: {0}", [err]), tone: 'error' });
    } catch (err) {
      logError('ClaudeChatView.openWorkingFolder', err, { cwdPath });
    }
  };

  const interrupt = useCallback(() => {
    backend?.interrupt(tabId);
  }, [backend, tabId]);

  const decide = useCallback(
    (requestId: string, decision: { behavior: 'allow' | 'deny'; always?: boolean; updatedInput?: Record<string, unknown>; message?: string }) => {
      dispatch({ type: 'permission_resolved', requestId, allowed: decision.behavior === 'allow' });
      backend?.respondPermission(tabId, requestId, decision);
    },
    [backend, tabId]
  );

  /** A message typed on the phone (Orca Mobile): the same steps as Enter, without the draft. */
  const sendFromPhone = useCallback(
    async (text: string): Promise<{ success: boolean; error?: string }> => {
      if (!backend) return { success: false, error: t("Este chat no puede recibir mensajes") };
      if (starting) return { success: false, error: t("El chat todavía se está iniciando") };
      if (state.ended) return { success: false, error: t("Este chat terminó: reanúdalo en el ordenador") };
      triedAccountsRef.current.clear();
      setAutoSwitch('idle');
      dispatch({ type: 'send', text, imageCount: 0 });
      stickRef.current = true;
      try {
        const res = await backend.send(tabId, { text, images: [] });
        if (!res.success) throw new Error(res.error || t("No se pudo enviar el mensaje"));
        return { success: true };
      } catch (err) {
        const error = err instanceof Error ? err.message : String(err);
        dispatch({ type: 'event', event: { id: tabId, type: 'error', error } });
        return { success: false, error };
      }
    },
    [backend, tabId, starting, state.ended]
  );

  const mobileRef = useRef({ sendFromPhone, decide, interrupt });
  mobileRef.current = { sendFromPhone, decide, interrupt };
  useEffect(
    () =>
      registerMobileChat(tabId, {
        send: (text) => mobileRef.current.sendFromPhone(text),
        decide: (requestId, behavior) => mobileRef.current.decide(requestId, { behavior }),
        interrupt: () => mobileRef.current.interrupt(),
      }),
    [tabId]
  );
  const modelShown = state.appliedModel || state.model;
  useEffect(() => {
    const items = state.items;
    publishMobileChat(tabId, () => ({
      items: toMobileItems(items),
      meta: { running: state.running, ended: state.ended, starting, ...(modelShown ? { model: modelShown } : {}) },
    }));
  }, [tabId, state.items, state.running, state.ended, starting, modelShown]);

  const changeMode = async (next: string) => {
    setMode(next);
    if (isClaude) saveChatPrefs({ mode: next as ClaudePermissionMode });
    dispatch({ type: 'local_permission_mode', mode: next });
    const res = await backend?.setPermissionMode(tabId, next);
    if (res && !res.success) dispatch({ type: 'notice', text: t("No se pudo cambiar el modo: {0}", [res.error]), tone: 'error' });
  };

  const modelInfo = activeModelInfo(state.models, selectedModel, state.model || claudeDefaults?.model || undefined);
  // Keyed by the real model so aliases (default / opus → same id) share one choice
  const modelKey = modelInfo?.resolvedModel ?? modelInfo?.value ?? 'default';
  const effortLevels = effortLevelsFor(modelInfo);
  const effort: ClaudeEffortLevel | '' = effortLevels.includes(effortByModel[modelKey]) ? effortByModel[modelKey] : '';
  // Without a yanote choice, Claude Code uses the effort from its settings: show that one
  const shownEffort: ClaudeEffortLevel | '' = effort || inheritedEffort(claudeDefaults, modelInfo);

  /** Sends the effort remembered for `key` (or the default) to the running session. */

  const applyEffort = useCallback(
    async (key: string, level: ClaudeEffortLevel | '') => {
      appliedEffortRef.current = `${key}:${level}`;
      const res = await backend?.setEffort(tabId, level || null);
      if (res && !res.success) dispatch({ type: 'notice', text: t("No se pudo cambiar el esfuerzo: {0}", [res.error]), tone: 'error' });
    },
    [backend, tabId]
  );

  // Once Claude reports its model, apply the effort the user picked for it in earlier chats
  useEffect(() => {
    if (!modelInfo || state.ended || appliedEffortRef.current !== null) return;
    if (effort) void applyEffort(modelKey, effort);
    else appliedEffortRef.current = `${modelKey}:`;
  }, [modelInfo, modelKey, effort, state.ended, applyEffort]);

  // A restarted process starts from scratch: re-apply on the next model report
  useEffect(() => {
    appliedEffortRef.current = null;
  }, [restartKey]);

  const changeModel = async (model: string) => {
    setSelectedModel(model);
    const res = await backend?.setModel(tabId, model || null);
    if (res && !res.success) {
      dispatch({ type: 'notice', text: t("No se pudo cambiar el modelo: {0}", [res.error]), tone: 'error' });
      return;
    }
    if (isClaude) saveChatPrefs({ model });
    const next = activeModelInfo(state.models, model, undefined);
    const key = next?.resolvedModel ?? next?.value ?? 'default';
    const remembered = effortByModel[key];
    const level = remembered && effortLevelsFor(next).includes(remembered) ? remembered : '';
    // Each model keeps its own effort; models without effort control drop back to the default
    if (effortLevelsFor(next).length > 0 || effort) await applyEffort(key, level);
    dispatch({
      type: 'notice',
      text: t("Modelo: {0}{1}", [next?.displayName || model || 'predeterminado', level ? t(" · esfuerzo {0}", [EFFORT_LABELS[level].toLowerCase()]) : '']),
      tone: 'info',
    });
  };

  // A remembered model that this account/version no longer offers: back to the default
  useEffect(() => {
    if (!selectedModel || state.models.length === 0 || state.models.some((m) => m.value === selectedModel)) return;
    setSelectedModel('');
    if (isClaude) saveChatPrefs({ model: '' });
    void backend?.setModel(tabId, null);
    dispatch({ type: 'notice', text: t("El modelo {0} ya no está disponible: uso el predeterminado.", [selectedModel]), tone: 'info' });
  }, [state.models, selectedModel, backend, isClaude, tabId]);

  const changeEffort = async (level: ClaudeEffortLevel | '') => {
    setEffortByModel((prev) => {
      const next = { ...prev };
      if (level) next[modelKey] = level;
      else delete next[modelKey];
      saveEffortByModel(next);
      return next;
    });
    await applyEffort(modelKey, level);
  };

  const addFiles = async (files: File[]) => {
    const imgs = files.filter((f) => f.type.startsWith('image/'));
    if (!imgs.length) return false;
    try {
      const read = await Promise.all(imgs.map(readImage));
      setImages((prev) => [...prev, ...read]);
    } catch (err) {
      logError('ClaudeChatView.addFiles', err, { tabId, files: imgs.map((f) => ({ name: f.name, type: f.type, size: f.size })) });
    }
    return true;
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (suggestions.length) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        setCmdIndex((i) => (i + (e.key === 'ArrowDown' ? 1 : suggestions.length - 1)) % suggestions.length);
        return;
      }
      if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey && draft !== `/${suggestions[cmdIndex].name.replace(/^\//, '')}`)) {
        e.preventDefault();
        setDraft(`/${suggestions[cmdIndex].name.replace(/^\//, '')} `);
        return;
      }
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void send();
    } else if (e.key === 'Escape' && state.running) {
      e.preventDefault();
      interrupt();
    }
  };

  const visible = topLevelItems(state.items);
  const lastTextId = [...visible].reverse().find((i) => i.kind === 'text')?.id;
  const streamingSomething = state.items.some((i) => (i.kind === 'text' || i.kind === 'thinking') && i.streaming);
  // Where the agent works: what it reports, else the folder the backend started it in
  const cwdPath = (state.cwd || startCwd || cwd || '').trim();
  // What Claude will really use next turn (its resolved settings), falling back to what it last reported
  const shownModelId = provider === 'codex' ? (selectedModel && selectedModel !== 'default' ? selectedModel : '') : state.appliedModel || state.model;
  // Claude ids read better formatted; other agents (Antigravity) report their own display names
  const shownModel = shownModelId?.startsWith('claude-')
    ? modelLabel(shownModelId)
    : state.models.find((m) => m.value === shownModelId)?.displayName || modelLabel(shownModelId);
  const headerEffort = state.appliedEffort ? EFFORT_LABELS[state.appliedEffort] : '';

  // Export the conversation as Markdown, to keep it or paste it into another AI session
  const hasConversation = state.items.some((i) => i.kind === 'user' || i.kind === 'text');
  const exportMarkdown = () =>
    chatToMarkdown(state.items, { model: shownModel || undefined, cwd: state.cwd || cwd, assistantName: agentName, source: backend?.source });
  const copyConversation = async () => {
    try {
      await navigator.clipboard.writeText(exportMarkdown());
      dispatch({ type: 'notice', text: t("Conversación copiada como Markdown: pégala en cualquier otra IA."), tone: 'info' });
    } catch (err) {
      dispatch({ type: 'notice', text: t("No se pudo copiar: {0}", [err instanceof Error ? err.message : String(err)]), tone: 'error' });
    }
  };
  const saveConversation = async () => {
    if (!api?.saveTextAs) return;
    const stamp = new Date().toISOString().slice(0, 16).replace('T', ' ').replace(':', '-');
    const res = await api.saveTextAs({ content: exportMarkdown(), defaultName: `chat-${provider} ${stamp}`, defaultDir: state.cwd || cwd });
    if (res.success) dispatch({ type: 'notice', text: t("Conversación guardada en {0}", [res.path]), tone: 'info' });
    else if (!res.canceled) dispatch({ type: 'notice', text: t("No se pudo guardar: {0}", [res.error]), tone: 'error' });
  };

  return (
    <div
      className={`absolute inset-0 flex flex-col bg-background dark:bg-background text-foreground dark:text-foreground ${isActive ? '' : 'invisible pointer-events-none'}`}
      aria-hidden={!isActive}
      data-testid={`claude-chat-${tabId}`}
      data-chat-tab={tabId}
    >
      {/* Session strip */}
      <div className="h-8 shrink-0 flex items-center gap-1.5 px-2 border-b border-border text-[10.5px] font-semibold overflow-hidden whitespace-nowrap">
        <AgentLogo provider={provider} size={13} />
        {/* Full working folder; when it doesn't fit it trims from the left so the folder name stays visible */}
        {cwdPath && api?.openPath ? (
          // Click: open the working folder in Explorer
          <button
            type="button"
            onClick={() => void openWorkingFolder()}
            className="truncate min-w-0 [direction:rtl] text-left cursor-pointer rounded-sm hover:underline decoration-1 underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            title={t("Abrir {0} en el Explorador", [cwdPath])}
            aria-label={t("Abrir {0} en el Explorador", [cwdPath])}
            data-testid="claude-cwd"
          >
            <bdi dir="ltr">{cwdPath}</bdi>
          </button>
        ) : (
          <span className="truncate min-w-0 [direction:rtl] text-left" title={cwdPath || agentName} data-testid="claude-cwd">
            <bdi dir="ltr">{cwdPath || agentName}</bdi>
          </span>
        )}
        {shownModel && (
          <span
            className="hidden min-[360px]:inline opacity-60 truncate"
            title={t("Modelo: {0}{1}", [state.appliedModel || state.model, headerEffort ? t(" · esfuerzo {0}", [headerEffort.toLowerCase()]) : ''])}
            data-testid="claude-model-effort"
          >
            · {shownModel}
            {headerEffort && ` · ${headerEffort}`}
          </span>
        )}
        {!shownModel && (starting || defaultsLoading) && <LoadingSkeleton label={t("Cargando modelo del chat")} variant="line" className="hidden min-[360px]:flex" />}
        <span className="flex-1" />
        {provider === 'codex' && onLogin && (
          <button type="button" onClick={() => onLogin({ id: accountId, name: accountName })} title={t("Iniciar sesión en Codex")} aria-label={t("Iniciar sesión en Codex")} className={`${btn} h-6 px-1.5 bg-card dark:bg-muted`}>
            <UserRound size={11} strokeWidth={1.75} />
          </button>
        )}
        {hasAccounts && (
          <button
            type="button"
            onClick={() => setAccountMenuOpen((o) => !o)}
            title={isClaude ? t("Cuenta de Claude: {0} (clic para cambiar)", [accountName]) : t("Cuenta de {0}: {1} (clic para cambiar)", [agentName, accountName])}
            aria-label={isClaude ? t("Cuenta de Claude: {0}", [accountName]) : t("Cuenta de {0}: {1}", [agentName, accountName])}
            aria-expanded={accountMenuOpen}
            className={`${btn} h-6 px-1.5 max-w-[9rem] shrink-0 bg-card dark:bg-muted ${accountMenuOpen ? 'bg-accent text-foreground' : ''}`}
          >
            <UserRound size={11} strokeWidth={1.75} className="shrink-0" />
            <span className="truncate hidden min-[400px]:inline">{accountsApi && accountReadyId !== accountId ? <LoadingSkeleton label={t("Cargando cuenta del chat")} variant="line" className="max-w-16" /> : accountName}</span>
            <ChevronDown size={10} strokeWidth={1.75} className="shrink-0" />
          </button>
        )}
        {state.contextTokens > 0 && (
          <span className="hidden min-[480px]:inline opacity-60" title={t("Tokens de contexto de la última llamada")}>
            {formatTokens(state.contextTokens)} ctx
          </span>
        )}
        {state.totalCostUsd > 0 && <span className="opacity-60">${state.totalCostUsd.toFixed(state.totalCostUsd < 1 ? 3 : 2)}</span>}
        {hasConversation && (
          <>
            <button
              type="button"
              onClick={() => void copyConversation()}
              className={`${btn} h-6 w-6 bg-card dark:bg-muted`}
              title={t("Copiar la conversación como Markdown (para pegarla en otra IA)")}
              aria-label={t("Copiar conversación")}
            >
              <ClipboardCopy size={11} strokeWidth={1.75} />
            </button>
            {api?.saveTextAs && (
              <button
                type="button"
                onClick={() => void saveConversation()}
                className={`${btn} h-6 w-6 bg-card dark:bg-muted`}
                title={t("Guardar la conversación como archivo .md")}
                aria-label={t("Guardar conversación")}
              >
                <Download size={11} strokeWidth={1.75} />
              </button>
            )}
          </>
        )}
        {state.ended && (
          <button
            type="button"
            onClick={() => setRestartKey((k) => k + 1)}
            className={`${btn} h-6 px-1.5 bg-accent text-foreground`}
            title={t("Reanudar la sesión de {0}", [agentName])}
          >
            <RotateCcw size={11} strokeWidth={1.75} /> {' '}{t("Reanudar")}</button>
        )}
      </div>

      {hasAccounts && accountMenuOpen && (
        <ClaudeAccountMenu
          agent={provider}
          currentId={accountId}
          onClose={() => setAccountMenuOpen(false)}
          onSwitch={(a) => void switchAccount(a)}
          onLogin={(a) => {
            setAccountMenuOpen(false);
            login(a);
          }}
        />
      )}

      {pins.length > 0 && <PinnedStrip pins={pins} onUnpin={onUnpin} />}

      {/* Transcript */}
      <div
        ref={scrollRef}
        onScroll={(e) => {
          const el = e.currentTarget;
          stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
        }}
        className="claude-chat-scroll flex-1 min-h-0 overflow-y-auto px-2.5 min-[640px]:px-4 py-3"
      >
        <div className="max-w-3xl mx-auto space-y-2.5">
          {historyLoading && visible.length > 0 && <LoadingSkeleton label={t("Cargando historial del chat")} variant="line" />}
          {visible.length === 0 && (starting || historyLoading) && (
            <LoadingSkeleton label={historyLoading ? t("Cargando historial del chat") : t("Iniciando {0}", [agentName])} variant="chat" className="py-4" />
          )}
          {visible.length === 0 && !starting && !historyLoading && (
            <div className="pt-10 text-center space-y-2">
              <AgentLogo provider={provider} size={28} className="mx-auto" />
              <div className="text-sm font-semibold">{t("¿En qué te ayudo?")}</div>
              <div className="text-[11px] opacity-60">
                {t("Trabaja en")}{' '}<span className="font-mono">{state.cwd || cwd || t("la carpeta de notas")}</span>{provider !== 'codex' && <>{t(". Escribe")}{' '}<span className="font-mono">/</span> {' '}{t("para ver comandos.")}</>}</div>
            </div>
          )}

          {visible.map((item) => {
            switch (item.kind) {
              case 'user':
                return (
                  <div key={item.id} className="flex justify-end">
                    <div className="max-w-[88%] px-2.5 py-1.5 rounded-md border border-border bg-accent text-foreground shadow-sm text-[13px] whitespace-pre-wrap break-words">
                      {item.imageCount > 0 && (
                        <div className="text-[10px] font-semibold opacity-70 mb-0.5">
                          🖼 {item.imageCount} {item.imageCount === 1 ? 'imagen' : t("imágenes")}
                        </div>
                      )}
                      {item.text}
                    </div>
                  </div>
                );
              case 'text':
                return (
                  <div key={item.id} className="group relative">
                    <Markdown text={item.text} />
                    {item.streaming && <span className="inline-block w-2 h-3.5 bg-foreground animate-pulse align-middle" />}
                    {!item.streaming && item.id === lastTextId && speech.state.status === 'idle' && (
                      <button
                        type="button"
                        onClick={() => speech.play(markdownToSegments(item.text).map((text) => ({ text })))}
                        title={t("Leer en voz alta")}
                        className={`${btn} h-6 w-6 mt-1 bg-card dark:bg-muted opacity-50 hover:opacity-100`}
                      >
                        <Volume2 size={12} strokeWidth={1.75} />
                      </button>
                    )}
                  </div>
                );
              case 'thinking':
                return item.text.trim() ? (
                  <details key={item.id} className="text-[12px] opacity-70" open={item.streaming}>
                    <summary className="cursor-pointer font-semibold flex items-center gap-1 select-none">
                      <Brain size={12} strokeWidth={1.75} /> {item.streaming ? t('Pensando…') : t("Razonamiento")}
                    </summary>
                    <div className="mt-1 pl-3 border-l border-border/20 dark:border-border italic whitespace-pre-wrap">{item.text}</div>
                  </details>
                ) : null;
              case 'tool':
                return <ToolCard key={item.id} item={item} all={state.items} running={state.running} />;
              case 'permission':
                return <PermissionCard key={item.id} item={item} onDecide={decide} agentName={agentName} />;
              case 'result':
                return (
                  <div
                    key={item.id}
                    className={`text-[10px] font-semibold flex items-center gap-1 ${item.isError ? 'text-destructive' : 'opacity-50'}`}
                  >
                    {item.isError ? <CircleAlert size={11} strokeWidth={1.75} /> : <Check size={11} strokeWidth={1.75} />}
                    {(item.durationMs / 1000).toFixed(1)}s{item.costUsd > 0 ? ` · $${item.costUsd.toFixed(4)}` : ''}
                    {item.errors.length > 0 && <span className="font-medium truncate">· {item.errors.join(' · ')}</span>}
                  </div>
                );
              case 'notice':
                return (
                  <div
                    key={item.id}
                    className={`flex items-start gap-1.5 text-[11px] font-medium px-2 py-1 rounded-md border ${
                      item.tone === 'error'
                        ? 'border-destructive bg-destructive/10 text-destructive'
                        : 'border-border/20 dark:border-border opacity-70'
                    }`}
                  >
                    <span className="min-w-0 flex-1 break-words">{item.text}</span>
                    <DismissButton onClick={() => dispatch({ type: 'dismiss', id: item.id })} />
                  </div>
                );
              default:
                return null;
            }
          })}

          {state.authRequired && (
            <div className={`${card} p-3 space-y-2 bg-muted`} role="alert">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold">
                <ShieldCheck size={15} strokeWidth={1.75} /> {' '}{provider === 'codex' ? t("Iniciar sesión en Codex") : provider === 'antigravity' ? t("Iniciar sesión en Antigravity") : t("Inicia sesión en Claude")}</div>
              <p className="text-[12px] opacity-80">
                {provider === 'antigravity' ? t("Se abrió una terminal con el inicio de sesión de Google para la cuenta {0}. Cuando termines, vuelve aquí y pulsa «Ya inicié sesión, reintentar».", [accountName]) : provider === 'codex' ? t("Inicia sesión con tu cuenta de ChatGPT mediante el acceso oficial de Codex. Después vuelve a este chat y pulsa reintentar.") : t("El chat usa Claude Code con tu propia cuenta: tu suscripción de Claude o una API key de Anthropic. Se abrirá una terminal con el inicio de sesión oficial de Claude Code, que continúa en tu navegador. yanote no ve tus credenciales.")}</p>
              <div className="flex flex-wrap gap-1.5">
                <button type="button" onClick={() => login({ id: accountId, name: accountName })} className={`${btn} h-7 px-2.5 bg-accent text-foreground`}>
                  {t("Iniciar sesión")}{accountId !== 'default' ? ` (${accountName})` : ''}
                </button>
                {hasAccounts && (
                  <button type="button" onClick={() => setAccountMenuOpen(true)} className={`${btn} h-7 px-2.5 bg-card dark:bg-muted`}>
                    <UserRound size={11} strokeWidth={1.75} /> {' '}{t("Usar otra cuenta")}</button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    // A session that never authenticated has nothing to resume: start a fresh one
                    // (Antigravity keeps its conversation: only its sign-in changed)
                    if (provider !== 'antigravity') sessionIdRef.current = undefined;
                    awaitingLoginRef.current = false;
                    dispatch({ type: 'auth_retry' });
                    setRestartKey((k) => k + 1);
                  }}
                  className={`${btn} h-7 px-2.5 bg-card dark:bg-muted`}
                >
                  <RotateCcw size={11} strokeWidth={1.75} /> {' '}{t("Ya inicié sesión, reintentar")}</button>
              </div>
            </div>
          )}

          {isClaude && state.rateLimited && !state.running && (
            <div className={`${card} p-3 space-y-2 bg-muted`} role="alert" data-testid="rate-limit-card">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold">
                <UserRound size={15} strokeWidth={1.75} /> {accountName} {' '}{t("llegó a su límite de uso")}</div>
              {autoSwitch === 'searching' ? (
                <p className="text-[12px] opacity-80 flex items-center gap-1.5" data-testid="auto-switch-searching">
                  <Loader2 size={12} strokeWidth={1.75} className="animate-spin" /> {t("Buscando otra cuenta con cuota disponible…")}</p>
              ) : (
                <p className="text-[12px] opacity-80">
                  {autoSwitch === 'none' ? t("Ninguna otra cuenta con sesión iniciada tiene cuota disponible ahora.") + ' ' : ''}
                  {t("Puedes esperar a que se reinicie o seguir esta misma conversación con otra de tus cuentas.")}</p>
              )}
              {autoSwitch === 'idle' && loadChatPrefs().autoSwitchAccount !== true && (
                <p className="text-[11px] opacity-60" data-testid="auto-switch-hint">
                  {t("Si quieres que yanote cambie de cuenta solo la próxima vez, actívalo en «Cambiar de cuenta».")}</p>
              )}
              <button type="button" onClick={() => setAccountMenuOpen(true)} className={`${btn} h-7 px-2.5 bg-accent text-foreground`}>
                <UserRound size={11} strokeWidth={1.75} /> {' '}{t("Cambiar de cuenta")}</button>
            </div>
          )}

          {state.running && !streamingSomething && (
            <div className="flex items-center gap-1.5 text-[11px] font-semibold opacity-60">
              <Loader2 size={12} strokeWidth={1.75} className="animate-spin" />
              {state.status === 'compacting'
                ? t("Compactando conversación…")
                : pendingPermissions(state.items).length > 0
                ? t("Esperando tu respuesta…")
                : t("Trabajando…")}
            </div>
          )}
        </div>
      </div>

      <div className="relative shrink-0 [&>*]:pointer-events-auto">
        <SpeechPlayerBar speech={speech} />
      </div>

      {/* Composer */}
      <div className="shrink-0 border-t border-border p-2 bg-background">
        <div className="max-w-3xl mx-auto relative">
          {suggestions.length > 0 && (
            <div role="listbox" className={`${card} absolute bottom-full mb-1.5 left-0 right-0 py-1 z-20 max-h-56 overflow-auto`}>
              {suggestions.map((c, i) => (
                <button
                  key={c.name}
                  type="button"
                  role="option"
                  aria-selected={i === cmdIndex}
                  onMouseDown={(e) => {
                    e.preventDefault();
                    setDraft(`/${c.name.replace(/^\//, '')} `);
                    inputRef.current?.focus();
                  }}
                  className={`w-full text-left px-2 py-1 flex gap-2 items-baseline cursor-pointer ${i === cmdIndex ? 'bg-accent text-foreground' : ''}`}
                >
                  <span className="text-[12px] font-semibold font-mono shrink-0">/{c.name.replace(/^\//, '')}</span>
                  <span className="text-[11px] opacity-70 truncate">{c.description}</span>
                </button>
              ))}
            </div>
          )}

          <div className={`${card} p-1.5 focus-within:shadow-sm`}>
            {images.length > 0 && (
              <div className="flex flex-wrap gap-1.5 mb-1.5">
                {images.map((img, i) => (
                  <div key={i} className="relative">
                    <img src={img.url} alt="" className="h-12 w-12 object-cover rounded-md border border-border" />
                    <button
                      type="button"
                      aria-label={t("Quitar imagen")}
                      onClick={() => setImages((prev) => prev.filter((_, j) => j !== i))}
                      className="absolute -top-1.5 -right-1.5 h-4 w-4 rounded-full bg-destructive border border-border flex items-center justify-center cursor-pointer"
                    >
                      <X size={8} strokeWidth={4} className="text-foreground" />
                    </button>
                  </div>
                ))}
              </div>
            )}
            <textarea
              spellCheck={true}
              lang={getLanguage()}
              data-chat-composer
              ref={inputRef}
              value={draft}
              rows={1}
              onChange={onDraftChange}
              onKeyDown={onKeyDown}
              onPaste={(e) => {
                const files = Array.from(e.clipboardData.files);
                if (files.some((f) => f.type.startsWith('image/'))) {
                  e.preventDefault();
                  void addFiles(files);
                }
              }}
              onDrop={(e) => {
                const files = Array.from(e.dataTransfer.files);
                if (files.some((f) => f.type.startsWith('image/'))) {
                  e.preventDefault();
                  void addFiles(files);
                }
              }}
              placeholder={state.ended ? t("Sesión terminada — pulsa Reanudar") : state.running ? t("Escribe para encolar otro mensaje…") : provider === 'codex' ? t("Pregúntale a Codex…") : t("Pregúntale a {0}… ( / comandos )", [agentName])}
              disabled={state.ended}
              aria-label={t("Mensaje para {0}", [agentName])}
              className="w-full resize-none bg-transparent outline-none text-[13px] leading-snug px-1 py-0.5 placeholder:text-foreground/40 dark:placeholder:text-muted-foreground"
            />
            <div className="flex items-end gap-1 mt-1">
              {/* Pickers wrap onto a second line on narrow windows; send/stop stay pinned right */}
              <div className="flex flex-1 min-w-0 flex-wrap items-center gap-1">
              <Select
                size="xs"
                value={mode}
                onChange={(e) => void changeMode(e.target.value)}
                title={modes.find((m) => m.value === mode)?.hint}
                aria-label={t("Modo de permisos")}
                className={`max-w-[9.5rem] px-1 font-semibold ${
                  mode === 'bypassPermissions' || mode === 'danger-full-access' || mode === 'full-access'
                    ? 'bg-destructive text-destructive-foreground hover:bg-destructive/90'
                    : mode === 'plan'
                    ? 'bg-secondary text-foreground'
                    : mode === 'acceptEdits' || mode === 'accept-edits' || mode === 'auto'
                    ? 'bg-success/15 text-foreground'
                    : 'bg-card dark:bg-muted'
                }`}
              >
                {modes.map((m) => (
                  <option key={m.value} value={m.value} title={m.hint}>
                    {m.label}
                  </option>
                ))}
              </Select>
              {state.models.length > 0 && (
                <Select
                  size="xs"
                  value={selectedModel || modelInfo?.value || ''}
                  onChange={(e) => void changeModel(e.target.value)}
                  aria-label={t("Modelo")}
                  title={modelInfo?.description || t("Modelo")}
                  className="max-w-[9.5rem] px-1 font-semibold bg-card dark:bg-muted"
                >
                  {!modelInfo && <option value="">{t("Modelo")}</option>}
                  {state.models.map((m) => (
                    <option key={m.value} value={m.value} title={m.description}>
                      {modelOptionLabel(m)}
                    </option>
                  ))}
                </Select>
              )}
              {starting && state.models.length === 0 && <LoadingSkeleton label={t("Cargando modelos disponibles")} variant="line" className="max-w-24 py-1.5" />}
              {effortLevels.length > 0 && (
                <Select
                  size="xs"
                  value={shownEffort}
                  onChange={(e) => void changeEffort(e.target.value as ClaudeEffortLevel | '')}
                  aria-label={t("Esfuerzo")}
                  title={t("Esfuerzo de razonamiento para {0} (se recuerda por modelo)", [modelInfo?.displayName ?? t("este modelo")])}
                  className={`max-w-[7rem] px-1 font-semibold ${
                    shownEffort === 'max' || shownEffort === 'xhigh' ? 'bg-secondary text-foreground' : 'bg-card dark:bg-muted'
                  }`}
                >
                  <option value="">{shownEffort ? t("Predeterminado") : t("Esfuerzo")}</option>
                  {effortLevels.map((l) => (
                    <option key={l} value={l}>
                      {EFFORT_LABELS[l]}
                    </option>
                  ))}
                </Select>
              )}
              <label title={t("Adjuntar imagen")} className={`${btn} h-6 w-6 bg-card dark:bg-muted`}>
                <ImagePlus size={12} strokeWidth={1.75} />
                <input
                  type="file"
                  accept="image/*"
                  multiple
                  className="hidden"
                  onChange={(e) => {
                    void addFiles(Array.from(e.target.files || []));
                    e.target.value = '';
                  }}
                />
              </label>
              </div>
              {state.running && (
                <button type="button" onClick={interrupt} title={t("Detener (Esc)")} aria-label={t("Detener")} className={`${btn} h-7 w-7 bg-destructive text-destructive-foreground`}>
                  <Square size={11} strokeWidth={1.75} fill="currentColor" />
                </button>
              )}
              <button
                type="button"
                onClick={() => void send()}
                disabled={starting || !backend || state.ended || (!draft.trim() && images.length === 0)}
                title={t("Enviar (Enter)")}
                aria-label={t("Enviar")}
                className={`${btn} h-7 w-7 bg-accent text-foreground`}
              >
                <ArrowUp size={14} strokeWidth={1.75} />
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

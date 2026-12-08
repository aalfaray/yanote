import { t, useLanguage, configureLanguage } from './lib/i18n';
import React, { useState, useEffect, useCallback, useRef } from 'react';
import { TitleBar } from './components/TitleBar';
import { TabBar } from './components/TabBar';
import { Editor } from './components/Editor';
import { TerminalView } from './components/TerminalView';
import { ClaudeChatView } from './components/ClaudeChatView';
import { UpdateNotice } from './components/UpdateNotice';
import { SettingsModal } from './components/SettingsModal';
import { RecentFilesDrawer } from './components/RecentFilesDrawer';
import { addRecentFile, removeRecentFile } from './lib/recentFiles';
import { ConfirmModal } from './components/ui/ConfirmModal';
import type { TabItem, TerminalShell, RecentFile, OpenTarget, SavedIdea, ChatProvider } from './types/desktop';
import { Save, Check, AlertCircle, FileText, FileDown } from 'lucide-react';
import { parentDir, isMarkdownFile, baseName, notePathOf } from './lib/paths';
import { copyText } from './lib/clipboard';
import { ClaudeUsageMeter, useClaudeUsage } from './components/ClaudeUsageMeter';
import { AntigravityUsageMeter } from './components/AntigravityUsageMeter';
import { useAntigravityUsage } from './hooks/useAntigravityUsage';
import { LoadingSkeleton } from './components/ui/Skeleton';
import { chatNotificationFor } from './lib/claudeNotify';
import { PROVIDER_LABELS } from './lib/chatBackends';
import { DismissButton } from './components/ui/DismissButton';
import { IdeasDrawer } from './components/IdeasDrawer';
import { addIdea, removeIdea } from './lib/ideas';
import { toSavedTabs, restoreTab } from './lib/session';
import { installMobileActions, publishMobileNotes, publishMobileTabs } from './lib/mobileMirror';
import { useAppContextMenu } from './hooks/useAppContextMenu';
import { readAloudTarget, requestReadAloud } from './lib/readAloud';
import { logError } from './lib/logger';
import { AppContextMenu } from './components/ui/AppContextMenu';
import { FileExplorer, MIN_EXPLORER_WIDTH, MAX_EXPLORER_WIDTH } from './components/FileExplorer';

const STARTUP_TAB_ID = 'tab-startup';
// index.html reads this before the app loads so a reload starts on the right background
const DARK_MODE_CACHE_KEY = 'yanote:darkMode';

function applyDarkClass(dark: boolean) {
  document.documentElement.classList.toggle('dark', dark);
  try {
    localStorage.setItem(DARK_MODE_CACHE_KEY, dark ? '1' : '0');
  } catch {
    // Storage unavailable: only the reload background is affected
  }
}

export const App: React.FC = () => {
  useLanguage();
  // Tabs State
  const [tabs, setTabs] = useState<TabItem[]>([
    {
      id: STARTUP_TAB_ID,
      title: 'scratch-1.md',
      path: null,
      content: '',
      isDirty: false,
    },
  ]);
  const [activeTabId, setActiveTabId] = useState<string>(STARTUP_TAB_ID);

  // Orca Mobile: the phone lists the chat tabs and acts on them, and reads/edits the notes
  useEffect(
    () =>
      installMobileActions((path, content) => {
        const same = (p: string | null) => Boolean(p) && p!.toLowerCase() === path.toLowerCase();
        // Only clean tabs: the main process refuses phone saves over unsaved desktop edits
        setTabs((prev) => prev.map((tab) => (same(tab.path) && !tab.isDirty ? { ...tab, content, revision: (tab.revision ?? 0) + 1 } : tab)));
      }),
    []
  );
  useEffect(() => {
    publishMobileTabs(
      tabs
        .filter((tab) => tab.kind === 'claude')
        .map((tab) => ({ tabId: tab.id, title: tab.title, provider: tab.provider ?? 'claude', active: tab.id === activeTabId }))
    );
    publishMobileNotes(
      tabs
        .filter((tab) => tab.kind !== 'claude' && tab.kind !== 'terminal' && tab.path)
        .map((tab) => ({ path: tab.path!, title: tab.title, isDirty: Boolean(tab.isDirty) }))
    );
  }, [tabs, activeTabId]);
  // Set once the previous session is restored: saving before that would wipe it
  const [sessionReady, setSessionReady] = useState(!window.yanoteAPI);
  // Settings > "Avisarme cuando Claude termine" (on by default)
  const notifyClaudeRef = useRef(true);
  // Claude account new chats start with (Settings > accounts / the chat's account menu)
  const activeAccountRef = useRef('default');
  // Codex / Antigravity accounts new chats of that agent use (each agent has its own accounts)
  const activeCodexAccountRef = useRef('default');
  const activeAgyAccountRef = useRef('default');
  const activeAccountFor = (provider: ChatProvider) =>
    provider === 'codex' ? activeCodexAccountRef : provider === 'antigravity' ? activeAgyAccountRef : activeAccountRef;

  // App & Window State
  const [isDarkMode, setIsDarkMode] = useState(false);
  const [notesDir, setNotesDir] = useState<string>('');
  const [notification, setNotification] = useState<{ text: string; type: 'success' | 'info' | 'error' } | null>(null);

  // Modals
  const [isSettingsOpen, setIsSettingsOpen] = useState(false);
  const [isFilesDrawerOpen, setIsFilesDrawerOpen] = useState(false);
  const [isIdeasOpen, setIsIdeasOpen] = useState(false);
  // Orca-style file explorer on the left (Ctrl+Shift+E); open state and width are remembered
  const [isExplorerOpen, setIsExplorerOpen] = useState(false);
  const [explorerWidth, setExplorerWidth] = useState(240);
  const [explorerFolder, setExplorerFolder] = useState<string | null>(null);
  const explorerFolderChanged = useRef(false);
  // Folder picked in the explorer: where the + button opens new chats and terminals
  const [explorerTarget, setExplorerTarget] = useState<string | undefined>(undefined);
  const explorerChanged = useRef(false);
  const [ideas, setIdeas] = useState<SavedIdea[]>([]);
  const ideasRef = useRef<SavedIdea[]>([]);
  const [recentFiles, setRecentFiles] = useState<RecentFile[]>([]);
  const [openingFiles, setOpeningFiles] = useState(0);
  const withFileLoading = useCallback(async <T,>(read: () => Promise<T>) => {
    setOpeningFiles((n) => n + 1);
    try { return await read(); } finally { setOpeningFiles((n) => n - 1); }
  }, []);
  const recentFilesRef = useRef<RecentFile[]>([]);
  const [closingTab, setClosingTab] = useState<TabItem | null>(null);
  const [isQuitConfirmOpen, setIsQuitConfirmOpen] = useState(false);
  const [windowOpacity, setWindowOpacity] = useState(1);
  const appearanceChanged = useRef({ dark: false, opacity: false });
  // Tab that should receive keyboard focus as soon as it renders (newly created tabs)
  const [focusTabId, setFocusTabId] = useState<string | null>(null);
  const clearFocusRequest = useCallback(() => setFocusTabId(null), []);
  const [editorViewMode, setEditorViewMode] = useState<'rich-text' | 'source'>('rich-text');

  const tabsRef = useRef(tabs);
  tabsRef.current = tabs;
  const activeTabIdRef = useRef(activeTabId);
  // Latest "open file" handler, so the Ctrl+O shortcut never uses a stale tabs list
  const openFileRef = useRef<(() => void) | null>(null);
  activeTabIdRef.current = activeTabId;

  // Auto-hide notification
  useEffect(() => {
    if (notification) {
      const timer = setTimeout(() => setNotification(null), 3000);
      return () => clearTimeout(timer);
    }
  }, [notification]);

  // Notes folder (used for new notes) & app config
  const refreshNotes = useCallback(async () => {
    if (!window.yanoteAPI) return;
    try {
      const dir = await window.yanoteAPI.getNotesPath();
      setNotesDir(dir);
      const config = await window.yanoteAPI.getAppConfig();
      notifyClaudeRef.current = config?.notifyClaude !== false;
    } catch (err) {
      logError('App.refreshNotes', err);
    }
  }, []);

  useEffect(() => {
    const initApp = async () => {
      if (window.yanoteAPI) {
        try {
          const config = await window.yanoteAPI.getAppConfig();
          const locale = await window.yanoteAPI.getLocaleInfo?.().catch((err) => { logError('App.locale', err); return undefined; });
          configureLanguage(config.language || 'auto', locale?.systemLanguages);
          if (Array.isArray(config.ideas)) {
            ideasRef.current = config.ideas;
            setIdeas(config.ideas);
          }
          if (Array.isArray(config.recentFiles)) {
            recentFilesRef.current = config.recentFiles;
            setRecentFiles(config.recentFiles);
          }
          notifyClaudeRef.current = config.notifyClaude !== false;
          if (typeof config.activeClaudeAccount === 'string') activeAccountRef.current = config.activeClaudeAccount;
          if (typeof config.activeCodexAccount === 'string') activeCodexAccountRef.current = config.activeCodexAccount;
          if (typeof config.activeAgyAccount === 'string') activeAgyAccountRef.current = config.activeAgyAccount;
          if (!appearanceChanged.current.opacity && typeof config.opacity === 'number') setWindowOpacity(config.opacity);
          if (!explorerChanged.current) {
            setIsExplorerOpen(config.explorerOpen === true);
            if (typeof config.explorerWidth === 'number') setExplorerWidth(Math.max(MIN_EXPLORER_WIDTH, Math.min(MAX_EXPLORER_WIDTH, config.explorerWidth)));
          }
          if (!explorerFolderChanged.current && typeof config.explorerFolder === 'string' && config.explorerFolder) {
            setExplorerFolder(config.explorerFolder);
          }
          const dark = Boolean(config.darkMode);
          if (!appearanceChanged.current.dark) setIsDarkMode(dark);
          if (!appearanceChanged.current.dark) applyDarkClass(dark);

          // Reopen the tabs left open last time: notes (that still exist), unsaved notes,
          // terminals and Claude chats (resumed), in the same order
          const saved = Array.isArray(config.openTabs) ? config.openTabs : [];
          const restored: TabItem[] = [];
          let activeRestored: TabItem | undefined;
          const stamp = Date.now();
          for (const [i, t] of saved.entries()) {
            const id = `${t.kind === 'claude' ? 'claude' : t.kind === 'terminal' ? 'term' : 'tab'}-restored-${i}-${stamp}`;
            let tab: TabItem | null = restoreTab(t, id);
            if (!tab && (!t.kind || t.kind === 'note')) {
              const contentRes = await withFileLoading(() => window.yanoteAPI!.readFile(t.path));
              if (contentRes.success && contentRes.content !== undefined) {
                tab = { id, title: t.title, path: t.path, content: contentRes.content, isDirty: false, isPinned: t.isPinned };
              }
            }
            if (tab && (!t.kind || t.kind === 'note') && !Number.isInteger(config.activeTabIndex) && t.path === config.activeTabPath) activeRestored = tab;
            if (!tab) continue;
            restored.push(tab);
            if (i === config.activeTabIndex) activeRestored = tab;
          }

          // Only replace the startup placeholder, never tabs the user already opened
          const untouched = (prev: TabItem[]) => prev.length === 1 && prev[0].id === STARTUP_TAB_ID && !prev[0].isDirty && !prev[0].content;
          if (restored.length && untouched(tabsRef.current)) {
            const active = activeRestored || restored[restored.length - 1];
            setTabs((prev) => (untouched(prev) ? restored : prev));
            setActiveTabId((prevId) => (prevId === STARTUP_TAB_ID ? active.id : prevId));
          }
        } catch (err) {
          logError('App.init', err);
        }
        setSessionReady(true);
        // Launched with a folder/file ("Abrir con yanote"): open it once the notes are in place
        try {
          const target = await window.yanoteAPI.takeOpenTarget?.();
          if (target) await openTargetRef.current(target);
        } catch (err) {
          logError('App.openTarget', err);
        }
      }
    };
    initApp();
  }, []);

  // Persist pending edits as well as paths, with a debounce while typing.
  const savedTabs = toSavedTabs(tabs);
  const sessionKey = JSON.stringify([savedTabs, Math.max(0, tabs.findIndex((t) => t.id === activeTabId))]);
  useEffect(() => {
    if (!sessionReady || !window.yanoteAPI) return;
    const timer = setTimeout(() => {
      const [openTabs, activeTabIndex] = JSON.parse(sessionKey);
      void window.yanoteAPI?.saveAppConfig({ openTabs, activeTabIndex });
    }, 800);
    return () => clearTimeout(timer);
  }, [sessionKey, sessionReady]);
  /** Writes the session right away (on quit the debounced save may not have run yet). */

  const saveSession = () => {
    if (!sessionReady || !window.yanoteAPI) return Promise.resolve();
    const [openTabs, activeTabIndex] = JSON.parse(sessionKey);
    return window.yanoteAPI
      .saveAppConfig({ openTabs, activeTabIndex })
      .then(() => undefined)
      .catch((err) => logError('App.saveSession', err));
  };

  // Dark Mode Toggle
  const handleToggleDarkMode = useCallback(async () => {
    appearanceChanged.current.dark = true;
    setIsDarkMode((prev) => {
      const next = !prev;
      applyDarkClass(next);
      if (window.yanoteAPI) {
        window.yanoteAPI.saveAppConfig({ darkMode: next }).catch((err) => {
          logError('App.saveDarkMode', err);
        });
      }
      setNotification({
        type: 'info',
        text: next ? t("🌙 Modo Oscuro Activado") : t("☀️ Modo Claro Activado"),
      });
      return next;
    });
  }, []);

  // Window transparency: update the UI immediately, the main process applies & persists it
  const handleChangeOpacity = useCallback((value: number) => {
    appearanceChanged.current.opacity = true;
    const next = Math.min(1, Math.max(0.3, value));
    setWindowOpacity(next);
    window.yanoteAPI?.setOpacity?.(next).catch((err) => {
      logError('App.setOpacity', err);
    });
  }, []);

  // Tab Management (Orca Style)
  // Ids are generated and activated OUTSIDE the state updaters: StrictMode runs updaters
  // twice, which would otherwise activate an id that never made it into the tab list.
  const handleNewTab = () => {
    const newId = `tab-${Date.now()}-${Math.random().toString(36).substring(2, 8)}`;
    setTabs((prev) => {
      const scratchCount = prev.filter((t) => t.title.startsWith('scratch-')).length + 1;
      const newTitle = `scratch-${scratchCount}.md`;
      const newTab: TabItem = {
        id: newId,
        title: newTitle,
        path: null,
        content: '',
        isDirty: true,
      };
      return [...prev, newTab];
    });
    setActiveTabId(newId);
    setFocusTabId(newId);
  };

  const handleNewTerminal = (shell: TerminalShell, options: { title?: string; initialCommand?: string; cwd?: string } = {}) => {
    const newId = `term-${Date.now()}-${Math.random().toString(36).substring(2, 8)}`;
    // Open where the user is: the folder of the active note, else (main process) the notes folder
    const current = tabs.find((t) => t.id === activeTabId);
    const cwd = options.cwd ?? (current?.kind === 'terminal' || current?.kind === 'claude' ? current.cwd : parentDir(current?.path ?? null) ?? undefined);
    setTabs((prev) => {
      const baseName = shell === 'powershell' ? 'PowerShell' : 'CMD';
      const count = prev.filter((t) => t.kind === 'terminal' && t.shell === shell).length + 1;
      const newTab: TabItem = {
        id: newId,
        title: options.title || (count > 1 ? `${baseName} ${count}` : baseName),
        path: null,
        content: '',
        isDirty: false,
        kind: 'terminal',
        shell,
        cwd,
        initialCommand: options.initialCommand,
      };
      return [...prev, newTab];
    });
    setActiveTabId(newId);
  };

  const handleNewClaude = (folder?: string, initialDraft?: string, provider: ChatProvider = 'claude') => {
    const newId = `${provider}-${Date.now()}-${Math.random().toString(36).substring(2, 8)}`;
    // Same folder rule as terminals: where the active note lives, else the notes folder
    const current = tabs.find((t) => t.id === activeTabId);
    const cwd =
      folder ??
      (current?.kind === 'terminal' || current?.kind === 'claude' ? current.cwd : parentDir(current?.path ?? null) ?? undefined);
    setTabs((prev) => {
      const baseName = PROVIDER_LABELS[provider];
      const count = prev.filter((t) => t.kind === 'claude' && (t.provider ?? 'claude') === provider).length + 1;
      return [
        ...prev,
        {
          id: newId,
          title: count > 1 ? `${baseName} ${count}` : baseName,
          path: null,
          content: '',
          isDirty: false,
          kind: 'claude',
          cwd,
          ...(provider !== 'claude' ? { provider } : {}),
          // From a chat of the same agent: same account; otherwise the account picked last
          accountId:
            current?.kind === 'claude' && (current.provider ?? 'claude') === provider && current.accountId
              ? current.accountId
              : activeAccountFor(provider).current,
          ...(initialDraft ? { initialDraft } : {}),
        },
      ];
    });
    setActiveTabId(newId);
  };

  /** Sign-in runs Claude Code's own `auth login` in a terminal tab: yanote never sees the credentials */

  const handleClaudeLogin = async (account: { id: string; name: string }) => {
    const command = (await window.yanoteAPI?.claudeAccounts?.loginCommand(account.id)) || 'claude auth login';
    const title = account.id === 'default' ? t("Iniciar sesión en Claude") : t("Iniciar sesión: {0}", [account.name]);
    handleNewTerminal('powershell', { title, initialCommand: command });
  };

  /** Codex's official `codex login` for that account (its own CODEX_HOME), in a terminal tab */
  const handleCodexLogin = async (account: { id: string; name: string }, cwd?: string) => {
    try {
      const command = (await window.yanoteAPI?.codexAccounts?.loginCommand(account.id)) || (await window.yanoteAPI?.codexLoginCommand?.());
      const title = account.id === 'default' ? t("Iniciar sesión en Codex") : t("Iniciar sesión en Codex: {0}", [account.name]);
      if (command) handleNewTerminal('powershell', { title, initialCommand: command, cwd });
    } catch (err) { logError('App.codexLogin', err, { accountId: account.id }); }
  };

  /** Antigravity's own Google sign-in for that account (yanote first puts that account in place) */
  const handleAgyLogin = async (account: { id: string; name: string }, cwd?: string, tabId?: string) => {
    try {
      // The chat asking moves to that account itself: it isn't "another open chat"
      const command = await window.yanoteAPI?.agyAccounts?.loginCommand(account.id, tabId);
      const title = account.id === 'default' ? t("Iniciar sesión en Antigravity") : t("Iniciar sesión en Antigravity: {0}", [account.name]);
      if (command) handleNewTerminal('powershell', { title, initialCommand: command, cwd });
    } catch (err) {
      logError('App.agyLogin', err, { accountId: account.id });
      setNotification({ type: 'error', text: err instanceof Error ? err.message : String(err) });
    }
  };

  // A chat moved to another account: remember it on the tab and for the next chats
  const handleChatAccountChange = (tabId: string, accountId: string) => {
    activeAccountFor(tabsRef.current.find((t) => t.id === tabId)?.provider ?? 'claude').current = accountId;
    setTabs((prev) => prev.map((t) => (t.id === tabId ? { ...t, accountId } : t)));
  };

  const handleSelectTab = (id: string) => {
    setActiveTabId(id);
  };

  const executeCloseTab = useCallback((id: string) => {
    setTabs((prev) => {
      const nextTabs = prev.filter((t) => t.id !== id);
      // The last tab can be closed too: the window then shows "Ninguna nota abierta"
      if (activeTabIdRef.current === id) setActiveTabId(nextTabs.length > 0 ? nextTabs[nextTabs.length - 1].id : '');
      return nextTabs;
    });
    setClosingTab(null);
  }, []);

  const handleCloseTab = useCallback((id: string) => {
    const currentTabs = tabsRef.current;
    const tabToClose = currentTabs.find((t) => t.id === id);
    if (!tabToClose) return;
    if (tabToClose.isPinned) return; // Pinned tabs cannot be closed without unpinning
    if (tabToClose.isDirty) {
      setClosingTab(tabToClose);
      return;
    }
    executeCloseTab(id);
  }, [executeCloseTab]);

  const handleTogglePinTab = useCallback((id: string) => {
    setTabs((prev) => {
      const target = prev.find((t) => t.id === id);
      if (!target) return prev;
      const isNowPinned = !target.isPinned;
      const updated = prev.map((t) => (t.id === id ? { ...t, isPinned: isNowPinned } : t));
      setNotification({
        type: 'info',
        text: isNowPinned ? t("📌 Pestaña fijada: {0}", [target.title]) : t("Pestaña desfijada: {0}", [target.title]),
      });
      return [...updated.filter((t) => t.isPinned), ...updated.filter((t) => !t.isPinned)];
    });
  }, []);

  const handleCloseOthers = useCallback((id: string) => {
    const currentTabs = tabsRef.current;
    const unpinnedOthers = currentTabs.filter((t) => t.id !== id && !t.isPinned);
    if (unpinnedOthers.length === 0) return;

    const dirtyOther = unpinnedOthers.find((t) => t.isDirty);
    if (dirtyOther) {
      setClosingTab(dirtyOther);
      return;
    }

    setTabs((prev) => prev.filter((t) => t.id === id || t.isPinned));
    setActiveTabId(id);
    setNotification({
      type: 'info',
      text: t("Otras pestañas cerradas"),
    });
  }, []);

  const handleCloseAll = useCallback(() => {
    const currentTabs = tabsRef.current;
    const unpinned = currentTabs.filter((t) => !t.isPinned);
    const dirtyTab = unpinned.find((t) => t.isDirty);
    if (dirtyTab) {
      setClosingTab(dirtyTab);
      return;
    }

    const pinned = currentTabs.filter((t) => t.isPinned);
    if (pinned.length > 0) {
      setTabs(pinned);
      setActiveTabId(pinned[0].id);
    } else {
      // Everything closes: "+" opens a new tab
      setTabs([]);
      setActiveTabId('');
    }
    setNotification({
      type: 'info',
      text: t("Pestañas cerradas"),
    });
  }, []);

  const handleTogglePreview = useCallback(() => {
    setEditorViewMode((prev) => {
      const next = prev === 'rich-text' ? 'source' : 'rich-text';
      setNotification({
        type: 'info',
        text: next === 'source' ? t("📝 Modo Código Fuente Markdown") : t("👁️ Modo Vista Previa Enriquecida"),
      });
      return next;
    });
  }, []);

  // Tab menu > copy id / path / relative path (TabBar only forwards the click)
  const copyAndNotify = useCallback(async (text: string, done: string, scope: string) => {
    const ok = await copyText(text, scope);
    setNotification(ok ? { type: 'success', text: `✓ ${done}: ${text}` } : { type: 'error', text: t("No se pudo copiar al portapapeles") });
  }, []);
  const handleCopyId = useCallback((tab: TabItem) => void copyAndNotify(tab.id, t("ID copiado"), 'App.copyId'), [copyAndNotify]);
  const handleCopyPath = useCallback(
    (tab: TabItem) => void copyAndNotify(notePathOf(tab, notesDir), t("Ruta copiada"), 'App.copyPath'),
    [copyAndNotify, notesDir]
  );
  const handleCopyRelativePath = useCallback(
    (tab: TabItem) => void copyAndNotify(tab.title, t("Ruta relativa copiada"), 'App.copyRelativePath'),
    [copyAndNotify]
  );

  const handleRevealInExplorer = useCallback(async (tab: TabItem) => {
    if (window.yanoteAPI?.revealInExplorer) {
      const res = await window.yanoteAPI.revealInExplorer(tab.path || undefined);
      if (res.success) {
        setNotification({
          type: 'success',
          text: t("✓ Abriendo en el Explorador de archivos"),
        });
      } else {
        setNotification({
          type: 'info',
          text: t("Explorador: {0}", [res.error || 'Abierto']),
        });
      }
    } else {
      setNotification({
        type: 'info',
        text: t("Explorador (navegador): {0}", [tab.path || tab.title]),
      });
    }
  }, []);

  const handleToggleExplorer = useCallback(() => {
    explorerChanged.current = true;
    setIsExplorerOpen((prev) => {
      const next = !prev;
      window.yanoteAPI?.saveAppConfig({ explorerOpen: next }).catch((err) => logError('App.saveExplorerOpen', err));
      return next;
    });
  }, []);

  // Width is saved once the drag settles
  useEffect(() => {
    if (!explorerChanged.current || !window.yanoteAPI) return;
    const timer = setTimeout(() => {
      window.yanoteAPI?.saveAppConfig({ explorerWidth }).catch((err) => logError('App.saveExplorerWidth', err));
    }, 500);
    return () => clearTimeout(timer);
  }, [explorerWidth]);

  // Global keyboard shortcuts (Ctrl+Shift+D to toggle dark mode, Ctrl+Shift+E explorer, Ctrl+W, Ctrl+Alt+W, Ctrl+O)
  useEffect(() => {
    const handleGlobalKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'o') {
        e.preventDefault();
        openFileRef.current?.();
      } else if ((e.ctrlKey || e.metaKey) && e.shiftKey && !e.altKey && e.key.toLowerCase() === 'e') {
        e.preventDefault();
        handleToggleExplorer();
      } else if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'd') {
        e.preventDefault();
        handleToggleDarkMode();
      } else if ((e.ctrlKey || e.metaKey) && e.altKey && e.key.toLowerCase() === 'w') {
        e.preventDefault();
        handleCloseAll();
      } else if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'w') {
        e.preventDefault();
        if (activeTabIdRef.current) {
          handleCloseTab(activeTabIdRef.current);
        }
      }
    };
    window.addEventListener('keydown', handleGlobalKeyDown);
    return () => window.removeEventListener('keydown', handleGlobalKeyDown);
  }, [handleToggleDarkMode, handleToggleExplorer, handleCloseAll, handleCloseTab]);

  const handleRenameTab = async (id: string, newTitle: string) => {
    const tab = tabs.find((t) => t.id === id);
    if (!tab) return;

    if (tab.path && window.yanoteAPI) {
      // Rename file on disk
      const newPath = tab.path.replace(/[^\\/]+$/, newTitle);
      const res = await window.yanoteAPI.renameFile(tab.path, newPath);
      if (res.success) {
        setTabs((prev) =>
          prev.map((t) => (t.id === id ? { ...t, title: newTitle, path: newPath } : t))
        );
        refreshNotes();
        return;
      }
    }
    // Scratchpad / terminal tab rename in memory (terminals have nothing to save)
    const isTerminal = tab.kind === 'terminal' || tab.kind === 'claude';
    setTabs((prev) =>
      prev.map((t) => (t.id === id ? { ...t, title: newTitle, isDirty: !isTerminal, customTitle: true } : t))
    );
  };

  const handleContentChange = (content: string, isNormalization = false) => {
    // Opening a note makes the rich editor reformat it: keep that text, but it isn't an unsaved edit
    setTabs((prev) =>
      prev.map((t) => (t.id === activeTabId ? { ...t, content, isDirty: isNormalization ? t.isDirty : true } : t))
    );
  };

  // Save current active tab to disk
  const handleSaveActiveTab = async () => {
    const activeTab = tabs.find((t) => t.id === activeTabId);
    if (!activeTab || activeTab.kind === 'terminal' || activeTab.kind === 'claude') return;

    if (!window.yanoteAPI) {
      // Browser preview fallback
      setTabs((prev) =>
        prev.map((t) => (t.id === activeTabId ? { ...t, isDirty: false } : t))
      );
      setNotification({ type: 'success', text: t("Nota guardada (modo navegador): {0}", [activeTab.title]) });
      return;
    }

    try {
      let targetPath = activeTab.path;
      if (!targetPath) {
        // Generate path inside notes directory
        const baseDir = notesDir || (await window.yanoteAPI.getNotesPath());
        const sep = baseDir.includes('\\') ? '\\' : '/';
        targetPath = `${baseDir}${sep}${activeTab.title}`;
      }

      const res = await window.yanoteAPI.writeFile(targetPath, activeTab.content);
      if (res.success) {
        setTabs((prev) =>
          prev.map((t) =>
            t.id === activeTabId ? { ...t, path: targetPath, isDirty: false } : t
          )
        );
        setNotification({
          type: 'success',
          text: t("✓ Guardado: {0}", [activeTab.title]),
        });
        // A note saved for the first time joins the history
        if (!activeTab.path) recordRecentFiles([{ path: targetPath, name: activeTab.title }]);
        await refreshNotes();
      } else {
        setNotification({
          type: 'error',
          text: t("Error al guardar: {0}", [res.error]),
        });
      }
    } catch (err: any) {
      setNotification({ type: 'error', text: err.message });
    }
  };

  // Export a note to PDF (rendered Markdown, A4), then open it so the user sees the result
  const handleExportPdf = useCallback(async (tab: TabItem) => {
    if (tab.kind === 'terminal' || tab.kind === 'claude') return;
    if (!window.yanoteAPI?.exportPdf) {
      setNotification({ type: 'info', text: t("Exportar a PDF solo está disponible en la app de escritorio") });
      return;
    }
    try {
      const { markdownToPrintHtml } = await import('./lib/exportPdf');
      const folder = parentDir(tab.path) ?? undefined;
      const html = markdownToPrintHtml(tab.content, tab.title.replace(/\.(md|markdown|mdx)$/i, ''), folder);
      const res = await window.yanoteAPI.exportPdf({ html, defaultName: tab.title, defaultDir: folder });
      if (res.success && res.path) {
        setNotification({ type: 'success', text: t("✓ PDF exportado: {0}", [res.path.split(/[\\/]/).pop()]) });
        void window.yanoteAPI.openPath?.(res.path);
      } else if (!res.canceled) {
        setNotification({ type: 'error', text: t("No se pudo exportar: {0}", [res.error]) });
      }
    } catch (err: any) {
      setNotification({ type: 'error', text: t("No se pudo exportar: {0}", [err?.message ?? err]) });
    }
  }, []);

  // Opens a file in a tab, or focuses the tab if that file is already open
  const openFileInTab = (filePath: string, name: string, content: string) => {
    const existing = tabs.find((t) => t.path === filePath);
    if (existing) {
      setActiveTabId(existing.id);
      return;
    }
    const newTab: TabItem = {
      id: `tab-${name}-${Date.now()}`,
      title: name,
      path: filePath,
      content,
      isDirty: false,
    };
    // The empty start-up note is just a placeholder: the file takes its place
    const isBlankPlaceholder = (prev: TabItem[]) =>
      prev.length === 1 && !prev[0].path && !prev[0].kind && !prev[0].content && !prev[0].isDirty;
    setTabs((prev) => (isBlankPlaceholder(prev) ? [newTab] : [...prev, newTab]));
    setActiveTabId(newTab.id);
  };

  // --- Recent files history (title bar "Archivos recientes") ---
  const updateRecentFiles = (next: RecentFile[]) => {
    recentFilesRef.current = next;
    setRecentFiles(next);
    void window.yanoteAPI?.saveAppConfig({ recentFiles: next });
  };
  const recordRecentFiles = (files: { path: string; name: string }[]) => {
    if (!files.length) return;
    const now = Date.now();
    // Last one ends up first, matching the order they were opened in
    updateRecentFiles(files.reduce((list, f, i) => addRecentFile(list, f, now + i), recentFilesRef.current));
  };

  const handleOpenRecent = async (file: RecentFile) => {
    const existing = tabs.find((t) => t.path === file.path);
    if (existing) {
      setActiveTabId(existing.id);
      recordRecentFiles([file]);
      return;
    }
    if (!window.yanoteAPI) return;
    const res = await withFileLoading(() => window.yanoteAPI!.readFile(file.path));
    if (res.success && res.content !== undefined) {
      openFileInTab(file.path, file.name, res.content);
      recordRecentFiles([file]);
    } else {
      // Moved or deleted: drop it from the history
      updateRecentFiles(removeRecentFile(recentFilesRef.current, file.path));
      setNotification({ type: 'error', text: t("No se pudo abrir {0}: {1}", [file.name, res.error || t("ya no existe")]) });
    }
  };

  // Browse the disk for one or more .md files (new-tab menu / Ctrl+O); each opens in its own tab
  const handleOpenFile = async () => {
    if (!window.yanoteAPI?.openMarkdownFile) return;
    const res = await withFileLoading(() => window.yanoteAPI!.openMarkdownFile!());
    if (!res) return; // cancelled

    const now = Date.now();
    const newTabs: TabItem[] = [];
    let lastId: string | null = null;
    res.files.forEach((file, i) => {
      const existing = tabs.find((t) => t.path === file.path);
      if (existing) {
        lastId = existing.id;
        return;
      }
      const tab: TabItem = {
        id: `tab-${file.name}-${now}-${i}`,
        title: file.name,
        path: file.path,
        content: file.content,
        isDirty: false,
      };
      newTabs.push(tab);
      lastId = tab.id;
    });
    if (newTabs.length) setTabs((prev) => [...prev, ...newTabs]);
    if (lastId) setActiveTabId(lastId);
    recordRecentFiles(res.files);

    if (res.errors.length) {
      setNotification({ type: 'error', text: t("No se pudo abrir: {0}", [res.errors.join(' · ')]) });
    }
  };
  useEffect(() => {
    openFileRef.current = handleOpenFile;
  });

  // "Abrir con yanote" from Explorer: a folder becomes the working folder and gets a Claude chat
  // there; a markdown file opens in a tab. The main process already saved the folder in the config.
  const handleOpenTarget = async (target: OpenTarget) => {
    const name = target.path.split(/[\\/]/).filter(Boolean).pop() || target.path;
    if (target.type === 'folder') {
      setNotesDir(target.path);
      handleNewClaude(target.path);
      setNotification({ type: 'success', text: t("📂 Carpeta abierta: {0}", [name]) });
      return;
    }
    const res = await withFileLoading(async () => window.yanoteAPI?.readFile(target.path));
    if (res?.success && res.content !== undefined) {
      openFileInTab(target.path, name, res.content);
      recordRecentFiles([{ path: target.path, name }]);
    } else {
      setNotification({ type: 'error', text: t("No se pudo abrir {0}: {1}", [name, res?.error || t("error desconocido")]) });
    }
  };
  const openTargetRef = useRef(handleOpenTarget);
  useEffect(() => {
    openTargetRef.current = handleOpenTarget;
  });
  useEffect(() => window.yanoteAPI?.onOpenTarget?.((target) => void openTargetRef.current(target)), []);

  // --- Windows notification when a Claude chat finishes or waits for you, unless you're looking at it ---
  useEffect(
    () =>
      window.yanoteAPI?.onClaudeEvent?.((evt) => {
        if (!notifyClaudeRef.current) return;
        const tab = tabsRef.current.find((t) => t.id === evt.id);
        const note = chatNotificationFor(evt, tab?.title ?? 'Claude');
        // Skipped by the main process when this chat is the active tab of the focused window
        if (note) void window.yanoteAPI?.notify?.({ ...note, tabId: evt.id, skipIfFocused: activeTabIdRef.current === evt.id });
      }),
    []
  );
  // --- Ideas & pins from the right-click menu ---
  const updateIdeas = (next: SavedIdea[]) => {
    ideasRef.current = next;
    setIdeas(next);
    window.yanoteAPI?.saveAppConfig({ ideas: next })?.catch((err) => logError('App.updateIdeas', err, { count: next.length }));
  };
  const saveIdeaRef = useRef<(p: { text: string; chatTabId: string | null }) => void>(() => {});
  saveIdeaRef.current = ({ text, chatTabId }) => {
    try {
      // Where it came from: the chat it was selected in, else the tab on screen
      const from = tabs.find((t) => t.id === chatTabId) || tabs.find((t) => t.id === activeTabId);
      const cwd = from?.kind === 'claude' || from?.kind === 'terminal' ? from.cwd || notesDir : parentDir(from?.path ?? null) ?? undefined;
      updateIdeas(addIdea(ideasRef.current, { text, source: from?.title, cwd: cwd || undefined }));
      setNotification({ type: 'success', text: t("💡 Idea guardada") });
    } catch (err) {
      logError('App.saveIdea', err, { chatTabId });
      setNotification({ type: 'error', text: t("No se pudo guardar la idea") });
    }
  };
  const pinInChat = (text: string, tabId: string) => {
    try {
      const clean = text.trim();
      if (!clean) return;
      setTabs((prev) =>
        prev.map((t) =>
          t.id === tabId && !(t.chatPins || []).some((p) => p.text === clean)
            ? { ...t, chatPins: [...(t.chatPins || []), { id: `pin-${Date.now().toString(36)}`, text: clean }] }
            : t
        )
      );
    } catch (err) {
      logError('App.pinInChat', err, { tabId });
    }
  };
  // A chat's Claude Code session, kept so the chat comes back after a restart
  // The chat's topic names its tab, unless the user renamed it
  const handleChatTopic = useCallback((tabId: string, title: string) => {
    setTabs((prev) => prev.map((t) => (t.id === tabId && !t.customTitle && t.title !== title ? { ...t, title } : t)));
  }, []);
  // Another yanote window, for another project (its own tabs and working folder)
  const handleNewWindow = () => {
    window.yanoteAPI?.newWindow?.().catch((err) => {
      logError('App.handleNewWindow', err);
      setNotification({ type: 'error', text: t("No se pudo abrir otra ventana") });
    });
  };
  const handleChatSessionId = useCallback((tabId: string, sessionId: string) => {
    setTabs((prev) => prev.map((t) => (t.id === tabId && t.sessionId !== sessionId ? { ...t, sessionId } : t)));
  }, []);
  const handleUnpin = (tabId: string, pinId: string) =>
    setTabs((prev) => prev.map((t) => (t.id === tabId ? { ...t, chatPins: (t.chatPins || []).filter((p) => p.id !== pinId) } : t)));
  // --- Right-click menu in yanote's own style (replaces the native one everywhere) ---
  const contextMenu = useAppContextMenu({
    sendToChat: (text) => handleNewClaude(undefined, text),
    saveIdea: (text, chatTabId) => saveIdeaRef.current({ text, chatTabId }),
    pin: pinInChat,
    readAloud: (text, from) => {
      const target = readAloudTarget(from.chatTabId, from.termTabId, activeTabIdRef.current);
      if (target) requestReadAloud(target, text);
    },
  });

  // Clicking the notification brings that chat to the front
  useEffect(
    () =>
      window.yanoteAPI?.onFocusTab?.((id) => {
        if (tabsRef.current.some((t) => t.id === id)) setActiveTabId(id);
      }),
    []
  );

  // --- Drag & drop .md files from Explorer onto the window: each opens in a tab ---
  const [isDraggingFiles, setIsDraggingFiles] = useState(false);
  const openDroppedFiles = async (files: File[]) => {
    const opened: { path: string; name: string }[] = [];
    const errors: string[] = [];
    for (const file of files) {
      const filePath = await window.yanoteAPI?.getPathForFile?.(file);
      if (!filePath) {
        errors.push(file.name);
        continue;
      }
      const res = await withFileLoading(() => window.yanoteAPI!.readFile(filePath));
      if (res.success && res.content !== undefined) {
        openFileInTab(filePath, baseName(filePath), res.content);
        opened.push({ path: filePath, name: baseName(filePath) });
      } else {
        errors.push(`${file.name}: ${res.error || t("no se pudo leer")}`);
      }
    }
    recordRecentFiles(opened);
    if (errors.length) setNotification({ type: 'error', text: t("No se pudo abrir: {0}", [errors.join(' · ')]) });
    else if (opened.length > 1) setNotification({ type: 'success', text: t("✓ {0} notas abiertas", [opened.length]) });
  };
  const openDroppedRef = useRef(openDroppedFiles);
  useEffect(() => {
    openDroppedRef.current = openDroppedFiles;
  });
  useEffect(() => {
    const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types || []).includes('Files');
    let depth = 0; // dragenter/leave fire for every child element
    const onEnter = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      depth++;
      setIsDraggingFiles(true);
    };
    const onLeave = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      depth = Math.max(0, depth - 1);
      if (depth === 0) setIsDraggingFiles(false);
    };
    const onOver = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      e.preventDefault(); // allows dropping anywhere
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
    };
    // Capture phase: markdown files are ours even when dropped on the editor or a terminal
    const onDropCapture = (e: DragEvent) => {
      depth = 0;
      setIsDraggingFiles(false);
      const files = Array.from(e.dataTransfer?.files || []);
      const markdown = files.filter((f) => isMarkdownFile(f.name));
      if (!markdown.length) return; // e.g. images for the Claude chat keep their own handler
      e.preventDefault();
      e.stopPropagation();
      void openDroppedRef.current(markdown);
    };
    // Bubble phase: any other file nobody handled must not navigate away from the app
    const onDropBubble = (e: DragEvent) => {
      if (hasFiles(e)) e.preventDefault();
    };
    window.addEventListener('dragenter', onEnter);
    window.addEventListener('dragleave', onLeave);
    window.addEventListener('dragover', onOver);
    window.addEventListener('drop', onDropCapture, true);
    window.addEventListener('drop', onDropBubble);
    return () => {
      window.removeEventListener('dragenter', onEnter);
      window.removeEventListener('dragleave', onLeave);
      window.removeEventListener('dragover', onOver);
      window.removeEventListener('drop', onDropCapture, true);
      window.removeEventListener('drop', onDropBubble);
    };
  }, []);

  const activeTab = tabs.find((t) => t.id === activeTabId) || tabs[0];
  const claudeTabIds = tabs.filter((t) => t.kind === 'claude' && (t.provider ?? 'claude') === 'claude').map((t) => t.id);
  const isClaudeCodeActive = activeTab?.kind === 'claude' && (activeTab.provider ?? 'claude') === 'claude';
  const claudeUsage = useClaudeUsage(claudeTabIds, isClaudeCodeActive ? activeTab.id : undefined);
  const isAntigravityActive = activeTab?.kind === 'claude' && activeTab.provider === 'antigravity';
  const antigravityUsage = useAntigravityUsage(isAntigravityActive ? activeTab.id : undefined);
  const isClaudeActive = activeTab?.kind === 'claude';
  const isTerminalActive = activeTab?.kind === 'terminal' || isClaudeActive;
  // Follow the active tab until the user chooses a folder to browse independently.
  const explorerRoot =
    explorerFolder || (activeTab?.kind === 'terminal' || activeTab?.kind === 'claude' ? activeTab.cwd : parentDir(activeTab?.path ?? null)) || notesDir || undefined;

  const navigateExplorer = (folder: string | null) => {
    explorerFolderChanged.current = true;
    setExplorerFolder(folder);
    window.yanoteAPI?.saveAppConfig({ explorerFolder: folder }).catch((err) => logError('App.saveExplorerFolder', err));
  };

  // Opening a tab from the explorer must not move it: while it follows the active tab, the new
  // tab would take it to that tab's folder and the user would lose where they were browsing.
  const keepExplorerPlace = () => {
    if (isExplorerOpen && !explorerFolder && explorerRoot) navigateExplorer(explorerRoot);
  };

  /** With the explorer open, the + button opens chats and terminals in the folder picked there */
  const explorerTargetFolder = () => {
    if (!isExplorerOpen || !explorerTarget) return undefined;
    keepExplorerPlace();
    return explorerTarget;
  };

  return (
    <div className="w-screen h-screen flex flex-col bg-background overflow-hidden border border-border transition-colors">
      {/* 1. Custom Frameless Titlebar */}
      <TitleBar
        isDarkMode={isDarkMode}
        onToggleDarkMode={handleToggleDarkMode}
        onOpenSettings={() => setIsSettingsOpen(true)}
        onOpenFiles={() => setIsFilesDrawerOpen(true)}
        onOpenIdeas={() => setIsIdeasOpen(true)}
        isExplorerOpen={isExplorerOpen}
        onToggleExplorer={handleToggleExplorer}
        ideasCount={ideas.length}
        onRequestClose={() => setIsQuitConfirmOpen(true)}
        opacity={windowOpacity}
        onChangeOpacity={handleChangeOpacity}
      />

      {/* 2. Orca-style Tab Bar for Multiple Markdown Documents */}
      <TabBar
        tabs={tabs}
        activeTabId={activeTabId}
        onSelectTab={handleSelectTab}
        onCloseTab={handleCloseTab}
        onNewTab={handleNewTab}
        onNewTerminal={(shell) => {
          const cwd = explorerTargetFolder();
          handleNewTerminal(shell, cwd ? { cwd } : {});
        }}
        onNewClaude={(provider) => handleNewClaude(explorerTargetFolder(), undefined, provider)}
        onOpenFile={handleOpenFile}
        onNewWindow={window.yanoteAPI?.newWindow ? handleNewWindow : undefined}
        onRenameTab={handleRenameTab}
        onTogglePinTab={handleTogglePinTab}
        onCloseOthers={handleCloseOthers}
        onCloseAll={handleCloseAll}
        onTogglePreview={handleTogglePreview}
        onCopyPath={handleCopyPath}
        onCopyRelativePath={handleCopyRelativePath}
        onCopyId={handleCopyId}
        onRevealInExplorer={handleRevealInExplorer}
        onExportPdf={(tab) => void handleExportPdf(tab)}
      />

      <div className="flex-1 min-h-0 w-full relative overflow-hidden flex flex-row">
      {isExplorerOpen && (
        <FileExplorer
          root={explorerRoot}
          followsActiveTab={!explorerFolder}
          onNavigateFolder={navigateExplorer}
          onTargetFolderChange={setExplorerTarget}
          tabTitles={Object.fromEntries(tabs.map((t) => [t.id, t.title]))}
          activeTabId={activeTab?.id}
          openPaths={tabs.filter((t) => t.path).map((t) => t.path as string)}
          width={explorerWidth}
          onResize={(w) => {
            explorerChanged.current = true;
            setExplorerWidth(w);
          }}
          onClose={handleToggleExplorer}
          onOpenNote={(path, name) => void handleOpenRecent({ path, name, openedAt: Date.now() })}
          onFocusTab={setActiveTabId}
          onNewChat={(folder) => {
            keepExplorerPlace();
            handleNewClaude(folder);
          }}
          onNewTerminal={(folder) => {
            keepExplorerPlace();
            handleNewTerminal('powershell', { cwd: folder });
          }}
          onNotify={(text, type) => setNotification({ text, type })}
        />
      )}
      {/* 3. Main Editor (@mdxeditor/editor with the app theme) */}
      <div className="flex-1 min-w-0 h-full relative overflow-hidden flex flex-col">
        {/* Terminal tabs stay mounted (hidden when inactive) so their sessions survive tab switches */}
        {tabs
          .filter((t) => t.kind === 'terminal')
          .map((t) => (
            <TerminalView
              key={t.id}
              tabId={t.id}
              shell={t.shell || 'powershell'}
              cwd={t.cwd}
              initialCommand={t.initialCommand}
              isActive={t.id === activeTab?.id}
              isDarkMode={isDarkMode}
            />
          ))}

        {/* Claude chats also stay mounted so the Claude Code process and transcript survive tab switches */}
        {tabs
          .filter((t) => t.kind === 'claude')
          .map((t) => (
            <ClaudeChatView
              key={t.id}
              tabId={t.id}
              cwd={t.cwd}
              isActive={t.id === activeTab?.id}
              provider={t.provider ?? 'claude'}
              onLogin={(a) => void (t.provider === 'codex' ? handleCodexLogin(a, t.cwd) : t.provider === 'antigravity' ? handleAgyLogin(a, t.cwd, t.id) : handleClaudeLogin(a))}
              accountId={t.accountId}
              initialDraft={t.initialDraft}
              pins={t.chatPins}
              resumeSessionId={t.sessionId}
              onSessionId={(sessionId) => handleChatSessionId(t.id, sessionId)}
              onTopic={(title) => handleChatTopic(t.id, title)}
              onUnpin={(pinId) => handleUnpin(t.id, pinId)}
              onAccountChange={(accountId) => handleChatAccountChange(t.id, accountId)}
            />
          ))}

        {!sessionReady && tabs.length === 1 && activeTab?.id === STARTUP_TAB_ID ? (
          <LoadingSkeleton label={t("Restaurando sesión")} className="p-5 max-w-3xl w-full mx-auto" />
        ) : isTerminalActive ? null : activeTab ? (
          <Editor
            // A note saved from the phone replaces the text: start the editor over with it
            key={`revision-${activeTab.revision ?? 0}`}
            tabId={activeTab.id}
            markdown={activeTab.content}
            onChange={handleContentChange}
            onSave={handleSaveActiveTab}
            isDarkMode={isDarkMode}
            viewMode={editorViewMode}
            autoFocus={focusTabId === activeTab.id}
            onAutoFocused={clearFocusRequest}
          />
        ) : (
          <div className="flex-1 flex items-center justify-center text-xs font-medium text-muted-foreground">
            {t("Ninguna nota abierta. Haz clic en \"+\" para crear una nueva pestaña.")}</div>
        )}

        {sessionReady && openingFiles > 0 && <LoadingSkeleton label={t("Abriendo archivos")} variant="line" className="absolute top-2 right-3 z-30 p-2 bg-background border border-border rounded-md pointer-events-none" />}
        {/* Drop hint while dragging files over the window (doesn't block the drop target below) */}
        {isDraggingFiles && (
          <div
            data-testid="drop-overlay"
            className="pointer-events-none absolute inset-2 z-40 flex items-center justify-center rounded-md border border-dashed border-border bg-accent/25 dark:bg-accent/10"
          >
            <div className="flex items-center gap-2 px-3 py-2 bg-accent text-foreground border border-border rounded-md shadow-sm font-semibold text-xs text-center">
              <FileText size={16} strokeWidth={1.75} className="shrink-0" />
              <span>{t("Suelta tus .md para abrirlos")}</span>
            </div>
          </div>
        )}

        {/* Floating Notification Pill */}
        {notification && (
          <div
            role={notification.type === 'error' ? 'alert' : 'status'}
            className={`absolute bottom-14 right-2 min-[640px]:bottom-8 min-[640px]:right-3 max-w-[calc(100%-16px)] z-30 px-3 py-1.5 rounded-md border border-border font-semibold text-xs shadow-sm flex items-center gap-1.5 animate-in slide-in-from-bottom-2 duration-150 ${
              notification.type === 'success'
                ? 'bg-popover text-success'
                : notification.type === 'error'
                ? 'bg-popover text-destructive'
                : 'bg-accent text-foreground'
            }`}
          >
            {notification.type === 'success' ? (
              <Check size={14} strokeWidth={1.75} />
            ) : (
              <AlertCircle size={14} strokeWidth={1.75} />
            )}
            <span className="min-w-0">{notification.text}</span>
            <DismissButton onClick={() => setNotification(null)} />
          </div>
        )}
      </div>
      </div>

      {/* 4. Bottom Status Bar */}
      <div className="h-7 w-full bg-background border-t border-border flex items-center justify-between px-2 text-[10px] select-none shrink-0 font-medium z-20 text-foreground transition-colors whitespace-nowrap overflow-hidden">
        <div className="flex items-center gap-1.5 min-w-0 shrink">
          {/* Active Tab filename & dirty state */}
          <span className="h-5 truncate max-w-[130px] min-[420px]:max-w-[180px] flex items-center gap-1 shrink min-w-0 leading-none">
            <span className="text-foreground/60 dark:text-muted-foreground hidden min-[360px]:inline">{isClaudeActive ? 'Chat:' : isTerminalActive ? 'Terminal:' : 'Nota:'}</span>
            <span className="text-foreground font-semibold truncate">{activeTab?.title}</span>
            {activeTab?.isDirty && (
              <span className="text-destructive font-semibold shrink-0" title={t("Cambios sin guardar")}>
                <span aria-hidden="true" className="min-[480px]:hidden">●</span>
                <span className="hidden min-[480px]:inline">{t("*sin guardar")}</span>
              </span>
            )}
          </span>

          {!isTerminalActive && (
          <>
          <div className="h-5 w-px bg-border shrink-0" />

          {/* Quick Save Button */}
          <button
            onClick={handleSaveActiveTab}
            className="h-5 flex items-center gap-1 px-1.5 leading-none bg-accent hover:bg-accent text-foreground border border-border rounded-md shadow-sm active:shadow-none cursor-pointer font-semibold whitespace-nowrap shrink-0"
            title={t("Guardar nota (Ctrl + S)")}
          >
            <Save size={10} strokeWidth={1.75} className="shrink-0" />
            <span className="whitespace-nowrap">
              {t("Guardar")}<span className="hidden min-[480px]:inline"> (Ctrl+S)</span>
            </span>
          </button>

          {/* Export the note to PDF */}
          <button
            onClick={() => activeTab && void handleExportPdf(activeTab)}
            className="h-5 flex items-center gap-1 px-1.5 leading-none bg-popover text-popover-foreground border border-border rounded-lg shadow-md active:shadow-none cursor-pointer font-semibold whitespace-nowrap shrink-0"
            title={t("Exportar la nota a PDF")}
          >
            <FileDown size={10} strokeWidth={1.75} className="shrink-0" />
            <span className="whitespace-nowrap">PDF</span>
          </button>
          </>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0 ml-1">
          {/* Claude Code plan usage belongs only to Claude Code chats. */}
          {isClaudeCodeActive && <ClaudeUsageMeter usage={claudeUsage} />}
          {isAntigravityActive && <AntigravityUsageMeter usage={antigravityUsage} />}

        </div>
      </div>

      {/* Modals & Drawers */}
      <SettingsModal
        isOpen={isSettingsOpen}
        onClose={() => setIsSettingsOpen(false)}
        onConfigChanged={refreshNotes}
        onSaved={() => setNotification({ type: 'success', text: t("¡Ajustes guardados correctamente!") })}
      />

      {contextMenu.menu && (
        <AppContextMenu
          x={contextMenu.menu.x}
          y={contextMenu.menu.y}
          entries={contextMenu.menu.entries}
          onAction={contextMenu.runAction}
          onClose={contextMenu.close}
        />
      )}

      <IdeasDrawer
        loading={!sessionReady}
        isOpen={isIdeasOpen}
        onClose={() => setIsIdeasOpen(false)}
        ideas={ideas}
        onRemove={(id) => updateIdeas(removeIdea(ideasRef.current, id))}
        onSendToNewChat={(idea) => {
          setIsIdeasOpen(false);
          handleNewClaude(idea.cwd, idea.text);
        }}
        onInsertInChat={
          activeTab?.kind === 'claude'
            ? (idea) => {
                setIsIdeasOpen(false);
                window.dispatchEvent(new CustomEvent('yanote:append-draft', { detail: { tabId: activeTab.id, text: idea.text } }));
              }
            : undefined
        }
      />

      <RecentFilesDrawer
        loading={!sessionReady}
        isOpen={isFilesDrawerOpen}
        onClose={() => setIsFilesDrawerOpen(false)}
        recentFiles={recentFiles}
        openPaths={tabs.filter((t) => t.path).map((t) => t.path as string)}
        onOpenRecent={handleOpenRecent}
        onRemoveRecent={(filePath) => updateRecentFiles(removeRecentFile(recentFilesRef.current, filePath))}
        onClearRecent={() => updateRecentFiles([])}
        onBrowse={handleOpenFile}
      />

      {/* Confirmation Modal for Closing Unsaved Tab */}
      <ConfirmModal
        isOpen={Boolean(closingTab)}
        title={t("Cambios sin guardar")}
        message={t("La nota \"{0}\" tiene cambios sin guardar.", [closingTab?.title])}
        subMessage={t("¿Deseas descartar los cambios y cerrar esta pestaña de todos modos?")}
        confirmText={t("Descartar y Cerrar")}
        cancelText={t("Cancelar")}
        saveAndCloseText={t("Guardar y Cerrar")}
        onConfirm={() => {
          if (closingTab) executeCloseTab(closingTab.id);
        }}
        onCancel={() => setClosingTab(null)}
        onSaveAndConfirm={async () => {
          if (closingTab) {
            await handleSaveActiveTab();
            executeCloseTab(closingTab.id);
          }
        }}
      />

      {/* New version available -> ask, download, restart */}
      <UpdateNotice unsavedCount={tabs.filter((t) => t.isDirty).length} />

      {/* Confirmation before quitting the whole app from the titlebar close button */}
      <ConfirmModal
        isOpen={isQuitConfirmOpen}
        title={t("Cerrar yanote")}
        message={t("¿Estás seguro de que deseas cerrar el programa?")}
        subMessage={(() => {
          const unsaved = tabs.filter((t) => t.isDirty).length;
          const terminals = tabs.filter((t) => t.kind === 'terminal').length;
          const chats = tabs.filter((t) => t.kind === 'claude').length;
          const warnings = [
            unsaved > 0 ? t("{0} {1} cambios sin guardar que se perderán.", [unsaved, unsaved === 1 ? t("nota tiene") : t("notas tienen")]) : '',
            terminals > 0 ? `${terminals} ${terminals === 1 ? t("terminal abierta se cerrará") : t("terminales abiertas se cerrarán")}.` : '',
            chats > 0 ? `${chats} ${chats === 1 ? t("chat con IA se cerrará") : t("chats con IA se cerrarán")}.` : '',
          ].filter(Boolean);
          return warnings.length > 0 ? warnings.join(' ') : t("Todas tus notas están guardadas.");
        })()}
        confirmText={t("Sí, cerrar")}
        cancelText={t("Cancelar")}
        onConfirm={async () => {
          setIsQuitConfirmOpen(false);
          // Write the latest tabs right away: the debounced save may not have run yet
          await saveSession();
          window.yanoteAPI?.close();
        }}
        onCancel={() => setIsQuitConfirmOpen(false)}
      />
    </div>
  );
};

export default App;

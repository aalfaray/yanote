package main

// Wiring only: builds the services and maps every channel the page uses (window.yanoteAPI,
// see src/lib/desktopBridge.ts) to them. The logic lives in internal/*.

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"

	"yanote/internal/agy"
	"yanote/internal/claude"
	"yanote/internal/codex"
	"yanote/internal/config"
	"yanote/internal/envpath"
	"yanote/internal/export"
	"yanote/internal/files"
	"yanote/internal/filetree"
	"yanote/internal/instance"
	"yanote/internal/ipc"
	"yanote/internal/language"
	"yanote/internal/logsvc"
	"yanote/internal/mobile"
	"yanote/internal/opentarget"
	"yanote/internal/speech"
	"yanote/internal/terminal"
	"yanote/internal/update"
	"yanote/internal/winapi"
)

var mainLog = logsvc.Get("main")

// App is bound to the page: its only method is Invoke.
type App struct {
	ctx        context.Context
	router     *ipc.Router
	logService *logsvc.Service
	dataDir    string
	configFile string
	iconPath   string
	exePath    string
	production bool
	portable   bool

	// slot: this window's number among the open yanote windows (0 = the first one); windows
	// above 0 keep their tabs in sessionFile instead of app-config.json
	slot        int
	sessionFile string

	cfgMu   sync.Mutex
	cfg     config.Config
	session config.Config

	lang     *language.Service
	terms    *terminal.Service
	speech   *speech.Service
	watcher  *filetree.Watcher
	chats    *claude.ChatService
	accounts *claude.Accounts
	// codexAccounts: several Codex sign-ins, one CODEX_HOME each
	codexAccounts *codex.Accounts
	// agyAccounts: several Google sign-ins for Antigravity, swapped in Credential Manager
	agyAccounts *agy.Accounts
	accUsage    *claude.AccountUsage
	codexUsage  *codex.AccountUsage
	codex       *codex.Service
	agy         *agy.Service
	agyUsage    *agy.UsageService
	exporter    *export.Service
	mobile      *mobile.Service
	updates     *update.Service
	updOnce     sync.Once

	openMu        sync.Mutex
	pendingTarget *opentarget.Target

	mobileMu      sync.Mutex
	mobilePending map[int]chan map[string]any
	mobileNext    int

	opacityMu    sync.Mutex
	opacityTimer *time.Timer
}

// NewApp builds every service (before the window exists).
func NewApp(dataDir string, logService *logsvc.Service, mobileBundle fs.FS, iconPNG []byte, production, portable bool, slot int) *App {
	exe, _ := os.Executable()
	a := &App{
		router: ipc.NewRouter(), logService: logService, dataDir: dataDir, exePath: exe,
		configFile: filepath.Join(dataDir, "app-config.json"), production: production, portable: portable,
		terms: terminal.New(), speech: &speech.Service{}, watcher: filetree.NewWatcher(),
		chats: claude.NewChatService(), codex: codex.New(), agy: agy.New(), agyUsage: &agy.UsageService{},
		mobilePending: map[int]chan map[string]any{},
		slot:          slot, sessionFile: instance.SessionFile(dataDir, slot),
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		mainLog.Error("data folder could not be created", err, logsvc.Ctx{"dataDir": dataDir})
	}
	// Notifications need the icon as a file
	a.iconPath = filepath.Join(dataDir, "icon.png")
	if err := os.WriteFile(a.iconPath, iconPNG, 0o644); err != nil {
		mainLog.Warn("icon could not be written", err, nil)
		a.iconPath = ""
	}
	a.cfg = config.Load(a.configFile, filepath.Join(dataDir, "notes"))
	if a.sessionFile != "" {
		a.session = config.LoadSession(a.sessionFile, a.cfg)
		a.cfg = withSession(a.cfg, a.session)
	}
	a.lang = &language.Service{
		GetPreference:      func() string { return config.String(a.config(), "language") },
		GetSystemLanguages: winapi.PreferredLanguages,
	}
	save := func(p map[string]any) { a.updateConfig(p) }
	// Accounts are shared by every window (each its own process): read them from disk, not from
	// this window's copy, or an account added in another window is missing here and lost on save
	accountsCfg := func() map[string]any { return config.ReadRaw(a.configFile, a.config()) }
	a.accounts = claude.NewAccounts(accountsCfg, save, filepath.Join(dataDir, "claude-accounts"), envpath.Current, claude.ExecutableNow)
	a.codexAccounts = codex.NewAccounts(accountsCfg, save, filepath.Join(dataDir, "codex-accounts"), envpath.Current)
	a.agyAccounts = agy.NewAccounts(accountsCfg, save, filepath.Join(dataDir, "agy-accounts"))
	a.accUsage = claude.NewAccountUsage(a.accounts)
	a.codexUsage = codex.NewAccountUsage(a.codexAccounts)
	a.exporter = &export.Service{
		Translate:  func(s string) string { return a.lang.T(s) },
		Dialog:     a.saveDialog,
		DefaultDir: func() string { return a.notesPath() },
		FindEdge:   export.FindEdge,
	}
	a.mobile = mobile.New(dataDir, mobileBundle, appVersion)
	a.mobile.GetNotesRoot = a.notesPath
	a.mobile.RequestAction = a.requestMobileAction
	a.pendingTarget = opentarget.Parse(os.Args, 1, "")
	if _, _, ok := winapi.FocusTabFromArg(os.Args[1:]); ok {
		a.pendingTarget = nil
	}
	a.register()
	return a
}

func (a *App) config() map[string]any {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg
}

func (a *App) notesPath() string { return config.String(a.config(), "notesPath") }

// withSession lays a window's own session over the shared config.
func withSession(shared, session config.Config) config.Config {
	out := config.Config{}
	for k, v := range shared {
		out[k] = v
	}
	for k, v := range session {
		out[k] = v
	}
	return out
}

// updateConfig saves a change. Shared settings are merged into what is on disk right now, so
// another yanote window's changes are kept; a window above 0 keeps its session apart.
func (a *App) updateConfig(partial map[string]any) map[string]any {
	a.cfgMu.Lock()
	shared, own := map[string]any{}, map[string]any{}
	for k, v := range partial {
		if a.sessionFile != "" && config.IsSessionKey(k) {
			own[k] = v
		} else {
			shared[k] = v
		}
	}
	saved := config.Save(a.configFile, config.ReadRaw(a.configFile, a.cfg), shared)
	if a.sessionFile != "" {
		if len(own) > 0 {
			a.session = config.SaveSession(a.sessionFile, a.session, own)
		}
		saved = withSession(saved, a.session)
	}
	a.cfg = saved
	cfg := a.cfg
	a.cfgMu.Unlock()
	if a.ctx != nil {
		if _, ok := partial["darkMode"]; ok {
			a.applyBackground()
		}
	}
	return cfg
}

func (a *App) applyBackground() {
	if a.config()["darkMode"] == true {
		runtime.WindowSetBackgroundColour(a.ctx, 0x28, 0x2c, 0x34, 255)
	} else {
		runtime.WindowSetBackgroundColour(a.ctx, 255, 255, 255, 255)
	}
}

func (a *App) emit(channel string, payload any) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, channel, payload)
	}
}

// Invoke is the single bridge method the page calls: window.go.main.App.Invoke(channel, args).
func (a *App) Invoke(channel string, args []json.RawMessage) (any, error) {
	return a.router.Invoke(channel, args)
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	winapi.RegisterUserEntries(a.exePath, a.iconPath)
	if err := files.EnsureNotesDir(a.notesPath()); err != nil {
		mainLog.Error("notes folder could not be created", err, nil)
	}
	if op, ok := a.config()["opacity"].(float64); ok && op < 1 {
		go func() {
			time.Sleep(300 * time.Millisecond)
			winapi.SetOpacity(op)
		}()
	}
	// The phone connects to one window: the first one (the others would find its port taken)
	if a.slot == 0 && a.config()["mobileRemoteEnabled"] == true {
		go a.mobile.Start(mobile.DefaultPort)
	}
}

func (a *App) domReady(ctx context.Context) {
	a.updOnce.Do(a.setupUpdates)
}

func (a *App) shutdown(ctx context.Context) {
	a.speech.Stop()
	a.terms.KillAll()
	a.chats.StopAll()
	a.accUsage.StopAll()
	a.codexUsage.StopAll()
	a.agy.StopAll()
	a.codex.StopAll()
	a.watcher.UnwatchAll()
	a.mobile.Stop()
}

func (a *App) updateMode() string {
	switch {
	case !a.production:
		return "disabled"
	case a.portable:
		return "portable"
	default:
		return "auto"
	}
}

func (a *App) setupUpdates() {
	a.updates = &update.Service{
		Mode: a.updateMode(), CurrentVersion: appVersion, Fetch: update.FetchLatest,
		OpenExternal: func(u string) { runtime.BrowserOpenURL(a.ctx, u) },
		Emit:         func(e update.Event) { a.emit("update:event", e) },
		Quit:         func() { runtime.Quit(a.ctx) },
	}
	if a.updates.Mode == "disabled" {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				mainLog.Panic("update loop", r, nil)
			}
		}()
		time.Sleep(8 * time.Second)
		a.updates.Check(false)
		for range time.Tick(6 * time.Hour) {
			a.updates.Check(false)
		}
	}()
}

// focusTab brings this window to the front and shows a tab (a notification was clicked).
func (a *App) focusTab(tabID string) {
	defer func() {
		if r := recover(); r != nil {
			mainLog.Panic("focus tab", r, nil)
		}
	}()
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	winapi.BringToFront()
	a.emit("app:focusTab", tabID)
}

// newWindow opens another yanote window (another project), optionally on a folder.
func (a *App) newWindow(folder string) error {
	args := []string{}
	if folder != "" {
		args = append(args, folder)
	}
	cmd := exec.Command(a.exePath, args...)
	return cmd.Start()
}

// applyOpenTarget: a folder becomes the working folder (new notes, terminals and chats start there).
func (a *App) applyOpenTarget(t *opentarget.Target) *opentarget.Target {
	if t != nil && t.Type == "folder" {
		a.updateConfig(map[string]any{"notesPath": t.Path})
	}
	return t
}

func (a *App) openDirectory(title, def string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: title, DefaultDirectory: def, CanCreateDirectories: true})
}

func (a *App) saveDialog(title, dir, name, filterName, ext string) (string, error) {
	return runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title: title, DefaultDirectory: dir, DefaultFilename: name,
		Filters: []runtime.FileFilter{{DisplayName: filterName, Pattern: "*." + ext}},
	})
}

func shellOpen(target string) error {
	return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(target), nil, nil, windows.SW_SHOWNORMAL)
}

func showInFolder(path string) {
	cmd := exec.Command("explorer.exe", "/select,", path)
	if err := cmd.Start(); err != nil {
		mainLog.Warn("could not reveal in Explorer", err, logsvc.Ctx{"path": path})
	}
}

// requestMobileAction runs a phone action in the page (same code as typing in the tab).
func (a *App) requestMobileAction(action map[string]any) map[string]any {
	if a.ctx == nil {
		return map[string]any{"success": false, "error": "yanote no tiene la ventana abierta"}
	}
	a.mobileMu.Lock()
	a.mobileNext++
	reqID := a.mobileNext
	ch := make(chan map[string]any, 1)
	a.mobilePending[reqID] = ch
	a.mobileMu.Unlock()
	payload := map[string]any{"reqId": reqID}
	for k, v := range action {
		payload[k] = v
	}
	a.emit("mobile:action", payload)
	select {
	case res := <-ch:
		return res
	case <-time.After(15 * time.Second):
		a.mobileMu.Lock()
		delete(a.mobilePending, reqID)
		a.mobileMu.Unlock()
		return map[string]any{"success": false, "error": "yanote no respondió a tiempo"}
	}
}

func (a *App) mobileStatus() map[string]any {
	st := a.mobile.Status()
	st["enabled"] = a.config()["mobileRemoteEnabled"] == true
	return st
}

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

	cfgMu sync.Mutex
	cfg   config.Config

	lang     *language.Service
	terms    *terminal.Service
	speech   *speech.Service
	watcher  *filetree.Watcher
	chats    *claude.ChatService
	accounts *claude.Accounts
	accUsage *claude.AccountUsage
	codex    *codex.Service
	agy      *agy.Service
	agyUsage *agy.UsageService
	exporter *export.Service
	mobile   *mobile.Service
	updates  *update.Service
	updOnce  sync.Once

	openMu        sync.Mutex
	pendingTarget *opentarget.Target

	mobileMu      sync.Mutex
	mobilePending map[int]chan map[string]any
	mobileNext    int

	opacityMu    sync.Mutex
	opacityTimer *time.Timer
}

// NewApp builds every service (before the window exists).
func NewApp(dataDir string, logService *logsvc.Service, mobileBundle fs.FS, iconPNG []byte, production, portable bool) *App {
	exe, _ := os.Executable()
	a := &App{
		router: ipc.NewRouter(), logService: logService, dataDir: dataDir, exePath: exe,
		configFile: filepath.Join(dataDir, "app-config.json"), production: production, portable: portable,
		terms: terminal.New(), speech: &speech.Service{}, watcher: filetree.NewWatcher(),
		chats: claude.NewChatService(), codex: codex.New(), agy: agy.New(), agyUsage: &agy.UsageService{},
		mobilePending: map[int]chan map[string]any{},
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
	a.lang = &language.Service{
		GetPreference:      func() string { return config.String(a.config(), "language") },
		GetSystemLanguages: winapi.PreferredLanguages,
	}
	a.accounts = &claude.Accounts{
		GetConfig:  a.config,
		SaveConfig: func(p map[string]any) { a.updateConfig(p) },
		Root:       filepath.Join(dataDir, "claude-accounts"),
		Env:        envpath.Current,
		GetExe:     claude.ExecutableNow,
	}
	a.accUsage = claude.NewAccountUsage(a.accounts)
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
	if a.pendingTarget != nil && winapi.FocusTabFromArg(os.Args[1:]) != "" {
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

func (a *App) updateConfig(partial map[string]any) map[string]any {
	a.cfgMu.Lock()
	a.cfg = config.Save(a.configFile, a.cfg, partial)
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
	if a.config()["mobileRemoteEnabled"] == true {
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

// onSecondInstance: launching yanote again ("Abrir con yanote", a notification click) hands
// the folder/file/tab to this window.
func (a *App) onSecondInstance(args []string, cwd string) {
	defer func() {
		if r := recover(); r != nil {
			mainLog.Panic("second instance", r, nil)
		}
	}()
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	winapi.BringToFront()
	if tab := winapi.FocusTabFromArg(args); tab != "" {
		a.emit("app:focusTab", tab)
		return
	}
	full := append([]string{"yanote"}, args...)
	if t := a.applyOpenTarget(opentarget.Parse(full, 1, cwd)); t != nil {
		a.emit("app:openTarget", t)
	}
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

package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"yanote/internal/config"
	"yanote/internal/instance"
	"yanote/internal/language"
	"yanote/internal/logsvc"
	"yanote/internal/winapi"
)

//go:embed all:dist
var assets embed.FS

//go:embed build/icon.png
var iconPNG []byte

//go:embed package.json
var packageJSON []byte

//go:embed src/locales/en.json
var englishJSON []byte

// buildMode is "production" in release builds (-ldflags "-X main.buildMode=production").
var buildMode = "dev"

var appVersion = func() string {
	var p struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(packageJSON, &p); err != nil || p.Version == "" {
		return "0.0.0"
	}
	return p.Version
}()

// dataDirs works out where yanote keeps its data and logs (%APPDATA%\yanote, or next to a portable copy).
func dataDirs(production bool) (dataDir, logsDir string, portable bool) {
	appData, _ := os.UserConfigDir() // %APPDATA%
	userData := filepath.Join(appData, "yanote")
	if custom := os.Getenv("YANOTE_USER_DATA"); custom != "" {
		// E2E tests run on a throwaway folder so they never touch the user's notes
		return custom, filepath.Join(custom, "logs"), false
	}
	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)
	// Installed copies have the uninstaller next to them; any other production copy is portable
	if production {
		if _, err := os.Stat(filepath.Join(exeDir, "uninstall.exe")); err != nil {
			portable = true
		}
	}
	portableDir := os.Getenv("PORTABLE_EXECUTABLE_DIR")
	if portable && portableDir == "" {
		portableDir = exeDir
	}
	if !portable {
		portableDir = ""
	}
	dataDir = config.BaseDataDir(portableDir, exe, userData)
	if dataDir == userData {
		logsDir = filepath.Join(userData, "logs")
	} else {
		logsDir = filepath.Join(dataDir, "logs")
	}
	return dataDir, logsDir, portable
}

func main() {
	production := buildMode == "production"
	dataDir, logsDir, portable := dataDirs(production)
	logService := logsvc.Configure(logsDir)
	language.LoadEnglish(englishJSON)
	defer func() {
		if r := recover(); r != nil {
			mainLog.Panic("fatal", r, nil)
			panic(r)
		}
	}()

	// Renamed from BoldNotes: bring the old settings along
	appData, _ := os.UserConfigDir()
	if dataDir == filepath.Join(appData, "yanote") {
		config.MigrateLegacy(dataDir, []string{filepath.Join(appData, "boldnotes"), filepath.Join(appData, "BoldNotes")})
	}

	mobileBundle, err := fs.Sub(assets, "dist/mobile-web")
	if err != nil {
		mainLog.Warn("mobile page not embedded", err, nil)
	}
	frontend, err := fs.Sub(assets, "dist")
	if err != nil {
		mainLog.Error("page not embedded", err, nil)
		return
	}
	// A notification click launches yanote with yanote://focus-tab/<window>/<tab>: hand it to
	// that window instead of opening another one
	if n, tab, ok := winapi.FocusTabFromArg(os.Args[1:]); ok && instance.Forward(dataDir, n, tab) {
		return
	}
	// Several windows can run at once (one per project): each takes its own slot
	slot, err := instance.Acquire(dataDir)
	if err != nil {
		mainLog.Error("no window slot left", err, nil)
		return
	}
	defer slot.Release()
	app := NewApp(dataDir, logService, mobileBundle, iconPNG, production, portable, slot.N)
	slot.Listen(app.focusTab)

	bg := options.NewRGB(255, 255, 255)
	if app.config()["darkMode"] == true {
		bg = options.NewRGB(0x28, 0x2c, 0x34)
	}
	opts := &options.App{
		Title:            "yanote",
		Width:            520,
		Height:           680,
		MinWidth:         340,
		MinHeight:        400,
		Frameless:        true,
		BackgroundColour: bg,
		AssetServer:      &assetserver.Options{Assets: frontend},
		OnStartup:        app.startup,
		OnDomReady:       app.domReady,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		CSSDragProperty:  "--wails-draggable",
		CSSDragValue:     "drag",
		DragAndDrop:      &options.DragAndDrop{EnableFileDrop: true},
		Windows: &windows.Options{
			WebviewUserDataPath: filepath.Join(dataDir, "webview"),
			Theme:               windows.SystemDefault,
		},
	}
	// E2E tests drive the page from Playwright's browser (wails dev server): the native window
	// stays hidden and blank so only that page reads and saves the config.
	if os.Getenv("YANOTE_E2E") == "1" {
		opts.StartHidden = true
		opts.AssetServer.Middleware = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.Host, "wails.localhost") {
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte("<!doctype html><title>e2e</title>"))
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	if err := wails.Run(opts); err != nil {
		mainLog.Error("window could not start", err, nil)
	}
}

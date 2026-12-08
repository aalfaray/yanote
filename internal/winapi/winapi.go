// Package winapi holds the Windows pieces Wails doesn't cover: window opacity and focus state,
// toast notifications (with a click that brings a tab back), the preferred UI languages and the
// per-user registry entries (no admin rights needed).
package winapi

import (
	"encoding/base64"
	"fmt"
	"html"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("winapi")

// AppID is the AppUserModelID notifications show under (also kept by the 1.x installs being updated).
const AppID = "com.yanote.app"

// Protocol is the URL scheme a notification click opens (yanote://focus-tab/<id>).
const Protocol = "yanote"

var (
	user32                     = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows            = user32.NewProc("EnumWindows")
	procGetWindowThreadProcess = user32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW          = user32.NewProc("GetClassNameW")
	procGetWindowLongPtrW      = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW      = user32.NewProc("SetWindowLongPtrW")
	procSetLayeredWindowAttrs  = user32.NewProc("SetLayeredWindowAttributes")
	procGetForegroundWindow    = user32.NewProc("GetForegroundWindow")
	procIsIconic               = user32.NewProc("IsIconic")
	procIsWindowVisible        = user32.NewProc("IsWindowVisible")
	procSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	procAllowSetForeground     = user32.NewProc("AllowSetForegroundWindow")
)

const (
	gwlExStyle  = ^uintptr(19) // -20
	wsExLayered = 0x00080000
	lwaAlpha    = 0x2
	asfwAny     = ^uintptr(0) // ASFW_ANY
)

// MainWindow finds this process's Wails window.
func MainWindow() uintptr {
	pid := uint32(os.Getpid())
	var found uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wpid uint32
		procGetWindowThreadProcess.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if wpid != pid {
			return 1
		}
		buf := make([]uint16, 256)
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
		if n > 0 && syscall.UTF16ToString(buf[:n]) == "wailsWindow" {
			found = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return found
}

// SetOpacity applies window transparency (1 = opaque, the layered style is removed).
func SetOpacity(opacity float64) {
	hwnd := MainWindow()
	if hwnd == 0 {
		log.Warn("setOpacity: window not found", nil, nil)
		return
	}
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	if opacity >= 1 {
		if style&wsExLayered != 0 {
			procSetWindowLongPtrW.Call(hwnd, gwlExStyle, style&^wsExLayered)
		}
		return
	}
	if style&wsExLayered == 0 {
		procSetWindowLongPtrW.Call(hwnd, gwlExStyle, style|wsExLayered)
	}
	alpha := uintptr(opacity*255 + 0.5)
	if r, _, err := procSetLayeredWindowAttrs.Call(hwnd, 0, alpha, lwaAlpha); r == 0 {
		log.Warn("setOpacity failed", err, logsvc.Ctx{"opacity": opacity})
	}
}

// IsLookingAt reports whether the window is visible, not minimized and in the foreground.
func IsLookingAt() bool {
	hwnd := MainWindow()
	if hwnd == 0 {
		return false
	}
	fg, _, _ := procGetForegroundWindow.Call()
	iconic, _, _ := procIsIconic.Call(hwnd)
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	return fg == hwnd && iconic == 0 && visible != 0
}

// BringToFront asks Windows to focus the window.
func BringToFront() {
	if hwnd := MainWindow(); hwnd != 0 {
		procSetForegroundWindow.Call(hwnd)
	}
}

// AllowAnyForeground lets the next instance hand focus over to us.
func AllowAnyForeground() { procAllowSetForeground.Call(asfwAny) }

// PreferredLanguages is the user's UI language list (e.g. ["es-ES", "en-US"]).
func PreferredLanguages() []string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		log.Warn("preferred languages unreadable", err, nil)
		return []string{}
	}
	return langs
}

// RegisterUserEntries writes the per-user registry keys notifications need: the AppUserModelID
// (name + icon in the Action Center) and the yanote:// protocol a click opens. HKCU only.
func RegisterUserEntries(exe, iconPath string) {
	set := func(path string, values map[string]string) {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			log.Warn("registry key not created", err, logsvc.Ctx{"key": path})
			return
		}
		defer k.Close()
		for name, v := range values {
			if err := k.SetStringValue(name, v); err != nil {
				log.Warn("registry value not written", err, logsvc.Ctx{"key": path, "name": name})
			}
		}
	}
	aumid := map[string]string{"DisplayName": "yanote"}
	if iconPath != "" {
		aumid["IconUri"] = iconPath
	}
	set(`Software\Classes\AppUserModelId\`+AppID, aumid)
	set(`Software\Classes\`+Protocol, map[string]string{"": "URL:yanote", "URL Protocol": ""})
	set(`Software\Classes\`+Protocol+`\shell\open\command`, map[string]string{"": fmt.Sprintf(`"%s" "%%1"`, exe)})
}

// FocusTabFromArg reads a yanote://focus-tab/<window>/<tab id> argument: the window (slot) that
// showed the notification and its tab. ok is false when there is none.
func FocusTabFromArg(args []string) (slot int, tab string, ok bool) {
	prefix := Protocol + "://focus-tab/"
	for _, a := range args {
		a = strings.Trim(a, `"`)
		if !strings.HasPrefix(strings.ToLower(a), prefix) {
			continue
		}
		rest := strings.TrimSuffix(a[len(prefix):], "/")
		if win, id, found := strings.Cut(rest, "/"); found {
			if n, err := strconv.Atoi(win); err == nil && id != "" {
				return n, id, true
			}
		}
		return 0, rest, rest != ""
	}
	return 0, "", false
}

const toastScript = `
$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$raw = [Console]::In.ReadToEnd()
$xmlText = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($raw.Trim()))
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml($xmlText)
$toast = New-Object Windows.UI.Notifications.ToastNotification $xml
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('` + AppID + `').Show($toast)
`

func encodePS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[i*2] = byte(c)
		b[i*2+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Notify shows a Windows toast; clicking it opens yanote://focus-tab/<tabID>.
func Notify(title, body string, slot int, tabID, iconPath string) bool {
	launch := ""
	if tabID != "" {
		launch = fmt.Sprintf(` activationType="protocol" launch="%s"`, html.EscapeString(fmt.Sprintf("%s://focus-tab/%d/%s", Protocol, slot, tabID)))
	}
	icon := ""
	if iconPath != "" {
		icon = fmt.Sprintf(`<image placement="appLogoOverride" src="%s"/>`, html.EscapeString("file:///"+strings.ReplaceAll(iconPath, `\`, "/")))
	}
	xml := fmt.Sprintf(`<toast%s><visual><binding template="ToastGeneric">%s<text>%s</text><text>%s</text></binding></visual></toast>`,
		launch, icon, html.EscapeString(clip(title, 120)), html.EscapeString(clip(body, 300)))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePS(toastScript))
	envpath.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString([]byte(xml)))
	if err := cmd.Start(); err != nil {
		log.Error("notification failed", err, nil)
		return false
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Warn("notification script failed", err, nil)
		}
	}()
	return true
}

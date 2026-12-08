// Package config loads and saves app-config.json. The config is a JSON object kept as a map so
// the renderer can store any key (saves merge into it: {...old, ...new}),
// while known keys are sanitized on every load/save.
package config

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"yanote/internal/language"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("configService")

const (
	MinOpacity       = 0.3
	MaxOpacity       = 1.0
	maxRecentFiles   = 30
	maxOpenTabs      = 50
	maxScratchChars  = 500000
	maxIdeas         = 200
	defaultExplorerW = 240.0
)

// Config is the whole app config.
type Config = map[string]any

var legacyKeys = []string{"githubRepo", "githubBranch", "githubToken", "autoSyncOnSave", "welcomeSeen", "alwaysOnTop"}

// ClampOpacity keeps window opacity in [0.3, 1] so the app can never become invisible.
func ClampOpacity(v any) float64 {
	n, ok := toFloat(v)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return MaxOpacity
	}
	n = math.Round(n*100) / 100
	return math.Min(MaxOpacity, math.Max(MinOpacity, n))
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		var f float64
		if err := json.Unmarshal([]byte(strings.TrimSpace(x)), &f); err == nil {
			return f, true
		}
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case nil:
		return 0, true
	}
	return 0, false
}

func str(v any, max int) string {
	s, ok := v.(string)
	if !ok || s == "" {
		return ""
	}
	if len([]rune(s)) > max {
		return string([]rune(s)[:max])
	}
	return s
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

// BaseDataDir is where yanote keeps its data: portable folder, else the user's app data.
func BaseDataDir(portableDir, execPath, defaultUserData string) string {
	if portableDir != "" {
		return filepath.Join(portableDir, "data")
	}
	flag := filepath.Join(filepath.Dir(execPath), "portable-data")
	if info, err := os.Stat(flag); err == nil && info.IsDir() {
		return flag
	}
	if defaultUserData != "" {
		return defaultUserData
	}
	wd, _ := os.Getwd()
	return filepath.Join(wd, ".yanote-data")
}

// SanitizeRecentFiles keeps well-formed entries, newest first, capped.
func SanitizeRecentFiles(v any) []any {
	list, _ := v.([]any)
	out := []any{}
	for _, item := range list {
		f, ok := item.(map[string]any)
		if !ok {
			continue
		}
		p, _ := f["path"].(string)
		_, nameOk := f["name"].(string)
		_, atOk := f["openedAt"].(float64)
		if p == "" || !nameOk || !atOk {
			continue
		}
		out = append(out, f)
		if len(out) >= maxRecentFiles {
			break
		}
	}
	return out
}

var (
	sessionRe = regexp.MustCompile(`^[\w-]{1,100}$`)
	accountRe = regexp.MustCompile(`^[\w-]{1,64}$`)
)

// SanitizeOpenTabs keeps the tabs left open last time: notes, unsaved notes, terminals, chats.
func SanitizeOpenTabs(v any) []any {
	list, _ := v.([]any)
	out := []any{}
	seen := map[string]bool{}
	for _, item := range list {
		t, ok := item.(map[string]any)
		if !ok {
			continue
		}
		title := str(t["title"], 200)
		kind, _ := t["kind"].(string)
		if kind == "" {
			kind = "note"
		}
		switch kind {
		case "note":
			p, _ := t["path"].(string)
			if strings.TrimSpace(p) == "" || seen[p] {
				continue
			}
			seen[p] = true
			if title == "" {
				title = filepath.Base(p)
			}
			tab := map[string]any{"kind": "note", "path": p, "title": title, "isPinned": t["isPinned"] == true}
			if c, ok := t["content"].(string); ok && t["isDirty"] == true {
				tab["content"] = c
				tab["isDirty"] = true
			}
			out = append(out, tab)
		case "scratch":
			c, ok := t["content"].(string)
			if !ok {
				continue
			}
			if title == "" {
				title = "scratch.md"
			}
			out = append(out, map[string]any{"kind": "scratch", "title": title, "content": truncate(c, maxScratchChars), "isPinned": t["isPinned"] == true})
		case "terminal":
			if title == "" {
				title = "Terminal"
			}
			shell, _ := t["shell"].(string)
			if shell != "powershell" && shell != "cmd" {
				shell = "powershell"
			}
			tab := map[string]any{"kind": "terminal", "title": title, "shell": shell}
			if cwd := str(t["cwd"], 4096); cwd != "" {
				tab["cwd"] = cwd
			}
			out = append(out, tab)
		case "claude":
			if title == "" {
				title = "Claude"
			}
			tab := map[string]any{"kind": "claude", "title": title}
			if cwd := str(t["cwd"], 4096); cwd != "" {
				tab["cwd"] = cwd
			}
			if s, ok := t["sessionId"].(string); ok && sessionRe.MatchString(s) {
				tab["sessionId"] = s
			}
			if s, ok := t["accountId"].(string); ok && accountRe.MatchString(s) {
				tab["accountId"] = s
			}
			if pinsIn, ok := t["pins"].([]any); ok {
				pins := []any{}
				for _, pi := range pinsIn {
					p, ok := pi.(map[string]any)
					if !ok {
						continue
					}
					id, idOk := p["id"].(string)
					text, textOk := p["text"].(string)
					if !idOk || !textOk {
						continue
					}
					pins = append(pins, map[string]any{"id": truncate(id, 80), "text": truncate(text, 20000)})
					if len(pins) >= 50 {
						break
					}
				}
				if len(pins) > 0 {
					tab["pins"] = pins
				}
			}
			if p, _ := t["provider"].(string); p == "antigravity" || p == "codex" {
				tab["provider"] = p
			}
			out = append(out, tab)
		default:
			continue
		}
		if len(out) >= maxOpenTabs {
			break
		}
	}
	return out
}

// SanitizeIdeas keeps the ideas saved from the right-click menu.
func SanitizeIdeas(v any) []any {
	list, _ := v.([]any)
	out := []any{}
	for _, item := range list {
		i, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, idOk := i["id"].(string)
		text, textOk := i["text"].(string)
		if !idOk || !textOk || strings.TrimSpace(text) == "" {
			continue
		}
		createdAt, ok := i["createdAt"].(float64)
		if !ok || math.IsNaN(createdAt) || math.IsInf(createdAt, 0) {
			createdAt = 0
		}
		idea := map[string]any{"id": truncate(id, 80), "text": truncate(text, 20000), "createdAt": createdAt}
		if s, _ := i["source"].(string); s != "" {
			idea["source"] = truncate(s, 200)
		}
		if c, _ := i["cwd"].(string); c != "" {
			idea["cwd"] = c
		}
		out = append(out, idea)
		if len(out) >= maxIdeas {
			break
		}
	}
	return out
}

// Defaults is the config of a first start.
func Defaults(notesPath string) Config {
	return Config{
		"notesPath": notesPath, "language": "auto", "notifyClaude": true, "mobileRemoteEnabled": false,
		"ideas": []any{}, "claudeAccounts": []any{}, "activeClaudeAccount": "default",
		"codexAccounts": []any{}, "activeCodexAccount": "default", "darkMode": false,
		"opacity": MaxOpacity, "openTabs": []any{}, "activeTabPath": nil, "activeTabIndex": nil,
		"recentFiles": []any{}, "explorerOpen": false, "explorerWidth": defaultExplorerW, "explorerFolder": nil,
	}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	default:
		return true
	}
}

// Load reads the config file; a missing or broken file gives the defaults.
func Load(file, defaultNotesPath string) Config {
	raw, err := os.ReadFile(file)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			log.Warn("config unreadable, using defaults", err, logsvc.Ctx{"configFilePath": file})
		}
		return Defaults(defaultNotesPath)
	}
	if strings.TrimSpace(string(raw)) == "" {
		log.Warn("config unreadable, using defaults", errors.New("El archivo de configuración está vacío"), logsvc.Ctx{"configFilePath": file})
		return Defaults(defaultNotesPath)
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil || p == nil {
		if err == nil {
			err = errors.New("El archivo de configuración no es un objeto")
		}
		log.Warn("config unreadable, using defaults", err, logsvc.Ctx{"configFilePath": file})
		return Defaults(defaultNotesPath)
	}
	notes := defaultNotesPath
	if s, ok := p["notesPath"].(string); ok && s != "" {
		notes = s
	} else if truthy(p["notesPath"]) {
		notes = defaultNotesPath
	}
	c := Config{
		"notesPath":           notes,
		"language":            language.Normalize(p["language"]),
		"notifyClaude":        p["notifyClaude"] != false,
		"mobileRemoteEnabled": p["mobileRemoteEnabled"] == true,
		"ideas":               SanitizeIdeas(p["ideas"]),
		"darkMode":            truthy(p["darkMode"]),
		"openTabs":            SanitizeOpenTabs(p["openTabs"]),
		"recentFiles":         SanitizeRecentFiles(p["recentFiles"]),
		"explorerOpen":        p["explorerOpen"] == true,
	}
	if a, ok := p["claudeAccounts"].([]any); ok {
		c["claudeAccounts"] = a
	} else {
		c["claudeAccounts"] = []any{}
	}
	if a, ok := p["agyAccounts"].([]any); ok {
		c["agyAccounts"] = a
	} else {
		c["agyAccounts"] = []any{}
	}
	for _, k := range []string{"activeAgyAccount", "agyCredentialOwner"} {
		if s, ok := p[k].(string); ok {
			c[k] = s
		}
	}
	if m, ok := p["agyAccountEmails"].(map[string]any); ok {
		c["agyAccountEmails"] = m
	}
	if a, ok := p["codexAccounts"].([]any); ok {
		c["codexAccounts"] = a
	} else {
		c["codexAccounts"] = []any{}
	}
	if s, ok := p["activeCodexAccount"].(string); ok {
		c["activeCodexAccount"] = s
	} else {
		c["activeCodexAccount"] = "default"
	}
	if s, ok := p["activeClaudeAccount"].(string); ok {
		c["activeClaudeAccount"] = s
	} else {
		c["activeClaudeAccount"] = "default"
	}
	if v, ok := p["opacity"]; ok {
		c["opacity"] = ClampOpacity(v)
	} else {
		c["opacity"] = MaxOpacity
	}
	if s, ok := p["activeTabPath"].(string); ok {
		c["activeTabPath"] = s
	} else {
		c["activeTabPath"] = nil
	}
	if n, ok := p["activeTabIndex"].(float64); ok && n >= 0 && n == math.Trunc(n) {
		c["activeTabIndex"] = n
	} else {
		c["activeTabIndex"] = nil
	}
	if n, ok := p["explorerWidth"].(float64); ok && !math.IsInf(n, 0) && !math.IsNaN(n) {
		c["explorerWidth"] = n
	} else {
		c["explorerWidth"] = defaultExplorerW
	}
	if s, ok := p["explorerFolder"].(string); ok && strings.TrimSpace(s) != "" {
		c["explorerFolder"] = s
	} else {
		c["explorerFolder"] = nil
	}
	return c
}

// Save merges partial into current, sanitizes, writes the file and returns the result.
// On failure it logs and returns current unchanged.
func Save(file string, current, partial Config) Config {
	if partial == nil {
		log.Error("saving config failed", errors.New("Objeto de configuración no válido"), logsvc.Ctx{"configFilePath": file})
		return current
	}
	merged := Config{}
	for k, v := range current {
		merged[k] = v
	}
	for k, v := range partial {
		merged[k] = v
	}
	merged["language"] = language.Normalize(merged["language"])
	if v, ok := merged["opacity"]; ok {
		merged["opacity"] = ClampOpacity(v)
	}
	if v, ok := merged["recentFiles"]; ok {
		merged["recentFiles"] = SanitizeRecentFiles(v)
	}
	if v, ok := merged["openTabs"]; ok {
		merged["openTabs"] = SanitizeOpenTabs(v)
	}
	if v, ok := merged["ideas"]; ok {
		merged["ideas"] = SanitizeIdeas(v)
	}
	delete(merged, "activeTabId")
	for _, k := range legacyKeys {
		delete(merged, k)
	}
	b, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		log.Error("saving config failed", err, logsvc.Ctx{"configFilePath": file})
		return current
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		log.Error("saving config failed", err, logsvc.Ctx{"configFilePath": file})
		return current
	}
	// Write to a temp file then rename, so a crash mid-write never leaves a broken config
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		log.Error("saving config failed", err, logsvc.Ctx{"configFilePath": file})
		return current
	}
	if err := os.Rename(tmp, file); err != nil {
		log.Error("saving config failed", err, logsvc.Ctx{"configFilePath": file})
		return current
	}
	return merged
}

// MigrateLegacy copies app-config.json from the old app folders (BoldNotes) on the first run.
// Never overwrites an existing config. Returns the folder it migrated from, or "".
func MigrateLegacy(dataDir string, legacyDirs []string) string {
	target := filepath.Join(dataDir, "app-config.json")
	if _, err := os.Stat(target); err == nil {
		return ""
	}
	for _, dir := range legacyDirs {
		if dir == "" {
			continue
		}
		a, _ := filepath.Abs(dir)
		b, _ := filepath.Abs(dataDir)
		if strings.EqualFold(a, b) {
			continue
		}
		src := filepath.Join(dir, "app-config.json")
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			log.Error("migrating legacy config failed", err, logsvc.Ctx{"dataDir": dataDir})
			return ""
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			log.Error("migrating legacy config failed", err, logsvc.Ctx{"dataDir": dataDir})
			return ""
		}
		return dir
	}
	return ""
}

// String returns a string value from the config ("" when missing).
func String(c Config, key string) string {
	s, _ := c[key].(string)
	return s
}

// SessionKeys are what each window keeps for itself (several windows, one per project): its tabs
// and drafts, the active tab, the explorer's folder and the working folder. The rest is shared.
var SessionKeys = []string{"openTabs", "activeTabPath", "activeTabIndex", "explorerFolder", "notesPath"}

// IsSessionKey reports whether a config key belongs to the window's session.
func IsSessionKey(k string) bool {
	for _, s := range SessionKeys {
		if s == k {
			return true
		}
	}
	return false
}

// ReadRaw reads the config file as it is on disk (another window may have changed it), or
// returns fallback when it can't be read.
func ReadRaw(file string, fallback Config) Config {
	b, err := os.ReadFile(file)
	if err != nil {
		return fallback
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		log.Warn("config unreadable on disk, keeping memory copy", err, logsvc.Ctx{"configFilePath": file})
		return fallback
	}
	return m
}

// LoadSession reads a window's own session file; a window seen for the first time starts with
// no tabs (the page opens an empty note) in the shared working folder.
func LoadSession(file string, shared Config) Config {
	s := Config{"openTabs": []any{}, "activeTabPath": nil, "activeTabIndex": nil, "explorerFolder": nil, "notesPath": shared["notesPath"]}
	b, err := os.ReadFile(file)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			log.Warn("window session unreadable", err, logsvc.Ctx{"file": file})
		}
		return s
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		log.Warn("window session unreadable", err, logsvc.Ctx{"file": file})
		return s
	}
	s["openTabs"] = SanitizeOpenTabs(m["openTabs"])
	if v, ok := m["activeTabPath"].(string); ok {
		s["activeTabPath"] = v
	}
	if n, ok := m["activeTabIndex"].(float64); ok && n >= 0 && n == math.Trunc(n) {
		s["activeTabIndex"] = n
	}
	if v, ok := m["explorerFolder"].(string); ok && strings.TrimSpace(v) != "" {
		s["explorerFolder"] = v
	}
	if v, ok := m["notesPath"].(string); ok && v != "" {
		s["notesPath"] = v
	}
	return s
}

// SaveSession merges partial session keys into the window's session file and returns it.
func SaveSession(file string, current, partial Config) Config {
	merged := Config{}
	for _, k := range SessionKeys {
		if v, ok := current[k]; ok {
			merged[k] = v
		}
	}
	for k, v := range partial {
		if IsSessionKey(k) {
			merged[k] = v
		}
	}
	merged["openTabs"] = SanitizeOpenTabs(merged["openTabs"])
	b, err := json.MarshalIndent(merged, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(file), 0o755)
	}
	if err == nil {
		tmp := file + ".tmp"
		if err = os.WriteFile(tmp, b, 0o644); err == nil {
			err = os.Rename(tmp, file)
		}
	}
	if err != nil {
		log.Error("saving window session failed", err, logsvc.Ctx{"file": file})
		return current
	}
	return merged
}

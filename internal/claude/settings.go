package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var settingsLog = logsvc.Get("claudeSettings")

// Efforts are the effort levels Claude Code accepts.
var Efforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

func readJSON(file string) map[string]any {
	b, err := os.ReadFile(file)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			settingsLog.Warn("unreadable Claude settings file", err, logsvc.Ctx{"file": file})
		}
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		settingsLog.Warn("unreadable Claude settings file", err, logsvc.Ctx{"file": file})
		return nil
	}
	return m
}

// Defaults is claude:defaults' answer.
type Defaults struct {
	Model         *string           `json:"model"`
	EffortLevel   *string           `json:"effortLevel"`
	ModelEfforts  map[string]string `json:"modelEfforts"`
	EffortFromEnv *string           `json:"effortFromEnv"`
}

// ReadDefaults is the model and effort Claude Code will start a chat with, from the same places
// it reads them: user, project and local settings, then ANTHROPIC_MODEL / CLAUDE_CODE_EFFORT_LEVEL.
func ReadDefaults(configDir, cwd string, env envpath.Env) Defaults {
	userDir := configDir
	if userDir == "" {
		userDir = env.Get("CLAUDE_CONFIG_DIR")
	}
	if userDir == "" {
		home, _ := os.UserHomeDir()
		userDir = filepath.Join(home, ".claude")
	}
	files := []string{filepath.Join(userDir, "settings.json")}
	if cwd != "" {
		files = append(files, filepath.Join(cwd, ".claude", "settings.json"), filepath.Join(cwd, ".claude", "settings.local.json"))
	}
	d := Defaults{ModelEfforts: map[string]string{}}
	for _, f := range files {
		s := readJSON(f)
		if s == nil {
			continue
		}
		if m, ok := s["model"].(string); ok && strings.TrimSpace(m) != "" {
			v := strings.TrimSpace(m)
			d.Model = &v
		}
		if e, ok := s["effortLevel"].(string); ok && Efforts[e] {
			v := e
			d.EffortLevel = &v
		}
		if ms, ok := s["modelSettings"].(map[string]any); ok {
			for name, conf := range ms {
				if c, ok := conf.(map[string]any); ok {
					if e, ok := c["effortLevel"].(string); ok && Efforts[e] {
						d.ModelEfforts[name] = e
					}
				}
			}
		}
	}
	if m := strings.TrimSpace(env.Get("ANTHROPIC_MODEL")); m != "" {
		d.Model = &m
	}
	if e := strings.ToLower(env.Get("CLAUDE_CODE_EFFORT_LEVEL")); Efforts[e] {
		d.EffortFromEnv = &e
	}
	return d
}

// FindExecutable finds the user's installed `claude` (PATH, then the native installer's folder).
func FindExecutable(env envpath.Env) string {
	home, _ := os.UserHomeDir()
	return envpath.FindOnPath(env, "claude.exe", filepath.Join(home, ".local", "bin"))
}

// ExecutableNow finds `claude` with a PATH fresh from the registry.
func ExecutableNow() string {
	return FindExecutable(envpath.WithFreshPath(envpath.Current()))
}

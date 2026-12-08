// Package envpath builds child process environments: a PATH refreshed from the registry (so
// tools installed after yanote started are found), working folder fallbacks and env helpers.
package envpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("terminalService")

// Env is an environment as a case-preserving map (Windows names are case-insensitive).
type Env map[string]string

// Current returns the process environment.
func Current() Env {
	env := Env{}
	for _, kv := range os.Environ() {
		if i := strings.Index(kv, "="); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	return env
}

// Clone copies the environment.
func (e Env) Clone() Env {
	out := make(Env, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out
}

// Key finds the existing spelling of a variable name (case-insensitive), or name itself.
func (e Env) Key(name string) string {
	for k := range e {
		if strings.EqualFold(k, name) {
			return k
		}
	}
	return name
}

// Get reads a variable case-insensitively.
func (e Env) Get(name string) string { return e[e.Key(name)] }

// Set writes a variable, keeping its existing spelling.
func (e Env) Set(name, value string) { e[e.Key(name)] = value }

// Delete removes a variable case-insensitively.
func (e Env) Delete(name string) { delete(e, e.Key(name)) }

// List returns KEY=VALUE pairs for exec.Cmd.Env.
func (e Env) List() []string {
	out := make([]string, 0, len(e))
	for k, v := range e {
		out = append(out, k+"="+v)
	}
	return out
}

func readRegistryPath(root registry.Key, key string) string {
	k, err := registry.OpenKey(root, key, registry.QUERY_VALUE)
	if err != nil {
		log.Warn("cannot read PATH from registry", err, logsvc.Ctx{"key": key})
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("Path")
	if err != nil {
		if err != registry.ErrNotExist {
			log.Warn("cannot read PATH from registry", err, logsvc.Ctx{"key": key})
		}
		return ""
	}
	return v
}

var winVar = regexp.MustCompile(`%([^%]+)%`)

func expand(value string, env Env) string {
	return winVar.ReplaceAllStringFunc(value, func(m string) string {
		name := m[1 : len(m)-1]
		for k, v := range env {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return m
	})
}

// ReadPathFn reads the machine and user PATH (injectable for tests).
var ReadPathFn = func() (machine, user string) {
	machine = readRegistryPath(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`)
	user = readRegistryPath(registry.CURRENT_USER, `Environment`)
	return
}

// WithFreshPath rebuilds PATH from the registry (machine + user); entries only in the current
// PATH are kept at the end.
func WithFreshPath(env Env) Env {
	out := env.Clone()
	if runtime.GOOS != "windows" {
		return out
	}
	machine, user := ReadPathFn()
	if machine == "" && user == "" {
		return out
	}
	key := out.Key("Path")
	if _, ok := out[key]; !ok {
		key = "Path"
	}
	seen := map[string]bool{}
	entries := []string{}
	for _, raw := range strings.Split(strings.Join([]string{machine, user, out[key]}, ";"), ";") {
		entry := expand(strings.TrimSpace(raw), out)
		id := strings.TrimRight(strings.ToLower(entry), `\/`)
		if entry != "" && !seen[id] {
			seen[id] = true
			entries = append(entries, entry)
		}
	}
	out[key] = strings.Join(entries, ";")
	return out
}

// IsDir reports whether p is an existing folder.
func IsDir(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			log.Warn("cannot stat cwd candidate", err, logsvc.Ctx{"path": p})
		}
		return false
	}
	return info.IsDir()
}

// ResolveCwd returns the first candidate that is an existing folder, else the home folder.
func ResolveCwd(candidates ...string) string {
	for _, c := range candidates {
		if IsDir(c) {
			return c
		}
	}
	home, _ := os.UserHomeDir()
	return home
}

// FindOnPath finds an executable name on the PATH of env.
func FindOnPath(env Env, name string, extraDirs ...string) string {
	dirs := []string{}
	for _, d := range strings.Split(env.Get("PATH"), string(os.PathListSeparator)) {
		if d = strings.TrimSpace(d); d != "" {
			dirs = append(dirs, d)
		}
	}
	dirs = append(dirs, extraDirs...)
	for _, d := range dirs {
		candidate := filepath.Join(d, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// HideWindow keeps console windows of child processes hidden.
func HideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// PSQuote quotes a PowerShell single-quoted literal.
func PSQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

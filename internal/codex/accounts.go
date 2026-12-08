package codex

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"yanote/internal/accounts"
	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var accLog = logsvc.Get("codexAccountService")

// SharedItems are Codex settings copied from the main account into a new one.
var SharedItems = []string{"config.toml", "AGENTS.md", "prompts", "skills", "rules", "models_cache.json"}

// Accounts are several Codex accounts, each its own CODEX_HOME folder (its own `codex login`).
// yanote never reads auth.json: it runs Codex's own login / logout / login status.
type Accounts struct {
	*accounts.Registry
	Env func() envpath.Env
}

// NewAccounts builds Codex's account list on the app config.
func NewAccounts(getConfig func() map[string]any, saveConfig func(map[string]any), root string, env func() envpath.Env) *Accounts {
	a := &Accounts{Env: env}
	a.Registry = &accounts.Registry{
		ListKey: "codexAccounts", ActiveKey: "activeCodexAccount", Root: root, EnvVar: "CODEX_HOME",
		DefaultDir: func() string { return Home(a.Env()) }, SharedItems: SharedItems,
		GetConfig: getConfig, SaveConfig: saveConfig,
	}
	return a
}

func (a *Accounts) run(id string, args ...string) (string, error) {
	env := a.EnvFor(id, envpath.WithFreshPath(a.Env()))
	exe := FindExecutable(env)
	if exe == "" {
		return "", errNoCodex
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env.List()
	envpath.HideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// Status is the account's sign-in, from `codex login status`.
type Status struct {
	Success  bool    `json:"success"`
	Error    string  `json:"error,omitempty"`
	LoggedIn bool    `json:"loggedIn"`
	Email    *string `json:"email"`
	Plan     *string `json:"plan"`
	Method   *string `json:"method"`
}

// ParseLoginStatus reads `codex login status` ("Logged in using ChatGPT", "Not logged in"…).
func ParseLoginStatus(out string) Status {
	lower := strings.ToLower(out)
	s := Status{Success: true}
	if strings.Contains(lower, "not logged in") || !strings.Contains(lower, "logged in") {
		return s
	}
	s.LoggedIn = true
	method := "chatgpt"
	if strings.Contains(lower, "api key") {
		method = "api_key"
	}
	s.Method = &method
	return s
}

// Status runs `codex login status` for the account.
func (a *Accounts) Status(id string) Status {
	if a.Find(id) == nil {
		return Status{Error: "Cuenta no encontrada"}
	}
	out, err := a.run(id, "login", "status")
	if err == errNoCodex {
		return Status{Error: err.Error()}
	}
	// "Not logged in" exits with an error code: the text is what counts
	if out == "" && err != nil {
		accLog.Warn("codex login status failed", err, logsvc.Ctx{"accountId": id})
		return Status{Error: err.Error()}
	}
	return ParseLoginStatus(out)
}

// Logout runs `codex logout` for the account (its folder stays, to sign in again later).
func (a *Accounts) Logout(id string) accounts.SimpleResult {
	if a.Find(id) == nil {
		return accounts.SimpleResult{Error: "Cuenta no encontrada"}
	}
	if out, err := a.run(id, "logout"); err != nil {
		accLog.Error("codex logout failed", err, logsvc.Ctx{"accountId": id, "output": out})
		return accounts.SimpleResult{Error: err.Error()}
	}
	return accounts.SimpleResult{Success: true}
}

// LoginCommand is the PowerShell line running Codex's official sign-in for the account.
func (a *Accounts) LoginCommand(id string) *string {
	acc := a.Find(id)
	if acc == nil {
		return nil
	}
	exe := FindExecutable(envpath.WithFreshPath(a.Env()))
	call := "codex"
	if exe != "" {
		call = "& " + envpath.PSQuote(exe)
	}
	line := call + " login"
	if acc.ConfigDir != nil {
		line = "$env:CODEX_HOME=" + envpath.PSQuote(*acc.ConfigDir) + "; " + line
	}
	return &line
}

// CopySession copies a conversation (its rollout file) to another account so it can be resumed there.
func (a *Accounts) CopySession(sessionID, fromID, toID string) accounts.SimpleResult {
	if !sessionRe.MatchString(sessionID) {
		return accounts.SimpleResult{Error: "Sesión inválida"}
	}
	from, to := a.Find(fromID), a.Find(toID)
	if from == nil || to == nil {
		return accounts.SimpleResult{Error: "Cuenta no encontrada"}
	}
	fromHome, toHome := a.DirOf(from), a.DirOf(to)
	fa, _ := filepath.Abs(fromHome)
	ta, _ := filepath.Abs(toHome)
	if strings.EqualFold(fa, ta) {
		f := false
		return accounts.SimpleResult{Success: true, Copied: &f}
	}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(fromHome, sub)
		file := findRollout(root, sessionID)
		if file == "" {
			continue
		}
		rel, err := filepath.Rel(fromHome, file)
		if err != nil {
			rel = filepath.Join("sessions", filepath.Base(file))
		}
		// Resumed sessions are looked up under sessions/
		rel = strings.Replace(rel, "archived_sessions", "sessions", 1)
		if err := accounts.CopyTree(file, filepath.Join(toHome, rel)); err != nil {
			accLog.Error("copying codex session failed", err, logsvc.Ctx{"file": file})
			return accounts.SimpleResult{Error: err.Error()}
		}
		t := true
		return accounts.SimpleResult{Success: true, Copied: &t}
	}
	return accounts.SimpleResult{Error: "No encontré la conversación"}
}

// HomeFor is the CODEX_HOME of an account ("" = the normal one).
func (a *Accounts) HomeFor(id string) string { return a.ConfigDirFor(id) }

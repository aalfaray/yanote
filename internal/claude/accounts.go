package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"yanote/internal/accounts"
	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var accLog = logsvc.Get("claudeAccountService")

// DefaultID is the main account (the normal ~/.claude).
const DefaultID = accounts.DefaultID

var sessionIDRe = regexp.MustCompile(`^[\w-]+$`)

// Account is one Claude account.
type Account = accounts.Account

// ListResult is claudeAccounts:list's answer.
type ListResult = accounts.ListResult

// SimpleResult is { success, error, copied }.
type SimpleResult = accounts.SimpleResult

// Claude Code settings copied from the main account into a new one so it behaves the same.
var SharedItems = []string{"settings.json", "CLAUDE.md", "keybindings.json", "agents", "commands", "skills"}

// Accounts are several Claude accounts, each a Claude Code config folder (CLAUDE_CONFIG_DIR).
// yanote never reads the credentials: it runs Claude Code's own `auth` commands.
type Accounts struct {
	*accounts.Registry
	Env    func() envpath.Env
	GetExe func() string
}

// NewAccounts builds Claude's account list on the app config.
func NewAccounts(getConfig func() map[string]any, saveConfig func(map[string]any), root string, env func() envpath.Env, getExe func() string) *Accounts {
	a := &Accounts{Env: env, GetExe: getExe}
	a.Registry = &accounts.Registry{
		ListKey: "claudeAccounts", ActiveKey: "activeClaudeAccount", Root: root, EnvVar: "CLAUDE_CONFIG_DIR",
		DefaultDir: a.defaultConfigDir, SharedItems: SharedItems, GetConfig: getConfig, SaveConfig: saveConfig,
	}
	return a
}

func (a *Accounts) defaultConfigDir() string {
	if d := a.Env().Get("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func (a *Accounts) find(id string) *Account { return a.Find(id) }

func (a *Accounts) dirOf(acc *Account) string { return a.DirOf(acc) }

func runCLI(exe string, args []string, env envpath.Env, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env.List()
	envpath.HideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// Status is claudeAccounts:status' answer.
type Status struct {
	Success  bool    `json:"success"`
	Error    string  `json:"error,omitempty"`
	LoggedIn bool    `json:"loggedIn"`
	Email    *string `json:"email"`
	Plan     *string `json:"plan"`
	Method   *string `json:"method"`
}

// Status runs `claude auth status --json` for the account.
func (a *Accounts) Status(id string) Status {
	acc := a.find(id)
	if acc == nil {
		return Status{Error: "Cuenta no encontrada"}
	}
	exe := a.GetExe()
	if exe == "" {
		return Status{Error: "No encontré Claude Code"}
	}
	env := a.EnvFor(acc.ID, envpath.WithFreshPath(a.Env()))
	env.Delete("CLAUDECODE")
	out, runErr := runCLI(exe, []string{"auth", "status", "--json"}, env, 20*time.Second)
	var info map[string]any
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		cause := runErr
		if cause == nil {
			cause = err
		}
		accLog.Error("auth status: unreadable answer from Claude Code", cause, logsvc.Ctx{"stdout": clip(out, 300)})
		if runErr != nil {
			return Status{Error: runErr.Error()}
		}
		return Status{Error: "Respuesta inesperada de Claude Code"}
	}
	s := Status{Success: true, LoggedIn: info["loggedIn"] == true}
	if v, ok := info["email"].(string); ok {
		s.Email = &v
	}
	if v, ok := info["subscriptionType"].(string); ok {
		s.Plan = &v
	}
	if v, ok := info["authMethod"].(string); ok {
		s.Method = &v
	}
	return s
}

// Logout signs the account out with `claude auth logout` (its folder stays).
func (a *Accounts) Logout(id string) SimpleResult {
	acc := a.find(id)
	if acc == nil {
		return SimpleResult{Error: "Cuenta no encontrada"}
	}
	exe := a.GetExe()
	if exe == "" {
		return SimpleResult{Error: "No encontré Claude Code"}
	}
	env := a.EnvFor(acc.ID, envpath.WithFreshPath(a.Env()))
	env.Delete("CLAUDECODE")
	if _, err := runCLI(exe, []string{"auth", "logout"}, env, 20*time.Second); err != nil {
		accLog.Error("auth logout failed", err, logsvc.Ctx{"accountId": acc.ID})
		return SimpleResult{Error: err.Error()}
	}
	return SimpleResult{Success: true}
}

// LoginCommand is the PowerShell line that runs Claude Code's sign-in for the account.
func (a *Accounts) LoginCommand(id string) *string {
	acc := a.find(id)
	if acc == nil {
		return nil
	}
	call := "claude"
	if exe := a.GetExe(); exe != "" {
		call = "& " + envpath.PSQuote(exe)
	}
	line := call + " auth login"
	if acc.ConfigDir != nil {
		line = "$env:CLAUDE_CONFIG_DIR=" + envpath.PSQuote(*acc.ConfigDir) + "; " + line
	}
	return &line
}

// CopySession copies a conversation to another account so it can be resumed there.
func (a *Accounts) CopySession(sessionID, fromID, toID string) SimpleResult {
	if !sessionIDRe.MatchString(sessionID) {
		return SimpleResult{Error: "Sesión inválida"}
	}
	from, to := a.find(fromID), a.find(toID)
	if from == nil || to == nil {
		return SimpleResult{Error: "Cuenta no encontrada"}
	}
	fromDir, toDir := a.dirOf(from), a.dirOf(to)
	fa, _ := filepath.Abs(fromDir)
	ta, _ := filepath.Abs(toDir)
	if strings.EqualFold(fa, ta) {
		f := false
		return SimpleResult{Success: true, Copied: &f}
	}
	projects := filepath.Join(fromDir, "projects")
	folders, err := os.ReadDir(projects)
	if err != nil {
		accLog.Error("copySession: cannot read projects folder", err, logsvc.Ctx{"projects": projects, "sessionId": sessionID})
		return SimpleResult{Error: "No encontré la conversación"}
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		file := filepath.Join(projects, folder.Name(), sessionID+".jsonl")
		if _, err := os.Stat(file); err != nil {
			continue
		}
		target := filepath.Join(toDir, "projects", folder.Name())
		if err := accounts.CopyTree(file, filepath.Join(target, sessionID+".jsonl")); err != nil {
			accLog.Error("copySession failed", err, logsvc.Ctx{"file": file})
			return SimpleResult{Error: err.Error()}
		}
		// Subagent transcripts / large tool results live next to it
		extra := filepath.Join(projects, folder.Name(), sessionID)
		if _, err := os.Stat(extra); err == nil {
			if err := accounts.CopyTree(extra, filepath.Join(target, sessionID)); err != nil {
				accLog.Warn("copySession: extra files not copied", err, logsvc.Ctx{"dir": extra})
			}
		}
		t := true
		return SimpleResult{Success: true, Copied: &t}
	}
	return SimpleResult{Error: "No encontré la conversación"}
}

func (a *Accounts) findTranscript(sessionID, accountID string) string {
	if !sessionIDRe.MatchString(sessionID) {
		return ""
	}
	acc := a.find(accountID)
	dir := a.defaultConfigDir()
	if acc != nil {
		dir = a.dirOf(acc)
	}
	projects := filepath.Join(dir, "projects")
	folders, err := os.ReadDir(projects)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			accLog.Error("findTranscript: cannot read projects folder", err, logsvc.Ctx{"projects": projects, "sessionId": sessionID})
		}
		return ""
	}
	for _, f := range folders {
		if !f.IsDir() {
			continue
		}
		file := filepath.Join(projects, f.Name(), sessionID+".jsonl")
		if _, err := os.Stat(file); err == nil {
			return file
		}
	}
	return ""
}

// ReadHistory returns the last `limit` main-thread messages of a conversation, shaped like the
// live ones, so a chat restored after a restart shows what was said.
func (a *Accounts) ReadHistory(sessionID, accountID string, limit int) []any {
	out := []any{}
	file := a.findTranscript(sessionID, accountID)
	if file == "" {
		return out
	}
	f, err := os.Open(file)
	if err != nil {
		accLog.Error("readHistory: cannot read transcript", err, logsvc.Ctx{"file": file, "sessionId": sessionID})
		return out
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1024*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var entry struct {
				Type        string          `json:"type"`
				IsSidechain bool            `json:"isSidechain"`
				IsMeta      bool            `json:"isMeta"`
				Message     json.RawMessage `json:"message"`
			}
			if jerr := json.Unmarshal(line, &entry); jerr != nil {
				accLog.Warn("readHistory: skipped malformed transcript line", jerr, logsvc.Ctx{"file": file, "chars": len(line)})
			} else if (entry.Type == "user" || entry.Type == "assistant") && !entry.IsSidechain && !entry.IsMeta &&
				len(entry.Message) > 0 && entry.Message[0] == '{' {
				out = append(out, map[string]any{"type": entry.Type, "message": entry.Message, "parent_tool_use_id": nil})
			}
		}
		if err != nil {
			if err != io.EOF {
				accLog.Error("readHistory: read failed", err, logsvc.Ctx{"file": file})
			}
			break
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var accLog = logsvc.Get("claudeAccountService")

// DefaultID is the main account (the normal ~/.claude).
const DefaultID = "default"
const defaultName = "Principal"

// Copied from the main account into a new one so it behaves the same.
var sharedItems = []string{"settings.json", "CLAUDE.md", "keybindings.json", "agents", "commands", "skills"}

var (
	accountIDRe = regexp.MustCompile(`^[\w-]{1,64}$`)
	sessionIDRe = regexp.MustCompile(`^[\w-]+$`)
)

// Account is one Claude account.
type Account struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ConfigDir *string `json:"configDir"`
	IsDefault bool    `json:"isDefault"`
}

// Accounts manages several Claude accounts, each a Claude Code config folder (CLAUDE_CONFIG_DIR).
// yanote never reads the credentials: it runs Claude Code's own `auth` commands.
type Accounts struct {
	GetConfig  func() map[string]any
	SaveConfig func(partial map[string]any)
	Root       string
	Env        func() envpath.Env
	GetExe     func() string
}

func (a *Accounts) defaultConfigDir() string {
	if d := a.Env().Get("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// extras are the added accounts from the config, sanitized.
func (a *Accounts) extras() []Account {
	list, _ := a.GetConfig()["claudeAccounts"].([]any)
	seen := map[string]bool{DefaultID: true}
	out := []Account{}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		dir, _ := m["configDir"].(string)
		if !accountIDRe.MatchString(id) || seen[id] || strings.TrimSpace(dir) == "" {
			continue
		}
		seen[id] = true
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = "Cuenta"
		}
		d := dir
		out = append(out, Account{ID: id, Name: truncate(name, 40), ConfigDir: &d})
	}
	return out
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (a *Accounts) saveExtras(list []Account, extra map[string]any) {
	out := []any{}
	for _, acc := range list {
		out = append(out, map[string]any{"id": acc.ID, "name": acc.Name, "configDir": *acc.ConfigDir})
	}
	partial := map[string]any{"claudeAccounts": out}
	for k, v := range extra {
		partial[k] = v
	}
	a.SaveConfig(partial)
}

// ListResult is claudeAccounts:list's answer.
type ListResult struct {
	Accounts []Account `json:"accounts"`
	ActiveID string    `json:"activeId"`
}

// List returns the accounts and the active one.
func (a *Accounts) List() ListResult {
	accounts := append([]Account{{ID: DefaultID, Name: defaultName, IsDefault: true}}, a.extras()...)
	active, _ := a.GetConfig()["activeClaudeAccount"].(string)
	for _, acc := range accounts {
		if acc.ID == active {
			return ListResult{Accounts: accounts, ActiveID: active}
		}
	}
	return ListResult{Accounts: accounts, ActiveID: DefaultID}
}

func (a *Accounts) find(id string) *Account {
	if id == "" {
		id = DefaultID
	}
	for _, acc := range a.List().Accounts {
		if acc.ID == id {
			acc := acc
			return &acc
		}
	}
	return nil
}

// ConfigDirFor is the folder Claude Code uses for this account ("" = its normal default).
func (a *Accounts) ConfigDirFor(id string) string {
	if acc := a.find(id); acc != nil && acc.ConfigDir != nil {
		return *acc.ConfigDir
	}
	return ""
}

// EnvFor is the environment for running Claude Code as this account.
func (a *Accounts) EnvFor(id string, base envpath.Env) envpath.Env {
	env := base.Clone()
	if dir := a.ConfigDirFor(id); dir != "" {
		env.Set("CLAUDE_CONFIG_DIR", dir)
	}
	return env
}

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
		accLog.Error("auth status: unreadable answer from Claude Code", cause, logsvc.Ctx{"stdout": truncate(out, 300)})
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

// SimpleResult is { success, error }.
type SimpleResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Copied  *bool  `json:"copied,omitempty"`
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

// Add creates a new account folder (with the main account's settings copied in).
func (a *Accounts) Add(name string) (*Account, error) {
	id := "acc-" + strconv.FormatInt(time.Now().UnixMilli(), 36) + strconv.FormatInt(rand.Int63n(1679616), 36)
	dir := filepath.Join(a.Root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		accLog.Error("could not create account folder", err, logsvc.Ctx{"dir": dir})
		return nil, err
	}
	from := a.defaultConfigDir()
	for _, item := range sharedItems {
		src := filepath.Join(from, item)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := CopyTree(src, filepath.Join(dir, item)); err != nil {
			accLog.Warn("could not copy shared item into new account", err, logsvc.Ctx{"item": item, "configDir": dir})
		}
	}
	extras := a.extras()
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("Cuenta %d", len(extras)+2)
	}
	acc := Account{ID: id, Name: truncate(name, 40), ConfigDir: &dir}
	a.saveExtras(append(extras, acc), nil)
	return &acc, nil
}

// Rename renames an added account (the main one keeps its name).
func (a *Accounts) Rename(id, name string) bool {
	if id == DefaultID || strings.TrimSpace(name) == "" {
		return false
	}
	list := a.extras()
	for i := range list {
		if list[i].ID == id {
			list[i].Name = truncate(strings.TrimSpace(name), 40)
		}
	}
	a.saveExtras(list, nil)
	return true
}

// Remove forgets an account and deletes its folder (only folders yanote created).
func (a *Accounts) Remove(id string) bool {
	list := a.extras()
	var acc *Account
	rest := []Account{}
	for _, x := range list {
		if x.ID == id {
			x := x
			acc = &x
		} else {
			rest = append(rest, x)
		}
	}
	if acc == nil {
		return false
	}
	var extra map[string]any
	if active, _ := a.GetConfig()["activeClaudeAccount"].(string); active == id {
		extra = map[string]any{"activeClaudeAccount": DefaultID}
	}
	a.saveExtras(rest, extra)
	root, _ := filepath.Abs(a.Root)
	dir, _ := filepath.Abs(*acc.ConfigDir)
	if strings.HasPrefix(strings.ToLower(dir), strings.ToLower(root)+string(filepath.Separator)) {
		if err := os.RemoveAll(dir); err != nil {
			accLog.Warn("could not delete removed account folder", err, logsvc.Ctx{"configDir": dir})
		}
	}
	return true
}

// SetActive selects the account new chats use.
func (a *Accounts) SetActive(id string) bool {
	if a.find(id) == nil {
		return false
	}
	a.SaveConfig(map[string]any{"activeClaudeAccount": id})
	return true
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

func (a *Accounts) dirOf(acc *Account) string {
	if acc.ConfigDir != nil {
		return *acc.ConfigDir
	}
	return a.defaultConfigDir()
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
		if err := CopyTree(file, filepath.Join(target, sessionID+".jsonl")); err != nil {
			accLog.Error("copySession failed", err, logsvc.Ctx{"file": file})
			return SimpleResult{Error: err.Error()}
		}
		// Subagent transcripts / large tool results live next to it
		extra := filepath.Join(projects, folder.Name(), sessionID)
		if _, err := os.Stat(extra); err == nil {
			if err := CopyTree(extra, filepath.Join(target, sessionID)); err != nil {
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

// CopyTree copies a file or a folder recursively.
func CopyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	var firstErr error
	for _, e := range entries {
		if err := CopyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Package accounts keeps several accounts of one agent CLI side by side (Claude Code, Codex).
// Each extra account is its own config folder (CLAUDE_CONFIG_DIR, CODEX_HOME…) holding its own
// sign-in; the "Principal" account is the CLI's normal folder. yanote never reads credentials:
// it only points the CLI at the right folder and runs the CLI's own login/logout/status.
package accounts

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("accounts")

// DefaultID is the main account (the CLI's normal folder).
const DefaultID = "default"

const defaultName = "Principal"

var idRe = regexp.MustCompile(`^[\w-]{1,64}$`)

// Account is one account of an agent.
type Account struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ConfigDir *string `json:"configDir"`
	IsDefault bool    `json:"isDefault"`
}

// ListResult is the accounts list and the account new chats use.
type ListResult struct {
	Accounts []Account `json:"accounts"`
	ActiveID string    `json:"activeId"`
}

// Registry stores one agent's accounts in the app config.
type Registry struct {
	ListKey    string // config key of the extra accounts, e.g. "claudeAccounts"
	ActiveKey  string // config key of the active account, e.g. "activeClaudeAccount"
	Root       string // where new account folders are created
	EnvVar     string // variable pointing the CLI at a folder, e.g. "CLAUDE_CONFIG_DIR"
	DefaultDir func() string
	// SharedItems are copied from the main account into a new one so it behaves the same
	SharedItems []string
	GetConfig   func() map[string]any
	SaveConfig  func(partial map[string]any)

	// mu serializes read-modify-write of the list: two quick adds must not drop each other
	mu sync.Mutex
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Extras are the added accounts, sanitized.
func (r *Registry) Extras() []Account {
	list, _ := r.GetConfig()[r.ListKey].([]any)
	seen := map[string]bool{DefaultID: true}
	out := []Account{}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		dir, _ := m["configDir"].(string)
		if !idRe.MatchString(id) || seen[id] || strings.TrimSpace(dir) == "" {
			continue
		}
		seen[id] = true
		name, _ := m["name"].(string)
		if name = strings.TrimSpace(name); name == "" {
			name = "Cuenta"
		}
		d := dir
		out = append(out, Account{ID: id, Name: truncate(name, 40), ConfigDir: &d})
	}
	return out
}

func (r *Registry) save(list []Account, extra map[string]any) {
	out := []any{}
	for _, a := range list {
		out = append(out, map[string]any{"id": a.ID, "name": a.Name, "configDir": *a.ConfigDir})
	}
	partial := map[string]any{r.ListKey: out}
	for k, v := range extra {
		partial[k] = v
	}
	r.SaveConfig(partial)
}

// List returns the accounts (main first) and the active one.
func (r *Registry) List() ListResult {
	all := append([]Account{{ID: DefaultID, Name: defaultName, IsDefault: true}}, r.Extras()...)
	active, _ := r.GetConfig()[r.ActiveKey].(string)
	for _, a := range all {
		if a.ID == active {
			return ListResult{Accounts: all, ActiveID: active}
		}
	}
	return ListResult{Accounts: all, ActiveID: DefaultID}
}

// Find returns an account ("" = the main one), or nil.
func (r *Registry) Find(id string) *Account {
	if id == "" {
		id = DefaultID
	}
	for _, a := range r.List().Accounts {
		if a.ID == id {
			a := a
			return &a
		}
	}
	return nil
}

// ConfigDirFor is the folder of the account ("" = the CLI's normal one).
func (r *Registry) ConfigDirFor(id string) string {
	if a := r.Find(id); a != nil && a.ConfigDir != nil {
		return *a.ConfigDir
	}
	return ""
}

// DirOf is the account's real folder (the main one resolves to the CLI's default).
func (r *Registry) DirOf(a *Account) string {
	if a != nil && a.ConfigDir != nil {
		return *a.ConfigDir
	}
	return r.DefaultDir()
}

// EnvFor is the environment for running the CLI as this account.
func (r *Registry) EnvFor(id string, base envpath.Env) envpath.Env {
	env := base.Clone()
	if dir := r.ConfigDirFor(id); dir != "" {
		env.Set(r.EnvVar, dir)
	}
	return env
}

// Add creates a new account folder, with the main account's shared settings copied in.
func (r *Registry) Add(name string) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := "acc-" + strconv.FormatInt(time.Now().UnixMilli(), 36) + strconv.FormatInt(rand.Int63n(1679616), 36)
	dir := filepath.Join(r.Root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Error("could not create account folder", err, logsvc.Ctx{"dir": dir})
		return nil, err
	}
	from := r.DefaultDir()
	for _, item := range r.SharedItems {
		src := filepath.Join(from, item)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := CopyTree(src, filepath.Join(dir, item)); err != nil {
			log.Warn("could not copy shared item into new account", err, logsvc.Ctx{"item": item, "configDir": dir})
		}
	}
	extras := r.Extras()
	if name = strings.TrimSpace(name); name == "" {
		name = fmt.Sprintf("Cuenta %d", len(extras)+2)
	}
	a := Account{ID: id, Name: truncate(name, 40), ConfigDir: &dir}
	r.save(append(extras, a), nil)
	return &a, nil
}

// Rename renames an added account (the main one keeps its name).
func (r *Registry) Rename(id, name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == DefaultID || strings.TrimSpace(name) == "" {
		return false
	}
	list := r.Extras()
	for i := range list {
		if list[i].ID == id {
			list[i].Name = truncate(strings.TrimSpace(name), 40)
		}
	}
	r.save(list, nil)
	return true
}

// Remove forgets an account and deletes its folder (only folders yanote created).
func (r *Registry) Remove(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	var gone *Account
	rest := []Account{}
	for _, a := range r.Extras() {
		if a.ID == id {
			a := a
			gone = &a
		} else {
			rest = append(rest, a)
		}
	}
	if gone == nil {
		return false
	}
	var extra map[string]any
	if active, _ := r.GetConfig()[r.ActiveKey].(string); active == id {
		extra = map[string]any{r.ActiveKey: DefaultID}
	}
	r.save(rest, extra)
	root, _ := filepath.Abs(r.Root)
	dir, _ := filepath.Abs(*gone.ConfigDir)
	if strings.HasPrefix(strings.ToLower(dir), strings.ToLower(root)+string(filepath.Separator)) {
		if err := os.RemoveAll(dir); err != nil {
			log.Warn("could not delete removed account folder", err, logsvc.Ctx{"configDir": dir})
		}
	}
	return true
}

// SetActive selects the account new chats use.
func (r *Registry) SetActive(id string) bool {
	if r.Find(id) == nil {
		return false
	}
	r.SaveConfig(map[string]any{r.ActiveKey: id})
	return true
}

// SimpleResult is { success, error, copied }.
type SimpleResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Copied  *bool  `json:"copied,omitempty"`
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

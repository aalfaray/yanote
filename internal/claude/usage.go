package claude

import (
	"errors"
	"os"
	"sync"
	"time"

	"yanote/internal/logsvc"
)

var usageLog = logsvc.Get("claudeAccountUsageService")

// AccountUsage reads each account's plan usage through a quota-only Claude Code connection:
// no tools, no settings, no prompt and no saved session.
type AccountUsage struct {
	Accounts *Accounts
	Timeout  time.Duration

	mu          sync.Mutex
	cache       map[string]cached
	inflight    map[string]*call
	generations map[string]int
	active      map[*Conn]bool
}

type cached struct {
	value Usage
	at    time.Time
}

type call struct {
	done  chan struct{}
	value Usage
}

// NewAccountUsage creates the service.
func NewAccountUsage(a *Accounts) *AccountUsage {
	return &AccountUsage{Accounts: a, Timeout: 20 * time.Second, cache: map[string]cached{}, inflight: map[string]*call{}, generations: map[string]int{}, active: map[*Conn]bool{}}
}

func (u *AccountUsage) read(id string) (usage Usage) {
	defer func() {
		if r := recover(); r != nil {
			usageLog.Panic("usage read", r, logsvc.Ctx{"accountId": id})
			usage = Usage{Error: "Error interno al consultar el uso"}
		}
	}()
	exe := u.Accounts.GetExe()
	if exe == "" {
		return Usage{Error: "No encontré Claude Code"}
	}
	env := ChildEnv(u.Accounts.Env(), u.Accounts.ConfigDirFor(id))
	home, _ := os.UserHomeDir()
	args := append(BaseArgs(),
		"--permission-prompt-tool", "stdio",
		"--setting-sources", "",
		"--tools", "",
		"--strict-mcp-config",
		"--permission-mode", "default",
		"--no-session-persistence")
	var conn *Conn
	conn, err := Dial(ConnOptions{
		Exe: exe, Args: args, Env: env, Cwd: home,
		OnPermission: func(cliID string, req map[string]any) {
			// A quota connection never runs tools
			if conn != nil {
				conn.RespondPermission(cliID, map[string]any{"behavior": "deny", "message": "Consulta de uso", "toolUseID": req["tool_use_id"]})
			}
		},
	})
	if err != nil {
		return Usage{Error: err.Error()}
	}
	u.mu.Lock()
	u.active[conn] = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		delete(u.active, conn)
		u.mu.Unlock()
		conn.Close()
	}()
	type answer struct {
		res map[string]any
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				usageLog.Panic("get_usage", r, nil)
				ch <- answer{err: errors.New("Error interno")}
			}
		}()
		if _, err := conn.Initialization(); err != nil {
			ch <- answer{err: err}
			return
		}
		res, err := conn.Request(map[string]any{"subtype": "get_usage", "skip_behaviors": true}, u.Timeout)
		ch <- answer{res, err}
	}()
	select {
	case a := <-ch:
		if a.err != nil {
			return Usage{Error: a.err.Error()}
		}
		return SummarizeUsage(a.res)
	case <-time.After(u.Timeout):
		return Usage{Error: "La consulta de uso tardó demasiado"}
	}
}

// Usage returns the account's usage (cached 30 s unless force).
func (u *AccountUsage) Usage(id string, force bool) Usage {
	found := false
	for _, a := range u.Accounts.List().Accounts {
		if a.ID == id {
			found = true
		}
	}
	if !found {
		return Usage{Error: "Cuenta no encontrada"}
	}
	u.mu.Lock()
	if c, ok := u.inflight[id]; ok {
		u.mu.Unlock()
		<-c.done
		return c.value
	}
	if c, ok := u.cache[id]; ok && !force && time.Since(c.at) < 30*time.Second {
		u.mu.Unlock()
		return c.value
	}
	c := &call{done: make(chan struct{})}
	u.inflight[id] = c
	gen := u.generations[id]
	u.mu.Unlock()

	c.value = u.read(id)
	u.mu.Lock()
	if c.value.Success && gen == u.generations[id] {
		u.cache[id] = cached{value: c.value, at: time.Now()}
	}
	if u.inflight[id] == c {
		delete(u.inflight, id)
	}
	u.mu.Unlock()
	close(c.done)
	return c.value
}

// Invalidate forgets the cached usage (after sign-in/out or removal).
func (u *AccountUsage) Invalidate(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.cache, id)
	delete(u.inflight, id)
	u.generations[id]++
}

// StopAll closes every quota connection.
func (u *AccountUsage) StopAll() {
	u.mu.Lock()
	conns := make([]*Conn, 0, len(u.active))
	for c := range u.active {
		conns = append(conns, c)
	}
	u.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

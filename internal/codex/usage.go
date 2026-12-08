package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var usageLog = logsvc.Get("codexAccountUsageService")

// UsageWindow is one plan window: percent used (0-100) and when it resets (ISO).
type UsageWindow struct {
	Percent  float64 `json:"percent"`
	ResetsAt *string `json:"resetsAt"`
}

// Usage has the same shape as Claude's, so the account menu shows both alike.
type Usage struct {
	Success   bool         `json:"success"`
	Error     string       `json:"error,omitempty"`
	Available bool         `json:"available"`
	Plan      *string      `json:"plan"`
	FiveHour  *UsageWindow `json:"fiveHour"`
	Weekly    *UsageWindow `json:"weekly"`
}

// AccountUsage reads each Codex account's plan limits from `codex app-server`
// (account/rateLimits/read): no chat, no tools, nothing saved.
type AccountUsage struct {
	Accounts *Accounts
	Timeout  time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	cache       map[string]cachedUsage
	inflight    map[string]*usageCall
	generations map[string]int
}

type cachedUsage struct {
	value Usage
	at    time.Time
}

type usageCall struct {
	done  chan struct{}
	value Usage
}

// NewAccountUsage creates the service.
func NewAccountUsage(a *Accounts) *AccountUsage {
	ctx, cancel := context.WithCancel(context.Background())
	return &AccountUsage{Accounts: a, Timeout: 20 * time.Second, ctx: ctx, cancel: cancel,
		cache: map[string]cachedUsage{}, inflight: map[string]*usageCall{}, generations: map[string]int{}}
}

type rpcLine struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// waitFor reads app-server lines until the answer with that id (notifications are skipped).
func waitFor(sc *bufio.Scanner, id int) (json.RawMessage, error) {
	for sc.Scan() {
		var line rpcLine
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.ID == nil || *line.ID != id {
			continue
		}
		if line.Error != nil {
			return nil, errors.New(line.Error.Message)
		}
		return line.Result, nil
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}

func (u *AccountUsage) read(id string) (usage Usage) {
	defer func() {
		if r := recover(); r != nil {
			usageLog.Panic("codex usage read", r, logsvc.Ctx{"accountId": id})
			usage = Usage{Error: "Error interno al consultar el uso"}
		}
	}()
	env := u.Accounts.EnvFor(id, envpath.WithFreshPath(u.Accounts.Env()))
	exe := FindExecutable(env)
	if exe == "" {
		return Usage{Error: errNoCodex.Error()}
	}
	ctx, cancel := context.WithTimeout(u.ctx, u.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "app-server")
	cmd.Env = env.List()
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	envpath.HideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Usage{Error: err.Error()}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Usage{Error: err.Error()}
	}
	if err := cmd.Start(); err != nil {
		usageLog.Error("codex app-server did not start", err, logsvc.Ctx{"accountId": id})
		return Usage{Error: err.Error()}
	}
	defer func() {
		stdin.Close()
		cancel()
		_ = cmd.Wait()
	}()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	send := func(msg string) error {
		_, err := io.WriteString(stdin, msg+"\n")
		return err
	}
	result := make(chan Usage, 1)
	go func() {
		if err := send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"yanote","version":"1"}}}`); err != nil {
			result <- Usage{Error: err.Error()}
			return
		}
		if _, err := waitFor(sc, 1); err != nil {
			result <- Usage{Error: err.Error()}
			return
		}
		if err := send(`{"jsonrpc":"2.0","method":"initialized"}`); err != nil {
			result <- Usage{Error: err.Error()}
			return
		}
		if err := send(`{"jsonrpc":"2.0","id":2,"method":"account/rateLimits/read"}`); err != nil {
			result <- Usage{Error: err.Error()}
			return
		}
		res, err := waitFor(sc, 2)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "authentication required") {
				result <- Usage{Error: "Inicia sesión en Codex para ver el uso"}
				return
			}
			result <- Usage{Error: err.Error()}
			return
		}
		result <- SummarizeRateLimits(res)
	}()
	select {
	case r := <-result:
		if !r.Success {
			usageLog.Warn("codex usage unavailable", errors.New(r.Error), logsvc.Ctx{"accountId": id})
		}
		return r
	case <-ctx.Done():
		return Usage{Error: "La consulta de uso tardó demasiado"}
	}
}

type rateWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins *int     `json:"windowDurationMins"`
	ResetsAt           *int64   `json:"resetsAt"`
}

// SummarizeRateLimits turns account/rateLimits/read's answer into the 5-hour and weekly windows.
func SummarizeRateLimits(raw json.RawMessage) Usage {
	var res struct {
		RateLimits *struct {
			Primary   *rateWindow `json:"primary"`
			Secondary *rateWindow `json:"secondary"`
			PlanType  *string     `json:"planType"`
		} `json:"rateLimits"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return Usage{Error: "Respuesta inesperada de Codex"}
	}
	out := Usage{Success: true}
	if res.RateLimits == nil {
		return out
	}
	if p := res.RateLimits.PlanType; p != nil && *p != "" {
		out.Plan = p
	}
	for i, w := range []*rateWindow{res.RateLimits.Primary, res.RateLimits.Secondary} {
		win := toWindow(w)
		if win == nil {
			continue
		}
		// The window length says which is which; otherwise primary is the short one
		weekly := i == 1
		if w.WindowDurationMins != nil {
			weekly = *w.WindowDurationMins >= 24*60
		}
		if weekly && out.Weekly == nil {
			out.Weekly = win
		} else if !weekly && out.FiveHour == nil {
			out.FiveHour = win
		}
	}
	out.Available = out.FiveHour != nil || out.Weekly != nil
	return out
}

func toWindow(w *rateWindow) *UsageWindow {
	if w == nil || w.UsedPercent == nil {
		return nil
	}
	pct := *w.UsedPercent
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	out := &UsageWindow{Percent: pct}
	if w.ResetsAt != nil && *w.ResetsAt > 0 {
		s := time.Unix(*w.ResetsAt, 0).UTC().Format(time.RFC3339)
		out.ResetsAt = &s
	}
	return out
}

// Usage returns the account's limits (cached 30 s unless force).
func (u *AccountUsage) Usage(id string, force bool) Usage {
	if u.Accounts.Find(id) == nil {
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
	c := &usageCall{done: make(chan struct{})}
	u.inflight[id] = c
	gen := u.generations[id]
	u.mu.Unlock()

	c.value = u.read(id)
	u.mu.Lock()
	if c.value.Success && gen == u.generations[id] {
		u.cache[id] = cachedUsage{value: c.value, at: time.Now()}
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

// StopAll ends every running usage query.
func (u *AccountUsage) StopAll() { u.cancel() }

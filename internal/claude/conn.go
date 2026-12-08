// Package claude drives Claude Code directly over its stream-json protocol (what the official
// Agent SDK does underneath): user turns and control requests go in on stdin, typed messages
// and control requests (tool permissions) come out on stdout.
package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
	"yanote/internal/proc"
)

var connLog = logsvc.Get("claudeChatService")

// ConnOptions describe one Claude Code process.
type ConnOptions struct {
	Exe  string
	Args []string
	Env  envpath.Env
	Cwd  string
	// OnMessage receives every SDK message (assistant, user, stream_event, result, system…).
	OnMessage func(raw json.RawMessage, typ string)
	// OnPermission receives can_use_tool requests; answer with Conn.RespondPermission.
	OnPermission func(requestID string, req map[string]any)
	// OnPermissionCancelled: Claude Code withdrew a pending permission request.
	OnPermissionCancelled func(requestID string)
	OnStderr              func(line string)
	OnExit                func(code int, err error, stderr string)
}

type controlResult struct {
	response map[string]any
	err      error
}

// Conn is one running Claude Code process.
type Conn struct {
	p        *proc.Process
	mu       sync.Mutex
	pending  map[string]chan controlResult
	closed   bool
	stderr   []string
	initDone chan struct{}
	init     map[string]any
	initErr  error
}

// BaseArgs are the arguments every structured session needs.
func BaseArgs() []string {
	return []string{"--output-format", "stream-json", "--verbose", "--input-format", "stream-json"}
}

// ChildEnv is the environment Claude Code runs with from yanote.
func ChildEnv(base envpath.Env, configDir string) envpath.Env {
	env := envpath.WithFreshPath(base)
	// The page is the UI, not a terminal: keep the CLI from thinking it runs nested in Claude Code
	env.Delete("CLAUDECODE")
	env.Delete("NODE_OPTIONS")
	env.Delete("DEBUG")
	if env.Get("CLAUDE_CODE_ENTRYPOINT") == "" {
		env.Set("CLAUDE_CODE_ENTRYPOINT", "sdk-ts")
	}
	if configDir != "" {
		env.Set("CLAUDE_CONFIG_DIR", configDir)
	}
	return env
}

func newRequestID() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36) + strconv.FormatInt(rand.Int63n(1<<40), 36)
}

// Dial starts Claude Code and sends the initialize request.
func Dial(o ConnOptions) (*Conn, error) {
	c := &Conn{pending: map[string]chan controlResult{}, initDone: make(chan struct{})}
	p, err := proc.Start(proc.Options{
		Exe:  o.Exe,
		Args: o.Args,
		Env:  o.Env,
		Cwd:  o.Cwd,
		OnLine: func(line []byte) {
			c.handleLine(line, o)
		},
		OnStderr: func(line string) {
			c.mu.Lock()
			c.stderr = append(c.stderr, line)
			if len(c.stderr) > 40 {
				c.stderr = c.stderr[len(c.stderr)-40:]
			}
			c.mu.Unlock()
			if o.OnStderr != nil {
				o.OnStderr(line)
			}
		},
		OnExit: func(code int, err error) {
			c.mu.Lock()
			c.closed = true
			pending := c.pending
			c.pending = map[string]chan controlResult{}
			tail := strings.Join(c.stderr, "\n")
			c.mu.Unlock()
			for _, ch := range pending {
				ch <- controlResult{err: errors.New("Claude Code se cerró")}
			}
			if o.OnExit != nil {
				o.OnExit(code, err, tail)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	c.p = p
	go func() {
		defer func() {
			if r := recover(); r != nil {
				connLog.Panic("initialize", r, nil)
			}
			close(c.initDone)
		}()
		res, err := c.Request(map[string]any{"subtype": "initialize", "hooks": nil}, 60*time.Second)
		c.mu.Lock()
		c.init, c.initErr = res, err
		c.mu.Unlock()
		if err != nil {
			connLog.Warn("initialize failed", err, nil)
		}
	}()
	return c, nil
}

func (c *Conn) handleLine(line []byte, o ConnOptions) {
	defer func() {
		if r := recover(); r != nil {
			connLog.Panic("handling Claude Code output", r, logsvc.Ctx{"chars": len(line)})
		}
	}()
	var head struct {
		Type      string          `json:"type"`
		RequestID string          `json:"request_id"`
		Request   map[string]any  `json:"request"`
		Response  json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		// stray non-JSON output
		if o.OnStderr != nil {
			o.OnStderr(string(line))
		}
		return
	}
	switch head.Type {
	case "control_response":
		var r struct {
			Subtype   string         `json:"subtype"`
			RequestID string         `json:"request_id"`
			Response  map[string]any `json:"response"`
			Error     string         `json:"error"`
		}
		if err := json.Unmarshal(head.Response, &r); err != nil {
			connLog.Warn("unreadable control_response", err, nil)
			return
		}
		c.mu.Lock()
		ch := c.pending[r.RequestID]
		delete(c.pending, r.RequestID)
		c.mu.Unlock()
		if ch == nil {
			return
		}
		if r.Subtype == "error" {
			msg := r.Error
			if msg == "" {
				msg = "Claude Code rechazó la solicitud"
			}
			ch <- controlResult{err: errors.New(msg)}
		} else {
			ch <- controlResult{response: r.Response}
		}
	case "control_request":
		subtype, _ := head.Request["subtype"].(string)
		if subtype == "can_use_tool" && o.OnPermission != nil {
			o.OnPermission(head.RequestID, head.Request)
			return
		}
		c.writeJSON(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": head.RequestID, "error": fmt.Sprintf("yanote no atiende %q", subtype),
		}})
	case "control_cancel_request":
		if o.OnPermissionCancelled != nil {
			o.OnPermissionCancelled(head.RequestID)
		}
	case "keep_alive", "transcript_mirror":
		// protocol noise
	default:
		if o.OnMessage != nil {
			raw := make([]byte, len(line))
			copy(raw, line)
			o.OnMessage(raw, head.Type)
		}
	}
}

func (c *Conn) writeJSON(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		connLog.Error("could not encode message for Claude Code", err, nil)
		return false
	}
	return c.p.WriteLine(b)
}

// Request sends a control request and waits for its response.
func (c *Conn) Request(req map[string]any, timeout time.Duration) (map[string]any, error) {
	id := newRequestID()
	ch := make(chan controlResult, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("La sesión de Claude no está activa")
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if !c.writeJSON(map[string]any{"request_id": id, "type": "control_request", "request": req}) {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, errors.New("Claude Code no está en ejecución")
	}
	select {
	case r := <-ch:
		return r.response, r.err
	case <-time.After(timeout):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, errors.New("Claude Code no respondió a tiempo")
	}
}

// Initialization waits for the initialize response (commands, models…).
func (c *Conn) Initialization() (map[string]any, error) {
	<-c.initDone
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.init, c.initErr
}

// SendUser queues one user turn.
func (c *Conn) SendUser(content any) bool {
	return c.writeJSON(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": content},
		"parent_tool_use_id": nil,
		"session_id":         "",
	})
}

// RespondPermission answers a can_use_tool request.
func (c *Conn) RespondPermission(requestID string, result map[string]any) bool {
	return c.writeJSON(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": requestID, "response": result,
	}})
}

// Close ends the session (stdin closed, then the process tree killed after a grace period).
func (c *Conn) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	go c.p.Stop(2 * time.Second)
}

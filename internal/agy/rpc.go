// Package agy runs chats with Google Antigravity CLI (`agy acp`, Agent Client Protocol over
// stdio). ACP updates are translated into the Claude-SDK-shaped messages the chat draws.
package agy

import (
	"encoding/json"
	"errors"

	"path/filepath"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
	"yanote/internal/proc"
)

var log = logsvc.Get("antigravityChatService")

// FindExecutable finds `agy` on PATH, else in its default install folder.
func FindExecutable(env envpath.Env) string {
	extra := []string{}
	if la := env.Get("LOCALAPPDATA"); la != "" {
		extra = append(extra, filepath.Join(la, "agy", "bin"))
	}
	return envpath.FindOnPath(env, "agy.exe", extra...)
}

// RPCError is a JSON-RPC error answer.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e.Message == "" {
		return "Error de Antigravity"
	}
	return e.Message
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

// RPC is a minimal JSON-RPC 2.0 peer over newline-delimited JSON.
type RPC struct {
	p       *proc.Process
	mu      sync.Mutex
	next    int
	pending map[int]chan rpcResult
	closed  bool
}

// RPCHandlers receive what the agent sends.
type RPCHandlers struct {
	OnNotification func(method string, params json.RawMessage)
	OnRequest      func(method string, params json.RawMessage) (any, error)
	OnStderr       func(line string)
	OnClose        func(code int, err error)
}

// StartRPC launches the agent process.
func StartRPC(exe string, args []string, env envpath.Env, cwd string, h RPCHandlers) (*RPC, error) {
	r := &RPC{next: 1, pending: map[int]chan rpcResult{}}
	p, err := proc.Start(proc.Options{
		Exe: exe, Args: args, Env: env, Cwd: cwd,
		OnLine:   func(line []byte) { r.handle(line, h) },
		OnStderr: h.OnStderr,
		OnExit: func(code int, err error) {
			r.mu.Lock()
			r.closed = true
			pending := r.pending
			r.pending = map[int]chan rpcResult{}
			r.mu.Unlock()
			for _, ch := range pending {
				ch <- rpcResult{err: errors.New("Antigravity se cerró")}
			}
			if h.OnClose != nil {
				h.OnClose(code, nil)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	r.p = p
	return r, nil
}

func (r *RPC) write(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		log.Error("could not encode ACP message", err, nil)
		return false
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return false
	}
	return r.p.WriteLine(b)
}

func (r *RPC) handle(line []byte, h RPCHandlers) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Panic("ACP message", rec, nil)
		}
	}()
	var msg struct {
		ID     *json.RawMessage `json:"id"`
		Method string           `json:"method"`
		Params json.RawMessage  `json:"params"`
		Result json.RawMessage  `json:"result"`
		Error  *RPCError        `json:"error"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return // stray log line
	}
	if len(msg.Params) == 0 {
		msg.Params = json.RawMessage("{}")
	}
	switch {
	case msg.Method != "" && msg.ID != nil:
		id := *msg.ID
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Panic("ACP request handler", rec, logsvc.Ctx{"method": msg.Method})
					r.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "internal error"}})
				}
			}()
			res, err := h.OnRequest(msg.Method, msg.Params)
			if err != nil {
				r.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": err.Error()}})
				return
			}
			r.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
		}()
	case msg.Method != "":
		h.OnNotification(msg.Method, msg.Params)
	case msg.ID != nil:
		var id int
		if json.Unmarshal(*msg.ID, &id) != nil {
			return
		}
		r.mu.Lock()
		ch := r.pending[id]
		delete(r.pending, id)
		r.mu.Unlock()
		if ch == nil {
			return
		}
		if msg.Error != nil {
			ch <- rpcResult{err: msg.Error}
		} else {
			ch <- rpcResult{result: msg.Result}
		}
	}
}

// Call sends a request and waits for the answer (no timeout: prompts last a whole turn).
func (r *RPC) Call(method string, params any) (json.RawMessage, error) {
	return r.CallTimeout(method, params, 0)
}

// CallTimeout is Call with a timeout (0 = none).
func (r *RPC) CallTimeout(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("Antigravity no está en ejecución")
	}
	id := r.next
	r.next++
	ch := make(chan rpcResult, 1)
	r.pending[id] = ch
	r.mu.Unlock()
	if !r.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}) {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, errors.New("Antigravity no está en ejecución")
	}
	if timeout <= 0 {
		res := <-ch
		return res.result, res.err
	}
	select {
	case res := <-ch:
		return res.result, res.err
	case <-time.After(timeout):
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, errors.New("Antigravity no respondió a tiempo")
	}
}

// Notify sends a notification.
func (r *RPC) Notify(method string, params any) {
	r.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Stop ends the process.
func (r *RPC) Stop() {
	go r.p.Stop(time.Second)
}

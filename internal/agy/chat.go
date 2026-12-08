package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

const protocolVersion = 1

// FullAccessMode is yanote's own "Acceso total" for Antigravity: its closest mode (auto) plus every
// remaining permission request approved at once, like `agy acp --dangerously-skip-permissions`
// but switchable during the chat.
const FullAccessMode = "full-access"

// fullAccessBase is the Antigravity mode used underneath full access.
const fullAccessBase = "auto"

var fullAccessOption = ModeOption{ID: FullAccessMode, Name: "Acceso total", Description: "Aprueba todo sin preguntar, también las acciones irreversibles."}

// Event is what agy:event sends.
type Event map[string]any

type permission struct {
	ch      chan any
	options []map[string]any
}

type session struct {
	mu         sync.Mutex
	rpc        *RPC
	sessionID  string
	pending    map[string]*permission
	queue      [][]any
	busy       bool
	closed     bool
	cfg        *Config
	translator *Translator
	send       func(Event)
	// fullAccess: every permission request is approved without asking
	fullAccess bool
	// accountID: the Antigravity account this chat signed in with
	accountID string
}

// Service runs one `agy acp` process per chat tab.
type Service struct {
	mu       sync.Mutex
	sessions map[string]*session
	next     int
	Env      func() envpath.Env
}

// New creates the Antigravity service.
func New() *Service { return &Service{sessions: map[string]*session{}, Env: envpath.Current} }

// StartOptions is agy:start's argument.
type StartOptions struct {
	ID             string `json:"id"`
	Cwd            string `json:"cwd"`
	Resume         string `json:"resume"`
	PermissionMode string `json:"permissionMode"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	AccountID      string `json:"accountId"`
}

// Result is the generic answer.
type Result struct {
	Success    bool   `json:"success"`
	Reused     bool   `json:"reused,omitempty"`
	Error      string `json:"error,omitempty"`
	Executable string `json:"executable,omitempty"`
	Source     string `json:"source,omitempty"`
	// Cwd is the folder the agent works in (the chat shows it and opens it in Explorer)
	Cwd string `json:"cwd,omitempty"`
}

func (s *Service) get(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

var authRe = regexp.MustCompile(`(?i)auth|log ?in|sign ?in|credential`)

func cancelled() any { return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}} }

func (ss *session) cancelPending() {
	ss.mu.Lock()
	pending := ss.pending
	ss.pending = map[string]*permission{}
	ss.mu.Unlock()
	for _, p := range pending {
		select {
		case p.ch <- cancelled():
		default:
		}
	}
}

// Start opens an Antigravity chat.
func (s *Service) Start(o StartOptions, fallbackCwd string, emit func(Event)) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("agy start", r, logsvc.Ctx{"id": o.ID})
			res = Result{Error: "Error interno al abrir el chat"}
		}
	}()
	if o.ID == "" {
		return Result{Error: "Falta el identificador del chat"}
	}
	if s.get(o.ID) != nil {
		return Result{Success: true, Reused: true}
	}
	env := envpath.WithFreshPath(s.Env())
	exe := FindExecutable(env)
	if exe == "" {
		return Result{Error: "No encontré Antigravity CLI (agy). Instálalo desde https://antigravity.google y vuelve a abrir el chat."}
	}
	ss := &session{pending: map[string]*permission{}, accountID: o.AccountID}
	s.mu.Lock()
	s.sessions[o.ID] = ss
	s.mu.Unlock()
	isCurrent := func() bool { return s.get(o.ID) == ss }
	ss.send = func(e Event) {
		if isCurrent() {
			e["id"] = o.ID
			emit(e)
		}
	}
	ss.translator = NewTranslator(
		func(m map[string]any) {
			// In full access the chat shows that mode, whatever Antigravity runs underneath
			if m["type"] == "system" && m["subtype"] == "init" && m["permissionMode"] != nil {
				ss.mu.Lock()
				if ss.fullAccess {
					m["permissionMode"] = FullAccessMode
				}
				ss.mu.Unlock()
			}
			ss.send(Event{"type": "message", "message": m})
		},
		func(e map[string]any) {
			if modes, ok := e["modes"].([]ModeOption); ok && len(modes) > 0 {
				e["modes"] = append([]ModeOption{fullAccessOption}, modes...)
			}
			ss.send(Event(e))
		},
	)
	workDir := envpath.ResolveCwd(o.Cwd, fallbackCwd)
	rpc, err := StartRPC(exe, []string{"acp"}, env, workDir, RPCHandlers{
		OnNotification: func(method string, params json.RawMessage) {
			if method != "session/update" {
				return
			}
			var p struct {
				SessionID string         `json:"sessionId"`
				Update    map[string]any `json:"update"`
			}
			if json.Unmarshal(params, &p) != nil {
				return
			}
			ss.mu.Lock()
			mine := p.SessionID == ss.sessionID
			ss.mu.Unlock()
			if !mine {
				return
			}
			if p.Update["sessionUpdate"] == "config_option_update" {
				cfg := ReadConfig(map[string]any{"configOptions": p.Update["configOptions"]})
				ss.mu.Lock()
				ss.cfg = &cfg
				ss.mu.Unlock()
			}
			ss.translator.Update(p.Update)
		},
		OnRequest: func(method string, params json.RawMessage) (any, error) {
			if method == "session/request_permission" {
				return s.askPermission(ss, params), nil
			}
			return nil, fmt.Errorf("Método no soportado: %s", method)
		},
		OnStderr: func(line string) { ss.send(Event{"type": "stderr", "data": line + "\n"}) },
		OnClose: func(code int, err error) {
			ss.mu.Lock()
			ss.closed = true
			ss.mu.Unlock()
			ss.cancelPending()
			if !isCurrent() {
				return
			}
			if err != nil {
				ss.send(Event{"type": "error", "error": err.Error()})
			} else {
				ss.send(Event{"type": "exit", "code": code})
			}
			s.mu.Lock()
			if s.sessions[o.ID] == ss {
				delete(s.sessions, o.ID)
			}
			s.mu.Unlock()
		},
	})
	if err != nil {
		s.mu.Lock()
		delete(s.sessions, o.ID)
		s.mu.Unlock()
		log.Error("agy could not start", err, logsvc.Ctx{"exe": exe})
		return Result{Error: err.Error()}
	}
	ss.rpc = rpc

	fail := func(err error) Result {
		if isCurrent() {
			s.Stop(o.ID)
		}
		msg := err.Error()
		if authRe.MatchString(msg) {
			msg += `. Inicia sesión ejecutando "agy" en una terminal.`
		}
		return Result{Error: msg}
	}
	initRaw, err := rpc.CallTimeout("initialize", map[string]any{
		"protocolVersion":    protocolVersion,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]any{"name": "yanote", "version": "1"},
	}, 60*time.Second)
	if err != nil {
		return fail(err)
	}
	if !isCurrent() {
		return fail(errors.New("Inicio del chat cancelado"))
	}
	var init struct {
		AgentCapabilities struct {
			LoadSession bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(initRaw, &init)

	var result map[string]any
	if o.Resume != "" && init.AgentCapabilities.LoadSession {
		// Loading replays the conversation as session/update notifications (the transcript)
		ss.mu.Lock()
		ss.sessionID = o.Resume
		ss.mu.Unlock()
		ss.translator.SetReplaying(true)
		raw, err := rpc.Call("session/load", map[string]any{"sessionId": o.Resume, "cwd": workDir, "mcpServers": []any{}})
		if err != nil {
			ss.mu.Lock()
			ss.sessionID = ""
			ss.mu.Unlock()
			ss.send(Event{"type": "message", "message": map[string]any{"type": "system", "subtype": "informational", "content": fmt.Sprintf("No se pudo retomar la conversación anterior (%s); empiezo una nueva.", err.Error())}})
		} else {
			_ = json.Unmarshal(raw, &result)
		}
		ss.translator.EndTurn()
		ss.translator.SetReplaying(false)
	}
	ss.mu.Lock()
	hasSession := ss.sessionID != ""
	ss.mu.Unlock()
	if !hasSession {
		if !isCurrent() {
			return fail(errors.New("Inicio del chat cancelado"))
		}
		raw, err := rpc.Call("session/new", map[string]any{"cwd": workDir, "mcpServers": []any{}})
		if err != nil {
			return fail(err)
		}
		result = map[string]any{}
		_ = json.Unmarshal(raw, &result)
		sid, _ := result["sessionId"].(string)
		ss.mu.Lock()
		ss.sessionID = sid
		ss.mu.Unlock()
	}
	if !isCurrent() {
		return fail(errors.New("Inicio del chat cancelado"))
	}
	ss.mu.Lock()
	sid := ss.sessionID
	ss.mu.Unlock()
	if sid == "" {
		return fail(errors.New("Antigravity no devolvió una sesión"))
	}
	if result == nil {
		result = map[string]any{}
	}
	cfg := ss.translator.Config(result, map[string]any{"session_id": sid, "cwd": workDir})
	ss.mu.Lock()
	ss.cfg = &cfg
	ss.mu.Unlock()
	// Apply what the chat asked for (remembered model / effort / mode)
	if o.Model != "" && o.Model != cfg.Model {
		_ = s.setConfig(ss, "model", o.Model)
	}
	if o.Effort != "" && o.Effort != cfg.Effort {
		_ = s.setConfig(ss, "thought_level", o.Effort)
	}
	if o.PermissionMode == FullAccessMode {
		ss.mu.Lock()
		ss.fullAccess = true
		ss.mu.Unlock()
		if cfg.Mode != fullAccessBase {
			_ = s.setConfig(ss, "mode", fullAccessBase)
		}
		// show the chosen mode in the picker
		ss.translator.EmitMessage(map[string]any{"type": "system", "subtype": "init", "permissionMode": FullAccessMode})
	} else if o.PermissionMode != "" && o.PermissionMode != cfg.Mode {
		for _, m := range cfg.Modes {
			if m.ID == o.PermissionMode {
				_ = s.setConfig(ss, "mode", o.PermissionMode)
				break
			}
		}
	}
	if !isCurrent() {
		return fail(errors.New("Inicio del chat cancelado"))
	}
	return Result{Success: true, Executable: exe, Source: "user", Cwd: workDir}
}

func (s *Service) askPermission(ss *session, params json.RawMessage) any {
	var p struct {
		ToolCall map[string]any   `json:"toolCall"`
		Options  []map[string]any `json:"options"`
	}
	_ = json.Unmarshal(params, &p)
	if p.ToolCall == nil {
		p.ToolCall = map[string]any{}
	}
	ss.mu.Lock()
	full := ss.fullAccess
	ss.mu.Unlock()
	if full {
		if answer := pickOption(p.Options, "allow_always", "allow_once"); answer != nil {
			return answer
		}
	}
	s.mu.Lock()
	s.next++
	requestID := fmt.Sprintf("agy-perm-%d", s.next)
	s.mu.Unlock()
	perm := &permission{ch: make(chan any, 1), options: p.Options}
	ss.mu.Lock()
	ss.pending[requestID] = perm
	ss.mu.Unlock()
	name, input := NormalizeTool(p.ToolCall)
	canAlways := false
	for _, o := range p.Options {
		if o["kind"] == "allow_always" {
			canAlways = true
		}
	}
	ev := Event{"type": "permission", "requestId": requestID, "toolName": name, "input": input, "toolUseId": p.ToolCall["toolCallId"], "canAlwaysAllow": canAlways}
	if t, ok := p.ToolCall["title"].(string); ok && t != "" {
		ev["title"] = t
	}
	ss.send(ev)
	return <-perm.ch
}

// Decision is the renderer's answer.
type Decision struct {
	Behavior string `json:"behavior"`
	Always   bool   `json:"always"`
}

// RespondPermission answers a pending permission request.
func (s *Service) RespondPermission(id, requestID string, d Decision) bool {
	ss := s.get(id)
	if ss == nil {
		return false
	}
	ss.mu.Lock()
	p := ss.pending[requestID]
	delete(ss.pending, requestID)
	ss.mu.Unlock()
	if p == nil {
		return false
	}
	pick := func(kinds ...string) map[string]any {
		for _, k := range kinds {
			for _, o := range p.options {
				if o["kind"] == k {
					return o
				}
			}
		}
		return nil
	}
	var option map[string]any
	if d.Behavior == "allow" {
		if d.Always {
			option = pick("allow_always", "allow_once")
		} else {
			option = pick("allow_once", "allow_always")
		}
	} else {
		option = pick("reject_once", "reject_always")
	}
	if option != nil {
		p.ch <- map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": option["optionId"]}}
	} else {
		p.ch <- cancelled()
	}
	return true
}

func (s *Service) drain(ss *session) {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("agy drain", r, nil)
		}
	}()
	ss.mu.Lock()
	if ss.busy {
		ss.mu.Unlock()
		return
	}
	ss.busy = true
	ss.mu.Unlock()
	defer func() {
		ss.mu.Lock()
		ss.busy = false
		ss.mu.Unlock()
	}()
	for {
		ss.mu.Lock()
		if len(ss.queue) == 0 || ss.closed {
			ss.mu.Unlock()
			return
		}
		prompt := ss.queue[0]
		ss.queue = ss.queue[1:]
		sid := ss.sessionID
		ss.mu.Unlock()
		started := time.Now()
		raw, err := ss.rpc.Call("session/prompt", map[string]any{"sessionId": sid, "prompt": prompt})
		ss.translator.EndTurn()
		result := map[string]any{"type": "result", "duration_ms": time.Since(started).Milliseconds(), "num_turns": 1, "session_id": sid}
		if err != nil {
			result["subtype"], result["is_error"], result["errors"] = "error_during_execution", true, []any{err.Error()}
		} else {
			var res struct {
				StopReason string `json:"stopReason"`
			}
			_ = json.Unmarshal(raw, &res)
			if res.StopReason == "refusal" {
				result["subtype"], result["is_error"], result["errors"] = "error_during_execution", true, []any{"El modelo se negó a responder"}
			} else {
				result["subtype"], result["is_error"], result["errors"] = "success", false, []any{}
			}
		}
		ss.send(Event{"type": "message", "message": result})
	}
}

// Image is a pasted image.
type Image struct {
	Data      string `json:"data"`
	MediaType string `json:"mediaType"`
}

// Payload is agy:send's argument.
type Payload struct {
	Text   string  `json:"text"`
	Images []Image `json:"images"`
}

// SendMessage queues a prompt (prompts run one at a time).
func (s *Service) SendMessage(id string, p Payload) Result {
	ss := s.get(id)
	if ss == nil {
		return Result{Error: "La sesión de Antigravity no está activa"}
	}
	ss.mu.Lock()
	hasSession := ss.sessionID != ""
	ss.mu.Unlock()
	if !hasSession {
		return Result{Error: "La sesión de Antigravity no está activa"}
	}
	prompt := []any{}
	for _, img := range p.Images {
		if img.Data != "" && img.MediaType != "" {
			prompt = append(prompt, map[string]any{"type": "image", "mimeType": img.MediaType, "data": img.Data})
		}
	}
	if p.Text != "" {
		prompt = append(prompt, map[string]any{"type": "text", "text": p.Text})
	}
	if len(prompt) == 0 {
		return Result{Error: "Mensaje vacío"}
	}
	ss.mu.Lock()
	ss.queue = append(ss.queue, prompt)
	ss.mu.Unlock()
	go s.drain(ss)
	return Result{Success: true}
}

func (s *Service) setConfig(ss *session, configID, value string) error {
	ss.mu.Lock()
	hasOptions := ss.cfg != nil && ss.cfg.HasConfigOptions
	sid := ss.sessionID
	ss.mu.Unlock()
	var raw json.RawMessage
	var err error
	switch {
	case hasOptions:
		raw, err = ss.rpc.CallTimeout("session/set_config_option", map[string]any{"sessionId": sid, "configId": configID, "value": value}, 30*time.Second)
	case configID == "model":
		raw, err = ss.rpc.CallTimeout("session/set_model", map[string]any{"sessionId": sid, "modelId": value}, 30*time.Second)
	case configID == "mode":
		raw, err = ss.rpc.CallTimeout("session/set_mode", map[string]any{"sessionId": sid, "modeId": value}, 30*time.Second)
	default:
		return errors.New("Esta versión de Antigravity no permite cambiarlo")
	}
	if err != nil {
		return err
	}
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	if _, ok := result["configOptions"].([]any); ok {
		cfg := ss.translator.Config(result, nil)
		ss.mu.Lock()
		ss.cfg = &cfg
		ss.mu.Unlock()
	} else {
		ss.mu.Lock()
		if ss.cfg != nil {
			switch configID {
			case "thought_level":
				ss.cfg.Effort = value
			case "model":
				ss.cfg.Model = value
			case "mode":
				ss.cfg.Mode = value
			}
		}
		ss.mu.Unlock()
	}
	return nil
}

func (s *Service) control(id string, fn func(*session) error) Result {
	ss := s.get(id)
	if ss == nil {
		return Result{Error: "La sesión de Antigravity no está activa"}
	}
	ss.mu.Lock()
	ok := ss.sessionID != ""
	ss.mu.Unlock()
	if !ok {
		return Result{Error: "La sesión de Antigravity no está activa"}
	}
	if err := fn(ss); err != nil {
		return Result{Error: err.Error()}
	}
	return Result{Success: true}
}

// Interrupt drops queued prompts and cancels the running one.
func (s *Service) Interrupt(id string) Result {
	return s.control(id, func(ss *session) error {
		ss.mu.Lock()
		ss.queue = nil
		sid := ss.sessionID
		ss.mu.Unlock()
		ss.cancelPending()
		ss.rpc.Notify("session/cancel", map[string]any{"sessionId": sid})
		return nil
	})
}

// SetPermissionMode changes the mode.
func (s *Service) SetPermissionMode(id, mode string) Result {
	return s.control(id, func(ss *session) error {
		full := mode == FullAccessMode
		target := mode
		if full {
			target = fullAccessBase
		}
		ss.mu.Lock()
		ss.fullAccess = full
		ss.mu.Unlock()
		if err := s.setConfig(ss, "mode", target); err != nil {
			return err
		}
		if full {
			// requests already waiting are approved too
			ss.approvePending()
			ss.translator.EmitMessage(map[string]any{"type": "system", "subtype": "init", "permissionMode": FullAccessMode})
		}
		return nil
	})
}

// pickOption answers a permission request with the first option of those kinds (nil if none).
func pickOption(options []map[string]any, kinds ...string) any {
	for _, k := range kinds {
		for _, o := range options {
			if o["kind"] == k {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o["optionId"]}}
			}
		}
	}
	return nil
}

// approvePending approves every request waiting for an answer.
func (ss *session) approvePending() {
	ss.mu.Lock()
	pending := ss.pending
	ss.pending = map[string]*permission{}
	ss.mu.Unlock()
	for id, p := range pending {
		answer := pickOption(p.options, "allow_always", "allow_once")
		if answer == nil {
			answer = cancelled()
		}
		select {
		case p.ch <- answer:
		default:
		}
		ss.send(Event{"type": "permission_cancelled", "requestId": id})
	}
}

// SetModel changes the model ("" keeps it).
func (s *Service) SetModel(id, model string) Result {
	if model == "" {
		return Result{Success: true}
	}
	return s.control(id, func(ss *session) error { return s.setConfig(ss, "model", model) })
}

// SetEffort changes the thinking level (nil returns to Antigravity's default, high).
func (s *Service) SetEffort(id string, level *string) Result {
	return s.control(id, func(ss *session) error {
		ss.mu.Lock()
		has := ss.cfg != nil && ss.cfg.HasThoughtLevel
		ss.mu.Unlock()
		if !has {
			if level == nil || *level == "" {
				return nil
			}
			return errors.New("Este modelo no tiene nivel de razonamiento")
		}
		v := "high"
		if level != nil && *level != "" {
			v = *level
		}
		return s.setConfig(ss, "thought_level", v)
	})
}

// Stop closes a chat.
func (s *Service) Stop(id string) bool {
	s.mu.Lock()
	ss := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if ss == nil {
		return false
	}
	ss.mu.Lock()
	ss.closed = true
	ss.mu.Unlock()
	ss.cancelPending()
	if ss.rpc != nil {
		ss.rpc.Stop()
	}
	return true
}

// StopAll closes every chat.
func (s *Service) StopAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Stop(id)
	}
}

// RunningAccounts are the accounts of the live chats other than exceptID.
func (s *Service) RunningAccounts(exceptID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for id, ss := range s.sessions {
		if id != exceptID {
			out = append(out, ss.accountID)
		}
	}
	return out
}

// ModelOf is the model a chat uses ("" when unknown).
func (s *Service) ModelOf(id string) string {
	ss := s.get(id)
	if ss == nil {
		return ""
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.cfg == nil {
		return ""
	}
	return ss.cfg.Model
}

// ---- usage -------------------------------------------------------------------------------

var groupGemini = regexp.MustCompile(`(?i)gemini`)
var groupOther = regexp.MustCompile(`(?i)claude|gpt`)
var isGemini = regexp.MustCompile(`(?i)^gemini`)
var isOther = regexp.MustCompile(`(?i)^(claude|gpt)`)

// UsageWindow is one quota window (percent used).
type UsageWindow struct {
	Percent  float64 `json:"percent"`
	ResetsAt *string `json:"resetsAt"`
}

// Usage is agy:usage's answer.
type Usage struct {
	Success   bool         `json:"success"`
	Error     string       `json:"error,omitempty"`
	Available bool         `json:"available"`
	Model     *string      `json:"model"`
	Group     *string      `json:"group"`
	FiveHour  *UsageWindow `json:"fiveHour"`
	Weekly    *UsageWindow `json:"weekly"`
}

// SummarizeUsage turns /usage (fractions remaining) into percent used for the model's family.
func SummarizeUsage(data map[string]any, model string) Usage {
	var m *string
	if model != "" {
		m = &model
	}
	u := Usage{Success: true, Model: m}
	groups, _ := obj(obj(obj(data)["command"])["data"])["groups"].([]any)
	var family *regexp.Regexp
	switch {
	case isGemini.MatchString(model):
		family = groupGemini
	case isOther.MatchString(model):
		family = groupOther
	}
	if family == nil {
		return u
	}
	var group map[string]any
	for _, g := range groups {
		gm := obj(g)
		if name, ok := gm["name"].(string); ok && family.MatchString(name) {
			group = gm
			break
		}
	}
	if group == nil {
		return u
	}
	name, _ := group["name"].(string)
	u.Group = &name
	window := func(w string) *UsageWindow {
		buckets, _ := group["buckets"].([]any)
		for _, b := range buckets {
			bm := obj(b)
			if bm == nil || bm["window"] != w || bm["disabled"] == true {
				continue
			}
			rem, ok := bm["remaining_fraction"].(float64)
			if !ok || rem < 0 || rem > 1 {
				return nil
			}
			out := &UsageWindow{Percent: (1 - rem) * 100}
			if r, ok := bm["reset_time"].(string); ok {
				if _, err := time.Parse(time.RFC3339, r); err == nil {
					out.ResetsAt = &r
				}
			}
			return out
		}
		return nil
	}
	u.FiveHour, u.Weekly = window("5h"), window("weekly")
	u.Available = u.FiveHour != nil || u.Weekly != nil
	return u
}

// UsageService queries the CLI's built-in quota command (never as an AI prompt).
type UsageService struct {
	mu       sync.Mutex
	cached   map[string]any
	at       time.Time
	inflight chan struct{}
	Env      func() envpath.Env
}

func (u *UsageService) fetch(force bool) (map[string]any, error) {
	u.mu.Lock()
	if u.inflight != nil {
		ch := u.inflight
		u.mu.Unlock()
		<-ch
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.cached == nil {
			return nil, errors.New("Antigravity no devolvió datos de cuota válidos")
		}
		return u.cached, nil
	}
	if !force && u.cached != nil && time.Since(u.at) < 30*time.Second {
		defer u.mu.Unlock()
		return u.cached, nil
	}
	ch := make(chan struct{})
	u.inflight = ch
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.inflight = nil
		u.mu.Unlock()
		close(ch)
	}()
	envFn := u.Env
	if envFn == nil {
		envFn = envpath.Current
	}
	env := envpath.WithFreshPath(envFn())
	exe := FindExecutable(env)
	if exe == "" {
		return nil, errors.New("Antigravity CLI no está instalado")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--print", "/usage", "--output-format", "json", "--print-timeout", "15s")
	cmd.Env = env.List()
	home, _ := os.UserHomeDir()
	cmd.Dir = home
	envpath.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, err
	}
	command := obj(data["command"])
	if data["status"] != "SUCCESS" || command["name"] != "usage" || !isList(obj(command["data"])["groups"]) {
		return nil, errors.New("Antigravity no devolvió datos de cuota válidos")
	}
	u.mu.Lock()
	u.cached, u.at = data, time.Now()
	u.mu.Unlock()
	return data, nil
}

// Usage returns the quota for a model.
func (u *UsageService) Usage(model string, force bool) Usage {
	data, err := u.fetch(force)
	if err != nil {
		log.Warn("agy usage failed", err, nil)
		return Usage{Error: err.Error()}
	}
	return SummarizeUsage(data, model)
}

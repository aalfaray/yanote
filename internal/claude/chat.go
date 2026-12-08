package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var chatLog = logsvc.Get("claudeChatService")

// PermissionModes are the modes Claude Code accepts.
var PermissionModes = map[string]bool{"default": true, "acceptEdits": true, "plan": true, "auto": true, "bypassPermissions": true}

// Event is what claude:event sends ({ id, type, ... }).
type Event map[string]any

// StartOptions is claude:start's argument.
type StartOptions struct {
	ID             string `json:"id"`
	Cwd            string `json:"cwd"`
	Resume         string `json:"resume"`
	PermissionMode string `json:"permissionMode"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	AccountID      string `json:"accountId"`
}

// Result is the generic { success, error } answer.
type Result struct {
	Success    bool   `json:"success"`
	Reused     bool   `json:"reused,omitempty"`
	Error      string `json:"error,omitempty"`
	Executable string `json:"executable,omitempty"`
	Source     string `json:"source,omitempty"`
	// Cwd is the folder the agent works in (the chat shows it and opens it in Explorer)
	Cwd string `json:"cwd,omitempty"`
}

type pendingPerm struct {
	input       any
	suggestions any
	toolUseID   any
}

type chatSession struct {
	conn    *Conn
	mu      sync.Mutex
	pending map[string]*pendingPerm // our requestId -> request
	byCLI   map[string]string       // our requestId -> Claude Code request_id
	send    func(Event)
}

// ChatService runs one Claude Code process per chat tab.
type ChatService struct {
	mu       sync.Mutex
	sessions map[string]*chatSession
	next     int
	Env      func() envpath.Env
	FindExe  func(envpath.Env) string
}

// NewChatService creates the chat service.
func NewChatService() *ChatService {
	return &ChatService{sessions: map[string]*chatSession{}, Env: envpath.Current, FindExe: FindExecutable}
}

func (s *ChatService) get(id string) *chatSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// Start opens a chat (reused when the tab already has one).
func (s *ChatService) Start(o StartOptions, configDir, fallbackCwd string, emit func(Event)) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			chatLog.Panic("claude start", r, logsvc.Ctx{"id": o.ID})
			res = Result{Error: "Error interno al abrir el chat"}
		}
	}()
	if o.ID == "" {
		return Result{Error: "Falta el identificador del chat"}
	}
	s.mu.Lock()
	if _, ok := s.sessions[o.ID]; ok {
		s.mu.Unlock()
		return Result{Success: true, Reused: true}
	}
	sess := &chatSession{pending: map[string]*pendingPerm{}, byCLI: map[string]string{}}
	s.sessions[o.ID] = sess
	s.mu.Unlock()
	isCurrent := func() bool { return s.get(o.ID) == sess }
	sess.send = func(e Event) {
		if isCurrent() {
			e["id"] = o.ID
			emit(e)
		}
	}
	drop := func() {
		s.mu.Lock()
		if s.sessions[o.ID] == sess {
			delete(s.sessions, o.ID)
		}
		s.mu.Unlock()
	}

	env := ChildEnv(s.Env(), configDir)
	exe := s.FindExe(env)
	if exe == "" {
		drop()
		return Result{Error: "No encontré Claude Code. Instálalo desde https://claude.com/claude-code y vuelve a abrir el chat."}
	}
	mode := o.PermissionMode
	if !PermissionModes[mode] {
		mode = "default"
	}
	args := append(BaseArgs(),
		"--permission-prompt-tool", "stdio",
		"--setting-sources", "user,project,local",
		"--permission-mode", mode,
		"--allow-dangerously-skip-permissions",
		"--include-partial-messages")
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	if Efforts[o.Effort] {
		args = append(args, "--effort", o.Effort)
	}
	if o.Resume != "" {
		args = append(args, "--resume", o.Resume)
	}

	workDir := envpath.ResolveCwd(o.Cwd, fallbackCwd)
	conn, err := Dial(ConnOptions{
		Exe:  exe,
		Args: args,
		Env:  env,
		Cwd:  workDir,
		OnMessage: func(raw json.RawMessage, _ string) {
			sess.send(Event{"type": "message", "message": raw})
		},
		OnPermission: func(cliID string, req map[string]any) {
			s.askPermission(sess, cliID, req)
		},
		OnPermissionCancelled: func(cliID string) {
			sess.mu.Lock()
			var ours string
			for k, v := range sess.byCLI {
				if v == cliID {
					ours = k
				}
			}
			p := sess.pending[ours]
			delete(sess.pending, ours)
			delete(sess.byCLI, ours)
			sess.mu.Unlock()
			if p != nil {
				sess.conn.RespondPermission(cliID, map[string]any{"behavior": "deny", "message": "Solicitud cancelada", "toolUseID": p.toolUseID})
				sess.send(Event{"type": "permission_cancelled", "requestId": ours})
			}
		},
		OnStderr: func(line string) {
			sess.send(Event{"type": "stderr", "data": line})
		},
		OnExit: func(code int, err error, stderr string) {
			if code != 0 && isCurrent() {
				msg := fmt.Sprintf("Claude Code process exited with code %d", code)
				if t := strings.TrimSpace(stderr); t != "" {
					msg += ": " + lastLines(t, 6)
				}
				sess.send(Event{"type": "error", "error": msg})
			} else {
				sess.send(Event{"type": "exit"})
			}
			drop()
		},
	})
	if err != nil {
		drop()
		chatLog.Error("Claude Code could not start", err, logsvc.Ctx{"id": o.ID, "exe": exe})
		return Result{Error: err.Error()}
	}
	sess.conn = conn

	// Fills the "/" menu and model picker; failures are non-fatal
	go func() {
		defer func() {
			if r := recover(); r != nil {
				chatLog.Panic("capabilities", r, nil)
			}
		}()
		init, err := conn.Initialization()
		commands, models := any([]any{}), any([]any{})
		if err == nil && init != nil {
			if v, ok := init["commands"]; ok && v != nil {
				commands = v
			}
			if v, ok := init["models"]; ok && v != nil {
				models = v
			}
		}
		sess.send(Event{"type": "capabilities", "commands": commands, "models": models})
		if err == nil {
			s.reportApplied(sess)
		}
	}()
	return Result{Success: true, Executable: exe, Source: "user", Cwd: workDir}
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s *ChatService) askPermission(sess *chatSession, cliID string, req map[string]any) {
	s.mu.Lock()
	s.next++
	ours := fmt.Sprintf("perm-%d", s.next)
	s.mu.Unlock()
	sess.mu.Lock()
	sess.pending[ours] = &pendingPerm{input: req["input"], suggestions: req["permission_suggestions"], toolUseID: req["tool_use_id"]}
	sess.byCLI[ours] = cliID
	sess.mu.Unlock()
	suggestions, _ := req["permission_suggestions"].([]any)
	ev := Event{
		"type":           "permission",
		"requestId":      ours,
		"toolName":       req["tool_name"],
		"input":          req["input"],
		"toolUseId":      req["tool_use_id"],
		"canAlwaysAllow": len(suggestions) > 0,
	}
	for from, to := range map[string]string{"title": "title", "blocked_path": "blockedPath", "decision_reason": "decisionReason"} {
		if v, ok := req[from]; ok && v != nil {
			ev[to] = v
		}
	}
	sess.send(ev)
}

// Decision is the renderer's answer to a permission request.
type Decision struct {
	Behavior     string         `json:"behavior"`
	UpdatedInput map[string]any `json:"updatedInput"`
	Always       bool           `json:"always"`
	Message      string         `json:"message"`
}

// RespondPermission answers a pending permission request.
func (s *ChatService) RespondPermission(id, requestID string, d Decision) bool {
	sess := s.get(id)
	if sess == nil {
		return false
	}
	sess.mu.Lock()
	p := sess.pending[requestID]
	cliID := sess.byCLI[requestID]
	delete(sess.pending, requestID)
	delete(sess.byCLI, requestID)
	sess.mu.Unlock()
	if p == nil {
		return false
	}
	var result map[string]any
	if d.Behavior == "allow" {
		input := p.input
		if d.UpdatedInput != nil {
			input = d.UpdatedInput
		}
		result = map[string]any{"behavior": "allow", "updatedInput": input, "toolUseID": p.toolUseID}
		if d.Always && p.suggestions != nil {
			result["updatedPermissions"] = p.suggestions
		}
	} else {
		msg := d.Message
		if msg == "" {
			msg = "El usuario rechazó esta acción"
		}
		result = map[string]any{"behavior": "deny", "message": msg, "toolUseID": p.toolUseID}
	}
	return sess.conn.RespondPermission(cliID, result)
}

// BuildUserContent turns text + pasted images into Anthropic user content.
func BuildUserContent(text string, images []Image) any {
	blocks := []any{}
	for _, img := range images {
		if img.Data != "" && img.MediaType != "" {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MediaType, "data": img.Data}})
		}
	}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	if len(blocks) == 1 && text != "" && len(images) == 0 {
		return text
	}
	if len(blocks) == 1 {
		if b, ok := blocks[0].(map[string]any); ok && b["type"] == "text" {
			return text
		}
	}
	return blocks
}

// Image is a pasted image.
type Image struct {
	Data      string `json:"data"`
	MediaType string `json:"mediaType"`
}

// Payload is claude:send's argument.
type Payload struct {
	Text   string  `json:"text"`
	Images []Image `json:"images"`
}

// SendMessage queues a user turn.
func (s *ChatService) SendMessage(id string, p Payload) Result {
	sess := s.get(id)
	if sess == nil || sess.conn == nil {
		return Result{Error: "La sesión de Claude no está activa"}
	}
	content := BuildUserContent(p.Text, p.Images)
	if list, ok := content.([]any); ok && len(list) == 0 {
		return Result{Error: "Mensaje vacío"}
	}
	if str, ok := content.(string); ok && str == "" {
		return Result{Error: "Mensaje vacío"}
	}
	if !sess.conn.SendUser(content) {
		return Result{Error: "La sesión está cerrada"}
	}
	return Result{Success: true}
}

func (s *ChatService) reportApplied(sess *chatSession) {
	res, err := sess.conn.Request(map[string]any{"subtype": "get_settings"}, 15*time.Second)
	if err != nil || res == nil {
		return // older CLIs without get_settings: the selectors show their placeholders
	}
	applied, _ := res["applied"].(map[string]any)
	if applied == nil {
		return
	}
	ev := Event{"type": "applied_settings", "model": nil, "effort": nil}
	if m, ok := applied["model"].(string); ok {
		ev["model"] = m
	}
	if e, ok := applied["effort"].(string); ok && Efforts[e] {
		ev["effort"] = e
	}
	sess.send(ev)
}

func (s *ChatService) control(id string, req map[string]any, refresh bool) Result {
	sess := s.get(id)
	if sess == nil || sess.conn == nil {
		return Result{Error: "La sesión de Claude no está activa"}
	}
	if _, err := sess.conn.Request(req, 30*time.Second); err != nil {
		return Result{Error: err.Error()}
	}
	if refresh {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					chatLog.Panic("reportApplied", r, nil)
				}
			}()
			s.reportApplied(sess)
		}()
	}
	return Result{Success: true}
}

// Interrupt stops the current turn.
func (s *ChatService) Interrupt(id string) Result {
	return s.control(id, map[string]any{"subtype": "interrupt"}, false)
}

// SetPermissionMode changes the permission mode.
func (s *ChatService) SetPermissionMode(id, mode string) Result {
	if !PermissionModes[mode] {
		return Result{Error: "Modo inválido"}
	}
	return s.control(id, map[string]any{"subtype": "set_permission_mode", "mode": mode}, false)
}

// SetModel changes the model ("" = default).
func (s *ChatService) SetModel(id, model string) Result {
	req := map[string]any{"subtype": "set_model"}
	if model != "" {
		req["model"] = model
	}
	return s.control(id, req, true)
}

// SetEffort changes the effort level ("" returns to the model's default).
func (s *ChatService) SetEffort(id string, level *string) Result {
	var v any
	if level != nil && *level != "" {
		if !Efforts[*level] {
			return Result{Error: "Nivel de esfuerzo inválido"}
		}
		v = *level
	}
	return s.control(id, map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": v}}, true)
}

// UsageWindow is one rate-limit window.
type UsageWindow struct {
	Percent  float64 `json:"percent"`
	ResetsAt *string `json:"resetsAt"`
}

// Usage is the plan usage the status bar shows.
type Usage struct {
	Success   bool         `json:"success"`
	Error     string       `json:"error,omitempty"`
	Available bool         `json:"available"`
	Plan      *string      `json:"plan"`
	FiveHour  *UsageWindow `json:"fiveHour"`
	Weekly    *UsageWindow `json:"weekly"`
}

func usageWindow(v any) *UsageWindow {
	w, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	pct, ok := w["utilization"].(float64)
	if !ok {
		return nil
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	out := &UsageWindow{Percent: pct}
	if r, ok := w["resets_at"].(string); ok {
		out.ResetsAt = &r
	}
	return out
}

// SummarizeUsage keeps what the status bar shows from a get_usage answer.
func SummarizeUsage(res map[string]any) Usage {
	u := Usage{Success: true}
	if p, ok := res["subscription_type"].(string); ok && p != "" {
		u.Plan = &p
	}
	limits, _ := res["rate_limits"].(map[string]any)
	if res["rate_limits_available"] == true && limits != nil {
		u.Available = true
		u.FiveHour = usageWindow(limits["five_hour"])
		u.Weekly = usageWindow(limits["seven_day"])
	}
	return u
}

// Usage reads the plan usage through any live chat (the preferred one first).
func (s *ChatService) Usage(preferred string) Usage {
	s.mu.Lock()
	var sess *chatSession
	if p := s.sessions[preferred]; p != nil && p.conn != nil {
		sess = p
	}
	if sess == nil {
		for _, v := range s.sessions {
			if v.conn != nil {
				sess = v
				break
			}
		}
	}
	s.mu.Unlock()
	if sess == nil {
		return Usage{Error: "Sin sesión de Claude activa"}
	}
	res, err := sess.conn.Request(map[string]any{"subtype": "get_usage", "skip_behaviors": true}, 20*time.Second)
	if err != nil {
		return Usage{Error: err.Error()}
	}
	return SummarizeUsage(res)
}

// Stop closes a chat; pending permissions are denied.
func (s *ChatService) Stop(id string) bool {
	s.mu.Lock()
	sess := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if sess == nil {
		return false
	}
	sess.mu.Lock()
	for ours, p := range sess.pending {
		if sess.conn != nil {
			sess.conn.RespondPermission(sess.byCLI[ours], map[string]any{"behavior": "deny", "message": "Chat cerrado", "toolUseID": p.toolUseID})
		}
	}
	sess.pending = map[string]*pendingPerm{}
	sess.byCLI = map[string]string{}
	sess.mu.Unlock()
	if sess.conn != nil {
		sess.conn.Close()
	}
	return true
}

// StopAll closes every chat.
func (s *ChatService) StopAll() {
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

// ErrNoSession is returned when a chat isn't running.
var ErrNoSession = errors.New("La sesión de Claude no está activa")

// Title asks Claude Code for a short title of the chat's topic (what Claude Code names its
// sessions with); persisted in the session so /resume lists show it too. nil when unavailable.
func (s *ChatService) Title(id, description string) *string {
	sess := s.get(id)
	if sess == nil || sess.conn == nil || strings.TrimSpace(description) == "" {
		return nil
	}
	res, err := sess.conn.Request(map[string]any{"subtype": "generate_session_title", "description": description, "persist": true}, 60*time.Second)
	if err != nil {
		chatLog.Warn("session title not generated", err, logsvc.Ctx{"id": id})
		return nil
	}
	title, _ := res["title"].(string)
	if title = strings.TrimSpace(title); title == "" {
		return nil
	}
	return &title
}

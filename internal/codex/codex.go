// Package codex runs Codex chats through `codex exec --experimental-json` (what the Codex SDK
// does underneath), one process per turn, and translates its events into the Claude-SDK-shaped
// messages the chat already draws.
package codex

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
	"yanote/internal/proc"
)

var log = logsvc.Get("codexChatService")

// Mode is a sandbox mode (exec has no interactive approvals: the sandbox is the boundary).
type Mode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

var Modes = []Mode{
	{"read-only", "Solo lectura", "Consulta archivos sin modificarlos."},
	{"workspace-write", "Editar carpeta", "Permite modificar archivos dentro de la carpeta de trabajo."},
	{"danger-full-access", "Acceso total", "Permite ejecutar comandos y modificar archivos fuera de la carpeta de trabajo."},
}

var efforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true, "ultra": true}
var sessionRe = regexp.MustCompile(`(?i)^[a-f\d]{8}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{4}-[a-f\d]{12}$`)
var authRe = regexp.MustCompile(`(?i)unauthorized|not logged in|authentication|401|sign in|login required`)

func validMode(m string) bool {
	for _, x := range Modes {
		if x.ID == m {
			return true
		}
	}
	return false
}

// Home is the Codex config folder.
func Home(env envpath.Env) string {
	if h := env.Get("CODEX_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// FindExecutable finds codex.exe: next to yanote (bundled), then on PATH.
func FindExecutable(env envpath.Env) string {
	if exe, err := os.Executable(); err == nil {
		for _, c := range []string{
			filepath.Join(filepath.Dir(exe), "codex", "bin", "codex.exe"),
		} {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	// Development: the npm package's native binary
	if wd, err := os.Getwd(); err == nil {
		dev := filepath.Join(wd, "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc")
		for _, d := range []string{"bin", "codex"} {
			c := filepath.Join(dev, d, "codex.exe")
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return envpath.FindOnPath(env, "codex.exe")
}

// Model is one entry of the model picker.
type Model struct {
	Value                 string   `json:"value"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description,omitempty"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels,omitempty"`
}

// ReadModels reads the CLI's model cache (no hard-coded model names).
func ReadModels(env envpath.Env) []Model {
	models := []Model{{Value: "default", DisplayName: "Predeterminado"}}
	b, err := os.ReadFile(filepath.Join(Home(env), "models_cache.json"))
	if err != nil {
		return models // a first-time user has no cache
	}
	var cache struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Description string `json:"description"`
			Visibility  string `json:"visibility"`
			Levels      []any  `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(b, &cache); err != nil {
		log.Warn("models cache unreadable", err, nil)
		return models
	}
	seen := map[string]bool{"default": true}
	for _, m := range cache.Models {
		if m.Slug == "" || m.Visibility == "hide" || seen[m.Slug] {
			continue
		}
		seen[m.Slug] = true
		levels := []string{}
		for _, l := range m.Levels {
			var name string
			switch v := l.(type) {
			case string:
				name = v
			case map[string]any:
				name, _ = v["effort"].(string)
			}
			if efforts[name] {
				levels = append(levels, name)
			}
		}
		dn := m.DisplayName
		if dn == "" {
			dn = m.Slug
		}
		models = append(models, Model{Value: m.Slug, DisplayName: dn, Description: m.Description, SupportsEffort: len(levels) > 0, SupportedEffortLevels: levels})
	}
	return models
}

func findRollout(dir, sessionID string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if !e.IsDir() && strings.HasSuffix(e.Name(), "-"+sessionID+".jsonl") {
			return full
		}
		if e.IsDir() {
			if m := findRollout(full, sessionID); m != "" {
				return m
			}
		}
	}
	return ""
}

// ReadHistory restores visible user/assistant messages from a CLI rollout.
func ReadHistory(sessionID string, env envpath.Env) ([]any, error) {
	out := []any{}
	if !sessionRe.MatchString(sessionID) {
		return out, nil
	}
	home := Home(env)
	file := findRollout(filepath.Join(home, "sessions"), sessionID)
	if file == "" {
		file = findRollout(filepath.Join(home, "archived_sessions"), sessionID)
	}
	if file == "" {
		return nil, errors.New("No se encontró el historial de Codex")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	index := 0
	for sc.Scan() {
		var row struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil || row.Payload == nil {
			continue
		}
		pt, _ := row.Payload["type"].(string)
		// event_msg user_message is a real prompt; response_item user entries can be AGENTS.md
		if row.Type == "event_msg" && pt == "user_message" {
			msg, _ := row.Payload["message"].(string)
			content := []any{map[string]any{"type": "text", "text": msg}}
			if imgs, ok := row.Payload["images"].([]any); ok {
				for range imgs {
					content = append(content, map[string]any{"type": "image"})
				}
			}
			out = append(out, map[string]any{"type": "user", "message": map[string]any{"content": content}})
		} else if row.Type == "response_item" && pt == "message" && row.Payload["role"] == "assistant" {
			content := []any{}
			blocks, _ := row.Payload["content"].([]any)
			for _, b := range blocks {
				bm, _ := b.(map[string]any)
				if bm != nil && bm["type"] == "output_text" {
					t, _ := bm["text"].(string)
					content = append(content, map[string]any{"type": "text", "text": t})
				}
			}
			if len(content) > 0 {
				out = append(out, map[string]any{"type": "assistant", "message": map[string]any{"id": fmt.Sprintf("codex-history-%d", index), "content": content}})
				index++
			}
		}
	}
	return out, nil
}

// Event is what codex:event sends.
type Event map[string]any

// translator turns item.* events into streamed text, reasoning, tools and plans.
type translator struct {
	send      func(Event)
	prefix    string
	texts     map[string]string
	completed map[string]bool
}

func (t *translator) message(m map[string]any) { t.send(Event{"type": "message", "message": m}) }

func (t *translator) tool(id, name string, input any, result *string, failed bool) {
	t.message(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}})
	if result != nil {
		t.message(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": *result, "is_error": failed}}}})
	}
}

func strOf(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func (t *translator) handle(evType string, item map[string]any) {
	itemID := strOf(item, "id")
	if itemID == "" {
		return
	}
	id := t.prefix + ":" + itemID
	if t.completed[id] {
		return
	}
	done := evType == "item.completed"
	if done {
		t.completed[id] = true
	}
	failed := strOf(item, "status") == "failed"
	res := func(s string) *string {
		if !done {
			return nil
		}
		return &s
	}
	switch strOf(item, "type") {
	case "agent_message", "reasoning":
		thinking := strOf(item, "type") == "reasoning"
		text := strOf(item, "text")
		stream := func(ev map[string]any) {
			t.message(map[string]any{"type": "stream_event", "message_id": id, "event": ev})
		}
		prev, started := t.texts[id]
		if !started {
			stream(map[string]any{"type": "message_start", "message": map[string]any{"id": id}})
			block := map[string]any{"type": "text", "text": ""}
			if thinking {
				block = map[string]any{"type": "thinking", "thinking": ""}
			}
			stream(map[string]any{"type": "content_block_start", "index": 0, "content_block": block})
			prev = ""
		}
		if strings.HasPrefix(text, prev) && len(text) > len(prev) {
			delta := text[len(prev):]
			d := map[string]any{"type": "text_delta", "text": delta}
			if thinking {
				d = map[string]any{"type": "thinking_delta", "thinking": delta}
			}
			stream(map[string]any{"type": "content_block_delta", "index": 0, "delta": d})
		}
		t.texts[id] = text
		if done {
			stream(map[string]any{"type": "content_block_stop", "index": 0})
			block := map[string]any{"type": "text", "text": text}
			if thinking {
				block = map[string]any{"type": "thinking", "thinking": text}
			}
			t.message(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []any{block}}})
		}
	case "command_execution":
		exit, hasExit := item["exit_code"].(float64)
		t.tool(id, "Bash", map[string]any{"command": strOf(item, "command")}, res(strOf(item, "aggregated_output")), failed || (hasExit && exit != 0))
	case "file_change":
		changes, _ := item["changes"].([]any)
		for i, c := range changes {
			cm, _ := c.(map[string]any)
			if cm == nil {
				continue
			}
			kind, path := strOf(cm, "kind"), strOf(cm, "path")
			name := "Edit"
			if kind == "delete" {
				name = "Delete"
			} else if kind == "add" {
				name = "Write"
			}
			t.tool(fmt.Sprintf("%s:%d", id, i), name, map[string]any{"file_path": path}, res(kind+": "+path), failed)
		}
	case "mcp_tool_call":
		args, ok := item["arguments"].(map[string]any)
		if !ok {
			args = map[string]any{}
		}
		var text string
		if e, ok := item["error"].(map[string]any); ok && strOf(e, "message") != "" {
			text = strOf(e, "message")
		} else if r, ok := item["result"].(map[string]any); ok {
			parts := []string{}
			if content, ok := r["content"].([]any); ok {
				for _, c := range content {
					if cm, ok := c.(map[string]any); ok {
						parts = append(parts, strOf(cm, "text"))
					}
				}
			}
			text = strings.Join(parts, "\n")
			if text == "" {
				b, _ := json.Marshal(r)
				text = string(b)
			}
		} else {
			text = "{}"
		}
		t.tool(id, "mcp__"+strOf(item, "server")+"__"+strOf(item, "tool"), args, res(text), failed)
	case "web_search":
		t.tool(id, "WebSearch", map[string]any{"query": strOf(item, "query")}, res(strOf(item, "query")), false)
	case "todo_list":
		todos := []any{}
		items, _ := item["items"].([]any)
		for _, x := range items {
			xm, _ := x.(map[string]any)
			if xm == nil {
				continue
			}
			status := "pending"
			if xm["completed"] == true {
				status = "completed"
			}
			todos = append(todos, map[string]any{"content": strOf(xm, "text"), "activeForm": strOf(xm, "text"), "status": status})
		}
		t.tool(id, "TodoWrite", map[string]any{"todos": todos}, res(""), false)
	case "error":
		msg := strOf(item, "message")
		if msg == "" {
			msg = "Error de Codex"
		}
		t.message(map[string]any{"type": "system", "subtype": "informational", "level": "warning", "content": msg})
	}
}

type turn struct {
	text   string
	images []Image
}

// Image is a pasted image.
type Image struct {
	Data      string `json:"data"`
	MediaType string `json:"mediaType"`
}

type session struct {
	mu        sync.Mutex
	cwd       string
	mode      string
	model     string
	effort    string
	sessionID string
	queue     []turn
	busy      bool
	closed    bool
	current   *proc.Process
	aborted   bool
	exe       string
	env       envpath.Env
	send      func(Event)
}

// Service runs the Codex chats.
type Service struct {
	mu       sync.Mutex
	sessions map[string]*session
	nextTurn int
	Env      func() envpath.Env
}

// New creates the Codex service.
func New() *Service { return &Service{sessions: map[string]*session{}, Env: envpath.Current} }

// StartOptions is codex:start's argument.
type StartOptions struct {
	ID             string `json:"id"`
	Cwd            string `json:"cwd"`
	Resume         string `json:"resume"`
	PermissionMode string `json:"permissionMode"`
	Model          string `json:"model"`
	AccountID      string `json:"accountId"`
}

var errNoCodex = errors.New("No encontré el ejecutable de Codex. Instala Codex CLI o reinstala yanote.")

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

func (s *Service) settings(ss *session) {
	init := map[string]any{"type": "system", "subtype": "init", "cwd": ss.cwd, "permissionMode": ss.mode, "model": ss.model}
	if ss.sessionID != "" {
		init["session_id"] = ss.sessionID
	}
	ss.send(Event{"type": "message", "message": init})
	applied := Event{"type": "applied_settings", "model": nil, "effort": nil}
	if ss.model != "" {
		applied["model"] = ss.model
	}
	if ss.effort != "" {
		applied["effort"] = ss.effort
	}
	ss.send(applied)
}

// Start opens a Codex chat; home is the account's CODEX_HOME ("" = the normal one).
func (s *Service) Start(o StartOptions, home, fallbackCwd string, emit func(Event)) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("codex start", r, logsvc.Ctx{"id": o.ID})
			res = Result{Error: "Error interno al abrir el chat"}
		}
	}()
	if o.ID == "" {
		return Result{Error: "Falta el identificador del chat"}
	}
	if s.get(o.ID) != nil {
		return Result{Success: true, Reused: true}
	}
	if o.Resume != "" && !sessionRe.MatchString(o.Resume) {
		return Result{Error: "Sesión de Codex inválida"}
	}
	mode := o.PermissionMode
	if !validMode(mode) {
		mode = "read-only"
	}
	model := o.Model
	if model == "default" {
		model = ""
	}
	ss := &session{cwd: envpath.ResolveCwd(o.Cwd, fallbackCwd), mode: mode, model: model, sessionID: o.Resume}
	s.mu.Lock()
	s.sessions[o.ID] = ss
	s.mu.Unlock()
	ss.send = func(e Event) {
		if s.get(o.ID) == ss {
			e["id"] = o.ID
			emit(e)
		}
	}
	base := s.Env()
	if home != "" {
		base.Set("CODEX_HOME", home)
	}
	env := envpath.WithFreshPath(base)
	exe := FindExecutable(env)
	if exe == "" {
		s.mu.Lock()
		delete(s.sessions, o.ID)
		s.mu.Unlock()
		return Result{Error: errNoCodex.Error()}
	}
	// The npm package ships helper tools next to the binary (rg…)
	root := filepath.Dir(filepath.Dir(exe))
	env.Set("PATH", strings.Join([]string{filepath.Join(root, "codex-path"), filepath.Join(root, "path"), env.Get("PATH")}, ";"))
	if env.Get("CODEX_INTERNAL_ORIGINATOR_OVERRIDE") == "" {
		env.Set("CODEX_INTERNAL_ORIGINATOR_OVERRIDE", "codex_sdk_ts")
	}
	ss.exe, ss.env = exe, env
	models := ReadModels(base)
	if ss.model != "" {
		found := false
		for _, m := range models {
			if m.Value == ss.model {
				found = true
			}
		}
		if !found {
			models = append(models, Model{Value: ss.model, DisplayName: ss.model})
		}
	}
	ss.send(Event{"type": "capabilities", "commands": []any{}, "models": models, "modes": Modes})
	s.settings(ss)
	return Result{Success: true, Executable: exe, Source: "bundled", Cwd: ss.cwd}
}

func (s *Service) args(ss *session, images []string) []string {
	args := []string{"exec", "--experimental-json"}
	if ss.model != "" {
		args = append(args, "--model", ss.model)
	}
	args = append(args, "--sandbox", ss.mode, "--cd", ss.cwd, "--skip-git-repo-check")
	if ss.effort != "" {
		args = append(args, "--config", fmt.Sprintf("model_reasoning_effort=%q", ss.effort))
	}
	args = append(args, "--config", `approval_policy="never"`)
	if ss.sessionID != "" {
		args = append(args, "resume", ss.sessionID)
	}
	for _, img := range images {
		args = append(args, "--image", img)
	}
	return args
}

var imageExt = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif"}

func (s *Service) drain(ss *session) {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("codex drain", r, nil)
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
		t := ss.queue[0]
		ss.queue = ss.queue[1:]
		ss.aborted = false
		ss.mu.Unlock()
		s.runTurn(ss, t)
	}
}

func (s *Service) runTurn(ss *session, t turn) {
	started := time.Now()
	s.mu.Lock()
	s.nextTurn++
	turnNo := s.nextTurn
	s.mu.Unlock()
	tr := &translator{send: ss.send, prefix: fmt.Sprintf("codex-%d", turnNo), texts: map[string]string{}, completed: map[string]bool{}}
	var failure string
	finished := false
	var tempDir string
	images := []string{}
	if len(t.images) > 0 {
		dir, err := os.MkdirTemp("", "yanote-codex-")
		if err != nil {
			failure = err.Error()
		} else {
			tempDir = dir
			for i, img := range t.images {
				data, err := base64.StdEncoding.DecodeString(img.Data)
				if err != nil {
					failure = "Imagen inválida"
					break
				}
				file := filepath.Join(dir, fmt.Sprintf("%d.%s", i, imageExt[img.MediaType]))
				if err := os.WriteFile(file, data, 0o644); err != nil {
					failure = err.Error()
					break
				}
				images = append(images, file)
			}
		}
	}
	if tempDir != "" {
		defer func() {
			if err := os.RemoveAll(tempDir); err != nil {
				log.Warn("could not remove codex temp images", err, nil)
			}
		}()
	}
	var stderr []string
	var mu sync.Mutex
	if failure == "" {
		exitCh := make(chan int, 1)
		p, err := proc.Start(proc.Options{
			Exe: ss.exe, Args: s.args(ss, images), Env: ss.env, Cwd: ss.cwd,
			OnLine: func(line []byte) {
				var ev map[string]any
				if json.Unmarshal(line, &ev) != nil {
					return
				}
				typ := strOf(ev, "type")
				ss.mu.Lock()
				closed := ss.closed
				ss.mu.Unlock()
				if closed {
					return
				}
				switch {
				case typ == "thread.started":
					ss.mu.Lock()
					ss.sessionID = strOf(ev, "thread_id")
					ss.mu.Unlock()
					s.settings(ss)
				case typ == "turn.started":
					ss.send(Event{"type": "turn_started"})
				case strings.HasPrefix(typ, "item."):
					if item, ok := ev["item"].(map[string]any); ok {
						tr.handle(typ, item)
					}
				case typ == "turn.completed":
					finished = true
					input := 0.0
					if u, ok := ev["usage"].(map[string]any); ok {
						input, _ = u["input_tokens"].(float64)
					}
					// Codex input_tokens already includes cached input tokens
					ss.send(Event{"type": "message", "message": map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("codex-usage-%d", turnNo), "usage": map[string]any{"input_tokens": input}}}}})
				case typ == "turn.failed" || typ == "error":
					msg := ""
					if e, ok := ev["error"].(map[string]any); ok {
						msg = strOf(e, "message")
					}
					if msg == "" {
						msg = strOf(ev, "message")
					}
					if msg == "" {
						msg = "Error de Codex"
					}
					mu.Lock()
					failure = msg
					mu.Unlock()
				}
			},
			OnStderr: func(line string) {
				mu.Lock()
				stderr = append(stderr, line)
				if len(stderr) > 30 {
					stderr = stderr[1:]
				}
				mu.Unlock()
			},
			OnExit: func(code int, err error) { exitCh <- code },
		})
		if err != nil {
			failure = err.Error()
		} else {
			// The prompt goes on stdin, then stdin closes
			p.Write([]byte(t.text))
			p.CloseStdin()
			ss.mu.Lock()
			ss.current = p
			ss.mu.Unlock()
			code := <-exitCh
			ss.mu.Lock()
			ss.current = nil
			aborted := ss.aborted
			ss.mu.Unlock()
			mu.Lock()
			if !aborted && failure == "" && code != 0 {
				failure = fmt.Sprintf("Codex Exec exited with code %d: %s", code, strings.Join(stderr, "\n"))
			}
			if !finished && failure == "" && !aborted {
				failure = "Codex terminó sin completar la respuesta"
			}
			if aborted {
				failure = ""
			}
			mu.Unlock()
		}
	}
	ss.mu.Lock()
	closed, aborted, sid := ss.closed, ss.aborted, ss.sessionID
	ss.mu.Unlock()
	if failure != "" && authRe.MatchString(failure) {
		ss.send(Event{"type": "message", "message": map[string]any{"type": "assistant", "error": "authentication_failed", "message": map[string]any{"content": []any{}}}})
	}
	subtype := "success"
	errs := []any{}
	if failure != "" {
		subtype = "error_during_execution"
		errs = []any{failure}
	}
	result := map[string]any{"type": "result", "subtype": subtype, "is_error": failure != "", "errors": errs, "duration_ms": time.Since(started).Milliseconds(), "num_turns": 1, "session_id": nil}
	if sid != "" {
		result["session_id"] = sid
	}
	ss.send(Event{"type": "message", "message": result})
	if aborted && !closed {
		ss.send(Event{"type": "message", "message": map[string]any{"type": "system", "subtype": "informational", "content": "Turno detenido"}})
	}
}

// Payload is codex:send's argument.
type Payload struct {
	Text   *string `json:"text"`
	Images []Image `json:"images"`
}

// SendMessage queues a turn.
func (s *Service) SendMessage(id string, p Payload) Result {
	ss := s.get(id)
	if ss == nil || ss.exe == "" {
		return Result{Error: "La sesión de Codex no está activa"}
	}
	text := ""
	if p.Text != nil {
		text = *p.Text
	}
	for _, img := range p.Images {
		if img.Data == "" || imageExt[img.MediaType] == "" {
			return Result{Error: "Mensaje o imagen inválidos"}
		}
	}
	if strings.TrimSpace(text) == "" && len(p.Images) == 0 {
		return Result{Error: "Mensaje vacío"}
	}
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return Result{Error: "La sesión de Codex no está activa"}
	}
	ss.queue = append(ss.queue, turn{text: text, images: p.Images})
	ss.mu.Unlock()
	go s.drain(ss)
	return Result{Success: true}
}

func (s *Service) control(id string, update func(*session) string) Result {
	ss := s.get(id)
	if ss == nil || ss.exe == "" {
		return Result{Error: "La sesión de Codex no está activa"}
	}
	ss.mu.Lock()
	errText := update(ss)
	ss.mu.Unlock()
	if errText != "" {
		return Result{Error: errText}
	}
	s.settings(ss)
	return Result{Success: true}
}

// SetPermissionMode changes the sandbox.
func (s *Service) SetPermissionMode(id, mode string) Result {
	return s.control(id, func(ss *session) string {
		if !validMode(mode) {
			return "Modo de permisos inválido"
		}
		ss.mode = mode
		return ""
	})
}

// SetModel changes the model.
func (s *Service) SetModel(id, model string) Result {
	return s.control(id, func(ss *session) string {
		if model == "default" {
			model = ""
		}
		ss.model = model
		return ""
	})
}

// SetEffort changes the reasoning effort (nil = default).
func (s *Service) SetEffort(id string, effort *string) Result {
	return s.control(id, func(ss *session) string {
		if effort != nil && !efforts[*effort] {
			return "Esfuerzo inválido"
		}
		if effort == nil {
			ss.effort = ""
		} else {
			ss.effort = *effort
		}
		return ""
	})
}

// Interrupt drops queued turns and stops the running one.
func (s *Service) Interrupt(id string) Result {
	ss := s.get(id)
	if ss == nil {
		return Result{Error: "La sesión de Codex no está activa"}
	}
	ss.mu.Lock()
	ss.queue = nil
	p := ss.current
	if p != nil {
		ss.aborted = true
	}
	ss.mu.Unlock()
	if p != nil {
		proc.KillTree(p.Cmd)
	}
	return Result{Success: true}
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
	ss.queue = nil
	p := ss.current
	ss.aborted = p != nil
	ss.mu.Unlock()
	if p != nil {
		proc.KillTree(p.Cmd)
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

// LoginCommand is the PowerShell line that signs in to Codex.
func (s *Service) LoginCommand() (string, error) {
	exe := FindExecutable(envpath.WithFreshPath(s.Env()))
	if exe == "" {
		return "", errors.New("No se encontró el ejecutable de Codex")
	}
	return "& " + envpath.PSQuote(exe) + " login", nil
}

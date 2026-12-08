package agy

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strconv"
	"time"
)

var kindNames = map[string]string{
	"execute": "Bash", "read": "Read", "edit": "Edit", "delete": "Delete",
	"move": "Move", "search": "Grep", "fetch": "WebFetch", "think": "Think",
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// NormalizeTool turns an ACP tool call into Claude-like name + input.
func NormalizeTool(call map[string]any) (string, map[string]any) {
	raw := obj(call["rawInput"])
	if raw == nil {
		raw = obj(call["args"])
	}
	if raw == nil {
		raw = map[string]any{}
	}
	kind, _ := call["kind"].(string)
	name := kindNames[kind]
	if name == "" {
		name, _ = call["name"].(string)
	}
	if name == "" {
		name = "Herramienta"
	}
	input := map[string]any{}
	for k, v := range raw {
		input[k] = v
	}
	title, _ := call["title"].(string)
	filePath := ""
	if locs, ok := call["locations"].([]any); ok && len(locs) > 0 {
		filePath, _ = obj(locs[0])["path"].(string)
	}
	if filePath == "" {
		filePath = firstString(raw, "AbsolutePath", "TargetFile", "FilePath", "file_path", "path")
	}
	switch {
	case kind == "execute":
		cmd := firstString(raw, "CommandLine", "command", "Command")
		if cmd == "" {
			cmd = title
		}
		input["command"] = cmd
		if summary := firstString(raw, "toolSummary", "toolAction", "description"); summary != "" {
			input["description"] = summary
		}
	case name == "Grep":
		p := firstString(raw, "Query", "Pattern", "pattern", "query")
		if p == "" {
			p = title
		}
		input["pattern"] = p
	case name == "WebFetch":
		u := firstString(raw, "Url", "URL", "url")
		if u == "" {
			u = title
		}
		input["url"] = u
	}
	if filePath != "" {
		if _, ok := input["file_path"]; !ok {
			input["file_path"] = filePath
		}
	}
	if _, ok := input["description"]; !ok && title != "" && kind != "execute" {
		input["description"] = title
	}
	return name, input
}

// ToolResultText is the text of a tool result.
func ToolResultText(update map[string]any) string {
	parts := []string{}
	if content, ok := update["content"].([]any); ok {
		for _, ci := range content {
			c := obj(ci)
			if c == nil {
				continue
			}
			switch c["type"] {
			case "content":
				if t, ok := obj(c["content"])["text"].(string); ok {
					parts = append(parts, t)
				}
			case "diff":
				p, _ := c["path"].(string)
				if p == "" {
					p = "archivo"
				}
				parts = append(parts, "Cambios en "+p)
			case "terminal":
				parts = append(parts, "(salida en terminal)")
			}
		}
	}
	if len(parts) > 0 {
		out := parts[0]
		for _, p := range parts[1:] {
			out += "\n" + p
		}
		return out
	}
	switch out := update["rawOutput"].(type) {
	case string:
		return out
	case map[string]any:
		if s := firstString(out, "output", "Output", "result", "text", "error"); s != "" {
			return s
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	return ""
}

// ModelOption is one model of the picker.
type ModelOption struct {
	Value                 string   `json:"value"`
	DisplayName           string   `json:"displayName"`
	Description           any      `json:"description,omitempty"`
	SupportsEffort        bool     `json:"supportsEffort,omitempty"`
	SupportedEffortLevels []string `json:"supportedEffortLevels,omitempty"`
}

// ModeOption is one permission mode.
type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Config is what readConfig extracts.
type Config struct {
	Models           []ModelOption
	Model            string
	Effort           string
	Modes            []ModeOption
	Mode             string
	HasConfigOptions bool
	HasThoughtLevel  bool
}

var levelNames = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

// ReadConfig reads models / thinking levels / modes from the session's config options
// (or the older models/modes fields).
func ReadConfig(result map[string]any) Config {
	opts, _ := result["configOptions"].([]any)
	byCategory := func(cat string) map[string]any {
		for _, o := range opts {
			m := obj(o)
			if m != nil && (m["category"] == cat || m["id"] == cat) {
				return m
			}
		}
		return nil
	}
	modelOpt, levelOpt, modeOpt := byCategory("model"), byCategory("thought_level"), byCategory("mode")
	levels := []string{}
	if levelOpt != nil {
		if os, ok := levelOpt["options"].([]any); ok {
			for _, o := range os {
				if v, ok := obj(o)["value"].(string); ok && levelNames[v] {
					levels = append(levels, v)
				}
			}
		}
	}
	cfg := Config{Models: []ModelOption{}, Modes: []ModeOption{}, HasConfigOptions: len(opts) > 0, HasThoughtLevel: levelOpt != nil}
	if modelOpt != nil && isList(modelOpt["options"]) {
		for _, o := range modelOpt["options"].([]any) {
			m := obj(o)
			v, _ := m["value"].(string)
			n, _ := m["name"].(string)
			if n == "" {
				n = v
			}
			cfg.Models = append(cfg.Models, ModelOption{Value: v, DisplayName: n, Description: m["description"], SupportsEffort: len(levels) > 0, SupportedEffortLevels: levels})
		}
		cfg.Model, _ = modelOpt["currentValue"].(string)
	} else if models := obj(result["models"]); models != nil {
		if list, ok := models["availableModels"].([]any); ok {
			for _, o := range list {
				m := obj(o)
				v, _ := m["modelId"].(string)
				n, _ := m["name"].(string)
				if n == "" {
					n = v
				}
				cfg.Models = append(cfg.Models, ModelOption{Value: v, DisplayName: n, Description: m["description"]})
			}
		}
		cfg.Model, _ = models["currentModelId"].(string)
	}
	modesObj := obj(result["modes"])
	if modeOpt != nil && isList(modeOpt["options"]) {
		for _, o := range modeOpt["options"].([]any) {
			m := obj(o)
			v, _ := m["value"].(string)
			n, _ := m["name"].(string)
			if n == "" {
				n = v
			}
			d, _ := m["description"].(string)
			cfg.Modes = append(cfg.Modes, ModeOption{ID: v, Name: n, Description: d})
		}
		cfg.Mode, _ = modeOpt["currentValue"].(string)
	} else if modesObj != nil {
		if list, ok := modesObj["availableModes"].([]any); ok {
			for _, o := range list {
				m := obj(o)
				id, _ := m["id"].(string)
				n, _ := m["name"].(string)
				if n == "" {
					n = id
				}
				d, _ := m["description"].(string)
				cfg.Modes = append(cfg.Modes, ModeOption{ID: id, Name: n, Description: d})
			}
		}
		cfg.Mode, _ = modesObj["currentModeId"].(string)
	}
	// Fill in descriptions the config option omits, when both are present
	if modesObj != nil {
		if list, ok := modesObj["availableModes"].([]any); ok {
			for i := range cfg.Modes {
				for _, o := range list {
					m := obj(o)
					if m["id"] == cfg.Modes[i].ID && cfg.Modes[i].Description == "" {
						cfg.Modes[i].Description, _ = m["description"].(string)
					}
				}
			}
		}
	}
	if levelOpt != nil {
		cfg.Effort, _ = levelOpt["currentValue"].(string)
	}
	return cfg
}

func isList(v any) bool {
	_, ok := v.([]any)
	return ok
}

func newID() string {
	return fmt.Sprintf("agy-%d-%s", time.Now().UnixMilli(), strconv.FormatInt(rand.Int63n(2176782336), 36))
}

// Translator turns ACP session/update notifications into renderer events (one per session).
type Translator struct {
	EmitMessage func(map[string]any)
	Emit        func(map[string]any)

	msgID         string
	index         int
	blockKind     string
	planID        string
	replaying     bool
	finishedTools map[string]bool
}

// NewTranslator creates a translator.
func NewTranslator(emitMessage, emit func(map[string]any)) *Translator {
	return &Translator{EmitMessage: emitMessage, Emit: emit, index: -1, finishedTools: map[string]bool{}}
}

func (t *Translator) stream(ev map[string]any) {
	t.EmitMessage(map[string]any{"type": "stream_event", "event": ev, "parent_tool_use_id": nil})
}

func (t *Translator) ensureMessage() {
	if t.msgID != "" {
		return
	}
	t.msgID = newID()
	t.index = -1
	t.stream(map[string]any{"type": "message_start", "message": map[string]any{"id": t.msgID}})
}

func (t *Translator) closeBlock() {
	if t.blockKind != "" {
		t.stream(map[string]any{"type": "content_block_stop", "index": t.index})
	}
	t.blockKind = ""
}

func (t *Translator) chunk(kind, text string) {
	if text == "" {
		return
	}
	t.ensureMessage()
	if t.blockKind != kind {
		t.closeBlock()
		t.index++
		t.blockKind = kind
		block := map[string]any{"type": "text", "text": ""}
		if kind != "text" {
			block = map[string]any{"type": "thinking", "thinking": ""}
		}
		t.stream(map[string]any{"type": "content_block_start", "index": t.index, "content_block": block})
	}
	delta := map[string]any{"type": "text_delta", "text": text}
	if kind != "text" {
		delta = map[string]any{"type": "thinking_delta", "thinking": text}
	}
	t.stream(map[string]any{"type": "content_block_delta", "index": t.index, "delta": delta})
}

func (t *Translator) toolUse(id, name string, input any) {
	t.closeBlock()
	t.ensureMessage()
	t.EmitMessage(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "message": map[string]any{"id": t.msgID, "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}})
}

func (t *Translator) toolResult(u map[string]any) {
	id, _ := u["toolCallId"].(string)
	if id == "" || t.finishedTools[id] {
		return
	}
	t.finishedTools[id] = true
	t.EmitMessage(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{"role": "user", "content": []any{map[string]any{
		"type": "tool_result", "tool_use_id": id, "content": ToolResultText(u), "is_error": u["status"] == "failed",
	}}}})
}

// SetReplaying marks a session load (the transcript replays as updates).
func (t *Translator) SetReplaying(v bool) { t.replaying = v }

func textOf(u map[string]any) (string, bool) {
	c := obj(u["content"])
	if c == nil || c["type"] != "text" {
		return "", false
	}
	s, _ := c["text"].(string)
	return s, true
}

// Update handles one session/update.
func (t *Translator) Update(u map[string]any) {
	if u == nil {
		return
	}
	switch u["sessionUpdate"] {
	case "agent_message_chunk":
		if s, ok := textOf(u); ok {
			t.chunk("text", s)
		}
	case "agent_thought_chunk":
		if s, ok := textOf(u); ok {
			t.chunk("thinking", s)
		}
	case "user_message_chunk":
		// Live turns echo the prompt the chat already shows; only a replayed session needs it
		if s, ok := textOf(u); ok && t.replaying {
			t.EndTurn()
			t.Emit(map[string]any{"type": "user_message", "text": s})
		}
	case "tool_call":
		name, input := NormalizeTool(u)
		id, _ := u["toolCallId"].(string)
		t.toolUse(id, name, input)
		if u["status"] == "completed" || u["status"] == "failed" {
			t.toolResult(u)
		}
	case "tool_call_update":
		if u["rawInput"] != nil || u["title"] != nil || u["kind"] != nil || u["locations"] != nil {
			name, input := NormalizeTool(u)
			id, _ := u["toolCallId"].(string)
			t.toolUse(id, name, input)
		}
		if u["status"] == "completed" || u["status"] == "failed" {
			t.toolResult(u)
		}
	case "plan":
		entries, _ := u["entries"].([]any)
		if t.planID == "" {
			t.planID = newID()
		}
		todos := []any{}
		for _, e := range entries {
			em := obj(e)
			content := fmt.Sprint(em["content"])
			if em["content"] == nil {
				content = ""
			}
			status, _ := em["status"].(string)
			if status != "in_progress" && status != "completed" {
				status = "pending"
			}
			todos = append(todos, map[string]any{"content": content, "activeForm": content, "status": status})
		}
		t.toolUse(t.planID, "TodoWrite", map[string]any{"todos": todos})
	case "available_commands_update":
		cmds := []any{}
		list, _ := u["availableCommands"].([]any)
		for _, c := range list {
			cm := obj(c)
			hint := ""
			if in := obj(cm["input"]); in != nil {
				hint, _ = in["hint"].(string)
			}
			name, _ := cm["name"].(string)
			desc, _ := cm["description"].(string)
			cmds = append(cmds, map[string]any{"name": name, "description": desc, "argumentHint": hint})
		}
		t.Emit(map[string]any{"type": "capabilities", "commands": cmds, "models": []any{}})
	case "current_mode_update":
		t.EmitMessage(map[string]any{"type": "system", "subtype": "init", "permissionMode": u["currentModeId"]})
	case "config_option_update":
		t.Config(map[string]any{"configOptions": u["configOptions"]}, nil)
	}
}

// Config reports models / modes / applied settings after start or a config change.
func (t *Translator) Config(result map[string]any, extra map[string]any) Config {
	cfg := ReadConfig(result)
	init := map[string]any{"type": "system", "subtype": "init"}
	for k, v := range extra {
		init[k] = v
	}
	if cfg.Model != "" {
		init["model"] = cfg.Model
	}
	if cfg.Mode != "" {
		init["permissionMode"] = cfg.Mode
	}
	t.EmitMessage(init)
	if len(cfg.Models) > 0 || len(cfg.Modes) > 0 {
		t.Emit(map[string]any{"type": "capabilities", "commands": []any{}, "models": cfg.Models, "modes": cfg.Modes})
	}
	applied := map[string]any{"type": "applied_settings", "model": nil, "effort": nil}
	if cfg.Model != "" {
		applied["model"] = cfg.Model
	}
	if cfg.Effort != "" {
		applied["effort"] = cfg.Effort
	}
	t.Emit(applied)
	return cfg
}

// EndTurn closes the streamed message; the next chunk starts a new one.
func (t *Translator) EndTurn() {
	t.closeBlock()
	t.msgID = ""
	t.index = -1
	t.planID = ""
}

// Package ipc is the channel router between the page and the Go services: every handler runs
// inside recover, and a failure goes to the system log with its channel and arguments before
// reaching the page (its promise rejects).
package ipc

import (
	"encoding/json"
	"fmt"
	"strings"

	"yanote/internal/logsvc"
)

// Args are a call's arguments, still as JSON.
type Args []json.RawMessage

func (a Args) raw(i int) json.RawMessage {
	if i < len(a) {
		return a[i]
	}
	return nil
}

// Present reports whether argument i was given (and is not null/undefined).
func (a Args) Present(i int) bool {
	r := a.raw(i)
	return len(r) > 0 && string(r) != "null"
}

// Str is argument i as a string ("" when missing or not a string).
func (a Args) Str(i int) string {
	var s string
	if r := a.raw(i); r != nil {
		_ = json.Unmarshal(r, &s)
	}
	return s
}

// StrPtr is argument i as a string, nil when missing/null.
func (a Args) StrPtr(i int) *string {
	r := a.raw(i)
	if len(r) == 0 || string(r) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(r, &s) != nil {
		return nil
	}
	return &s
}

// Float is argument i as a number.
func (a Args) Float(i int) float64 {
	var f float64
	if r := a.raw(i); r != nil {
		_ = json.Unmarshal(r, &f)
	}
	return f
}

// Int is argument i as an integer.
func (a Args) Int(i int) int { return int(a.Float(i)) }

// Bool is argument i === true.
func (a Args) Bool(i int) bool {
	var b bool
	if r := a.raw(i); r != nil {
		_ = json.Unmarshal(r, &b)
	}
	return b
}

// Decode unmarshals argument i into v (false when missing or malformed).
func (a Args) Decode(i int, v any) bool {
	r := a.raw(i)
	if len(r) == 0 || string(r) == "null" {
		return false
	}
	return json.Unmarshal(r, v) == nil
}

// Handler runs one channel.
type Handler func(a Args) (any, error)

// Router maps channels to handlers.
type Router struct {
	handlers map[string]Handler
	log      logsvc.Logger
}

// NewRouter creates an empty router.
func NewRouter() *Router {
	return &Router{handlers: map[string]Handler{}, log: logsvc.Get("main:ipc")}
}

// Handle registers a channel.
func (r *Router) Handle(channel string, h Handler) { r.handlers[channel] = h }

// On registers a fire-and-forget channel (failures are logged and swallowed).
func (r *Router) On(channel string, fn func(a Args)) {
	r.handlers[channel] = func(a Args) (any, error) {
		fn(a)
		return nil, nil
	}
}

// Channels lists the registered channels.
func (r *Router) Channels() []string {
	out := make([]string, 0, len(r.handlers))
	for k := range r.handlers {
		out = append(out, k)
	}
	return out
}

// SummarizeArgs shortens arguments for the log (no file contents or images).
func SummarizeArgs(a Args) []any {
	out := make([]any, 0, len(a))
	for _, raw := range a {
		s := string(raw)
		var str string
		if json.Unmarshal(raw, &str) == nil {
			if len(str) > 200 {
				out = append(out, fmt.Sprintf("%s… (%d chars)", str[:200], len(str)))
			} else {
				out = append(out, str)
			}
			continue
		}
		if len(s) > 300 {
			out = append(out, s[:300]+"…")
		} else {
			out = append(out, json.RawMessage(raw))
		}
	}
	return out
}

// Invoke runs a channel.
func (r *Router) Invoke(channel string, a Args) (result any, err error) {
	h := r.handlers[channel]
	if h == nil {
		r.log.Error(fmt.Sprintf("IPC channel %q is not handled", channel), nil, nil)
		return nil, fmt.Errorf("No handler registered for '%s'", channel)
	}
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Panic(fmt.Sprintf("IPC handler %q failed", channel), rec, logsvc.Ctx{"channel": channel, "args": SummarizeArgs(a)})
			result, err = nil, fmt.Errorf("Error interno en %s", channel)
		}
	}()
	result, err = h(a)
	if err != nil && !strings.HasPrefix(channel, "log:") {
		r.log.Error(fmt.Sprintf("IPC handler %q failed", channel), err, logsvc.Ctx{"channel": channel, "args": SummarizeArgs(a)})
	}
	return result, err
}

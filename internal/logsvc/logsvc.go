// Package logsvc is the system log: one text file (yanote.log in the app's logs folder) every
// layer writes its failures to, so a bug report can say what failed, where (scope) and why.
//
// Line format:
//
//	2026-11-13T06:30:00.000Z [ERROR] [main:fs:readFile] No such file  {"filePath":"C:\\a.md"}
//	    stack...
//
// The file rotates to yanote.old.log past maxBytes. Logging never panics: if the disk write
// fails it falls back to stderr.
package logsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxBytes = 2 * 1024 * 1024
	maxText         = 4000
)

var levels = map[string]bool{"error": true, "warn": true, "info": true}

// Service writes entries to one log file.
type Service struct {
	FilePath string
	oldPath  string
	dir      string
	maxBytes int64
	now      func() time.Time
	mu       sync.Mutex
}

// New creates a log service writing to dir/yanote.log.
func New(dir string) *Service {
	file := filepath.Join(dir, "yanote.log")
	return &Service{FilePath: file, oldPath: filepath.Join(dir, "yanote.old.log"), dir: dir, maxBytes: defaultMaxBytes, now: time.Now}
}

func clip(s string) string {
	if len(s) > maxText {
		return s[:maxText]
	}
	return s
}

// FormatEntry renders one entry (multi-line when there is a stack).
func FormatEntry(t time.Time, level, scope, message, stack string, context any) string {
	defer func() { _ = recover() }()
	ctx := ""
	if context != nil {
		if b, err := json.Marshal(context); err == nil && string(b) != "{}" && string(b) != "null" {
			ctx = "  " + string(b)
		}
	}
	if scope == "" {
		scope = "app"
	}
	trace := ""
	if stack != "" {
		trace = "\n    " + strings.ReplaceAll(clip(stack), "\n", "\n    ")
	}
	return fmt.Sprintf("%s [%s] [%s] %s%s%s\n", t.UTC().Format("2006-01-02T15:04:05.000Z"), strings.ToUpper(level), scope, clip(message), ctx, trace)
}

func (s *Service) rotateIfNeeded() {
	if info, err := os.Stat(s.FilePath); err == nil && info.Size() > s.maxBytes {
		if err := os.Rename(s.FilePath, s.oldPath); err != nil {
			fmt.Fprintln(os.Stderr, "[log] rotate failed:", err)
		}
	}
}

func (s *Service) append(level, scope, message, stack string, context any) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(os.Stderr, "[log] write panicked:", r, "| original:", scope, message)
		}
	}()
	if !levels[level] {
		level = "error"
	}
	line := FormatEntry(s.now(), level, scope, message, stack, context)
	fmt.Fprint(os.Stderr, line)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "[log] mkdir failed:", err)
		return
	}
	s.rotateIfNeeded()
	f, err := os.OpenFile(s.FilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[log] write failed:", err, "| original:", scope, message)
		return
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		fmt.Fprintln(os.Stderr, "[log] write failed:", err)
	}
}

// Write logs one entry; err (optional) adds its message, context is any JSON-able detail.
func (s *Service) Write(level, scope, message string, err error, context any) {
	msg := message
	if err != nil {
		if msg != "" {
			msg += ": " + err.Error()
		} else {
			msg = err.Error()
		}
	}
	s.append(level, scope, msg, "", context)
}

// RendererEntry is what the page sends through log:write (untrusted shape).
type RendererEntry struct {
	Level   string         `json:"level"`
	Scope   string         `json:"scope"`
	Message string         `json:"message"`
	Stack   string         `json:"stack"`
	Context map[string]any `json:"context"`
}

// WriteFromRenderer stores an entry sent by the page (capped sizes, known fields only).
func (s *Service) WriteFromRenderer(e *RendererEntry) bool {
	if e == nil {
		return false
	}
	level := e.Level
	if !levels[level] {
		level = "error"
	}
	scope := e.Scope
	if scope == "" {
		scope = "app"
	}
	if len(scope) > 120 {
		scope = scope[:120]
	}
	var ctx any
	if len(e.Context) > 0 {
		ctx = e.Context
	}
	s.append(level, "renderer:"+scope, clip(e.Message), e.Stack, ctx)
	return true
}

// Logger is bound to one scope ("main:ipc", "terminalService"…).
type Logger struct {
	scope string
}

var (
	sharedMu sync.RWMutex
	shared   *Service
)

// Configure creates the app-wide log (main, at startup).
func Configure(dir string) *Service {
	s := New(dir)
	sharedMu.Lock()
	shared = s
	sharedMu.Unlock()
	return s
}

// Get returns a logger for one module. Before Configure entries only go to stderr.
func Get(scope string) Logger { return Logger{scope: scope} }

func (l Logger) emit(level, message string, err error, context any) {
	sharedMu.RLock()
	s := shared
	sharedMu.RUnlock()
	if s != nil {
		s.Write(level, l.scope, message, err, context)
		return
	}
	if os.Getenv("YANOTE_QUIET_LOG") != "" {
		return
	}
	fmt.Fprintf(os.Stderr, "[%s] %s %v %v\n", l.scope, message, err, context)
}

func (l Logger) Error(message string, err error, context any) { l.emit("error", message, err, context) }
func (l Logger) Warn(message string, err error, context any)  { l.emit("warn", message, err, context) }
func (l Logger) Info(message string, context any)             { l.emit("info", message, nil, context) }

// Panic logs a recovered panic with its stack.
func (l Logger) Panic(message string, r any, context any) {
	sharedMu.RLock()
	s := shared
	sharedMu.RUnlock()
	msg := fmt.Sprintf("%s: panic: %v", message, r)
	if s != nil {
		s.append("error", l.scope, msg, string(debug.Stack()), context)
		return
	}
	fmt.Fprintln(os.Stderr, msg)
}

// IsNotFound reports "not there" errors (missing file/folder): an answer, not a failure.
func IsNotFound(err error) bool {
	return err != nil && (errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "not a directory"))
}

// Ctx is a shorthand for log context maps.
type Ctx = map[string]any

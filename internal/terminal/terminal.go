// Package terminal runs the integrated terminals (PowerShell / CMD) on Windows pseudo consoles
// (ConPTY), keyed by tab id.
package terminal

import (
	"context"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/UserExistsError/conpty"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("terminalService")

var shells = map[string]string{
	"powershell": "powershell.exe -NoLogo",
	"cmd":        "cmd.exe",
}

// ResolveShell is the command line of a shell kind (PowerShell by default).
func ResolveShell(kind string) string {
	if s, ok := shells[kind]; ok {
		return s
	}
	return shells["powershell"]
}

// Event is what term:event sends: { id, type: 'data', data } or { id, type: 'exit', exitCode }.
type Event struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

// Options is term:create's argument.
type Options struct {
	ID             string `json:"id"`
	Shell          string `json:"shell"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	Cwd            string `json:"cwd"`
	InitialCommand string `json:"initialCommand"`
}

// Result is term:create's answer.
type Result struct {
	Success bool   `json:"success"`
	Reused  bool   `json:"reused,omitempty"`
	Error   string `json:"error,omitempty"`
}

type session struct {
	pty *conpty.ConPty
	mu  sync.Mutex
}

// Service manages the pseudo terminals.
type Service struct {
	mu       sync.Mutex
	sessions map[string]*session
}

// New creates the terminal service.
func New() *Service { return &Service{sessions: map[string]*session{}} }

// Create starts a terminal for opts.ID (reused when it already exists).
func (s *Service) Create(opts Options, fallbackCwd string, emit func(Event)) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("terminal create", r, logsvc.Ctx{"id": opts.ID})
			res = Result{Error: "Error interno al abrir la terminal"}
		}
	}()
	if opts.ID == "" {
		return Result{Error: "Falta el identificador de la terminal"}
	}
	s.mu.Lock()
	if _, ok := s.sessions[opts.ID]; ok {
		s.mu.Unlock()
		return Result{Success: true, Reused: true}
	}
	s.mu.Unlock()
	cols, rows := opts.Cols, opts.Rows
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}
	env := envpath.WithFreshPath(envpath.Current())
	env.Set("TERM", "xterm-256color")
	pty, err := conpty.Start(ResolveShell(opts.Shell),
		conpty.ConPtyDimensions(cols, rows),
		conpty.ConPtyWorkDir(envpath.ResolveCwd(opts.Cwd, fallbackCwd)),
		conpty.ConPtyEnv(env.List()))
	if err != nil {
		log.Error("terminal could not start", err, logsvc.Ctx{"id": opts.ID, "shell": opts.Shell})
		return Result{Error: err.Error()}
	}
	sess := &session{pty: pty}
	s.mu.Lock()
	s.sessions[opts.ID] = sess
	s.mu.Unlock()
	isCurrent := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sessions[opts.ID] == sess
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("terminal read loop", r, logsvc.Ctx{"id": opts.ID})
			}
		}()
		buf := make([]byte, 32*1024)
		var pending []byte
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				data := append(pending, buf[:n]...)
				// Hold back an incomplete UTF-8 sequence until the rest arrives
				cut := len(data)
				for i := len(data) - 1; i >= 0 && i >= len(data)-3; i-- {
					if utf8.RuneStart(data[i]) {
						if !utf8.FullRune(data[i:]) {
							cut = i
						}
						break
					}
				}
				pending = append([]byte(nil), data[cut:]...)
				if cut > 0 && isCurrent() {
					emit(Event{ID: opts.ID, Type: "data", Data: strings.ToValidUTF8(string(data[:cut]), "�")})
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("terminal wait", r, logsvc.Ctx{"id": opts.ID})
			}
		}()
		code, err := pty.Wait(context.Background())
		// Killed from the tab: its handles are already closed, nothing to report
		if !isCurrent() {
			return
		}
		if err != nil {
			log.Warn("terminal wait failed", err, logsvc.Ctx{"id": opts.ID})
		}
		s.mu.Lock()
		delete(s.sessions, opts.ID)
		s.mu.Unlock()
		if cerr := pty.Close(); cerr != nil {
			log.Warn("terminal close failed", cerr, logsvc.Ctx{"id": opts.ID})
		}
		exit := int(code)
		emit(Event{ID: opts.ID, Type: "exit", ExitCode: &exit})
	}()

	// e.g. `claude auth login` for the chat's sign-in button; typed as if the user ran it
	if cmd := strings.TrimSpace(opts.InitialCommand); cmd != "" {
		cmd = strings.Join(strings.FieldsFunc(cmd, func(r rune) bool { return r == '\r' || r == '\n' }), " ")
		s.Write(opts.ID, strings.TrimSpace(cmd)+"\r")
	}
	return Result{Success: true}
}

func (s *Service) get(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// Write sends keystrokes to a terminal.
func (s *Service) Write(id, data string) {
	sess := s.get(id)
	if sess == nil {
		return
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if _, err := sess.pty.Write([]byte(data)); err != nil {
		log.Warn("terminal write failed", err, logsvc.Ctx{"id": id})
	}
}

// Resize changes a terminal's size.
func (s *Service) Resize(id string, cols, rows int) {
	sess := s.get(id)
	if sess == nil || cols <= 1 || rows <= 1 {
		return
	}
	if err := sess.pty.Resize(cols, rows); err != nil {
		log.Warn("terminal resize failed", err, logsvc.Ctx{"id": id, "cols": cols, "rows": rows})
	}
}

// Kill closes a terminal.
func (s *Service) Kill(id string) bool {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	if err := sess.pty.Close(); err != nil {
		log.Warn("terminal kill failed", err, logsvc.Ctx{"id": id})
	}
	return true
}

// KillAll closes every terminal.
func (s *Service) KillAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Kill(id)
	}
}

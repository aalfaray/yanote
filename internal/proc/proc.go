// Package proc runs CLI child processes that speak newline-delimited JSON on stdio
// (Claude Code stream-json, Antigravity ACP, Codex exec --json).
package proc

import (
	"bufio"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("proc")

// Process is a running child with line-oriented stdout and serialized stdin writes.
type Process struct {
	Cmd   *exec.Cmd
	stdin io.WriteCloser
	wmu   sync.Mutex
	done  chan struct{}
	err   error
	once  sync.Once
}

// Options configure Start.
type Options struct {
	Exe      string
	Args     []string
	Env      envpath.Env
	Cwd      string
	OnLine   func(line []byte) // each stdout line (without the newline)
	OnStderr func(line string) // each stderr line
	OnExit   func(code int, err error)
}

// Start launches the process and its readers.
func Start(o Options) (*Process, error) {
	cmd := exec.Command(o.Exe, o.Args...)
	cmd.Dir = o.Cwd
	if o.Env != nil {
		cmd.Env = o.Env.List()
	}
	envpath.HideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{Cmd: cmd, stdin: stdin, done: make(chan struct{})}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Panic("stdout reader", r, logsvc.Ctx{"exe": o.Exe})
			}
		}()
		r := bufio.NewReaderSize(stdout, 1024*1024)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				trimmed := trimEOL(line)
				if len(trimmed) > 0 && o.OnLine != nil {
					o.OnLine(trimmed)
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer readers.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Panic("stderr reader", r, logsvc.Ctx{"exe": o.Exe})
			}
		}()
		s := bufio.NewScanner(stderr)
		s.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for s.Scan() {
			if o.OnStderr != nil {
				o.OnStderr(s.Text())
			}
		}
	}()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("process wait", r, logsvc.Ctx{"exe": o.Exe})
			}
		}()
		readers.Wait()
		err := cmd.Wait()
		p.err = err
		close(p.done)
		code := 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		if o.OnExit != nil {
			o.OnExit(code, err)
		}
	}()
	return p, nil
}

func trimEOL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// WriteLine writes one line to stdin (thread-safe). False when stdin is closed.
func (p *Process) WriteLine(b []byte) bool {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.stdin == nil {
		return false
	}
	if _, err := p.stdin.Write(append(b, '\n')); err != nil {
		return false
	}
	return true
}

// Write writes raw bytes to stdin (thread-safe).
func (p *Process) Write(b []byte) bool {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.stdin == nil {
		return false
	}
	_, err := p.stdin.Write(b)
	return err == nil
}

// CloseStdin ends the input (CLIs exit when their input ends).
func (p *Process) CloseStdin() {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.stdin != nil {
		if err := p.stdin.Close(); err != nil {
			log.Warn("closing stdin failed", err, nil)
		}
		p.stdin = nil
	}
}

// Done is closed when the process has exited.
func (p *Process) Done() <-chan struct{} { return p.done }

// Stop closes stdin, waits briefly, then kills the whole process tree.
func (p *Process) Stop(grace time.Duration) {
	p.once.Do(func() {
		p.CloseStdin()
		select {
		case <-p.done:
			return
		case <-time.After(grace):
		}
		KillTree(p.Cmd)
	})
}

// KillTree kills a process and its children (tools Claude Code started, MCP servers…).
func KillTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	kill := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	envpath.HideWindow(kill)
	if err := kill.Run(); err != nil {
		if err2 := cmd.Process.Kill(); err2 != nil {
			log.Warn("kill failed", err2, logsvc.Ctx{"pid": cmd.Process.Pid})
		}
	}
}

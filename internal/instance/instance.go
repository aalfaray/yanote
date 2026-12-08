// Package instance lets several yanote windows run side by side (one per project). Each running
// window holds a numbered slot: slot 0 keeps the session in app-config.json as always, the others
// in sessions/slot-N.json, so each window reopens its own tabs and drafts. A slot is held by an
// exclusive open of its lock file, which Windows releases when the process ends (even a crash).
// Each window also listens on a localhost port so a notification click can bring its tab back.
package instance

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("instance")

const maxSlots = 32

// Slot is this window's place among the running windows.
type Slot struct {
	N      int
	dir    string
	handle windows.Handle
	ln     net.Listener
}

func lockPath(dir string, n int) string { return filepath.Join(dir, fmt.Sprintf("slot-%d.lock", n)) }
func portPath(dir string, n int) string { return filepath.Join(dir, fmt.Sprintf("slot-%d.port", n)) }

// SessionFile is where a slot above 0 keeps its tabs ("" for slot 0: app-config.json).
func SessionFile(dataDir string, n int) string {
	if n == 0 {
		return ""
	}
	return filepath.Join(dataDir, "sessions", fmt.Sprintf("slot-%d.json", n))
}

func lockDir(dataDir string) string { return filepath.Join(dataDir, "instances") }

// tryLock opens the lock file with no sharing: it fails while another window holds it.
func tryLock(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// Acquire takes the lowest free slot.
func Acquire(dataDir string) (*Slot, error) {
	dir := lockDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for n := 0; n < maxSlots; n++ {
		h, err := tryLock(lockPath(dir, n))
		if err == nil {
			return &Slot{N: n, dir: dir, handle: h}, nil
		}
	}
	return nil, errors.New("demasiadas ventanas de yanote abiertas")
}

// Listen accepts "focus <tabId>" requests from a launched notification click.
func (s *Slot) Listen(onFocus func(tabID string)) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Warn("focus listener not started", err, nil)
		return
	}
	s.ln = ln
	port := ln.Addr().(*net.TCPAddr).Port
	if err := os.WriteFile(portPath(s.dir, s.N), []byte(strconv.Itoa(port)), 0o644); err != nil {
		log.Warn("focus port not written", err, nil)
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("focus listener", r, nil)
			}
		}()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			line, _ := bufio.NewReader(c).ReadString('\n')
			_ = c.Close()
			if tab, ok := strings.CutPrefix(strings.TrimSpace(line), "focus "); ok {
				onFocus(tab)
			}
		}
	}()
}

// Release frees the slot (the OS does it anyway when the process ends).
func (s *Slot) Release() {
	if s.ln != nil {
		_ = s.ln.Close()
	}
	_ = os.Remove(portPath(s.dir, s.N))
	if s.handle != 0 {
		_ = windows.CloseHandle(s.handle)
	}
}

// Forward hands a focus request to the window holding slot n. False when none answers.
func Forward(dataDir string, n int, tabID string) bool {
	b, err := os.ReadFile(portPath(lockDir(dataDir), n))
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimSpace(string(b)), time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = fmt.Fprintf(c, "focus %s\n", tabID)
	return err == nil
}

// Package filetree is the file explorer backend: one folder level at a time (folders first, in
// natural order), a recursive watcher that reports which folders changed, and git status colors.
package filetree

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rjeczalik/notify"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("fileTreeService")

var hidden = map[string]bool{".git": true}

// Entry is one row of the explorer.
type Entry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

// ListResult is tree:list's answer.
type ListResult struct {
	Success bool    `json:"success"`
	Error   string  `json:"error,omitempty"`
	Entries []Entry `json:"entries"`
}

// NaturalLess compares names case-insensitively with numbers by value ("file2" < "file10").
func NaturalLess(a, b string) bool {
	if c := naturalCompare(a, b); c != 0 {
		return c < 0
	}
	return a < b
}

func naturalCompare(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	i, j := 0, 0
	for i < len(ra) && j < len(rb) {
		ca, cb := ra[i], rb[j]
		if unicode.IsDigit(ca) && unicode.IsDigit(cb) {
			si := i
			for i < len(ra) && unicode.IsDigit(ra[i]) {
				i++
			}
			sj := j
			for j < len(rb) && unicode.IsDigit(rb[j]) {
				j++
			}
			na := strings.TrimLeft(string(ra[si:i]), "0")
			nb := strings.TrimLeft(string(rb[sj:j]), "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			continue
		}
		la, lb := baseRune(ca), baseRune(cb)
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	switch {
	case len(ra)-i < len(rb)-j:
		return -1
	case len(ra)-i > len(rb)-j:
		return 1
	}
	return 0
}

// baseRune folds case and the common Spanish accents ("base" sensitivity).
func baseRune(r rune) rune {
	r = unicode.ToLower(r)
	switch r {
	case 'á', 'à', 'ä', 'â':
		return 'a'
	case 'é', 'è', 'ë', 'ê':
		return 'e'
	case 'í', 'ì', 'ï', 'î':
		return 'i'
	case 'ó', 'ò', 'ö', 'ô':
		return 'o'
	case 'ú', 'ù', 'ü', 'û':
		return 'u'
	case 'ñ':
		return 'n'
	}
	return r
}

// ListDir lists one folder level.
func ListDir(dir string) ListResult {
	if dir == "" {
		return ListResult{Error: "Ruta no válida", Entries: []Entry{}}
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		log.Warn("listing folder failed", err, logsvc.Ctx{"dir": dir})
		code := "Error"
		switch {
		case logsvc.IsNotFound(err):
			code = "ENOENT"
		case os.IsPermission(err):
			code = "EPERM"
		default:
			code = err.Error()
		}
		return ListResult{Error: code, Entries: []Entry{}}
	}
	entries := []Entry{}
	for _, it := range items {
		if hidden[it.Name()] {
			continue
		}
		full := filepath.Join(dir, it.Name())
		isDir := it.IsDir()
		// Symlinks / junctions: follow them to know whether they open like a folder
		if !isDir && it.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(full); err == nil {
				isDir = info.IsDir()
			}
		}
		if !isDir && it.Type()&os.ModeIrregular != 0 {
			// Windows junctions show as irregular files
			if info, err := os.Stat(full); err == nil {
				isDir = info.IsDir()
			}
		}
		entries = append(entries, Entry{Name: it.Name(), Path: full, IsDir: isDir})
	}
	sortEntries(entries)
	return ListResult{Success: true, Entries: entries}
}

func sortEntries(e []Entry) {
	less := func(a, b Entry) bool {
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return NaturalLess(a.Name, b.Name)
	}
	// insertion-stable sort via sort.SliceStable equivalent
	for i := 1; i < len(e); i++ {
		for j := i; j > 0 && less(e[j], e[j-1]); j-- {
			e[j], e[j-1] = e[j-1], e[j]
		}
	}
}

// ParseGitStatus turns `git status --porcelain=v1 -z` into { absolutePath: code }.
func ParseGitStatus(output, topLevel string) map[string]string {
	status := map[string]string{}
	parts := strings.Split(output, "\x00")
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		rel := entry[3:]
		if x == 'R' || x == 'C' {
			i++
		}
		var code string
		switch {
		case x == '?' && y == '?':
			code = "?"
		case x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D'):
			code = "U"
		case x == 'D' || y == 'D':
			code = "D"
		case x == 'A':
			code = "A"
		case x == 'R' || x == 'C':
			code = "R"
		default:
			code = "M"
		}
		abs := filepath.Join(topLevel, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
		status[abs] = code
	}
	return status
}

// Run executes a program and returns its stdout, or ok=false on failure/timeout.
func Run(name string, args []string, cwd string, timeout time.Duration) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = cwd
	envpath.HideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return out.String(), true
}

// GitResult is tree:gitStatus's answer.
type GitResult struct {
	Success bool              `json:"success"`
	Repo    bool              `json:"repo"`
	Root    string            `json:"root,omitempty"`
	Branch  *string           `json:"branch,omitempty"`
	Status  map[string]string `json:"status"`
}

// GitStatus reads the git status of the repository containing dir.
func GitStatus(dir string) GitResult {
	if dir == "" {
		return GitResult{Status: map[string]string{}}
	}
	top, ok := Run("git", []string{"rev-parse", "--show-toplevel"}, dir, 8*time.Second)
	if !ok || strings.TrimSpace(top) == "" {
		return GitResult{Success: true, Status: map[string]string{}}
	}
	topLevel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(top)))
	out, ok := Run("git", []string{"status", "--porcelain=v1", "-z", "--untracked-files=all"}, topLevel, 8*time.Second)
	if !ok {
		return GitResult{Repo: true, Root: topLevel, Status: map[string]string{}}
	}
	res := GitResult{Success: true, Repo: true, Root: topLevel, Status: ParseGitStatus(out, topLevel)}
	if branch, ok := Run("git", []string{"rev-parse", "--abbrev-ref", "HEAD"}, topLevel, 8*time.Second); ok {
		b := strings.TrimSpace(branch)
		res.Branch = &b
	}
	return res
}

// Change is what tree:changed sends: folders whose listing may have changed.
type Change struct {
	Root string   `json:"root"`
	Dirs []string `json:"dirs"`
	Git  bool     `json:"git"`
}

type watch struct {
	root   string
	events chan notify.EventInfo
	stop   chan struct{}
}

// Watcher keeps one recursive watcher per key (the window): a new root replaces the old one.
type Watcher struct {
	mu      sync.Mutex
	watches map[string]*watch
	Delay   time.Duration
}

// NewWatcher creates a watcher batching changes every 150 ms.
func NewWatcher() *Watcher {
	return &Watcher{watches: map[string]*watch{}, Delay: 150 * time.Millisecond}
}

// WatchResult is tree:watch's answer.
type WatchResult struct {
	Success bool   `json:"success"`
	Reused  bool   `json:"reused,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Watch starts watching root for key; emit receives batched changes.
func (w *Watcher) Watch(key, root string, emit func(Change)) WatchResult {
	if root == "" {
		return WatchResult{Error: "Ruta no válida"}
	}
	w.mu.Lock()
	if cur, ok := w.watches[key]; ok && cur.root == root {
		w.mu.Unlock()
		return WatchResult{Success: true, Reused: true}
	}
	w.mu.Unlock()
	w.Unwatch(key)

	wt := &watch{root: root, events: make(chan notify.EventInfo, 512), stop: make(chan struct{})}
	if err := notify.Watch(filepath.Join(root, "..."), wt.events, notify.All); err != nil {
		log.Warn("watching folder failed", err, logsvc.Ctx{"root": root})
		return WatchResult{Error: err.Error()}
	}
	w.mu.Lock()
	w.watches[key] = wt
	w.mu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("watcher loop", r, logsvc.Ctx{"root": root})
			}
		}()
		dirs := map[string]bool{}
		git := false
		var timer <-chan time.Time
		for {
			select {
			case <-wt.stop:
				return
			case ev := <-wt.events:
				p := ev.Path()
				rel, err := filepath.Rel(root, p)
				if err != nil {
					rel = ""
				}
				segments := strings.Split(filepath.ToSlash(rel), "/")
				if len(segments) > 0 && segments[0] == ".git" {
					git = true
				} else {
					if rel == "" || rel == "." {
						dirs[root] = true
					} else {
						dirs[filepath.Dir(p)] = true
					}
					git = true
				}
				if timer == nil {
					timer = time.After(w.Delay)
				}
			case <-timer:
				timer = nil
				list := make([]string, 0, len(dirs))
				for d := range dirs {
					list = append(list, d)
				}
				dirs = map[string]bool{}
				g := git
				git = false
				w.mu.Lock()
				current := w.watches[key] == wt
				w.mu.Unlock()
				if current {
					emit(Change{Root: root, Dirs: list, Git: g})
				}
			}
		}
	}()
	return WatchResult{Success: true}
}

// Unwatch stops the watcher of key.
func (w *Watcher) Unwatch(key string) bool {
	w.mu.Lock()
	cur, ok := w.watches[key]
	if ok {
		delete(w.watches, key)
	}
	w.mu.Unlock()
	if !ok {
		return false
	}
	notify.Stop(cur.events)
	close(cur.stop)
	return true
}

// UnwatchAll stops every watcher.
func (w *Watcher) UnwatchAll() {
	w.mu.Lock()
	keys := make([]string, 0, len(w.watches))
	for k := range w.watches {
		keys = append(keys, k)
	}
	w.mu.Unlock()
	for _, k := range keys {
		w.Unwatch(k)
	}
}

// InstallInfo is claude:installInfo's answer.
type InstallInfo struct {
	Used    *string `json:"used"`
	Source  *string `json:"source"`
	User    *string `json:"user"`
	Bundled *string `json:"bundled"`
	Version *string `json:"version"`
}

func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ClaudeInstallInfo reports which Claude Code yanote runs and its version.
func ClaudeInstallInfo(user, bundled string) InstallInfo {
	used := user
	source := ""
	if user != "" {
		source = "user"
	} else if bundled != "" {
		used = bundled
		source = "bundled"
	}
	info := InstallInfo{Used: ptr(used), Source: ptr(source), User: ptr(user), Bundled: ptr(bundled)}
	if used != "" {
		if out, ok := Run(used, []string{"--version"}, "", 8*time.Second); ok {
			line := strings.Split(strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n"), "\n")[0]
			info.Version = ptr(line)
		}
	}
	return info
}

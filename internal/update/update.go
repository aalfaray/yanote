// Package update checks GitHub releases for a newer yanote.
//   - Installed copy: downloads the new installer (per user, no admin) and runs it silently,
//     then the installer starts yanote again.
//   - Portable copy: can't replace itself, so it opens the download page.
//   - Development: disabled.
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("updateService")

const (
	ReleasesAPI  = "https://api.github.com/repos/aalfaray/yanote/releases/latest"
	ReleasesPage = "https://github.com/aalfaray/yanote/releases/latest"
)

// CompareVersions is 1 if a > b, -1 if a < b, 0 if equal ("v1.2.0", "1.10.0-beta").
func CompareVersions(a, b string) int {
	parts := func(v string) []int {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
		v = strings.SplitN(v, "-", 2)[0]
		out := []int{}
		for _, p := range strings.Split(v, ".") {
			n, _ := strconv.Atoi(p)
			out = append(out, n)
		}
		return out
	}
	pa, pb := parts(a), parts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

var (
	reBr   = regexp.MustCompile(`(?i)<br\s*/?>`)
	reEnd  = regexp.MustCompile(`(?i)</(p|li|h\d)>`)
	reLi   = regexp.MustCompile(`(?i)<li[^>]*>`)
	reTag  = regexp.MustCompile(`<[^>]+>`)
	reGaps = regexp.MustCompile(`\n{3,}`)
)

// NotesToText turns release notes (HTML or Markdown) into plain text.
func NotesToText(raw string) string {
	s := reBr.ReplaceAllString(raw, "\n")
	s = reEnd.ReplaceAllString(s, "\n")
	s = reLi.ReplaceAllString(s, "• ")
	s = reTag.ReplaceAllString(s, "")
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'")
	s = r.Replace(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reGaps.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// Release is the latest GitHub release.
type Release struct {
	Version   string
	Notes     string
	URL       string
	Installer string // download URL of the Setup .exe
	Size      int64
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

var client = &http.Client{Timeout: 30 * time.Second}

// FetchLatest reads the latest release from the GitHub API.
func FetchLatest() (*Release, error) {
	req, err := http.NewRequest("GET", ReleasesAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "yanote-app")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub respondió %d", res.StatusCode)
	}
	var data ghRelease
	if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
		return nil, err
	}
	rel := &Release{Version: strings.TrimPrefix(strings.TrimPrefix(data.TagName, "v"), "V"), Notes: data.Body, URL: data.HTMLURL}
	if rel.URL == "" {
		rel.URL = ReleasesPage
	}
	for _, a := range data.Assets {
		name := strings.ToLower(a.Name)
		if strings.HasSuffix(name, ".exe") && strings.Contains(name, "setup") {
			rel.Installer = a.URL
			rel.Size = a.Size
		}
	}
	return rel, nil
}

// Event is what update:event sends.
type Event map[string]any

// Service is the update flow.
type Service struct {
	Mode           string // auto | portable | disabled
	CurrentVersion string
	Fetch          func() (*Release, error)
	OpenExternal   func(url string)
	Emit           func(Event)
	Quit           func()

	mu          sync.Mutex
	available   *Release
	downloaded  string
	downloading bool
}

// CheckResult is update:check's answer.
type CheckResult struct {
	Success bool   `json:"success"`
	Mode    string `json:"mode"`
	Error   string `json:"error,omitempty"`
}

// Check looks for a newer release; background checks fail quietly.
func (s *Service) Check(manual bool) CheckResult {
	if s.Mode == "disabled" {
		if manual {
			s.Emit(Event{"type": "error", "error": "Las actualizaciones solo funcionan en la versión instalada de yanote."})
		}
		return CheckResult{Mode: s.Mode}
	}
	rel, err := s.Fetch()
	if err != nil {
		log.Warn("update check failed", err, logsvc.Ctx{"manual": manual})
		if manual {
			s.Emit(Event{"type": "error", "error": err.Error()})
		}
		return CheckResult{Mode: s.Mode, Error: err.Error()}
	}
	if rel.Version != "" && CompareVersions(rel.Version, s.CurrentVersion) > 0 {
		s.mu.Lock()
		s.available = rel
		s.mu.Unlock()
		s.Emit(Event{"type": "available", "mode": s.Mode, "currentVersion": s.CurrentVersion, "version": rel.Version, "notes": NotesToText(rel.Notes), "url": rel.URL})
	} else if manual {
		s.Emit(Event{"type": "none", "currentVersion": s.CurrentVersion})
	}
	return CheckResult{Success: true, Mode: s.Mode}
}

// AcceptResult is update:accept's answer.
type AcceptResult struct {
	Success bool   `json:"success"`
	Opened  bool   `json:"opened,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Accept downloads the installer (installed copy) or opens the download page (portable).
func (s *Service) Accept() AcceptResult {
	s.mu.Lock()
	rel := s.available
	s.mu.Unlock()
	if rel == nil {
		return AcceptResult{Error: "No hay ninguna actualización disponible"}
	}
	if s.Mode == "portable" || rel.Installer == "" {
		s.OpenExternal(rel.URL)
		return AcceptResult{Success: true, Opened: true}
	}
	if s.Mode != "auto" {
		return AcceptResult{Error: "Actualizaciones desactivadas"}
	}
	s.mu.Lock()
	if s.downloading {
		s.mu.Unlock()
		return AcceptResult{Success: true}
	}
	s.downloading = true
	s.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("update download", r, nil)
			}
			s.mu.Lock()
			s.downloading = false
			s.mu.Unlock()
		}()
		path, err := s.download(rel)
		if err != nil {
			log.Error("update download failed", err, logsvc.Ctx{"version": rel.Version})
			s.Emit(Event{"type": "error", "error": err.Error()})
			return
		}
		s.mu.Lock()
		s.downloaded = path
		s.mu.Unlock()
		s.Emit(Event{"type": "downloaded", "version": rel.Version})
	}()
	return AcceptResult{Success: true}
}

type progressWriter struct {
	total, done int64
	last        int
	emit        func(Event)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.total > 0 {
		pct := int(p.done * 100 / p.total)
		if pct != p.last {
			p.last = pct
			p.emit(Event{"type": "progress", "percent": pct, "transferred": p.done, "total": p.total})
		}
	}
	return len(b), nil
}

func (s *Service) download(rel *Release) (string, error) {
	dl := &http.Client{Timeout: 30 * time.Minute}
	req, err := http.NewRequest("GET", rel.Installer, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "yanote-app")
	res, err := dl.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("GitHub respondió %d", res.StatusCode)
	}
	dir := filepath.Join(os.TempDir(), "yanote-update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, fmt.Sprintf("yanote-Setup-%s.exe", rel.Version))
	f, err := os.Create(target + ".part")
	if err != nil {
		return "", err
	}
	total := res.ContentLength
	if total <= 0 {
		total = rel.Size
	}
	pw := &progressWriter{total: total, last: -1, emit: s.Emit}
	_, copyErr := io.Copy(io.MultiWriter(f, pw), res.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if total > 0 && pw.done != total {
		return "", errors.New("la descarga quedó incompleta")
	}
	if err := os.Rename(target+".part", target); err != nil {
		return "", err
	}
	return target, nil
}

// Install runs the downloaded installer silently (it reopens yanote) and quits.
func (s *Service) Install() bool {
	s.mu.Lock()
	path := s.downloaded
	s.mu.Unlock()
	if s.Mode != "auto" || path == "" {
		return false
	}
	cmd := exec.Command(path, "/S", "--force-run")
	if err := cmd.Start(); err != nil {
		log.Error("could not start the installer", err, logsvc.Ctx{"path": path})
		s.Emit(Event{"type": "error", "error": err.Error()})
		return false
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.Quit()
	}()
	return true
}

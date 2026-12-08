package mobile

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	qrcode "github.com/skip2/go-qrcode"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("mobileRemoteService")

const (
	DefaultPort      = 6769
	stateFile        = "mobile-remote.json"
	unusedPairingTTL = 15 * time.Minute
	maxDevices       = 10
	chunkBytes       = 48 * 1024
	rangeBytes       = 384 * 1024
	maxTextChars     = 100000
	runtimeProtocol  = 3
	minMobileVersion = 2
	maxNotes         = 3000
	maxNoteDepth     = 8
	maxNoteBytes     = 2 * 1024 * 1024
)

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".woff2": "font/woff2", ".json": "application/json",
}

const fallbackHTML = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
	`<body style="font-family:system-ui;background:#111;color:#eee;padding:48px 24px">` +
	`<h2>yanote</h2><p>Falta la página móvil. Ejecuta <code>npm run build:mobile</code> y vuelve a abrir este equipo.</p></body>`

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Address is a network address of this computer.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

var lanRe = regexp.MustCompile(`^(192\.168|10\.|172\.(1[6-9]|2\d|3[01]))`)

// LanAddresses lists the IPv4 addresses the phone can reach (LAN first, then Tailscale).
func LanAddresses() []Address {
	out := []Address{}
	ifaces, err := net.Interfaces()
	if err != nil {
		log.Warn("network interfaces unreadable", err, nil)
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil || ipnet.IP.IsLoopback() {
				continue
			}
			ip := ipnet.IP.To4().String()
			kind := "other"
			if strings.HasPrefix(ip, "100.") {
				kind = "tailscale"
			} else if lanRe.MatchString(ip) {
				kind = "lan"
			}
			out = append(out, Address{Name: iface.Name, Address: ip, Kind: kind})
		}
	}
	rank := map[string]int{"lan": 0, "tailscale": 1, "other": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Kind] < rank[out[j].Kind] })
	return out
}

// Asset is one file of the mobile page.
type Asset struct {
	Path        string `json:"path"`
	Sha256      string `json:"sha256"`
	ByteLength  int    `json:"byteLength"`
	ContentType string `json:"contentType"`
	bytes       []byte
}

// Bundle is the page the app downloads, with Orca's manifest.
type Bundle struct {
	Manifest map[string]any
	byPath   map[string]*Asset
	buildID  string
}

// BuildBundle reads the mobile page from fsys (index.html at its root).
func BuildBundle(fsys fs.FS, appVersion string) *Bundle {
	assets := []*Asset{}
	if fsys != nil {
		if _, err := fs.Stat(fsys, "index.html"); err == nil {
			err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				ct := contentTypes[strings.ToLower(path.Ext(p))]
				if ct == "" {
					return nil
				}
				b, err := fs.ReadFile(fsys, p)
				if err != nil {
					return err
				}
				assets = append(assets, &Asset{Path: p, Sha256: sha256hex(b), ByteLength: len(b), ContentType: ct, bytes: b})
				return nil
			})
			if err != nil {
				log.Warn("mobile page could not be read", err, nil)
				assets = nil
			}
		}
	}
	if len(assets) == 0 {
		b := []byte(fallbackHTML)
		assets = []*Asset{{Path: "index.html", Sha256: sha256hex(b), ByteLength: len(b), ContentType: contentTypes[".html"], bytes: b}}
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
	hashed := make([]any, len(assets))
	total := 0
	byPath := map[string]*Asset{}
	for i, a := range assets {
		hashed[i] = map[string]any{"path": a.Path, "sha256": a.Sha256, "byteLength": a.ByteLength, "contentType": a.ContentType}
		total += a.ByteLength
		byPath[a.Path] = a
	}
	// Same buildId as the JS version: sha256 of JSON.stringify(hashed) with keys in that order
	parts := make([]string, len(assets))
	for i, a := range assets {
		p, _ := json.Marshal(a.Path)
		ct, _ := json.Marshal(a.ContentType)
		parts[i] = fmt.Sprintf(`{"path":%s,"sha256":"%s","byteLength":%d,"contentType":%s}`, p, a.Sha256, a.ByteLength, ct)
	}
	buildID := sha256hex([]byte("[" + strings.Join(parts, ",") + "]"))
	desktop := "yanote-" + appVersion
	if len(desktop) > 64 {
		desktop = desktop[:64]
	}
	return &Bundle{
		buildID: buildID,
		byPath:  byPath,
		Manifest: map[string]any{
			"schemaVersion": 1, "buildId": buildID, "desktopVersion": desktop,
			"minCompatibleRuntimeProtocolVersion": minMobileVersion, "runtimeProtocolVersion": runtimeProtocol,
			"pageVersion": 3, "entrypoint": "index.html", "totalBytes": total, "assets": hashed,
			// Only the host's home screen: the page navigates between chats by itself
			"routes": []any{map[string]any{"pathname": "/h/[hostId]", "grants": []any{}}},
		},
	}
}

func (b *Bundle) window(p map[string]any, windowBytes int) (map[string]any, string) {
	if p["buildId"] != b.buildID {
		return nil, "mobile_web_bundle_build_changed"
	}
	pth, _ := p["path"].(string)
	asset := b.byPath[pth]
	if asset == nil {
		return nil, "mobile_web_bundle_asset_unknown"
	}
	off, ok := p["offset"].(float64)
	offset := int(off)
	if !ok || float64(offset) != off || offset < 0 || offset%windowBytes != 0 || !(offset < asset.ByteLength || offset == 0) {
		return nil, "mobile_web_bundle_offset_invalid"
	}
	end := offset + windowBytes
	if end > asset.ByteLength {
		end = asset.ByteLength
	}
	return map[string]any{
		"buildId": b.buildID, "path": pth, "offset": offset, "assetByteLength": asset.ByteLength, "sha256": asset.Sha256,
		"eof": end >= asset.ByteLength, "dataBase64": base64.StdEncoding.EncodeToString(asset.bytes[offset:end]),
	}, ""
}

var noteExt = map[string]bool{".md": true, ".markdown": true, ".txt": true}

// NoteFile is one note the phone sees.
type NoteFile struct {
	Path   string  `json:"path"`
	Name   string  `json:"name"`
	Folder string  `json:"folder"`
	Mtime  float64 `json:"mtime"`
	Size   int64   `json:"size"`
	Open   bool    `json:"open"`
	Dirty  bool    `json:"dirty"`
}

func mtimeMs(t time.Time) float64 { return float64(t.UnixNano()) / 1e6 }

// ListNoteFiles lists the notes under root (subfolders included), newest first.
func ListNoteFiles(root string) []NoteFile {
	out := []NoteFile{}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > maxNoteDepth || len(out) >= maxNotes {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			log.Warn("notes folder unreadable", err, logsvc.Ctx{"dir": dir})
			return
		}
		for _, e := range entries {
			if len(out) >= maxNotes {
				return
			}
			if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			full := filepath.Join(dir, e.Name())
			if e.IsDir() {
				walk(full, depth+1)
			} else if e.Type().IsRegular() && noteExt[strings.ToLower(filepath.Ext(e.Name()))] {
				info, err := e.Info()
				if err != nil {
					continue
				}
				rel, _ := filepath.Rel(root, dir)
				if rel == "." {
					rel = ""
				}
				out = append(out, NoteFile{Path: full, Name: e.Name(), Folder: filepath.ToSlash(rel), Mtime: mtimeMs(info.ModTime()), Size: info.Size()})
			}
		}
	}
	if root != "" {
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			walk(root, 0)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Mtime > out[j].Mtime })
	return out
}

func samePath(a, b string) bool {
	x, _ := filepath.Abs(a)
	y, _ := filepath.Abs(b)
	return strings.EqualFold(x, y)
}

func isInside(root, file string) bool {
	r, _ := filepath.Abs(root)
	f, _ := filepath.Abs(file)
	rel, err := filepath.Rel(r, f)
	return err == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// Device is a paired phone.
type Device struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	TokenHash  string   `json:"tokenHash"`
	CreatedAt  float64  `json:"createdAt"`
	LastSeenAt *float64 `json:"lastSeenAt"`
}

type state struct {
	PublicKeyB64 string   `json:"publicKeyB64"`
	SecretKeyB64 string   `json:"secretKeyB64"`
	RuntimeID    string   `json:"runtimeId"`
	Devices      []Device `json:"devices"`
}

// OpenNote is a note tab open in yanote.
type OpenNote struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	IsDirty bool   `json:"isDirty"`
}

type conn struct {
	ws      *websocket.Conn
	wmu     sync.Mutex
	channel *Channel
	device  *Device
	token   string
	done    chan struct{}
	once    sync.Once
}

func (c *conn) closeDone() { c.once.Do(func() { close(c.done) }) }

// Service is the phone server.
type Service struct {
	DataDir       string
	Bundle        fs.FS
	AppVersion    string
	MachineName   string
	RequestAction func(action map[string]any) map[string]any
	GetNotesRoot  func() string

	mu        sync.Mutex
	st        *state
	server    *http.Server
	listener  net.Listener
	port      int
	lastError string
	bundle    *Bundle
	conns     map[*conn]bool
	openNotes []OpenNote
	Mirror    *Mirror
}

// New creates the phone service.
func New(dataDir string, bundle fs.FS, appVersion string) *Service {
	name, _ := os.Hostname()
	return &Service{DataDir: dataDir, Bundle: bundle, AppVersion: appVersion, MachineName: name, port: DefaultPort, conns: map[*conn]bool{}, Mirror: NewMirror(),
		RequestAction: func(map[string]any) map[string]any {
			return map[string]any{"success": false, "error": "yanote no está listo"}
		},
		GetNotesRoot: func() string { return "" },
	}
}

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func nowMs() float64 { return float64(time.Now().UnixNano()) / 1e6 }

func (s *Service) statePath() string { return filepath.Join(s.DataDir, stateFile) }

// loadState must be called with s.mu held.
func (s *Service) loadState() *state {
	if s.st != nil {
		return s.st
	}
	if b, err := os.ReadFile(s.statePath()); err == nil {
		var saved state
		if json.Unmarshal(b, &saved) == nil && saved.PublicKeyB64 != "" && saved.SecretKeyB64 != "" {
			if saved.RuntimeID == "" {
				saved.RuntimeID = uuid()
			}
			devices := []Device{}
			for _, d := range saved.Devices {
				if d.TokenHash != "" {
					devices = append(devices, d)
				}
			}
			saved.Devices = devices
			s.st = &saved
			return s.st
		}
		log.Warn("mobile pairing state unreadable; starting over", nil, nil)
	} else if !logsvc.IsNotFound(err) {
		log.Warn("mobile pairing state unreadable; starting over", err, nil)
	}
	kp, err := GenerateKeyPair()
	if err != nil {
		log.Error("could not create mobile keys", err, nil)
	}
	s.st = &state{PublicKeyB64: kp.PublicKeyB64, SecretKeyB64: kp.SecretKeyB64, RuntimeID: uuid(), Devices: []Device{}}
	s.saveState()
	return s.st
}

// saveState must be called with s.mu held.
func (s *Service) saveState() {
	if err := os.MkdirAll(s.DataDir, 0o755); err != nil {
		log.Error("mobile pairing state could not be saved", err, nil)
		return
	}
	b, _ := json.MarshalIndent(s.st, "", "  ")
	if err := os.WriteFile(s.statePath(), b, 0o600); err != nil {
		log.Error("mobile pairing state could not be saved", err, nil)
	}
}

func (s *Service) pruneUnused() {
	st := s.loadState()
	kept := []Device{}
	for _, d := range st.Devices {
		if d.LastSeenAt != nil || time.Duration(nowMs()-d.CreatedAt)*time.Millisecond < unusedPairingTTL {
			kept = append(kept, d)
		}
	}
	if len(kept) != len(st.Devices) {
		st.Devices = kept
		s.saveState()
	}
}

// findDevice must be called with s.mu held.
func (s *Service) findDevice(token string) *Device {
	if token == "" {
		return nil
	}
	h := sha256hex([]byte(token))
	st := s.loadState()
	for i := range st.Devices {
		if st.Devices[i].TokenHash == h {
			return &st.Devices[i]
		}
	}
	return nil
}

func (s *Service) currentBundle(rebuild bool) *Bundle {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bundle == nil || rebuild {
		s.bundle = BuildBundle(s.Bundle, s.AppVersion)
	}
	return s.bundle
}

func (s *Service) statusResult() map[string]any {
	s.mu.Lock()
	rid := s.loadState().RuntimeID
	s.mu.Unlock()
	_, tabs := s.Mirror.Tabs()
	return map[string]any{
		"runtimeId": rid, "protocolVersion": runtimeProtocol, "minCompatibleMobileVersion": minMobileVersion,
		"runtimeProtocolVersion": runtimeProtocol, "minCompatibleRuntimeClientVersion": minMobileVersion,
		"appVersion": s.AppVersion, "capabilities": []any{"mobileWeb.bundle.v1"}, "hostPlatform": "win32",
		"machineName": s.MachineName, "floatingWorkspaceEnabled": false, "graphStatus": "ready",
		"desktopWindowStatus": "available", "liveTabCount": len(tabs), "liveLeafCount": 0,
	}
}

func (s *Service) openNote(file string) *OpenNote {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.openNotes {
		if samePath(s.openNotes[i].Path, file) {
			n := s.openNotes[i]
			return &n
		}
	}
	return nil
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	a, _ := filepath.Abs(p)
	return a
}

// allowedNote: the phone may only touch notes in the notes folder, or ones open in a tab.
func (s *Service) allowedNote(file string) bool {
	if file == "" || !noteExt[strings.ToLower(filepath.Ext(file))] {
		return false
	}
	if s.openNote(file) != nil {
		return true
	}
	root := s.GetNotesRoot()
	if root == "" {
		return false
	}
	// Real paths, so a link inside the notes folder can't lead the phone out of it
	return isInside(realPath(root), realPath(file))
}

func (s *Service) listNotes() []NoteFile {
	root := s.GetNotesRoot()
	files := ListNoteFiles(root)
	seen := map[string]bool{}
	for _, f := range files {
		a, _ := filepath.Abs(f.Path)
		seen[strings.ToLower(a)] = true
	}
	s.mu.Lock()
	open := append([]OpenNote{}, s.openNotes...)
	s.mu.Unlock()
	for _, n := range open {
		a, _ := filepath.Abs(n.Path)
		if seen[strings.ToLower(a)] {
			continue
		}
		info, err := os.Stat(n.Path)
		if err != nil {
			continue
		}
		files = append(files, NoteFile{Path: n.Path, Name: filepath.Base(n.Path), Folder: filepath.Dir(n.Path), Mtime: mtimeMs(info.ModTime()), Size: info.Size()})
	}
	for i := range files {
		if o := s.openNote(files[i].Path); o != nil {
			files[i].Open = true
			files[i].Dirty = o.IsDirty
		}
	}
	return files
}

type rpcAnswer struct {
	ok      any
	code    string
	message string
}

func (s *Service) readNote(file string) rpcAnswer {
	if !s.allowedNote(file) {
		return rpcAnswer{code: "forbidden", message: "Esa nota no está en tu carpeta de notas"}
	}
	info, err := os.Stat(file)
	if err != nil {
		msg := err.Error()
		if logsvc.IsNotFound(err) {
			msg = "La nota ya no existe"
		}
		return rpcAnswer{code: "not_found", message: msg}
	}
	if info.Size() > maxNoteBytes {
		return rpcAnswer{code: "too_large", message: "La nota es demasiado grande para el teléfono"}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return rpcAnswer{code: "not_found", message: err.Error()}
	}
	o := s.openNote(file)
	return rpcAnswer{ok: map[string]any{"path": file, "name": filepath.Base(file), "content": string(b), "mtime": mtimeMs(info.ModTime()), "dirty": o != nil && o.IsDirty}}
}

func (s *Service) writeNote(file string, content any, baseMtime any) rpcAnswer {
	if !s.allowedNote(file) {
		return rpcAnswer{code: "forbidden", message: "Esa nota no está en tu carpeta de notas"}
	}
	text, ok := content.(string)
	if !ok || len(text) > maxNoteBytes {
		return rpcAnswer{code: "invalid_argument", message: "Contenido no válido"}
	}
	o := s.openNote(file)
	if o != nil && o.IsDirty {
		return rpcAnswer{code: "desktop_dirty", message: "Esta nota tiene cambios sin guardar en el ordenador. Guárdala allí primero."}
	}
	info, err := os.Stat(file)
	if err != nil {
		msg := err.Error()
		if logsvc.IsNotFound(err) {
			msg = "La nota ya no existe"
		}
		return rpcAnswer{code: "write_failed", message: msg}
	}
	base, _ := baseMtime.(float64)
	if d := mtimeMs(info.ModTime()) - base; d > 1 || d < -1 {
		return rpcAnswer{code: "conflict", message: "La nota cambió en el ordenador mientras la editabas. Ábrela de nuevo para ver la última versión."}
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		return rpcAnswer{code: "write_failed", message: err.Error()}
	}
	info, _ = os.Stat(file)
	// The open tab (if any) shows the new text
	if o != nil {
		go s.RequestAction(map[string]any{"type": "noteSaved", "path": o.Path, "content": text})
	}
	return rpcAnswer{ok: map[string]any{"success": true, "mtime": mtimeMs(info.ModTime())}}
}

func (s *Service) rendererAction(action map[string]any) map[string]any {
	tabID, _ := action["tabId"].(string)
	if !s.Mirror.TabExists(tabID) {
		return map[string]any{"success": false, "error": "Ese chat ya no está abierto en yanote"}
	}
	res := s.RequestAction(action)
	if res == nil {
		return map[string]any{"success": false}
	}
	return res
}

func intParam(p map[string]any, k string) (int, bool) {
	f, ok := p[k].(float64)
	if !ok || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

// HandleRPC answers one call from an authenticated phone.
func (s *Service) HandleRPC(method string, p map[string]any, done <-chan struct{}) rpcAnswer {
	if p == nil {
		p = map[string]any{}
	}
	waitMs := func() time.Duration {
		f, _ := p["waitMs"].(float64)
		return time.Duration(f) * time.Millisecond
	}
	switch method {
	case "status.get":
		return rpcAnswer{ok: s.statusResult()}
	case "mobileWeb.bundle.manifest":
		b := s.currentBundle(true)
		return rpcAnswer{ok: map[string]any{"manifest": b.Manifest, "chunkBytes": chunkBytes, "rangeBytes": rangeBytes}}
	case "mobileWeb.bundle.chunk", "mobileWeb.bundle.range":
		isRange := method == "mobileWeb.bundle.range"
		size := chunkBytes
		if isRange {
			size = rangeBytes
		}
		res, code := s.currentBundle(false).window(p, size)
		if code != "" {
			return rpcAnswer{code: code}
		}
		if isRange {
			res["encoding"] = "identity"
		}
		return rpcAnswer{ok: res}
	case "yanote.chats.list":
		since, ok := intParam(p, "version")
		if !ok {
			since = -1
		}
		s.Mirror.WaitFor(func() bool { v, _ := s.Mirror.Tabs(); return v != since }, waitMs(), done)
		v, tabs := s.Mirror.Tabs()
		return rpcAnswer{ok: map[string]any{"version": v, "tabs": tabs, "machineName": s.MachineName}}
	case "yanote.chat.get":
		tabID, ok := p["tabId"].(string)
		if !ok {
			return rpcAnswer{code: "invalid_argument", message: "Falta el chat"}
		}
		since, _ := intParam(p, "version")
		s.Mirror.WaitFor(func() bool { return !s.Mirror.TabExists(tabID) || s.Mirror.ChatVersion(tabID) != since }, waitMs(), done)
		if !s.Mirror.TabExists(tabID) {
			return rpcAnswer{code: "chat_closed", message: "Ese chat ya no está abierto en yanote"}
		}
		if d := s.Mirror.Chat(tabID, since); d != nil {
			return rpcAnswer{ok: d}
		}
		return rpcAnswer{ok: ChatDelta{Items: []json.RawMessage{}, Meta: json.RawMessage("null")}}
	case "yanote.chat.send":
		text, _ := p["text"].(string)
		text = strings.TrimSpace(text)
		if r := []rune(text); len(r) > maxTextChars {
			text = string(r[:maxTextChars])
		}
		tabID, ok := p["tabId"].(string)
		if text == "" || !ok {
			return rpcAnswer{code: "invalid_argument", message: "Mensaje vacío"}
		}
		return rpcAnswer{ok: s.rendererAction(map[string]any{"type": "send", "tabId": tabID, "text": text})}
	case "yanote.chat.decide":
		tabID, ok1 := p["tabId"].(string)
		reqID, ok2 := p["requestId"].(string)
		behavior, _ := p["behavior"].(string)
		if !ok1 || !ok2 || (behavior != "allow" && behavior != "deny") {
			return rpcAnswer{code: "invalid_argument", message: "Decisión inválida"}
		}
		return rpcAnswer{ok: s.rendererAction(map[string]any{"type": "decide", "tabId": tabID, "requestId": reqID, "behavior": behavior})}
	case "yanote.chat.interrupt":
		tabID, ok := p["tabId"].(string)
		if !ok {
			return rpcAnswer{code: "invalid_argument", message: "Falta el chat"}
		}
		return rpcAnswer{ok: s.rendererAction(map[string]any{"type": "interrupt", "tabId": tabID})}
	case "yanote.notes.list":
		root := s.GetNotesRoot()
		var r any
		if root != "" {
			r = root
		}
		return rpcAnswer{ok: map[string]any{"root": r, "notes": s.listNotes()}}
	case "yanote.notes.read":
		f, _ := p["path"].(string)
		return s.readNote(f)
	case "yanote.notes.write":
		f, _ := p["path"].(string)
		return s.writeNote(f, p["content"], p["mtime"])
	}
	return rpcAnswer{code: "method_not_found", message: "Unknown method: " + method}
}

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, ReadBufferSize: 64 * 1024, WriteBufferSize: 64 * 1024}

func (c *conn) send(text string) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := c.ws.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
		log.Warn("mobile socket write failed", err, nil)
	}
}

func (c *conn) reply(msg any) {
	if c.channel == nil {
		return
	}
	b, _ := json.Marshal(msg)
	c.wmu.Lock()
	sealed := c.channel.SealText(string(b))
	err := c.ws.WriteMessage(websocket.TextMessage, []byte(sealed))
	c.wmu.Unlock()
	if err != nil {
		log.Warn("mobile socket write failed", err, nil)
	}
}

func (c *conn) close(code int, reason string) {
	c.wmu.Lock()
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	c.wmu.Unlock()
	_ = c.ws.Close()
	c.closeDone()
}

func (s *Service) onConnection(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Warn("mobile websocket upgrade failed", err, nil)
		return
	}
	ws.SetReadLimit(8 * 1024 * 1024)
	c := &conn{ws: ws, done: make(chan struct{})}
	remote := r.RemoteAddr
	s.mu.Lock()
	s.conns[c] = true
	s.mu.Unlock()
	defer func() {
		if rec := recover(); rec != nil {
			log.Panic("mobile connection", rec, logsvc.Ctx{"remote": remote})
		}
		c.closeDone()
		_ = ws.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.TextMessage {
			continue // the phone sends no binary frames to these methods
		}
		text := string(data)
		if c.channel == nil {
			hello := ParseDirectHello(data)
			s.mu.Lock()
			st := s.loadState()
			kp := KeyPair{PublicKeyB64: st.PublicKeyB64, SecretKeyB64: st.SecretKeyB64}
			s.mu.Unlock()
			c.channel = CreateHostSession(hello, kp, nil)
			if c.channel == nil {
				c.send(`{"type":"e2ee_error","error":{"code":"bad_hello","message":"Expected an E2EE v2 hello"}}`)
				c.close(1008, "bad hello")
				return
			}
			b, _ := json.Marshal(c.channel.Ready)
			c.send(string(b))
			continue
		}
		plain, ok := c.channel.OpenText(text)
		if !ok {
			c.close(1008, "bad frame")
			return
		}
		var msg map[string]any
		if json.Unmarshal([]byte(plain), &msg) != nil {
			continue
		}
		if c.device == nil {
			var device *Device
			token, _ := msg["deviceToken"].(string)
			if msg["type"] == "e2ee_auth" && msg["v"] == float64(2) && msg["transcriptHashB64"] == c.channel.TranscriptHashB64 {
				s.mu.Lock()
				device = s.findDevice(token)
				if device != nil {
					now := nowMs()
					device.LastSeenAt = &now
					s.saveState()
				}
				s.mu.Unlock()
			}
			if device == nil {
				log.Info("mobile device refused", logsvc.Ctx{"remote": remote})
				c.reply(map[string]any{"type": "e2ee_error", "error": map[string]any{"code": "unauthorized", "message": "Unauthorized"}})
				c.close(1008, "unauthorized")
				return
			}
			c.device = device
			c.token = token
			log.Info("mobile device connected", logsvc.Ctx{"device": device.ID, "remote": remote})
			c.reply(map[string]any{"type": "e2ee_authenticated", "v": 2, "transcriptHashB64": c.channel.TranscriptHashB64})
			continue
		}
		id, ok1 := msg["id"].(string)
		method, ok2 := msg["method"].(string)
		if !ok1 || !ok2 {
			continue
		}
		s.mu.Lock()
		meta := map[string]any{"runtimeId": s.loadState().RuntimeID}
		valid := msg["deviceToken"] == c.token && s.findDevice(c.token) != nil
		s.mu.Unlock()
		if !valid {
			c.reply(map[string]any{"id": id, "ok": false, "error": map[string]any{"code": "unauthorized", "message": "Unauthorized"}, "_meta": meta})
			c.close(1008, "revoked")
			return
		}
		params, _ := msg["params"].(map[string]any)
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Panic("mobile RPC failed", rec, logsvc.Ctx{"method": method})
					c.reply(map[string]any{"id": id, "ok": false, "error": map[string]any{"code": "internal_error", "message": "Error interno de yanote"}, "_meta": meta})
				}
			}()
			res := s.HandleRPC(method, params, c.done)
			if res.code == "" {
				c.reply(map[string]any{"id": id, "ok": true, "result": res.ok, "_meta": meta})
			} else {
				m := res.message
				if m == "" {
					m = res.code
				}
				c.reply(map[string]any{"id": id, "ok": false, "error": map[string]any{"code": res.code, "message": m}, "_meta": meta})
			}
		}()
	}
}

// StartResult is start's answer.
type StartResult struct {
	Success bool   `json:"success"`
	Port    int    `json:"port,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Start listens on 0.0.0.0:port (0 = any free port).
func (s *Service) Start(port int) StartResult {
	s.mu.Lock()
	if s.server != nil {
		p := s.port
		s.mu.Unlock()
		return StartResult{Success: true, Port: p}
	}
	s.loadState()
	if port < 0 {
		port = DefaultPort
	}
	s.port = port
	s.mu.Unlock()
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		msg := err.Error()
		if strings.Contains(strings.ToLower(msg), "only one usage") || strings.Contains(msg, "address already in use") {
			msg = fmt.Sprintf("El puerto %d ya está en uso", port)
		}
		log.Warn("mobile server could not start", err, logsvc.Ctx{"port": port})
		s.mu.Lock()
		s.lastError = msg
		s.mu.Unlock()
		return StartResult{Error: msg}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.onConnection)
	srv := &http.Server{Handler: mux}
	s.mu.Lock()
	s.server, s.listener = srv, ln
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.lastError = ""
	p := s.port
	s.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("mobile server", r, nil)
			}
		}()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("mobile server stopped", err, nil)
		}
	}()
	log.Info("mobile server listening", logsvc.Ctx{"port": p})
	return StartResult{Success: true, Port: p}
}

// Stop closes every connection and the server.
func (s *Service) Stop() {
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = map[*conn]bool{}
	srv := s.server
	s.server = nil
	s.mu.Unlock()
	for _, c := range conns {
		c.closeDone()
		_ = c.ws.Close()
	}
	if srv != nil {
		if err := srv.Close(); err != nil {
			log.Warn("mobile server close failed", err, nil)
		}
	}
}

// IsRunning reports whether the server listens.
func (s *Service) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.server != nil
}

// Pairing is createPairing's answer.
type Pairing struct {
	Success   bool    `json:"success"`
	Error     string  `json:"error,omitempty"`
	URL       string  `json:"url,omitempty"`
	QRDataURL *string `json:"qrDataUrl,omitempty"`
	Endpoint  string  `json:"endpoint,omitempty"`
	DeviceID  string  `json:"deviceId,omitempty"`
}

// CreatePairing makes a new QR: a fresh token for one phone, valid until revoked
// (or 15 minutes if never used).
func (s *Service) CreatePairing(address string) Pairing {
	s.mu.Lock()
	s.pruneUnused()
	st := s.loadState()
	if len(st.Devices) >= maxDevices {
		s.mu.Unlock()
		return Pairing{Error: fmt.Sprintf("Máximo %d teléfonos: quita alguno antes", maxDevices)}
	}
	port := s.port
	s.mu.Unlock()
	addrs := LanAddresses()
	host := ""
	for _, a := range addrs {
		if address != "" && a.Address == address {
			host = address
		}
	}
	if host == "" && len(addrs) > 0 {
		host = addrs[0].Address
	}
	if host == "" {
		return Pairing{Error: "Este equipo no está conectado a ninguna red"}
	}
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		log.Error("random token failed", err, nil)
		return Pairing{Error: err.Error()}
	}
	token := hex.EncodeToString(tokenBytes)
	device := Device{ID: uuid(), Name: "Teléfono " + time.Now().Format("2/1/2006"), TokenHash: sha256hex([]byte(token)), CreatedAt: nowMs()}
	s.mu.Lock()
	st = s.loadState()
	st.Devices = append(st.Devices, device)
	s.saveState()
	pub := st.PublicKeyB64
	s.mu.Unlock()
	endpoint := fmt.Sprintf("ws://%s:%d", host, port)
	offer, _ := json.Marshal(map[string]any{"v": 2, "endpoint": endpoint, "deviceToken": token, "publicKeyB64": pub})
	code := base64.RawURLEncoding.EncodeToString(offer)
	url := "orca://pair?code=" + code
	res := Pairing{Success: true, URL: url, Endpoint: endpoint, DeviceID: device.ID}
	if png, err := qrcode.Encode(url, qrcode.Medium, 320); err == nil {
		d := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		res.QRDataURL = &d
	} else {
		log.Warn("QR could not be drawn", err, nil)
	}
	return res
}

// DeviceInfo is one row of the paired phones list.
type DeviceInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	CreatedAt  float64  `json:"createdAt"`
	LastSeenAt *float64 `json:"lastSeenAt"`
	Connected  bool     `json:"connected"`
}

// ListDevices lists the paired phones.
func (s *Service) ListDevices() []DeviceInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneUnused()
	online := map[string]bool{}
	for c := range s.conns {
		if c.device != nil {
			online[c.device.ID] = true
		}
	}
	out := []DeviceInfo{}
	for _, d := range s.loadState().Devices {
		out = append(out, DeviceInfo{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt, LastSeenAt: d.LastSeenAt, Connected: online[d.ID]})
	}
	return out
}

// RevokeDevice forgets a phone and closes its connections.
func (s *Service) RevokeDevice(id string) bool {
	s.mu.Lock()
	st := s.loadState()
	kept := []Device{}
	for _, d := range st.Devices {
		if d.ID != id {
			kept = append(kept, d)
		}
	}
	if len(kept) == len(st.Devices) {
		s.mu.Unlock()
		return false
	}
	st.Devices = kept
	s.saveState()
	victims := []*conn{}
	for c := range s.conns {
		if c.device != nil && c.device.ID == id {
			victims = append(victims, c)
		}
	}
	s.mu.Unlock()
	for _, c := range victims {
		c.close(1008, "revoked")
	}
	return true
}

// Status is mobile:status' answer (without `enabled`, added by the caller).
func (s *Service) Status() map[string]any {
	s.mu.Lock()
	running, port := s.server != nil, s.port
	var lastErr any
	if s.lastError != "" {
		lastErr = s.lastError
	}
	s.mu.Unlock()
	return map[string]any{"running": running, "port": port, "error": lastErr, "addresses": LanAddresses(), "devices": s.ListDevices()}
}

// PublishNotes stores the note tabs open in yanote.
func (s *Service) PublishNotes(list []OpenNote) {
	clean := []OpenNote{}
	for _, n := range list {
		if n.Path != "" {
			clean = append(clean, n)
		}
	}
	s.mu.Lock()
	s.openNotes = clean
	s.mu.Unlock()
}

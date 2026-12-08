// Package mobile lets the Orca Mobile app (iOS/Android) use yanote's chats and notes over the
// local network: QR pairing, a WebSocket, Orca's end-to-end encryption and a small RPC API.
package mobile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"regexp"
	"sort"

	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

// Orca Mobile's end-to-end encryption v2 (host side), mirroring stablyai/orca (MIT):
// X25519, a transcript of the hello/ready pair hashed into HKDF-SHA256, and XSalsa20-Poly1305
// frames whose nonce carries a per-direction counter.

const (
	protocolName      = "orca-mobile-e2ee"
	headerLen         = 32 + 1 + 1 + 8
	nonceLen          = 24
	maxTextFrameChars = 6 * 1024 * 1024
)

var b64re = regexp.MustCompile(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`)

// CanonicalB64 decodes strict base64 of exactly n bytes (n < 0: any length).
func CanonicalB64(v string, n int) []byte {
	if len(v) > maxTextFrameChars || !b64re.MatchString(v) {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil
	}
	if n >= 0 && len(b) != n {
		return nil
	}
	if base64.StdEncoding.EncodeToString(b) != v {
		return nil
	}
	return b
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func u32(n uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, n)
	return b
}

func field(name string, value []byte) []byte {
	var buf bytes.Buffer
	buf.Write(u32(uint32(len(name))))
	buf.WriteString(name)
	buf.Write(u32(uint32(len(value))))
	buf.Write(value)
	return buf.Bytes()
}

func strList(xs []string) []byte {
	var buf bytes.Buffer
	buf.Write(u32(uint32(len(xs))))
	for _, x := range xs {
		buf.Write(u32(uint32(len(x))))
		buf.WriteString(x)
	}
	return buf.Bytes()
}

func numList(xs []int) []byte {
	var buf bytes.Buffer
	buf.Write(u32(uint32(len(xs))))
	for _, x := range xs {
		buf.Write(u32(uint32(x)))
	}
	return buf.Bytes()
}

// KeyPair is the host's X25519 key pair (base64).
type KeyPair struct {
	PublicKeyB64 string `json:"publicKeyB64"`
	SecretKeyB64 string `json:"secretKeyB64"`
}

// GenerateKeyPair creates a new host key pair.
func GenerateKeyPair() (KeyPair, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return KeyPair{}, err
	}
	return KeyPair{PublicKeyB64: b64(pub[:]), SecretKeyB64: b64(priv[:])}, nil
}

// Context is the hello/ready context.
type Context struct {
	Protocol    string  `json:"protocol"`
	Initiator   string  `json:"initiator"`
	Responder   string  `json:"responder"`
	Transport   string  `json:"transport"`
	RelayHostID *string `json:"relayHostId,omitempty"`
}

// Hello is the phone's first message.
type Hello struct {
	Type               string `json:"type"`
	V                  int    `json:"v"`
	ClientPublicKeyB64 string `json:"clientPublicKeyB64"`
	ClientNonceB64     string `json:"clientNonceB64"`
	Capabilities       struct {
		Framing      []int    `json:"framing"`
		PayloadKinds []string `json:"payloadKinds"`
	} `json:"capabilities"`
	Context Context `json:"context"`
}

// Selection is the ready's framing choice.
type Selection struct {
	Framing      int      `json:"framing"`
	PayloadKinds []string `json:"payloadKinds"`
}

// Ready is the host's answer.
type Ready struct {
	Type                string    `json:"type"`
	V                   int       `json:"v"`
	DesktopPublicKeyB64 string    `json:"desktopPublicKeyB64"`
	ClientNonceB64      string    `json:"clientNonceB64"`
	DesktopNonceB64     string    `json:"desktopNonceB64"`
	Selection           Selection `json:"selection"`
	Context             Context   `json:"context"`
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func exactKeys(m map[string]any, keys ...string) bool {
	if m == nil {
		return false
	}
	got := keysOf(m)
	sort.Strings(keys)
	if len(got) != len(keys) {
		return false
	}
	for i := range got {
		if got[i] != keys[i] {
			return false
		}
	}
	return true
}

// ParseDirectHello accepts only a direct-connection v2 hello exactly as the app sends it.
func ParseDirectHello(raw []byte) *Hello {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	if !exactKeys(m, "type", "v", "clientPublicKeyB64", "clientNonceB64", "capabilities", "context") {
		return nil
	}
	caps, _ := m["capabilities"].(map[string]any)
	ctx, _ := m["context"].(map[string]any)
	if !exactKeys(caps, "framing", "payloadKinds") || !exactKeys(ctx, "protocol", "initiator", "responder", "transport") {
		return nil
	}
	var h Hello
	if json.Unmarshal(raw, &h) != nil {
		return nil
	}
	capsOK := len(h.Capabilities.Framing) == 1 && h.Capabilities.Framing[0] == 2 &&
		len(h.Capabilities.PayloadKinds) == 2 && h.Capabilities.PayloadKinds[0] == "text" && h.Capabilities.PayloadKinds[1] == "binary"
	if h.Type != "e2ee_hello" || h.V != 2 || !capsOK || h.Context.Protocol != protocolName ||
		h.Context.Initiator != "mobile" || h.Context.Responder != "desktop" || h.Context.Transport != "direct" {
		return nil
	}
	return &h
}

func ctxFields(prefix string, c Context) []byte {
	relay := ""
	if c.RelayHostID != nil {
		relay = *c.RelayHostID
	}
	return bytes.Join([][]byte{
		field(prefix+".context.protocol", []byte(c.Protocol)),
		field(prefix+".context.initiator", []byte(c.Initiator)),
		field(prefix+".context.responder", []byte(c.Responder)),
		field(prefix+".context.transport", []byte(c.Transport)),
		field(prefix+".context.relay-host-id", []byte(relay)),
	}, nil)
}

// EncodeTranscript is the byte transcript of the hello/ready pair.
func EncodeTranscript(h *Hello, r *Ready, clientPub, clientNonce, desktopPub, desktopNonce []byte) []byte {
	return bytes.Join([][]byte{
		field("domain", []byte("orca-mobile-e2ee/v2/transcript")),
		field("mobile-to-desktop.type", []byte(h.Type)),
		field("mobile-to-desktop.version", u32(uint32(h.V))),
		field("mobile-to-desktop.client-public-key", clientPub),
		field("mobile-to-desktop.client-nonce", clientNonce),
		field("mobile-to-desktop.capabilities.framing", numList(h.Capabilities.Framing)),
		field("mobile-to-desktop.capabilities.payload-kinds", strList(h.Capabilities.PayloadKinds)),
		ctxFields("mobile-to-desktop", h.Context),
		field("desktop-to-mobile.type", []byte(r.Type)),
		field("desktop-to-mobile.version", u32(uint32(r.V))),
		field("desktop-to-mobile.desktop-public-key", desktopPub),
		field("desktop-to-mobile.client-nonce-echo", clientNonce),
		field("desktop-to-mobile.desktop-nonce", desktopNonce),
		field("desktop-to-mobile.selection.framing", u32(uint32(r.Selection.Framing))),
		field("desktop-to-mobile.selection.payload-kinds", strList(r.Selection.PayloadKinds)),
		ctxFields("desktop-to-mobile", r.Context),
	}, nil)
}

type direction struct {
	key     [32]byte
	dir     byte
	counter uint64
}

// Channel is an established encrypted channel.
type Channel struct {
	Ready             Ready
	TranscriptHashB64 string
	sessionID         []byte
	out, in           direction
}

func deriveKeys(shared *[32]byte, clientNonce, desktopNonce, transcriptHash []byte) ([]byte, error) {
	salt := sha256.Sum256(bytes.Join([][]byte{[]byte("orca-mobile-e2ee/v2/salt\x00"), clientNonce, desktopNonce}, nil))
	info := append([]byte("orca-mobile-e2ee/v2/session\x00"), transcriptHash...)
	okm := make([]byte, 96)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared[:], salt[:], info), okm); err != nil {
		return nil, err
	}
	return okm, nil
}

func newChannel(ready Ready, transcriptHash []byte, okm []byte, desktop bool) *Channel {
	c := &Channel{Ready: ready, TranscriptHashB64: b64(transcriptHash), sessionID: okm[64:96]}
	var m2d, d2m [32]byte
	copy(m2d[:], okm[0:32])
	copy(d2m[:], okm[32:64])
	if desktop {
		c.out = direction{key: d2m, dir: 1}
		c.in = direction{key: m2d, dir: 0}
	} else {
		c.out = direction{key: m2d, dir: 0}
		c.in = direction{key: d2m, dir: 1}
	}
	return c
}

// CreateHostSession answers a hello as the desktop (nil for anything but a valid hello).
func CreateHostSession(h *Hello, kp KeyPair, random io.Reader) *Channel {
	if h == nil {
		return nil
	}
	clientPub := CanonicalB64(h.ClientPublicKeyB64, 32)
	clientNonce := CanonicalB64(h.ClientNonceB64, 32)
	if clientPub == nil || clientNonce == nil {
		return nil
	}
	if random == nil {
		random = rand.Reader
	}
	desktopNonce := make([]byte, 32)
	if _, err := io.ReadFull(random, desktopNonce); err != nil {
		return nil
	}
	ready := Ready{
		Type: "e2ee_ready", V: 2, DesktopPublicKeyB64: kp.PublicKeyB64, ClientNonceB64: h.ClientNonceB64,
		DesktopNonceB64: b64(desktopNonce), Selection: Selection{Framing: 2, PayloadKinds: []string{"text", "binary"}}, Context: h.Context,
	}
	desktopPub, err1 := base64.StdEncoding.DecodeString(kp.PublicKeyB64)
	secret, err2 := base64.StdEncoding.DecodeString(kp.SecretKeyB64)
	if err1 != nil || err2 != nil || len(secret) != 32 {
		return nil
	}
	transcript := EncodeTranscript(h, &ready, clientPub, clientNonce, desktopPub, desktopNonce)
	var peer, priv, shared [32]byte
	copy(peer[:], clientPub)
	copy(priv[:], secret)
	box.Precompute(&shared, &peer, &priv)
	hash := sha256.Sum256(transcript)
	okm, err := deriveKeys(&shared, clientNonce, desktopNonce, hash[:])
	if err != nil {
		return nil
	}
	return newChannel(ready, hash[:], okm, true)
}

func (c *Channel) frameParts(d *direction, kind byte, counter uint64) ([]byte, [24]byte) {
	header := make([]byte, headerLen)
	copy(header, c.sessionID)
	header[32] = d.dir
	header[33] = kind
	binary.BigEndian.PutUint64(header[34:], counter)
	var nonce [24]byte
	copy(nonce[:12], c.sessionID[:12])
	nonce[12] = 2
	nonce[13] = d.dir
	nonce[14] = kind
	binary.BigEndian.PutUint64(nonce[16:], counter)
	return header, nonce
}

// Seal encrypts plaintext as the next outbound frame (kind 0 = text, 1 = binary).
func (c *Channel) Seal(plain []byte, kind byte) []byte {
	header, nonce := c.frameParts(&c.out, kind, c.out.counter)
	c.out.counter++
	sealed := secretbox.Seal(nil, append(header, plain...), &nonce, &c.out.key)
	return append(nonce[:], sealed...)
}

// SealText encrypts a text frame as base64.
func (c *Channel) SealText(text string) string { return b64(c.Seal([]byte(text), 0)) }

// Open decrypts the next inbound frame (nil when it doesn't authenticate or is out of order).
func (c *Channel) Open(frame []byte, kind byte) []byte {
	header, nonce := c.frameParts(&c.in, kind, c.in.counter)
	if len(frame) < nonceLen+secretbox.Overhead+headerLen || !bytes.Equal(frame[:nonceLen], nonce[:]) {
		return nil
	}
	plain, ok := secretbox.Open(nil, frame[nonceLen:], &nonce, &c.in.key)
	if !ok || !bytes.Equal(plain[:headerLen], header) {
		return nil
	}
	c.in.counter++
	return plain[headerLen:]
}

// OpenText decrypts a base64 text frame ("", false when invalid).
func (c *Channel) OpenText(frameB64 string) (string, bool) {
	frame := CanonicalB64(frameB64, -1)
	if frame == nil {
		return "", false
	}
	plain := c.Open(frame, 0)
	if plain == nil {
		return "", false
	}
	return string(plain), true
}

// ClientSession is the phone side (used by tests to talk to the host like the app does).
type ClientSession struct {
	Hello       Hello
	HelloJSON   []byte
	pub, priv   [32]byte
	clientNonce []byte
	desktopPub  string
}

// NewClientSession creates a phone-side handshake.
func NewClientSession(desktopPublicKeyB64 string) (*ClientSession, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	cs := &ClientSession{pub: *pub, priv: *priv, clientNonce: nonce, desktopPub: desktopPublicKeyB64}
	raw := map[string]any{
		"type": "e2ee_hello", "v": 2, "clientPublicKeyB64": b64(pub[:]), "clientNonceB64": b64(nonce),
		"capabilities": map[string]any{"framing": []int{2}, "payloadKinds": []string{"text", "binary"}},
		"context":      map[string]any{"protocol": protocolName, "initiator": "mobile", "responder": "desktop", "transport": "direct"},
	}
	cs.HelloJSON, _ = json.Marshal(raw)
	_ = json.Unmarshal(cs.HelloJSON, &cs.Hello)
	return cs, nil
}

// AcceptReady completes the phone side.
func (cs *ClientSession) AcceptReady(r *Ready) *Channel {
	if r == nil || r.Type != "e2ee_ready" || r.DesktopPublicKeyB64 != cs.desktopPub || r.ClientNonceB64 != cs.Hello.ClientNonceB64 {
		return nil
	}
	desktopNonce := CanonicalB64(r.DesktopNonceB64, 32)
	desktopPub, err := base64.StdEncoding.DecodeString(cs.desktopPub)
	if desktopNonce == nil || err != nil {
		return nil
	}
	transcript := EncodeTranscript(&cs.Hello, r, cs.pub[:], cs.clientNonce, desktopPub, desktopNonce)
	hash := sha256.Sum256(transcript)
	var peer, shared [32]byte
	copy(peer[:], desktopPub)
	box.Precompute(&shared, &peer, &cs.priv)
	okm, err := deriveKeys(&shared, cs.clientNonce, desktopNonce, hash[:])
	if err != nil {
		return nil
	}
	return newChannel(*r, hash[:], okm, false)
}

package mobile

import (
	"encoding/json"
	"testing"
	"testing/fstest"
	"time"
)

func TestHandshakeAndFrames(t *testing.T) {
	kp, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	client, _ := NewClientSession(kp.PublicKeyB64)
	hello := ParseDirectHello(client.HelloJSON)
	if hello == nil {
		t.Fatal("valid hello refused")
	}
	host := CreateHostSession(hello, kp, nil)
	phone := client.AcceptReady(&host.Ready)
	if phone == nil || phone.TranscriptHashB64 != host.TranscriptHashB64 {
		t.Fatal("transcripts differ")
	}
	for i := 0; i < 3; i++ {
		got, ok := host.OpenText(phone.SealText("ping"))
		if !ok || got != "ping" {
			t.Fatal("phone -> desktop frame failed")
		}
		got, ok = phone.OpenText(host.SealText("pong"))
		if !ok || got != "pong" {
			t.Fatal("desktop -> phone frame failed")
		}
	}
	// A replayed frame (old counter) must not authenticate
	frame := phone.SealText("a")
	host.OpenText(frame)
	if _, ok := host.OpenText(frame); ok {
		t.Fatal("replay accepted")
	}
}

func TestHelloMustBeExact(t *testing.T) {
	for _, bad := range []string{
		`{}`,
		`{"type":"e2ee_hello","v":2,"clientPublicKeyB64":"x","clientNonceB64":"y","capabilities":{"framing":[2],"payloadKinds":["text","binary"]},"context":{"protocol":"orca-mobile-e2ee","initiator":"mobile","responder":"desktop","transport":"relay"}}`,
		`{"type":"e2ee_hello","v":2,"extra":1,"clientPublicKeyB64":"x","clientNonceB64":"y","capabilities":{"framing":[2],"payloadKinds":["text","binary"]},"context":{"protocol":"orca-mobile-e2ee","initiator":"mobile","responder":"desktop","transport":"direct"}}`,
	} {
		if ParseDirectHello([]byte(bad)) != nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if CanonicalB64("QUJD", 3) == nil || CanonicalB64("QUJ", -1) != nil {
		t.Fatal("canonical base64")
	}
}

func TestMirrorDeltas(t *testing.T) {
	m := NewMirror()
	m.PublishTabs([]json.RawMessage{json.RawMessage(`{"tabId":"t1"}`), json.RawMessage(`{"nope":1}`)})
	v, tabs := m.Tabs()
	if v != 1 || len(tabs) != 1 {
		t.Fatalf("tabs %d %v", v, tabs)
	}
	m.PublishTabs([]json.RawMessage{json.RawMessage(`{ "tabId": "t1" }`)})
	if v2, _ := m.Tabs(); v2 != 1 {
		t.Fatal("same tabs must not bump the version")
	}
	items := func(xs ...string) []json.RawMessage {
		out := []json.RawMessage{}
		for _, x := range xs {
			out = append(out, json.RawMessage(x))
		}
		return out
	}
	m.PublishChat("t1", &Snapshot{Items: items(`1`, `2`)})
	m.PublishChat("t1", &Snapshot{Items: items(`1`, `2`, `3`)})
	d := m.Chat("t1", 1)
	if d.Version != 2 || d.From != 2 || len(d.Items) != 1 {
		t.Fatalf("%+v", d)
	}
	if d := m.Chat("t1", 2); d.From != 3 || len(d.Items) != 0 {
		t.Fatalf("up to date: %+v", d)
	}
	done := make(chan struct{})
	start := time.Now()
	go func() {
		time.Sleep(50 * time.Millisecond)
		m.PublishChat("t1", &Snapshot{Items: items(`1`)})
	}()
	m.WaitFor(func() bool { return m.ChatVersion("t1") == 3 }, 2*time.Second, done)
	if time.Since(start) > time.Second {
		t.Fatal("wait did not wake up")
	}
}

func TestBundleWindows(t *testing.T) {
	fsys := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}, "assets/a.js": {Data: make([]byte, chunkBytes+10)}}
	b := BuildBundle(fsys, "1.0.0")
	assets := b.Manifest["assets"].([]any)
	if len(assets) != 2 {
		t.Fatalf("%v", assets)
	}
	w, code := b.window(map[string]any{"buildId": b.buildID, "path": "assets/a.js", "offset": float64(chunkBytes)}, chunkBytes)
	if code != "" || w["eof"] != true {
		t.Fatalf("%v %v", code, w)
	}
	if _, code := b.window(map[string]any{"buildId": "x"}, chunkBytes); code != "mobile_web_bundle_build_changed" {
		t.Fatal(code)
	}
	if _, code := b.window(map[string]any{"buildId": b.buildID, "path": "assets/a.js", "offset": float64(7)}, chunkBytes); code != "mobile_web_bundle_offset_invalid" {
		t.Fatal(code)
	}
}

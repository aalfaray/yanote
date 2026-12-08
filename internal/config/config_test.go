package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestClampOpacity(t *testing.T) {
	cases := map[any]float64{0.1: 0.3, 0.555: 0.56, 2.0: 1, "x": 1, nil: 0.3}
	for in, want := range cases {
		if got := ClampOpacity(in); got != want {
			t.Errorf("ClampOpacity(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestLoadDefaultsWhenMissingOrBroken(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app-config.json")
	c := Load(file, "N")
	if c["notesPath"] != "N" || c["language"] != "auto" || c["opacity"] != 1.0 {
		t.Fatalf("unexpected defaults: %v", c)
	}
	os.WriteFile(file, []byte("{broken"), 0o644)
	if Load(file, "N")["notesPath"] != "N" {
		t.Fatal("broken config should give defaults")
	}
}

func TestSaveMergesSanitizesAndDropsLegacyKeys(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app-config.json")
	cur := Load(file, "N")
	next := Save(file, cur, Config{
		"opacity":     0.1,
		"githubToken": "secret",
		"custom":      "kept",
		"openTabs": []any{
			map[string]any{"kind": "note", "path": "a.md"},
			map[string]any{"kind": "note", "path": "a.md"}, // duplicate
			map[string]any{"kind": "claude", "sessionId": "bad id!", "provider": "codex"},
			map[string]any{"kind": "terminal", "shell": "bash"},
			map[string]any{"kind": "nope"},
		},
	})
	if next["opacity"] != 0.3 || next["custom"] != "kept" {
		t.Fatalf("merge/clamp failed: %v", next)
	}
	if _, ok := next["githubToken"]; ok {
		t.Fatal("legacy key persisted")
	}
	tabs := next["openTabs"].([]any)
	if len(tabs) != 3 {
		t.Fatalf("want 3 tabs, got %d: %v", len(tabs), tabs)
	}
	chat := tabs[1].(map[string]any)
	if _, ok := chat["sessionId"]; ok || chat["provider"] != "codex" {
		t.Fatalf("chat tab not sanitized: %v", chat)
	}
	if tabs[2].(map[string]any)["shell"] != "powershell" {
		t.Fatal("unknown shell should become powershell")
	}
	// Saved file round-trips through Load with the dirty note content kept
	var onDisk map[string]any
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &onDisk); err != nil || onDisk["custom"] != "kept" {
		t.Fatalf("file not written: %v %s", err, b)
	}
}

func TestDirtyNoteContentSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app-config.json")
	Save(file, Load(file, "N"), Config{"openTabs": []any{
		map[string]any{"kind": "note", "path": "a.md", "isDirty": true, "content": "pendiente"},
		map[string]any{"kind": "scratch", "content": "borrador"},
	}})
	tabs := Load(file, "N")["openTabs"].([]any)
	if tabs[0].(map[string]any)["content"] != "pendiente" || tabs[1].(map[string]any)["content"] != "borrador" {
		t.Fatalf("drafts lost: %v", tabs)
	}
}

func TestMigrateLegacy(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "BoldNotes")
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "app-config.json"), []byte(`{"notesPath":"X"}`), 0o644)
	data := filepath.Join(root, "yanote")
	if MigrateLegacy(data, []string{old}) != old {
		t.Fatal("did not migrate")
	}
	if MigrateLegacy(data, []string{old}) != "" {
		t.Fatal("must never overwrite an existing config")
	}
}

func TestBaseDataDir(t *testing.T) {
	if got := BaseDataDir(`C:\p`, `C:\x\y.exe`, `C:\u`); got != filepath.Join(`C:\p`, "data") {
		t.Fatal(got)
	}
	if got := BaseDataDir("", `C:\nowhere\y.exe`, `C:\u`); got != `C:\u` {
		t.Fatal(got)
	}
}

func TestWindowSessionIsKeptApart(t *testing.T) {
	dir := t.TempDir()
	shared := Config{"notesPath": `C:\proyecto-a`}
	file := filepath.Join(dir, "sessions", "slot-1.json")
	s := LoadSession(file, shared)
	if len(s["openTabs"].([]any)) != 0 || s["notesPath"] != `C:\proyecto-a` {
		t.Fatalf("a new window starts empty in the shared folder: %v", s)
	}
	s = SaveSession(file, s, Config{"notesPath": `C:\proyecto-b`, "darkMode": true,
		"openTabs": []any{map[string]any{"kind": "scratch", "content": "borrador B"}}})
	if _, ok := s["darkMode"]; ok {
		t.Fatal("shared settings must not go into the window session")
	}
	again := LoadSession(file, shared)
	if again["notesPath"] != `C:\proyecto-b` || again["openTabs"].([]any)[0].(map[string]any)["content"] != "borrador B" {
		t.Fatalf("window session lost: %v", again)
	}
	if !IsSessionKey("openTabs") || IsSessionKey("darkMode") {
		t.Fatal("session keys")
	}
}

func TestReadRawSeesOtherWindowsChanges(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app-config.json")
	os.WriteFile(file, []byte(`{"ideas":[{"id":"1","text":"de otra ventana"}]}`), 0o644)
	merged := Save(file, ReadRaw(file, Config{}), Config{"darkMode": true})
	if len(merged["ideas"].([]any)) != 1 || merged["darkMode"] != true {
		t.Fatalf("%v", merged)
	}
}

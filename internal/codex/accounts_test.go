package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yanote/internal/envpath"
)

func TestParseLoginStatus(t *testing.T) {
	if s := ParseLoginStatus("Logged in using ChatGPT"); !s.LoggedIn || *s.Method != "chatgpt" {
		t.Fatalf("%+v", s)
	}
	if s := ParseLoginStatus("Logged in using an API key - sk-***"); !s.LoggedIn || *s.Method != "api_key" {
		t.Fatalf("%+v", s)
	}
	if s := ParseLoginStatus("Not logged in"); s.LoggedIn || !s.Success {
		t.Fatalf("%+v", s)
	}
}

func TestCopySessionBetweenAccounts(t *testing.T) {
	cfg := map[string]any{}
	main := t.TempDir()
	id := "0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	day := filepath.Join(main, "sessions", "2026", "12", "08")
	os.MkdirAll(day, 0o755)
	os.WriteFile(filepath.Join(day, "rollout-2026-12-08T10-00-00-"+id+".jsonl"), []byte("{}"), 0o644)
	a := NewAccounts(func() map[string]any { return cfg }, func(p map[string]any) {
		for k, v := range p {
			cfg[k] = v
		}
	}, t.TempDir(), func() envpath.Env { return envpath.Env{"CODEX_HOME": main} })
	other, err := a.Add("Otra")
	if err != nil {
		t.Fatal(err)
	}
	res := a.CopySession(id, "default", other.ID)
	if !res.Success || res.Copied == nil || !*res.Copied {
		t.Fatalf("%+v", res)
	}
	if findRollout(filepath.Join(*other.ConfigDir, "sessions"), id) == "" {
		t.Fatal("the conversation was not copied where codex resumes it")
	}
	if line := a.LoginCommand(other.ID); line == nil || !strings.Contains(*line, "$env:CODEX_HOME=") {
		t.Fatalf("login command must point at the account folder: %v", line)
	}
}

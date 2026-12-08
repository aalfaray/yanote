package accounts

import (
	"os"
	"path/filepath"
	"testing"

	"yanote/internal/envpath"
)

func newRegistry(t *testing.T) (*Registry, map[string]any, string) {
	cfg := map[string]any{}
	main := t.TempDir()
	os.WriteFile(filepath.Join(main, "config.toml"), []byte("x=1"), 0o644)
	r := &Registry{
		ListKey: "codexAccounts", ActiveKey: "activeCodexAccount", Root: t.TempDir(), EnvVar: "CODEX_HOME",
		DefaultDir: func() string { return main }, SharedItems: []string{"config.toml", "missing"},
		GetConfig: func() map[string]any { return cfg },
		SaveConfig: func(p map[string]any) {
			for k, v := range p {
				cfg[k] = v
			}
		},
	}
	return r, cfg, main
}

func TestRegistryLifecycle(t *testing.T) {
	r, cfg, _ := newRegistry(t)
	if l := r.List(); len(l.Accounts) != 1 || l.ActiveID != DefaultID || !l.Accounts[0].IsDefault {
		t.Fatalf("%+v", l)
	}
	acc, err := r.Add("  Trabajo  ")
	if err != nil || acc.Name != "Trabajo" {
		t.Fatalf("%v %+v", err, acc)
	}
	if _, err := os.Stat(filepath.Join(*acc.ConfigDir, "config.toml")); err != nil {
		t.Fatal("shared settings must be copied into the new account")
	}
	if !r.SetActive(acc.ID) || r.List().ActiveID != acc.ID {
		t.Fatal("set active")
	}
	if env := r.EnvFor(acc.ID, envpath.Env{}); env["CODEX_HOME"] != *acc.ConfigDir {
		t.Fatalf("env %v", env)
	}
	if r.Rename(DefaultID, "x") || !r.Rename(acc.ID, "Casa") || r.Find(acc.ID).Name != "Casa" {
		t.Fatal("rename")
	}
	if !r.Remove(acc.ID) || cfg["activeCodexAccount"] != DefaultID {
		t.Fatal("removing the active account falls back to the main one")
	}
	if _, err := os.Stat(*acc.ConfigDir); !os.IsNotExist(err) {
		t.Fatal("its folder must be deleted")
	}
	// A folder yanote didn't create is never deleted
	outside := t.TempDir()
	cfg["codexAccounts"] = []any{map[string]any{"id": "x1", "name": "Fuera", "configDir": outside}}
	r.Remove("x1")
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("deleted a folder outside the accounts root")
	}
}

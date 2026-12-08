package filetree

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNaturalOrder(t *testing.T) {
	if !NaturalLess("nota2", "nota10") || NaturalLess("nota10", "nota2") {
		t.Fatal("numbers must compare by value")
	}
	if !NaturalLess("apple", "Banana") {
		t.Fatal("case-insensitive")
	}
	if !NaturalLess("árbol", "casa") {
		t.Fatal("accents fold to base letters")
	}
}

func TestListDirFoldersFirstAndHidesGit(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, ".git"), 0o755)
	os.Mkdir(filepath.Join(dir, "z"), 0o755)
	os.WriteFile(filepath.Join(dir, "a.md"), nil, 0o644)
	r := ListDir(dir)
	if !r.Success || len(r.Entries) != 2 || r.Entries[0].Name != "z" || !r.Entries[0].IsDir {
		t.Fatalf("%+v", r)
	}
}

func TestParseGitStatus(t *testing.T) {
	out := " M a.md\x00?? b.md\x00R  new.md\x00old.md\x00UU c.md\x00 D d/\x00"
	s := ParseGitStatus(out, `C:\r`)
	want := map[string]string{`C:\r\a.md`: "M", `C:\r\b.md`: "?", `C:\r\new.md`: "R", `C:\r\c.md`: "U", `C:\r\d`: "D"}
	for k, v := range want {
		if s[k] != v {
			t.Errorf("%s = %q, want %q (all: %v)", k, s[k], v, s)
		}
	}
	if _, ok := s[`C:\r\old.md`]; ok {
		t.Error("rename source must be skipped")
	}
}

func TestWatcherBatchesChanges(t *testing.T) {
	dir := t.TempDir()
	w := NewWatcher()
	got := make(chan Change, 4)
	if r := w.Watch("k", dir, func(c Change) { got <- c }); !r.Success {
		t.Fatal(r.Error)
	}
	defer w.UnwatchAll()
	if r := w.Watch("k", dir, func(Change) {}); !r.Reused {
		t.Fatal("same root should be reused")
	}
	os.WriteFile(filepath.Join(dir, "x.md"), []byte("1"), 0o644)
	select {
	case c := <-got:
		if len(c.Dirs) == 0 || !c.Git {
			t.Fatalf("%+v", c)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change reported")
	}
}

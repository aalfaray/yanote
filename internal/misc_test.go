package internal_test

// Small pure functions of several services, in one file.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yanote/internal/agy"
	"yanote/internal/claude"
	"yanote/internal/envpath"
	"yanote/internal/export"
	"yanote/internal/ipc"
	"yanote/internal/language"
	"yanote/internal/logsvc"
	"yanote/internal/opentarget"
	"yanote/internal/speech"
	"yanote/internal/update"
)

func TestCompareVersions(t *testing.T) {
	if update.CompareVersions("v1.10.0", "1.9.9") != 1 || update.CompareVersions("1.8.0", "1.8.0-beta") != 0 || update.CompareVersions("1.2", "1.2.1") != -1 {
		t.Fatal("version compare")
	}
	if got := update.NotesToText("<p>Hola &amp; adiós</p><ul><li>uno</li></ul>"); got != "Hola & adiós\n• uno" {
		t.Fatalf("%q", got)
	}
}

func TestLanguage(t *testing.T) {
	if language.Resolve("auto", []string{"fr-FR", "es-MX"}) != "es" || language.Resolve("auto", []string{""}) != "en" {
		t.Fatal("resolve")
	}
	if language.Translate("Hola {0}", "es", "Ana") != "Hola Ana" {
		t.Fatal("placeholders")
	}
}

func TestOpenTarget(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "n.md")
	os.WriteFile(note, nil, 0o644)
	os.WriteFile(filepath.Join(dir, "x.exe"), nil, 0o644)
	if got := opentarget.Parse([]string{"yanote.exe", dir, "--flag"}, 1, ""); got == nil || got.Type != "folder" {
		t.Fatalf("%+v", got)
	}
	if got := opentarget.Parse([]string{"yanote.exe", "n.md"}, 1, dir); got == nil || got.Type != "file" || got.Path != note {
		t.Fatalf("%+v", got)
	}
	if opentarget.Parse([]string{"yanote.exe", filepath.Join(dir, "x.exe")}, 1, "") != nil {
		t.Fatal("non-markdown file accepted")
	}
}

func TestWithFreshPath(t *testing.T) {
	old := envpath.ReadPathFn
	defer func() { envpath.ReadPathFn = old }()
	envpath.ReadPathFn = func() (string, string) { return `C:\m;%HOME%\bin`, `C:\u` }
	env := envpath.WithFreshPath(envpath.Env{"Path": `C:\u;C:\only-here`, "HOME": `C:\h`})
	if env["Path"] != `C:\m;C:\h\bin;C:\u;C:\only-here` {
		t.Fatal(env["Path"])
	}
}

// Same table as tests/frontend/speechRate.test.ts (sapiStepFor, the web engine)
func TestSapiRateMatchesTheWebEngine(t *testing.T) {
	for rate, step := range map[float64]int{0.5: -6, 0.75: -3, 1: 0, 1.25: 2, 1.5: 4, 2: 6, 3: 10} {
		if got := speech.ToSapiRate(rate); got != step {
			t.Errorf("ToSapiRate(%v) = %d, want %d", rate, got, step)
		}
	}
}

func TestSapiRate(t *testing.T) {
	if speech.ToSapiRate(2) != 6 || speech.ToSapiRate(1) != 0 || speech.ToSapiRate(100) != 10 || speech.ToSapiRate(0) != 0 {
		t.Fatal("sapi")
	}
}

func TestExportFileName(t *testing.T) {
	if export.FileName("Mi: nota?.md", "pdf") != "Mi_ nota_.pdf" || export.FileName("", "md") != "documento.md" {
		t.Fatal(export.FileName("Mi: nota?.md", "pdf"))
	}
}

func TestExportPdfWithEdge(t *testing.T) {
	edge := export.FindEdge()
	if edge == "" {
		t.Skip("Microsoft Edge not installed")
	}
	target := filepath.Join(t.TempDir(), "out.pdf")
	s := &export.Service{
		Translate:  func(s string) string { return s },
		Dialog:     func(_, _, _, _, _ string) (string, error) { return target, nil },
		DefaultDir: func() string { return "" },
		FindEdge:   export.FindEdge,
	}
	r := s.ExportPdf(export.PdfOptions{HTML: "<!doctype html><html><head></head><body><h1>Hola PDF</h1></body></html>", DefaultName: "n.md"})
	if !r.Success {
		t.Fatal(r.Error)
	}
	b, _ := os.ReadFile(target)
	if !strings.HasPrefix(string(b), "%PDF") {
		t.Fatal("not a PDF")
	}
	if r := (&export.Service{Translate: s.Translate, DefaultDir: s.DefaultDir, Dialog: func(_, _, _, _, _ string) (string, error) { return "", nil }}).SaveText(export.TextOptions{Content: new(string)}); !r.Canceled {
		t.Fatal("cancel")
	}
}

func TestClaudeContentAndUsage(t *testing.T) {
	if claude.BuildUserContent("hola", nil) != "hola" {
		t.Fatal("plain text stays a string")
	}
	blocks := claude.BuildUserContent("hola", []claude.Image{{Data: "AA", MediaType: "image/png"}}).([]any)
	if len(blocks) != 2 || blocks[0].(map[string]any)["type"] != "image" {
		t.Fatal("image first")
	}
	u := claude.SummarizeUsage(map[string]any{
		"subscription_type": "pro", "rate_limits_available": true,
		"rate_limits": map[string]any{"five_hour": map[string]any{"utilization": 120.0, "resets_at": "x"}, "seven_day": map[string]any{}},
	})
	if !u.Available || u.FiveHour.Percent != 100 || u.Weekly != nil || *u.Plan != "pro" {
		t.Fatalf("%+v", u)
	}
}

func TestClaudeDefaultsPriority(t *testing.T) {
	user, cwd := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(user, "settings.json"), []byte(`{"model":"opus","effortLevel":"high","modelSettings":{"opus":{"effortLevel":"max"}}}`), 0o644)
	os.MkdirAll(filepath.Join(cwd, ".claude"), 0o755)
	os.WriteFile(filepath.Join(cwd, ".claude", "settings.local.json"), []byte(`{"model":"sonnet"}`), 0o644)
	d := claude.ReadDefaults(user, cwd, envpath.Env{"CLAUDE_CODE_EFFORT_LEVEL": "LOW"})
	if *d.Model != "sonnet" || *d.EffortLevel != "high" || d.ModelEfforts["opus"] != "max" || *d.EffortFromEnv != "low" {
		t.Fatalf("%+v", d)
	}
}

func TestAgyTranslation(t *testing.T) {
	name, input := agy.NormalizeTool(map[string]any{"kind": "execute", "rawInput": map[string]any{"CommandLine": "dir"}, "title": "t"})
	if name != "Bash" || input["command"] != "dir" {
		t.Fatalf("%s %v", name, input)
	}
	cfg := agy.ReadConfig(map[string]any{"configOptions": []any{
		map[string]any{"category": "model", "currentValue": "gemini", "options": []any{map[string]any{"value": "gemini", "name": "Gemini"}}},
		map[string]any{"category": "thought_level", "currentValue": "high", "options": []any{map[string]any{"value": "high"}, map[string]any{"value": "weird"}}},
	}})
	if cfg.Model != "gemini" || cfg.Effort != "high" || !cfg.HasThoughtLevel || len(cfg.Models[0].SupportedEffortLevels) != 1 {
		t.Fatalf("%+v", cfg)
	}
	var msgs []map[string]any
	tr := agy.NewTranslator(func(m map[string]any) { msgs = append(msgs, m) }, func(map[string]any) {})
	tr.Update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ho"}})
	tr.Update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "la"}})
	tr.EndTurn()
	// message_start, block_start, delta, delta, block_stop
	if len(msgs) != 5 {
		t.Fatalf("%d messages: %v", len(msgs), msgs)
	}
	u := agy.SummarizeUsage(map[string]any{"command": map[string]any{"data": map[string]any{"groups": []any{
		map[string]any{"name": "Gemini Pro", "buckets": []any{map[string]any{"window": "5h", "remaining_fraction": 0.25}}},
	}}}}, "gemini-3")
	if !u.Available || u.FiveHour.Percent != 75 {
		t.Fatalf("%+v", u)
	}
}

func TestIpcRouterRecoversAndLogs(t *testing.T) {
	logsvc.Configure(t.TempDir())
	r := ipc.NewRouter()
	r.Handle("boom", func(ipc.Args) (any, error) { panic("kaput") })
	r.Handle("fail", func(ipc.Args) (any, error) { return nil, errors.New("nope") })
	if _, err := r.Invoke("boom", nil); err == nil {
		t.Fatal("panic must become an error")
	}
	if _, err := r.Invoke("fail", nil); err == nil || err.Error() != "nope" {
		t.Fatal(err)
	}
	if _, err := r.Invoke("missing", nil); err == nil {
		t.Fatal("unknown channel")
	}
	args := ipc.Args{[]byte(`"a"`), []byte(`3`), []byte(`null`)}
	if args.Str(0) != "a" || args.Int(1) != 3 || args.StrPtr(2) != nil || args.Present(5) {
		t.Fatal("args")
	}
}

func TestLogFormatAndRotation(t *testing.T) {
	dir := t.TempDir()
	s := logsvc.New(dir)
	s.Write("error", "scope", "falló", errors.New("causa"), map[string]any{"k": 1})
	b, _ := os.ReadFile(s.FilePath)
	if !strings.Contains(string(b), "[ERROR] [scope] falló: causa  {\"k\":1}") {
		t.Fatalf("%s", b)
	}
	if !s.WriteFromRenderer(&logsvc.RendererEntry{Level: "bogus", Scope: "x", Message: "m"}) {
		t.Fatal("renderer entry")
	}
	b, _ = os.ReadFile(s.FilePath)
	if !strings.Contains(string(b), "[ERROR] [renderer:x] m") {
		t.Fatalf("%s", b)
	}
}

// Package speech is the native text-to-speech fallback: Windows System.Speech (SAPI) driven
// through PowerShell, used when the Web Speech API exposes no voices.
package speech

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("speechService")

// SpeakScript picks the first enabled voice of the language, speaks each segment and reports
// progress on stdout ("SEG <index>", then "DONE").
const SpeakScript = `
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Speech
$raw = [Console]::In.ReadToEnd()
$json = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($raw.Trim()))
$req = $json | ConvertFrom-Json
$sintetizador = New-Object System.Speech.Synthesis.SpeechSynthesizer
try {
    $idioma = if ($req.language -eq 'en') { 'en-*' } else { 'es-*' }
    $voz = $sintetizador.GetInstalledVoices() | Where-Object { $_.Enabled -and $_.VoiceInfo.Culture.Name -like $idioma } | Select-Object -First 1
    if ($null -ne $voz) { $sintetizador.SelectVoice($voz.VoiceInfo.Name) }
    $sintetizador.Rate = [int]$req.rate
    $sintetizador.Volume = 100
    $sintetizador.SetOutputToDefaultAudioDevice()
    $i = [int]$req.start
    foreach ($texto in @($req.segments)) {
        [Console]::Out.WriteLine("SEG $i")
        [Console]::Out.Flush()
        $sintetizador.Speak([string]$texto)
        $i++
    }
    [Console]::Out.WriteLine('DONE')
    [Console]::Out.Flush()
} finally {
    $sintetizador.Dispose()
}
`

// ToSapiRate maps a speed multiplier to the SAPI step (-10…10); x2 ≈ 6 (10·log3(2)).
func ToSapiRate(rate float64) int {
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0
	}
	v := math.Round(10 * math.Log(rate) / math.Log(3))
	return int(math.Max(-10, math.Min(10, v)))
}

// Request is tts:speak's argument.
type Request struct {
	ID       any     `json:"id"`
	Segments []any   `json:"segments"`
	Start    int     `json:"start"`
	Rate     float64 `json:"rate"`
	Language string  `json:"language"`
}

// Event is { type: 'segment', index } | { type: 'end' } | { type: 'error', message }.
type Event struct {
	Type    string `json:"type"`
	Index   *int   `json:"index,omitempty"`
	Message string `json:"message,omitempty"`
}

// Result is tts:speak's answer.
type Result struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

func encodeRequest(segments []string, start int, rate float64, lang string) string {
	payload := map[string]any{"segments": segments, "start": start, "rate": ToSapiRate(rate)}
	if lang == "es" || lang == "en" {
		payload["language"] = lang
	}
	b, _ := json.Marshal(payload)
	return base64.StdEncoding.EncodeToString(b)
}

// EncodedScript is SpeakScript as PowerShell's -EncodedCommand (UTF-16LE base64).
func EncodedScript() string {
	u := utf16.Encode([]rune(SpeakScript))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[i*2] = byte(c)
		b[i*2+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

var segLine = regexp.MustCompile(`^SEG (\d+)$`)

// Service speaks one request at a time.
type Service struct {
	mu      sync.Mutex
	current *exec.Cmd
}

// Stop kills the current speech, if any.
func (s *Service) Stop() bool {
	s.mu.Lock()
	cmd := s.current
	s.current = nil
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return false
	}
	if err := cmd.Process.Kill(); err != nil {
		log.Warn("stopping speech process failed", err, nil)
	}
	return true
}

// Speak speaks the request's segments; onEvent receives progress.
func (s *Service) Speak(req Request, onEvent func(Event)) Result {
	s.Stop()
	segments := []string{}
	for _, seg := range req.Segments {
		if str, ok := seg.(string); ok && strings.TrimSpace(str) != "" {
			segments = append(segments, str)
		}
	}
	if len(segments) == 0 {
		onEvent(Event{Type: "end"})
		return Result{Error: "empty"}
	}
	rate := req.Rate
	if rate == 0 {
		rate = 1
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", EncodedScript())
	envpath.HideWindow(cmd)
	cmd.Stdin = strings.NewReader(encodeRequest(segments, req.Start, rate, req.Language))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Error("speech pipe failed", err, nil)
		onEvent(Event{Type: "error", Message: err.Error()})
		return Result{Error: err.Error()}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		log.Error("speech process failed to start", err, nil)
		onEvent(Event{Type: "error", Message: err.Error()})
		return Result{Error: err.Error()}
	}
	s.mu.Lock()
	s.current = cmd
	s.mu.Unlock()
	isCurrent := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.current == cmd
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Panic("speech loop", r, nil)
			}
		}()
		finished := false
		finish := func(ev Event) {
			if finished {
				return
			}
			finished = true
			s.mu.Lock()
			if s.current == cmd {
				s.current = nil
			}
			s.mu.Unlock()
			onEvent(ev)
		}
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if !isCurrent() {
				continue
			}
			line := strings.TrimSpace(scanner.Text())
			if m := segLine.FindStringSubmatch(line); m != nil {
				idx, _ := strconv.Atoi(m[1])
				onEvent(Event{Type: "segment", Index: &idx})
			} else if line == "DONE" {
				finish(Event{Type: "end"})
			}
		}
		err := cmd.Wait()
		// Killed by Stop(): stay silent, the renderer already knows
		if !isCurrent() && !finished {
			return
		}
		if err == nil {
			finish(Event{Type: "end"})
		} else {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = fmt.Sprintf("PowerShell terminó con código %d", cmd.ProcessState.ExitCode())
			}
			finish(Event{Type: "error", Message: msg})
		}
	}()
	return Result{Success: true}
}

// Package export saves a note as PDF (rendered by Microsoft Edge in headless mode, the same
// Chromium engine as the window) and plain text files through the native "Save as" dialog.
package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"yanote/internal/envpath"
	"yanote/internal/logsvc"
)

var log = logsvc.Get("exportService")

var badChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
var noteExt = regexp.MustCompile(`(?i)\.(md|markdown|mdx|txt)$`)

// FileName turns "Mi nota.md" into "Mi nota.pdf" without characters Windows forbids.
func FileName(name, ext string) string {
	if name == "" {
		name = "documento"
	}
	base := strings.TrimSpace(badChars.ReplaceAllString(noteExt.ReplaceAllString(name, ""), "_"))
	if base == "" {
		base = "documento"
	}
	return base + "." + ext
}

// SaveDialog asks where to save; "" means canceled.
type SaveDialog func(title, defaultDir, defaultName, filterName, ext string) (string, error)

// Service exports through the injected dialog.
type Service struct {
	Translate  func(string) string
	Dialog     SaveDialog
	DefaultDir func() string
	FindEdge   func() string
	TempDir    string
}

// Result is the export answer.
type Result struct {
	Success  bool   `json:"success"`
	Canceled bool   `json:"canceled,omitempty"`
	Path     string `json:"path,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (s *Service) askSavePath(defaultName, ext, filterName, defaultDir string) (string, error) {
	if defaultDir == "" {
		defaultDir = s.DefaultDir()
	}
	title := "Guardar como"
	if ext == "pdf" {
		title = "Exportar a PDF"
	}
	return s.Dialog(s.Translate(title), defaultDir, FileName(defaultName, ext), filterName, ext)
}

// PdfOptions is export:pdf's argument.
type PdfOptions struct {
	HTML        string `json:"html"`
	DefaultName string `json:"defaultName"`
	DefaultDir  string `json:"defaultDir"`
}

// FindEdge locates msedge.exe (present on every Windows 10/11).
func FindEdge() string {
	candidates := []string{}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		if base := os.Getenv(env); base != "" {
			candidates = append(candidates, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	if p, err := exec.LookPath("msedge.exe"); err == nil {
		return p
	}
	return ""
}

// printStyle gives the PDF A4 pages with 0.6in margins and printed backgrounds; the CSP keeps any
// script in the note from running while it renders.
const printStyle = `<meta http-equiv="Content-Security-Policy" content="script-src 'none'"><style>@page{size:A4;margin:0.6in}html{-webkit-print-color-adjust:exact;print-color-adjust:exact}</style>`

var headOpen = regexp.MustCompile(`(?i)<head[^>]*>`)

func withPrintStyle(html string) string {
	if loc := headOpen.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + printStyle + html[loc[1]:]
	}
	return printStyle + html
}

// ExportPdf renders a full HTML document to PDF.
func (s *Service) ExportPdf(o PdfOptions) Result {
	if o.HTML == "" {
		return Result{Error: "No hay contenido para exportar"}
	}
	target, err := s.askSavePath(o.DefaultName, "pdf", "PDF", o.DefaultDir)
	if err != nil {
		log.Error("save dialog failed", err, nil)
		return Result{Error: err.Error()}
	}
	if target == "" {
		return Result{Canceled: true}
	}
	edge := s.FindEdge()
	if edge == "" {
		return Result{Error: "No encontré Microsoft Edge para generar el PDF"}
	}
	tmp := s.TempDir
	if tmp == "" {
		tmp = os.TempDir()
	}
	stamp := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	// A temp file (not a data: URL) so big notes load and relative images resolve via <base>
	tmpHTML := filepath.Join(tmp, "yanote-export-"+stamp+".html")
	profile := filepath.Join(tmp, "yanote-export-profile-"+stamp)
	tmpPdf := filepath.Join(tmp, "yanote-export-"+stamp+".pdf")
	defer func() {
		for _, p := range []string{tmpHTML, tmpPdf} {
			if err := os.Remove(p); err != nil && !logsvc.IsNotFound(err) {
				log.Warn("could not remove export temp file", err, logsvc.Ctx{"path": p})
			}
		}
		if err := os.RemoveAll(profile); err != nil {
			log.Warn("could not remove export profile", err, logsvc.Ctx{"path": profile})
		}
	}()
	if err := os.WriteFile(tmpHTML, []byte(withPrintStyle(o.HTML)), 0o644); err != nil {
		log.Error("export: temp html failed", err, nil)
		return Result{Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, edge,
		"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions",
		"--no-pdf-header-footer", "--print-to-pdf-no-header",
		"--user-data-dir="+profile, "--print-to-pdf="+tmpPdf,
		"file:///"+filepath.ToSlash(tmpHTML))
	envpath.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if _, statErr := os.Stat(tmpPdf); statErr != nil {
		if err == nil {
			err = errors.New("Edge no generó el PDF")
		}
		log.Error("export: pdf failed", err, logsvc.Ctx{"output": string(out)})
		return Result{Error: err.Error()}
	}
	pdf, err := os.ReadFile(tmpPdf)
	if err != nil {
		log.Error("export: reading pdf failed", err, nil)
		return Result{Error: err.Error()}
	}
	if err := os.WriteFile(target, pdf, 0o644); err != nil {
		log.Error("export: writing pdf failed", err, logsvc.Ctx{"target": target})
		return Result{Error: err.Error()}
	}
	return Result{Success: true, Path: target}
}

// TextOptions is export:saveText's argument.
type TextOptions struct {
	Content     *string `json:"content"`
	DefaultName string  `json:"defaultName"`
	Ext         string  `json:"ext"`
	FilterName  string  `json:"filterName"`
	DefaultDir  string  `json:"defaultDir"`
}

// SaveText saves text through "Save as" (Markdown by default).
func (s *Service) SaveText(o TextOptions) Result {
	if o.Content == nil {
		return Result{Error: "Contenido no válido"}
	}
	ext := o.Ext
	if ext == "" {
		ext = "md"
	}
	filter := o.FilterName
	if filter == "" {
		filter = "Markdown"
	}
	target, err := s.askSavePath(o.DefaultName, ext, filter, o.DefaultDir)
	if err != nil {
		log.Error("save dialog failed", err, nil)
		return Result{Error: err.Error()}
	}
	if target == "" {
		return Result{Canceled: true}
	}
	if err := os.WriteFile(target, []byte(*o.Content), 0o644); err != nil {
		log.Error("saveText failed", err, logsvc.Ctx{"target": target})
		return Result{Error: err.Error()}
	}
	return Result{Success: true, Path: target}
}

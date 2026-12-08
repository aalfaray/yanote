// Package opentarget finds what yanote was asked to open from the command line
// ("Abrir con yanote" in Explorer): the last argument that is a folder or a markdown file.
package opentarget

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("openTargetService")

var markdownExt = map[string]bool{".md": true, ".markdown": true, ".mdx": true, ".txt": true}
var driveOnly = regexp.MustCompile(`^[A-Za-z]:$`)

// Target is a folder or file to open.
type Target struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

func statSafe(p string) os.FileInfo {
	info, err := os.Stat(p)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			log.Warn("cannot stat open target", err, logsvc.Ctx{"path": p})
		}
		return nil
	}
	return info
}

// Parse looks at argv (skipping the first `skip` items) from the end. Switches are ignored.
func Parse(argv []string, skip int, cwd string) *Target {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	for i := len(argv) - 1; i >= skip && i >= 0; i-- {
		raw := argv[i]
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, "-") {
			continue
		}
		// A drive root arrives as `C:"` (the \" is an escaped quote in Windows argv parsing)
		cleaned := strings.TrimRight(strings.TrimSpace(raw), `"`)
		if driveOnly.MatchString(cleaned) {
			cleaned += string(filepath.Separator)
		}
		full := cleaned
		if !filepath.IsAbs(full) {
			full = filepath.Join(cwd, cleaned)
		}
		full = filepath.Clean(full)
		info := statSafe(full)
		if info == nil {
			continue
		}
		if info.IsDir() {
			return &Target{Type: "folder", Path: full}
		}
		if markdownExt[strings.ToLower(filepath.Ext(full))] {
			return &Target{Type: "file", Path: full}
		}
	}
	return nil
}

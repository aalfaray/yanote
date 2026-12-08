// Package clipimg saves the clipboard image to a temp PNG, so Ctrl+V in a terminal can hand
// images to CLIs like Claude Code (they attach an image when its path is pasted).
package clipimg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.design/x/clipboard"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("clipboardImageService")

const maxAge = 24 * time.Hour

var (
	initOnce sync.Once
	initErr  error
)

// DefaultDir is the folder pasted images are written to.
func DefaultDir() string { return filepath.Join(os.TempDir(), "yanote-paste") }

// CleanupOld deletes pasted images older than a day.
func CleanupOld(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !logsvc.IsNotFound(err) {
			log.Warn("cleanup: cannot list pasted images folder", err, logsvc.Ctx{"dir": dir})
		}
		return
	}
	for _, e := range entries {
		file := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			if err := os.Remove(file); err != nil && !logsvc.IsNotFound(err) {
				log.Warn("cleanup: cannot delete old pasted image", err, logsvc.Ctx{"file": file})
			}
		}
	}
}

// SavePNG writes png bytes to the paste folder and returns the path ("" when there is no image).
func SavePNG(png []byte, dir string, now time.Time) (string, error) {
	if len(png) == 0 {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	CleanupOld(dir, now)
	file := filepath.Join(dir, fmt.Sprintf("imagen-%d.png", now.UnixMilli()))
	if err := os.WriteFile(file, png, 0o644); err != nil {
		return "", err
	}
	return file, nil
}

// SaveClipboardImage reads the clipboard image and saves it; nil when there is none.
func SaveClipboardImage() *string {
	defer func() {
		if r := recover(); r != nil {
			log.Panic("could not save the clipboard image", r, nil)
		}
	}()
	initOnce.Do(func() { initErr = clipboard.Init() })
	if initErr != nil {
		log.Error("clipboard unavailable", initErr, nil)
		return nil
	}
	png, err := clipboard.Read(context.Background(), clipboard.FmtImage)
	if err != nil || len(png) == 0 {
		return nil
	}
	path, err := SavePNG(png, DefaultDir(), time.Now())
	if err != nil {
		log.Error("could not save the clipboard image", err, nil)
		return nil
	}
	if path == "" {
		return nil
	}
	return &path
}

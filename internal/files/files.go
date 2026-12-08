// Package files reads, writes, lists, renames and deletes notes, answering with Spanish
// messages the UI shows as they are ({ success, error }).
package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"yanote/internal/logsvc"
)

var log = logsvc.Get("fileService")

// Result is the { success, error, content } answer the renderer expects.
type Result struct {
	Success bool    `json:"success"`
	Error   string  `json:"error,omitempty"`
	Content *string `json:"content,omitempty"`
}

// Windows error numbers translated into messages for the UI.
const (
	errFileNotFound  = syscall.Errno(2)
	errPathNotFound  = syscall.Errno(3)
	errTooManyFiles  = syscall.Errno(4)
	errAccessDenied  = syscall.Errno(5)
	errWriteProtect  = syscall.Errno(19)
	errSharing       = syscall.Errno(32)
	errLock          = syscall.Errno(33)
	errDiskFull      = syscall.Errno(112)
	errInvalidName   = syscall.Errno(123)
	errDirNotEmpty   = syscall.Errno(145)
	errAlreadyExists = syscall.Errno(183)
	errFileExists    = syscall.Errno(80)
	errFilenameLong  = syscall.Errno(206)
)

// Describe translates a file system error into the message the UI shows.
func Describe(err error) string {
	if err == nil {
		return "Error desconocido"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case errFileNotFound, errPathNotFound:
			return "El archivo o la carpeta no existe"
		case errAccessDenied:
			return "Permiso denegado"
		case errAlreadyExists, errFileExists:
			return "Ya existe un archivo con ese nombre"
		case errDirNotEmpty:
			return "La carpeta no está vacía"
		case errDiskFull:
			return "No queda espacio en el disco"
		case errSharing, errLock:
			return "El archivo está en uso por otro programa"
		case errTooManyFiles:
			return "Demasiados archivos abiertos"
		case errWriteProtect:
			return "El disco es de solo lectura"
		case errFilenameLong:
			return "El nombre o la ruta es demasiado largo"
		case errInvalidName:
			return "Nombre de archivo o ruta no válido"
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "El archivo o la carpeta no existe"
	case errors.Is(err, fs.ErrPermission):
		return "Permiso denegado"
	case errors.Is(err, fs.ErrExist):
		return "Ya existe un archivo con ese nombre"
	}
	return err.Error()
}

// EnsureNotesDir creates the notes folder (never files inside it).
func EnsureNotesDir(dir string) error {
	if dir == "" {
		return errors.New("Ruta de la carpeta de notas no válida")
	}
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Error("ensureNotesDir failed", err, logsvc.Ctx{"dir": dir})
		return err
	}
	return nil
}

// Note is one entry of listNotes.
type Note struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	UpdatedAt string `json:"updatedAt"`
	Size      int64  `json:"size"`
}

// ListResult is listNotes' answer.
type ListResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Notes   []Note `json:"notes"`
}

// ListNotes lists the .md files of a folder, newest first.
func ListNotes(dir string) ListResult {
	if dir == "" {
		return ListResult{Error: "La carpeta no existe", Notes: []Note{}}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if logsvc.IsNotFound(err) {
			return ListResult{Error: "La carpeta no existe", Notes: []Note{}}
		}
		return ListResult{Error: Describe(err), Notes: []Note{}}
	}
	notes := []Note{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		info, err := os.Stat(full)
		if err != nil {
			log.Warn("listNotes: skipped unreadable file", err, logsvc.Ctx{"notesDir": dir, "file": e.Name()})
			continue
		}
		notes = append(notes, Note{Name: e.Name(), Path: full, UpdatedAt: info.ModTime().UTC().Format("2006-01-02T15:04:05.000Z"), Size: info.Size()})
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].UpdatedAt > notes[j].UpdatedAt })
	return ListResult{Success: true, Notes: notes}
}

// ReadFile reads a text file.
func ReadFile(path string) Result {
	if path == "" {
		return Result{Error: "Ruta de archivo no válida"}
	}
	info, err := os.Stat(path)
	if err != nil {
		if logsvc.IsNotFound(err) {
			return Result{Error: "El archivo no existe"}
		}
		return Result{Error: Describe(err)}
	}
	if info.IsDir() {
		return Result{Error: "La ruta indicada es una carpeta, no un archivo"}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		log.Warn("readFile failed", err, logsvc.Ctx{"filePath": path})
		return Result{Error: Describe(err)}
	}
	content := string(b)
	return Result{Success: true, Content: &content}
}

// WriteFile writes a text file, creating its folder when needed.
func WriteFile(path, content string) Result {
	if path == "" {
		return Result{Error: "Ruta de archivo no válida"}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Warn("writeFile: mkdir failed", err, logsvc.Ctx{"filePath": path})
		return Result{Error: Describe(err)}
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		log.Warn("writeFile failed", err, logsvc.Ctx{"filePath": path})
		return Result{Error: Describe(err)}
	}
	return Result{Success: true}
}

// DeleteFile deletes a file (never a folder); a missing file counts as deleted.
func DeleteFile(path string) Result {
	if path == "" {
		return Result{Error: "Ruta de archivo no válida"}
	}
	info, err := os.Stat(path)
	if err != nil {
		if logsvc.IsNotFound(err) {
			return Result{Success: true}
		}
		return Result{Error: Describe(err)}
	}
	if info.IsDir() {
		return Result{Error: "No se puede eliminar una carpeta"}
	}
	if err := os.Remove(path); err != nil {
		log.Warn("deleteFile failed", err, logsvc.Ctx{"filePath": path})
		return Result{Error: Describe(err)}
	}
	return Result{Success: true}
}

// RenameFile renames/moves a file without overwriting another one.
func RenameFile(oldPath, newPath string) Result {
	if oldPath == "" || newPath == "" {
		return Result{Error: "Ruta de origen o destino no válida"}
	}
	if _, err := os.Stat(oldPath); err != nil {
		return Result{Error: "El archivo de origen no existe"}
	}
	a, _ := filepath.Abs(oldPath)
	b, _ := filepath.Abs(newPath)
	if a != b {
		if _, err := os.Stat(newPath); err == nil {
			return Result{Error: "Ya existe un archivo con ese nombre"}
		}
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		log.Warn("renameFile failed", err, logsvc.Ctx{"oldPath": oldPath, "newPath": newPath})
		return Result{Error: Describe(err)}
	}
	return Result{Success: true}
}

// Exists reports whether a path exists.
func Exists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// MTimeMs is a file's modification time in milliseconds (JS Date.now() scale, fractional).
func MTimeMs(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e6
}

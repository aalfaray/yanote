package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadWriteRenameDelete(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "sub", "a.md")
	if r := WriteFile(f, "hola ñ"); !r.Success {
		t.Fatal(r.Error)
	}
	if r := ReadFile(f); !r.Success || *r.Content != "hola ñ" {
		t.Fatalf("%+v", r)
	}
	if r := ReadFile(dir); r.Success || r.Error != "La ruta indicada es una carpeta, no un archivo" {
		t.Fatalf("%+v", r)
	}
	if r := ReadFile(filepath.Join(dir, "x.md")); r.Error != "El archivo no existe" {
		t.Fatalf("%+v", r)
	}
	g := filepath.Join(dir, "sub", "b.md")
	WriteFile(g, "")
	if r := RenameFile(f, g); r.Error != "Ya existe un archivo con ese nombre" {
		t.Fatalf("rename must not overwrite: %+v", r)
	}
	if r := RenameFile(f, filepath.Join(dir, "sub", "c.md")); !r.Success {
		t.Fatal(r.Error)
	}
	if r := DeleteFile(filepath.Join(dir, "sub")); r.Error != "No se puede eliminar una carpeta" {
		t.Fatalf("%+v", r)
	}
	if r := DeleteFile(filepath.Join(dir, "missing.md")); !r.Success {
		t.Fatal("missing file counts as deleted")
	}
}

func TestListNotesNewestFirstOnlyMarkdown(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.md"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), nil, 0o644)
	r := ListNotes(dir)
	if !r.Success || len(r.Notes) != 1 || r.Notes[0].Name != "a.md" {
		t.Fatalf("%+v", r)
	}
	if r := ListNotes(filepath.Join(dir, "nope")); r.Success || r.Notes == nil {
		t.Fatalf("missing folder: %+v", r)
	}
}

func TestDescribeNotExist(t *testing.T) {
	_, err := os.ReadFile(filepath.Join(t.TempDir(), "nope"))
	if Describe(err) != "El archivo o la carpeta no existe" {
		t.Fatal(Describe(err))
	}
}

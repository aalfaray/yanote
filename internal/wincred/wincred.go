// Package wincred reads and writes generic entries of the Windows Credential Manager (per user).
// Secrets only move between entries: they are never logged, shown or sent to the page.
package wincred

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procCredRead   = advapi32.NewProc("CredReadW")
	procCredWrite  = advapi32.NewProc("CredWriteW")
	procCredDelete = advapi32.NewProc("CredDeleteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	errNotFound             = syscall.Errno(1168) // ERROR_NOT_FOUND
)

// ErrNotFound means there is no such entry.
var ErrNotFound = errors.New("credential not found")

type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// Entry is a generic credential: its user name and secret blob.
type Entry struct {
	UserName string
	Blob     []byte
}

// Read returns a generic credential.
func Read(target string) (*Entry, error) {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil, err
	}
	var c *credential
	r, _, e := procCredRead.Call(uintptr(unsafe.Pointer(t)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		if e == errNotFound {
			return nil, ErrNotFound
		}
		return nil, e
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(c)))
	blob := make([]byte, c.CredentialBlobSize)
	if c.CredentialBlobSize > 0 {
		copy(blob, unsafe.Slice(c.CredentialBlob, c.CredentialBlobSize))
	}
	return &Entry{UserName: windows.UTF16PtrToString(c.UserName), Blob: blob}, nil
}

// Write creates or replaces a generic credential (kept on this computer, for this user).
func Write(target string, e *Entry) error {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	u, err := windows.UTF16PtrFromString(e.UserName)
	if err != nil {
		return err
	}
	c := credential{Type: credTypeGeneric, TargetName: t, UserName: u, Persist: credPersistLocalMachine, CredentialBlobSize: uint32(len(e.Blob))}
	if len(e.Blob) > 0 {
		c.CredentialBlob = &e.Blob[0]
	}
	if r, _, err := procCredWrite.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return err
	}
	return nil
}

// Delete removes a generic credential; a missing one counts as removed.
func Delete(target string) error {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	if r, _, e := procCredDelete.Call(uintptr(unsafe.Pointer(t)), credTypeGeneric, 0); r == 0 && e != errNotFound {
		return e
	}
	return nil
}

// Exists reports whether a generic credential is there.
func Exists(target string) bool {
	_, err := Read(target)
	return err == nil
}

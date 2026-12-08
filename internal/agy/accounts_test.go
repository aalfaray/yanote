package agy

import (
	"testing"

	"yanote/internal/wincred"
)

// memStore stands in for Credential Manager: tests never touch the real sign-in.
type memStore map[string]*wincred.Entry

func (m memStore) Read(t string) (*wincred.Entry, error) {
	if e, ok := m[t]; ok {
		return e, nil
	}
	return nil, wincred.ErrNotFound
}
func (m memStore) Write(t string, e *wincred.Entry) error { m[t] = e; return nil }
func (m memStore) Delete(t string) error                  { delete(m, t); return nil }

func newTestAccounts(t *testing.T) (*Accounts, memStore, map[string]any) {
	cfg := map[string]any{}
	a := NewAccounts(func() map[string]any { return cfg }, func(p map[string]any) {
		for k, v := range p {
			cfg[k] = v
		}
	}, t.TempDir())
	store := memStore{CredTarget: {UserName: "antigravity", Blob: []byte("token-principal")}}
	a.Cred = store
	email := "principal@gmail.com"
	a.ActiveEmail = func() string { return email }
	return a, store, cfg
}

func TestSwitchingSwapsTheSignIn(t *testing.T) {
	a, store, cfg := newTestAccounts(t)
	work, _ := a.Add("Trabajo")
	if s := a.Status(work.ID); s.LoggedIn {
		t.Fatal("a new account has no sign-in yet")
	}
	if s := a.Status("default"); !s.LoggedIn || *s.Email != "principal@gmail.com" {
		t.Fatalf("%+v", s)
	}
	if err := a.Activate(work.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := store[CredTarget]; ok {
		t.Fatal("the new account must start signed out so agy asks to sign in")
	}
	if string(store[stashTarget("default")].Blob) != "token-principal" || cfg[ownerKey] != work.ID {
		t.Fatal("the main sign-in must be kept aside")
	}
	// The user signs in with the work account
	store[CredTarget] = &wincred.Entry{UserName: "antigravity", Blob: []byte("token-trabajo")}
	if s := a.Status("default"); !s.LoggedIn || *s.Email != "principal@gmail.com" {
		t.Fatalf("the kept-aside account still counts as signed in: %+v", s)
	}
	if err := a.Activate("default", nil); err != nil {
		t.Fatal(err)
	}
	if string(store[CredTarget].Blob) != "token-principal" || string(store[stashTarget(work.ID)].Blob) != "token-trabajo" {
		t.Fatal("switching back must restore each sign-in")
	}
}

func TestBusyChatsBlockTheSwitch(t *testing.T) {
	a, store, _ := newTestAccounts(t)
	work, _ := a.Add("Trabajo")
	if err := a.Activate(work.ID, []string{"default"}); err != ErrOtherAccountBusy {
		t.Fatalf("want ErrOtherAccountBusy, got %v", err)
	}
	if string(store[CredTarget].Blob) != "token-principal" {
		t.Fatal("a refused switch must leave the sign-in alone")
	}
	if err := a.Activate("default", []string{"default", ""}); err != nil {
		t.Fatal("same account: nothing to swap")
	}
}

func TestRemovingTheActiveAccountGivesItBack(t *testing.T) {
	a, store, _ := newTestAccounts(t)
	work, _ := a.Add("Trabajo")
	_ = a.Activate(work.ID, nil)
	store[CredTarget] = &wincred.Entry{UserName: "antigravity", Blob: []byte("token-trabajo")}
	if !a.Remove(work.ID) {
		t.Fatal("remove")
	}
	if string(store[CredTarget].Blob) != "token-principal" {
		t.Fatal("the main account's sign-in must come back")
	}
	if _, ok := store[stashTarget(work.ID)]; ok {
		t.Fatal("the removed account's sign-in must be deleted")
	}
	if a.Remove("default") {
		t.Fatal("the main account can't be removed")
	}
}

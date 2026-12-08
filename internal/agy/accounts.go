package agy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"yanote/internal/accounts"
	"yanote/internal/envpath"
	"yanote/internal/logsvc"
	"yanote/internal/wincred"
)

var accLog = logsvc.Get("antigravityAccountService")

// CredTarget is where Antigravity CLI keeps its Google sign-in (Windows Credential Manager):
// one entry for the whole computer.
const CredTarget = "gemini:antigravity"

// ErrOtherAccountBusy: another Antigravity chat is running with another account.
var ErrOtherAccountBusy = errors.New("Hay otro chat de Antigravity abierto con otra cuenta. Ciérralo antes de cambiar: Antigravity solo admite una cuenta a la vez en el equipo.")

func stashTarget(id string) string { return "yanote:antigravity:" + id }

const (
	ownerKey  = "agyCredentialOwner"
	emailsKey = "agyAccountEmails"
)

// Accounts are several Antigravity (Google) accounts. Antigravity has a single sign-in per
// computer, so switching swaps that credential: the current one is kept aside under yanote's own
// name and the chosen account's is put in its place. Secrets only move between Credential
// Manager entries; they are never logged, shown or sent to the page.
type Accounts struct {
	*accounts.Registry
	mu sync.Mutex
	// Cred is the credential store (Windows Credential Manager; replaceable in tests)
	Cred CredStore
	// ActiveEmail reads the signed-in Google address agy shows (google_accounts.json)
	ActiveEmail func() string
}

// CredStore reads and writes generic credentials.
type CredStore interface {
	Read(target string) (*wincred.Entry, error)
	Write(target string, e *wincred.Entry) error
	Delete(target string) error
}

type winStore struct{}

func (winStore) Read(t string) (*wincred.Entry, error)  { return wincred.Read(t) }
func (winStore) Write(t string, e *wincred.Entry) error { return wincred.Write(t, e) }
func (winStore) Delete(t string) error                  { return wincred.Delete(t) }

func geminiDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini")
}

func readActiveEmail() string {
	b, err := os.ReadFile(filepath.Join(geminiDir(), "google_accounts.json"))
	if err != nil {
		return ""
	}
	var m struct {
		Active string `json:"active"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Active
}

// NewAccounts builds Antigravity's account list on the app config.
func NewAccounts(getConfig func() map[string]any, saveConfig func(map[string]any), root string) *Accounts {
	a := &Accounts{Cred: winStore{}, ActiveEmail: readActiveEmail}
	a.Registry = &accounts.Registry{
		ListKey: "agyAccounts", ActiveKey: "activeAgyAccount", Root: root, EnvVar: "YANOTE_AGY_ACCOUNT",
		DefaultDir: geminiDir, GetConfig: getConfig, SaveConfig: saveConfig,
	}
	return a
}

// owner is the account whose sign-in is in Antigravity's credential right now.
func (a *Accounts) owner() string {
	if o, _ := a.GetConfig()[ownerKey].(string); o != "" && a.Find(o) != nil {
		return o
	}
	return accounts.DefaultID
}

func (a *Accounts) emails() map[string]any {
	out := map[string]any{}
	if m, ok := a.GetConfig()[emailsKey].(map[string]any); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// Activate puts the account's sign-in in place. busy are the accounts of other running
// Antigravity chats: switching under them would mix their tokens up, so it is refused.
func (a *Accounts) Activate(id string, busy []string) error {
	if id == "" {
		id = accounts.DefaultID
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Find(id) == nil {
		return errors.New("Cuenta no encontrada")
	}
	own := a.owner()
	if own == id {
		return nil
	}
	for _, b := range busy {
		if b == "" {
			b = accounts.DefaultID
		}
		if b != id {
			return ErrOtherAccountBusy
		}
	}
	emails := a.emails()
	// Keep the current sign-in aside (or forget it: it was signed out outside yanote)
	cur, err := a.Cred.Read(CredTarget)
	switch {
	case err == nil:
		if err := a.Cred.Write(stashTarget(own), cur); err != nil {
			accLog.Error("could not keep the current Antigravity sign-in", err, logsvc.Ctx{"account": own})
			return errors.New("No se pudo guardar la sesión actual de Antigravity")
		}
		if e := a.ActiveEmail(); e != "" {
			emails[own] = e
		}
	case errors.Is(err, wincred.ErrNotFound):
		_ = a.Cred.Delete(stashTarget(own))
	default:
		accLog.Error("could not read the Antigravity sign-in", err, nil)
		return errors.New("No se pudo leer la sesión de Antigravity")
	}
	// Bring the chosen account's sign-in (none yet: agy will ask to sign in)
	if next, err := a.Cred.Read(stashTarget(id)); err == nil {
		if err := a.Cred.Write(CredTarget, next); err != nil {
			accLog.Error("could not restore the Antigravity sign-in", err, logsvc.Ctx{"account": id})
			return errors.New("No se pudo activar la cuenta de Antigravity")
		}
	} else if err := a.Cred.Delete(CredTarget); err != nil {
		accLog.Error("could not clear the Antigravity sign-in", err, nil)
		return errors.New("No se pudo activar la cuenta de Antigravity")
	}
	a.SaveConfig(map[string]any{ownerKey: id, emailsKey: emails})
	accLog.Info("Antigravity account switched", logsvc.Ctx{"from": own, "to": id})
	return nil
}

// Status tells whether the account has a sign-in (in place or kept aside).
type Status struct {
	Success  bool    `json:"success"`
	Error    string  `json:"error,omitempty"`
	LoggedIn bool    `json:"loggedIn"`
	Email    *string `json:"email"`
	Plan     *string `json:"plan"`
	Method   *string `json:"method"`
}

func (a *Accounts) has(target string) bool {
	_, err := a.Cred.Read(target)
	return err == nil
}

// Status of one account.
func (a *Accounts) Status(id string) Status {
	if a.Find(id) == nil {
		return Status{Error: "Cuenta no encontrada"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := Status{Success: true}
	var email string
	if id == a.owner() {
		s.LoggedIn = a.has(CredTarget)
		email = a.ActiveEmail()
	} else {
		s.LoggedIn = a.has(stashTarget(id))
		email, _ = a.emails()[id].(string)
	}
	method := "google"
	s.Method = &method
	if s.LoggedIn && strings.TrimSpace(email) != "" {
		s.Email = &email
	}
	return s
}

// Logout forgets the account's sign-in (for the account in place: Antigravity signs out on the PC).
func (a *Accounts) Logout(id string) accounts.SimpleResult {
	if a.Find(id) == nil {
		return accounts.SimpleResult{Error: "Cuenta no encontrada"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == a.owner() {
		if err := a.Cred.Delete(CredTarget); err != nil {
			return accounts.SimpleResult{Error: err.Error()}
		}
	}
	if err := a.Cred.Delete(stashTarget(id)); err != nil {
		return accounts.SimpleResult{Error: err.Error()}
	}
	return accounts.SimpleResult{Success: true}
}

// Remove forgets an account and its kept sign-in. If its sign-in is in place, the main
// account's comes back first.
func (a *Accounts) Remove(id string) bool {
	if id == accounts.DefaultID || a.Find(id) == nil {
		return false
	}
	if a.owner() == id {
		if err := a.Activate(accounts.DefaultID, nil); err != nil {
			accLog.Warn("could not give the sign-in back to the main account", err, nil)
		}
	}
	if err := a.Cred.Delete(stashTarget(id)); err != nil {
		accLog.Warn("could not delete a removed account's sign-in", err, nil)
	}
	return a.Registry.Remove(id)
}

// LoginCommand activates the account and returns the line that runs Antigravity's own sign-in.
func (a *Accounts) LoginCommand(id string, busy []string) (string, error) {
	if err := a.Activate(id, busy); err != nil {
		return "", err
	}
	exe := FindExecutable(envpath.WithFreshPath(envpath.Current()))
	call := "agy"
	if exe != "" {
		call = "& " + envpath.PSQuote(exe)
	}
	return call + " acp --login", nil
}

// CopySession: Antigravity keeps conversations on this computer for every account, so a chat
// resumes with another account as it is.
func (a *Accounts) CopySession(string, string, string) accounts.SimpleResult {
	f := false
	return accounts.SimpleResult{Success: true, Copied: &f}
}

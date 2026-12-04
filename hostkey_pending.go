package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/scrypt"
)

// Host keys a batch pins while the vault is locked (a 予約 round, or a batch
// started by hand still running at the lock) wait in a.pendingPins for the
// next unlock. Quitting before that unlock used to lose them: the next locked
// round took the device's key as a first sight again (review 2026-12-04 B).
//
// They are kept on disk too, in data\hostkeys-pending.enc next to the vault,
// sealed like the vault: AES-256-GCM under a key scrypt derives (the vault's
// cost) from the master password with a salt of the file's own. The key is
// derived at the Lock — the last moment the password is known — in the
// background, and only when something can still pin (enabled schedules, a
// batch running); it opens this file alone, never the vault (another salt),
// and is dropped at the next unlock. The next Unlock opens the file with the
// password typed, adds its keys where the vault has none (a first sight
// never replaces a pin), saves the vault and removes the file.

const pinFileName = "hostkeys-pending.enc"

var pinFileMagic = []byte("PLTRPIN1")

const (
	pinSaltLen  = 16
	pinNonceLen = 12
)

// pinScryptN is the scrypt cost (the vault's; tests lower it).
var pinScryptN = 1 << 17

// pinSealKey is the key the pending pins are sealed with while locked.
type pinSealKey struct {
	salt, key []byte
}

func derivePinKey(password string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(password), salt, pinScryptN, 8, 1, 32)
}

func sealPins(k *pinSealKey, pins map[string]string) ([]byte, error) {
	plain, err := json.Marshal(pins)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, pinNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{}, pinFileMagic...)
	out = append(out, k.salt...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plain, pinFileMagic), nil
}

var errPinFile = errors.New("pending host key file does not open")

func openPins(password string, data []byte) (map[string]string, error) {
	n := len(pinFileMagic)
	if len(data) < n+pinSaltLen+pinNonceLen || string(data[:n]) != string(pinFileMagic) {
		return nil, errPinFile
	}
	salt := data[n : n+pinSaltLen]
	nonce := data[n+pinSaltLen : n+pinSaltLen+pinNonceLen]
	key, err := derivePinKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, data[n+pinSaltLen+pinNonceLen:], pinFileMagic)
	if err != nil {
		return nil, errPinFile
	}
	var pins map[string]string
	if err := json.Unmarshal(plain, &pins); err != nil {
		return nil, errPinFile
	}
	return pins, nil
}

// pendingPinsPath is the file beside the vault.
func (a *App) pendingPinsPath() string {
	return filepath.Join(filepath.Dir(a.vaultPath), pinFileName)
}

// armPinSealLocked starts deriving the key the pins of this lock are sealed
// with (the caller holds a.mu, at the Lock, the vault still open).
func (a *App) armPinSealLocked(password string) {
	a.disarmPinSealLocked()
	if password == "" || (a.schedInv == nil && !a.runActive && len(a.pinFileTaken) == 0) {
		return // nothing can pin a host key until the next unlock, nor waits unsaved
	}
	gen := a.pinGen
	ready := make(chan struct{})
	a.pinReady = ready
	go func() {
		defer close(ready)
		defer recoverGo("pinSeal")
		salt := make([]byte, pinSaltLen)
		if _, err := rand.Read(salt); err != nil {
			return
		}
		key, err := derivePinKey(password, salt)
		if err != nil {
			return
		}
		a.mu.Lock()
		ok := a.pinGen == gen && a.inv == nil
		if ok {
			a.pinKey = &pinSealKey{salt: salt, key: key}
		}
		has := len(a.pendingPins) > 0 || len(a.pinFileTaken) > 0
		a.mu.Unlock()
		if !ok {
			clear(key)
			return
		}
		if has {
			_ = a.writePendingPinsFile()
		}
	}()
}

// disarmPinSealLocked drops the key (unlock, a new or reset vault; the
// caller holds a.mu): a derivation still running finds its generation gone.
func (a *App) disarmPinSealLocked() {
	a.pinGen++
	if a.pinKey != nil {
		clear(a.pinKey.key)
	}
	a.pinKey, a.pinReady = nil, nil
}

// writePendingPinsFile seals the pins pinned while locked into the file
// (all of them each time; nothing while unlocked or before the key is
// there — the exit waits for it), with those an earlier unlock took in
// and no save wrote (pinFileTaken): the file held them, and this write
// used to replace them (review 2026-12-04 3rd B).
func (a *App) writePendingPinsFile() error {
	a.pinFileMu.Lock()
	defer a.pinFileMu.Unlock()
	a.mu.Lock()
	if a.inv != nil || a.pinKey == nil || (len(a.pendingPins) == 0 && len(a.pinFileTaken) == 0) {
		a.mu.Unlock()
		return nil
	}
	k := &pinSealKey{salt: a.pinKey.salt, key: append([]byte{}, a.pinKey.key...)}
	pins := maps.Clone(a.pinFileTaken)
	if pins == nil {
		pins = map[string]string{}
	}
	maps.Copy(pins, a.pendingPins) // a pin of this lock is the newer
	path := a.pendingPinsPath()
	a.mu.Unlock()
	defer clear(k.key)
	data, err := sealPins(k, pins)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// savePendingPinsForExit is the exit's: pins still waiting for an unlock
// are written to the file, waiting up to max for the key the Lock started.
// With the vault open, the pins an unlock took in that no save has written
// are (writeTakenPinsFile).
func (a *App) savePendingPinsForExit(max time.Duration) {
	a.mu.Lock()
	ready := a.pinReady
	need := a.inv == nil && (len(a.pendingPins) > 0 || len(a.pinFileTaken) > 0)
	open := a.inv != nil && len(a.pinFileTaken) > 0
	a.mu.Unlock()
	if open {
		_ = a.writeTakenPinsFile()
		return
	}
	if !need {
		return
	}
	if ready != nil {
		select {
		case <-ready:
		case <-time.After(max):
		}
	}
	// A write that fails leaves things as they were before this file existed
	// (the pins wait in memory only, lost with the exit).
	_ = a.writePendingPinsFile()
}

// writeTakenPinsFile is the exit's while the vault is open: the pins an
// unlock took in from the file that no save has written to the vault yet
// (pinFileTaken: a vault opened read-only, a save that fails) are sealed
// into the file again, under the password the vault is open with. Clearing
// one of them removes the file (forgetTakenPinLocked), and the others then
// waited in memory alone: quitting without a lock lost them, and their
// devices were first sights again (review 2026-12-05). Only what is still
// in pinFileTaken is written, so a cleared key does not come back.
//
// The key is derived outside a.mu (scrypt); the file is sealed and written
// under it, from pinFileTaken as it is then — a save that went through
// meanwhile (pinFileTaken nil, the file removed) is not undone.
func (a *App) writeTakenPinsFile() error {
	a.pinFileMu.Lock()
	defer a.pinFileMu.Unlock()
	a.mu.Lock()
	password := a.password
	need := a.inv != nil && password != "" && len(a.pinFileTaken) > 0
	a.mu.Unlock()
	if !need {
		return nil
	}
	salt := make([]byte, pinSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	key, err := derivePinKey(password, salt)
	if err != nil {
		return err
	}
	defer clear(key)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil || a.password != password || len(a.pinFileTaken) == 0 {
		return nil
	}
	data, err := sealPins(&pinSealKey{salt: salt, key: key}, a.pinFileTaken)
	if err != nil {
		return err
	}
	path := a.pendingPinsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readPendingPinsFile opens the file with the password just accepted by the
// vault (the caller holds pinFileMu). ok: there was a file and it opened.
// One that does not open with it (sealed under another vault's password,
// damaged) is of no use to this vault and is removed: left, every unlock
// ran scrypt on it again for nothing (review 2026-12-04 3rd B).
func (a *App) readPendingPinsFile(password string) (map[string]string, bool) {
	data, err := os.ReadFile(a.pendingPinsPath())
	if err != nil {
		return nil, false
	}
	pins, err := openPins(password, data)
	if err != nil {
		_ = os.Remove(a.pendingPinsPath())
		return nil, false
	}
	return pins, true
}

// dropTakenPinFileLocked removes the file once a save has written the pins
// an unlock took in from it (saveVaultLocked; the caller holds a.mu). Not
// under pinFileMu (taken before a.mu, never after): the file is written
// only while the vault is locked, and an unlock holds pinFileMu until it
// has the vault open, so no write of the file runs while this does. A
// removal that fails keeps pinFileTaken, for the next save to try again.
func (a *App) dropTakenPinFileLocked() {
	if a.pinFileTaken == nil {
		return
	}
	if err := os.Remove(a.pendingPinsPath()); err != nil && !os.IsNotExist(err) {
		return
	}
	_ = os.Remove(a.pendingPinsPath() + ".tmp")
	a.pinFileTaken = nil
}

// forgetTakenPinLocked: a host key the user clears (ClearHostKeys and the
// like; the caller holds a.mu, the vault open) is not taken in from the
// file again at the next unlock, nor carried over a lock — even when the
// save of the clearing fails (review 2026-12-04 3rd B). The other pins
// taken in stay in pinFileTaken: a lock writes them into the file again,
// and so does an exit with the vault open (writeTakenPinsFile).
func (a *App) forgetTakenPinLocked(addr string) {
	if a.pinFileTaken == nil {
		return
	}
	delete(a.pinFileTaken, addr)
	_ = os.Remove(a.pendingPinsPath())
	_ = os.Remove(a.pendingPinsPath() + ".tmp")
}

// mergeFilePins adds the file's pins where the vault has no key (a first
// sight never replaces a pin the vault holds).
func mergeFilePins(known map[string]string, pins map[string]string) map[string]string {
	for addr, fp := range pins {
		if addr == "" || fp == "" {
			continue
		}
		if known == nil {
			known = map[string]string{}
		}
		if _, ok := known[addr]; !ok {
			known[addr] = fp
		}
	}
	return known
}

// removePendingPinsFile drops the file (a new or reset vault starts without
// an old one's pins).
func (a *App) removePendingPinsFile() {
	a.pinFileMu.Lock()
	defer a.pinFileMu.Unlock()
	_ = os.Remove(a.pendingPinsPath())
	_ = os.Remove(a.pendingPinsPath() + ".tmp")
}

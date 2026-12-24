package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/kojio145/palaterm/internal/bundle"
	"github.com/kojio145/palaterm/internal/csvio"
	"github.com/kojio145/palaterm/internal/guard"
	"github.com/kojio145/palaterm/internal/history"
	"github.com/kojio145/palaterm/internal/logstore"
	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
	runpkg "github.com/kojio145/palaterm/internal/runner"
	"github.com/kojio145/palaterm/internal/session"
	"github.com/kojio145/palaterm/internal/vault"
)

// App is the Wails-bound backend. Its exported methods are callable from the
// frontend as window.go.main.App.<Method>.
type App struct {
	ctx       context.Context
	profiles  *profile.Registry
	runner    *runpkg.Runner
	vaultPath string

	mu       sync.Mutex
	password string           // held in memory only after unlock
	inv      *model.Inventory // nil until unlocked

	runCancel context.CancelFunc
	runActive bool        // a batch is in progress (blocks a second concurrent batch)
	runReq    *RunRequest // the by-hand batch's request while it runs (GetRunStatus)
	runSched  string      // the 予約 running it ("" = started by hand)
	// swapping: 入れ替えて起動し直す is under way (SwapUpdateAndRestart):
	// no batch starts — a 予約 waits as for a busy slot, one by hand is
	// refused — until PalaTerm ends, or the swap is undone (review
	// 2026-12-10). A batch started then was cut short by the quit.
	swapping bool

	// Host keys pinned during a batch are saved shortly after, together
	// (persistSoon), not one vault write per device inside the handshake.
	persistMu      sync.Mutex
	persistTimer   *time.Timer
	persistPending bool
	persistRun     sync.Mutex // held while a pending save is written

	// Open terminal windows → their stdin (LockTerminals).
	termsMu sync.Mutex
	terms   map[*exec.Cmd]*termChild
	termSeq int

	lang string // UI language, for the backend's own dialogs

	// Host keys pinned by a batch while the vault was locked, saved at the
	// next unlock — and sealed into data\hostkeys-pending.enc meanwhile, so
	// an exit before that unlock does not lose them (hostkey_pending.go):
	// pinKey is the key they are sealed with (derived at the Lock; pinGen
	// tells a derivation from an earlier lock, pinReady closes when it ends),
	// pinFileMu orders the file's writes against the unlock that takes it.
	pendingPins map[string]string
	pinKey      *pinSealKey
	pinGen      uint64
	pinReady    chan struct{}
	pinFileMu   sync.Mutex
	// pinFileTaken: the pins an Unlock took in from that file (or carried
	// over a lock, see below) that no save has written to the vault yet —
	// nil when there are none. The file is removed at the first save that
	// succeeds (saveVaultLocked) and when a host key is forgotten
	// (forgetTakenPinsLocked): left, the next unlock took it in again and
	// brought back a key the user had since cleared. Kept over a lock
	// (still unsaved: a failed save, a read-only vault) and written into
	// the file with that lock's own pins, which used to replace them
	// (review 2026-12-04 3rd B).
	pinFileTaken map[string]string

	// runRecent: the run tab's 最近使ったグループ (🔍 探す), newest first, in
	// memory only — a group name is a customer or site name and goes into
	// no Web storage, yet the list has to outlive the page reloads of a lock
	// and a language switch (review 2026-12-04 B, run_recent.go).
	runRecent []string

	lastDone *RunDone // the last batch's results (GetRunStatus)
	quitting bool     // ConfirmQuit: close without asking again

	// 予約: the scheduler's state, the copy of what the enabled schedules
	// need kept while the vault is locked (schedCopy), and the tray menu's
	// 終了 (close for real instead of hiding into the tray).
	sched    schedState
	schedInv *model.Inventory
	trayQuit bool

	// readOnly: the open vault was saved by a newer PalaTerm and is not
	// written back (see Unlock). unlockInfo is what the last Unlock found
	// for the page to say (GetUnlockInfo).
	readOnly   bool
	unlockInfo UnlockInfo

	// The command-set / profile file read last, waiting for the answer to
	// its name conflict (ResolveFileImport).
	pendingImport *pendingImport

	// The file PickImportFile's dialog chose last: the only one
	// PreviewImportFile / ApplyImport read (the page hands the path back).
	importPath string
	// importSig is the SHA-256 of what the last preview of importPath read
	// (importSig): ApplyImport reads the file again and applies it only
	// when it is still that (review 2026-12-10).
	importSig string

	// The device list PickListFile's dialog chose last: the only file the
	// 一覧の取り込み bindings read (pickedList), as importPath above.
	listPath string

	// runProg counts the running batch's devices for the lock screen
	// (GetRunCounts): numbers only, never a name. runSeen is the devices
	// counted so far (by name, in memory only).
	runProg runCounts
	runSeen map[string]bool
	// runLast is each device's last event of the batch started by hand,
	// by name: a page reloaded mid-run (ロック → 解錠) rebuilds its rows
	// from it instead of showing every device as 順番待ち (GetRunStatus).
	runLast map[string]runpkg.Event
	// snapSeq counts snapshotLocked's snapshots (persistOr; review 2026-12-04 B).
	snapSeq uint64
	// snapBase is the snapshot of a change whose save failed while a later
	// change had begun (so it could not be put back then): the next failed
	// save puts the inventory back to it, undoing both; any save that
	// succeeds clears it (persistOr; review 2026-12-04 2nd B).
	snapBase *invSnapshot
	saveSeq  uint64 // vault saves that succeeded (invSnapshot.saves)
	// snapDone: the snapshots whose persistOr has ended (the recent ones):
	// snapBase is put back only when every change begun after it has ended
	// — one still saving would report saved a change put back under it.
	snapDone map[uint64]bool
}

// vaultHostKeys is the batch runner's session.HostKeyStore backed by the
// vault. A type of its own, not App: every exported App method is a Wails
// binding, and GetHostKey / SetHostKey on App let the page read any pin
// and replace one (even while locked, through pendingPins).
type vaultHostKeys struct{ a *App }

// hostKeys is the vault-backed store the runner uses between batches.
func (a *App) hostKeys() session.HostKeyStore { return &vaultHostKeys{a} }

func (h *vaultHostKeys) GetHostKey(addr string) string { return h.a.pinnedHostKey(addr) }

func (h *vaultHostKeys) SetHostKey(addr, fingerprint string) { h.a.pinHostKey(addr, fingerprint) }

// UnlockInfo is what the lock screen asks after an Unlock: a backup that can
// replace a damaged vault (BackupAt, after a failed unlock), a vault saved by
// a newer PalaTerm (opened read-only), profiles given new keys.
type UnlockInfo struct {
	BackupAt string   `json:"backupAt,omitempty"`
	Newer    bool     `json:"newer,omitempty"`
	SavedBy  string   `json:"savedBy,omitempty"`
	ReadOnly bool     `json:"readOnly,omitempty"`
	Rekeyed  []string `json:"rekeyed,omitempty"`
}

// errReadOnly refuses a save to a vault a newer PalaTerm wrote.
var errReadOnly = errors.New("この保管庫は新しい版の PalaTerm で保存されているため、読み取り専用で開いています（この版で保存すると新しい版の設定が消えます）。変更は保存されていません")

// backupWorthTrying: the vault file is there but did not decrypt or parse —
// the failures a damaged file gives (not a missing or locked one).
func backupWorthTrying(err error) bool {
	return errors.Is(err, vault.ErrWrongPassword) ||
		strings.Contains(err.Error(), "not a PalaTerm vault file") ||
		strings.Contains(err.Error(), "corrupted inventory json")
}

// GetUnlockInfo returns what the last Unlock found (see UnlockInfo).
func (a *App) GetUnlockInfo() UnlockInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	info := a.unlockInfo
	info.ReadOnly = a.inv != nil && a.readOnly
	return info
}

// RestoreVaultBackup puts the vault's previous generation back (the lock
// screen's answer to a damaged vault) and unlocks it. The damaged file is
// kept beside it; its file name is returned.
func (a *App) RestoreVaultBackup(password string) (string, error) {
	if !a.locked() {
		return "", fmt.Errorf("保管庫は既に開いています")
	}
	if _, _, err := vault.LoadBackup(a.vaultPath, password); err != nil {
		return "", fmt.Errorf("1 世代前の控えを開けません")
	}
	kept, err := vault.RestoreBackup(a.vaultPath, time.Now())
	if err != nil {
		return "", err
	}
	// No vault was there to keep (review 2026-12-04 S-3): no name, not ".".
	name := ""
	if kept != "" {
		name = filepath.Base(kept)
	}
	if err := a.Unlock(password); err != nil {
		return name, err
	}
	return name, nil
}

// AllowOlderSave lets this PalaTerm save a vault a newer one wrote — the
// user's choice, knowing what the newer version added is lost.
func (a *App) AllowOlderSave() {
	a.mu.Lock()
	a.readOnly = false
	a.unlockInfo.ReadOnly = false
	a.mu.Unlock()
}

// saveVaultLocked (caller holds a.mu) writes the open vault under password.
func (a *App) saveVaultLocked(password string) error {
	if a.readOnly {
		return errReadOnly
	}
	err := vault.Save(a.vaultPath, password, a.inv)
	if err == nil {
		a.saveSeq++
		a.snapBase = nil // memory and the vault agree again (persistOr)
		a.dropTakenPinFileLocked()
	}
	return err
}

// NewApp constructs the backend with the vault stored next to the executable
// (portable: the whole tool + its encrypted data travel together).
func NewApp() *App {
	reg := profile.NewRegistry()
	a := &App{
		terms:     map[*exec.Cmd]*termChild{},
		profiles:  reg,
		runner:    runpkg.New(reg),
		vaultPath: defaultVaultPath(),
	}
	a.sched.kick = make(chan struct{}, 1)
	a.runner.HostKeys = a.hostKeys() // TOFU host key pinning backed by the vault
	// A panic inside one device's run fails that device; it is written to
	// data\error.log like one that ends a batch (review 2026-11-07 F-C-3).
	a.runner.OnPanic = func(where string, p any) { logPanic("runner "+where, p) }
	vault.Writer = appVersion
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	// Back from another program (Alt+Tab, the taskbar) the frame kept the
	// keyboard: a cell selected in 表で編集 took no typing until it was
	// clicked again. The terminal and paste windows have had this watch
	// since v1.9.19 (see keepKeyboardOnWebview).
	go keepKeyboardOnWebview(ctx)
	// On screen at once (the old fit), then where it was last closed:
	// placeMainWindow runs in the background and may not find the window
	// on a slow start.
	mainWin.fit(ctx)
	placeMainWindow()
	// Materialize the tool's folder layout next to the exe so users can find
	// everything: logs / export destinations / internal parts (data).
	for _, d := range []string{"logs", filepath.Join("export", "bundles"), filepath.Join("export", "command-sets"), filepath.Join("export", "os-profiles"), "data"} {
		_ = os.MkdirAll(filepath.Join(exeDir(), d), 0o755)
	}
	// What those folders hold is this user's (the vault, exported
	// passwords, device logs): on Windows a 0600 file inherits the folder's
	// ACL, so the folders themselves are limited to the user and SYSTEM
	// (acl_windows.go; a failure is logged, never fatal). The default log
	// root only — a log folder the user chose is theirs to permission.
	go func() {
		defer recoverGo("protectAppFolders")
		for _, d := range []string{"data", "export", "logs"} {
			protectFolder(filepath.Join(exeDir(), d))
		}
	}()
	// Keep a JSON of every default OS profile on disk (written only when the
	// file is missing — user-edited exports are never overwritten). Combined
	// with delete never touching these files, a removed default can always be
	// brought back via ファイル読込. Files from the short-lived regex-export
	// era (they carry a "regex" field) are replaced: imported as plain text
	// they would never match.
	profDir := filepath.Join(exeDir(), "export", "os-profiles")
	for _, p := range profile.Defaults() {
		path := filepath.Join(profDir, bundle.FileNameSafe(p.Name)+".json")
		if data, err := os.ReadFile(path); err == nil && !strings.Contains(string(data), `"regex"`) {
			continue
		}
		_, _ = bundle.WriteProfileJSON(profDir, p)
	}
	// GUI windows killed before they could delete their WebView2 profile
	// (a forced quit, a power cut) left the device's session on disk.
	go cleanStaleGUIProfiles()
	a.sched.mu.Lock()
	a.sched.statePath = schedCheckedPath() // the schedules' last look, kept across a restart
	a.sched.mu.Unlock()
	go a.schedLoop()
}

// ---- SSH host key pinning (session.HostKeyStore, see vaultHostKeys) ----

// pinnedHostKey returns the pinned fingerprint for addr ("host:port"), or "".
func (a *App) pinnedHostKey(addr string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return ""
	}
	return a.inv.KnownHostKeys[addr]
}

// pinHostKey pins addr's fingerprint on first sight and persists the vault.
func (a *App) pinHostKey(addr, fingerprint string) {
	a.mu.Lock()
	if a.inv == nil {
		// Locked while a batch runs: keep the pin for the next unlock.
		if a.pendingPins == nil {
			a.pendingPins = map[string]string{}
		}
		a.pendingPins[addr] = fingerprint
		a.mu.Unlock()
		// Kept on disk too (sealed), so quitting before the unlock does not
		// lose it (review 2026-12-04 B). Not in the handshake: in the
		// background, a few hundred bytes.
		go func() {
			defer recoverGo("writePendingPinsFile")
			_ = a.writePendingPinsFile()
		}()
		return
	}
	if a.inv.KnownHostKeys == nil {
		a.inv.KnownHostKeys = map[string]string{}
	}
	a.inv.KnownHostKeys[addr] = fingerprint
	a.mu.Unlock()
	a.persistSoon()
}

// pinChildHostKey records a host key a terminal window (--connect) saw for
// the first time and accepted (termEventPinHostKey; review 2026-12-10 A-3):
// the child never writes the vault, so a device used only in terminal
// windows used to be a first sight again at every window. Only where the
// vault has no key for addr (mergeFilePins' rule): a pin the vault holds is
// never replaced from a child — "機器を交換したので許可して再接続" drops the
// stale pin first (termEventClearHostKey, read before this line on the same
// pipe). With the vault locked the key is dropped: no new terminal window
// opens until the unlock, and the window holds it for its own lifetime.
func (a *App) pinChildHostKey(addr, fingerprint string) {
	if addr == "" || fingerprint == "" {
		return
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return
	}
	if _, ok := a.inv.KnownHostKeys[addr]; ok {
		a.mu.Unlock()
		return
	}
	a.inv.KnownHostKeys = mergeFilePins(a.inv.KnownHostKeys, map[string]string{addr: fingerprint})
	a.mu.Unlock()
	a.persistSoon()
}

// persistSoon saves the vault a moment from now, folding the requests that
// arrive meanwhile into one write. Pinning a host key happens inside the SSH
// handshake: saving the vault there (its key derivation takes a while) under
// a.mu made a first run against many new devices queue every handshake
// behind the previous save until connections timed out, and froze the UI.
func (a *App) persistSoon() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	a.persistPending = true
	if a.persistTimer != nil {
		return
	}
	a.persistTimer = time.AfterFunc(700*time.Millisecond, func() { a.writePending() })
}

// writePending saves if a save is still pending. persistRun is held through
// the write, so flushPersist (before Lock clears the vault from memory, and
// on exit) waits for a save already under way instead of returning while it
// runs — the timer firing just as the vault was locked used to lose the pin.
func (a *App) writePending() {
	a.persistRun.Lock()
	defer a.persistRun.Unlock()
	a.persistMu.Lock()
	pending := a.persistPending
	a.persistPending = false
	if a.persistTimer != nil {
		a.persistTimer.Stop()
		a.persistTimer = nil
	}
	a.persistMu.Unlock()
	if pending {
		_ = a.persist()
	}
}

// flushPersist writes a save persistSoon still has pending, now.
func (a *App) flushPersist() { a.writePending() }

// shutdown runs when the main window closes.
func (a *App) shutdown(ctx context.Context) {
	saveMainPlacement()
	// A batch still running is stopped like ■ 中止 and given a moment to
	// finish: its devices log out and the run's summary is written, so the
	// run shows in 実行履歴 as stopped instead of being cut off mid-way.
	a.stopRunForExit(5 * time.Second)
	a.waitSchedRuns(5 * time.Second) // the stopped 予約 round writes its line after execBatch returns
	// Host keys a round pinned while locked, sealed to disk for the next
	// unlock (the round above has ended: nothing pins after this).
	a.savePendingPinsForExit(5 * time.Second)
	closeGUIWindows()
	closeCmdsetWindows()
	a.flushPersist()
	trayHide()
	armWake(time.Time{})
	// Ask the terminal windows to close their sessions first, so each writes
	// its log summary (killed outright, they left an empty or unsummarised
	// run in 実行履歴), and give the GUI windows the moment they need to
	// delete their WebView2 profiles (killed, they leave the device's
	// cookies on disk until the next GUI window cleans up); then end
	// whatever is left.
	if a.openTerminals() > 0 {
		a.sendToTerminals(termCloseLine)
	}
	for i := 0; i < 30 && (a.openTerminals() > 0 || openGUIWindows() > 0); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	endChildren()
	// The holder line (PC name, Windows user) is for the refusal while the
	// app runs, not for whoever reads the folder later.
	releaseDataLock()
}

// stopRunForExit cancels the running batch (by hand or a 予約) and waits up
// to max for it to wind up (execBatch clears runActive after writing the
// summary). It reports whether the batch finished in time.
func (a *App) stopRunForExit(max time.Duration) bool {
	a.mu.Lock()
	active := a.runActive
	a.mu.Unlock()
	if !active {
		return true
	}
	a.cancelRun()
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		active = a.runActive
		a.mu.Unlock()
		if !active {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// ClearHostKeys drops the pinned host key of one device — its own, never a
// jump host's, which other devices share — so a legitimately replaced device
// can be re-pinned on the next connection.
func (a *App) ClearHostKeys(id string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	idx := a.inv.DeviceIndex(id)
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("機器が見つかりません")
	}
	// The key is pinned under the chain as connected: the own jump host
	// in front when the device goes through it. The name without it goes too
	// (pinned before the device used the own jump host).
	dev := a.inv.Devices[idx]
	resolved := a.inv.ResolveCredentials(dev)
	direct := dev.WithoutBastions() // 踏み台を使わない: pinned under the bare address
	names := []string{dev.OwnHostKeyName(), resolved.OwnHostKeyName(), direct.OwnHostKeyName()}
	// The same device by its other routes (予備の経路): its key there too.
	for n := 1; n <= len(dev.AltRoutes); n++ {
		v := dev.ViaRoute(n)
		rv := a.inv.ResolveCredentials(v)
		names = append(names, v.OwnHostKeyName(), rv.OwnHostKeyName())
	}
	for _, addr := range names {
		delete(a.inv.KnownHostKeys, addr)
		a.forgetTakenPinLocked(addr)
	}
	a.mu.Unlock()
	return a.persist()
}

// ClearHopHostKeys drops the pinned host key of one of a device's jump hosts
// (hop: 0-based in the chain as connected, the own jump hosts first; -1 =
// every hop of the device) — the way out when a jump host was replaced
// and every device behind it fails with 「踏み台N段目のホストキーが前回接続時と
// 異なります」. The device's own pin stays. Asked for by a button, after a
// confirmation, never from a connection's mismatch prompt (that one only
// ever lets the device's own key go).
func (a *App) ClearHopHostKeys(id string, hop int) error {
	return a.clearHopHostKeys(id, 0, hop)
}

// ClearRouteHopHostKeys is ClearHopHostKeys for a jump host of one of the
// device's other routes (予備の経路, route 1-based): hop counts in that
// route's chain as connected, the own jump hosts first when the route goes
// through them.
func (a *App) ClearRouteHopHostKeys(id string, route, hop int) error {
	if route < 1 {
		return fmt.Errorf("予備の経路が見つかりません")
	}
	return a.clearHopHostKeys(id, route, hop)
}

func (a *App) clearHopHostKeys(id string, route, hop int) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	idx := a.inv.DeviceIndex(id)
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("機器が見つかりません")
	}
	dev := a.inv.Devices[idx]
	if route > len(dev.AltRoutes) {
		a.mu.Unlock()
		return fmt.Errorf("予備の経路が見つかりません")
	}
	dev = dev.ViaRoute(route) // 0: the usual route
	resolved := a.inv.ResolveCredentials(dev)
	// Pinned under the chain as connected (own jump hosts in front) and,
	// from before the device used the own jump hosts, without them.
	var hops []string
	for _, d := range []model.Device{resolved, dev} {
		names := d.HostKeyNames()
		hops = append(hops, names[:len(names)-1]...)
	}
	n := len(resolved.ActiveBastions())
	if n == 0 {
		a.mu.Unlock()
		return fmt.Errorf("この機器は踏み台を使っていません")
	}
	if hop >= n {
		a.mu.Unlock()
		return fmt.Errorf("踏み台%d段目はありません（%d段まで）", hop+1, n)
	}
	if hop >= 0 {
		hops = []string{resolved.HostKeyNames()[hop]}
	} // negative: every hop
	for _, addr := range hops {
		delete(a.inv.KnownHostKeys, addr)
		a.forgetTakenPinLocked(addr)
	}
	a.mu.Unlock()
	return a.persist()
}

// ClearMyBastionHostKeys drops the pinned host keys of the user's own jump
// hosts (自分の踏み台), every hop: the way out when one was replaced. The
// devices' own pins stay.
func (a *App) ClearMyBastionHostKeys() error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	via := ""
	n := 0
	for _, b := range a.inv.MyBastions {
		if b.Host == "" {
			continue
		}
		n++
		addr := model.HopAddr(b.Host, b.EffectivePort())
		// Pinned under the bare address (commands typed on the hop) or
		// under the chain that leads to it (SSH tunnel).
		via = model.TunnelName(via, addr)
		delete(a.inv.KnownHostKeys, addr)
		delete(a.inv.KnownHostKeys, via)
		a.forgetTakenPinLocked(addr)
		a.forgetTakenPinLocked(via)
	}
	if n == 0 {
		a.mu.Unlock()
		return fmt.Errorf("自分の踏み台が設定されていません")
	}
	a.mu.Unlock()
	return a.persist()
}

// memHostKeys is the terminal child process's in-memory HostKeyStore, seeded
// from the vault's pinned keys (the child never writes the vault back).
type memHostKeys struct {
	mu sync.Mutex
	m  map[string]string
}

// runHostKeys is a batch's host-key store: checks go to the copy taken at
// the start of the run, new pins to the copy and to the vault (held for the
// next unlock if the vault is locked by then).
type runHostKeys struct {
	mem *memHostKeys
	app *App
}

func (r *runHostKeys) GetHostKey(addr string) string { return r.mem.GetHostKey(addr) }

func (r *runHostKeys) SetHostKey(addr, fp string) {
	r.mem.SetHostKey(addr, fp)
	r.app.pinHostKey(addr, fp)
}

func newMemHostKeys(seed map[string]string) *memHostKeys {
	s := &memHostKeys{m: map[string]string{}}
	for k, v := range seed {
		s.m[k] = v
	}
	return s
}

func (s *memHostKeys) GetHostKey(addr string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[addr]
}

func (s *memHostKeys) SetHostKey(addr, fp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[addr] = fp
}

// Delete forgets the pin for addr.
func (s *memHostKeys) Delete(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, addr)
}

// exeDir returns the folder PalaTerm.exe runs from (the user-facing tool folder).
func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

// defaultVaultPath keeps the encrypted vault under <exe>\data\ (internal
// parts live there so the exe's folder stays tidy). A vault from the old
// layout (directly next to the exe) is moved in on first access.
func defaultVaultPath() string {
	dir := exeDir()
	dataDir := filepath.Join(dir, "data")
	newPath := filepath.Join(dataDir, "palaterm_vault.enc")
	oldPath := filepath.Join(dir, "palaterm_vault.enc")
	if _, err := os.Stat(newPath); os.IsNotExist(err) {
		if _, err2 := os.Stat(oldPath); err2 == nil {
			if os.MkdirAll(dataDir, 0o755) != nil || os.Rename(oldPath, newPath) != nil {
				return oldPath
			}
			return newPath
		}
	}
	_ = os.MkdirAll(dataDir, 0o755)
	return newPath
}

// ---- Vault lifecycle ----

// VaultExists reports whether an encrypted inventory is already present.
func (a *App) VaultExists() bool { return vault.Exists(a.vaultPath) }

// errVaultBackupsExist refuses a new vault while a copy of an earlier one
// (.bak / .broken-*) is beside it: creating would delete what may be the
// last copy of every device. The lock screen offers to restore the backup;
// discarding it is CreateVaultDiscardingBackups, the user's explicit choice.
// (review 2026-12-04 S-3)
var errVaultBackupsExist = errors.New("以前の保管庫の控えがあります")

// VaultBackupState is what the lock screen shows when no vault is there but
// copies of an earlier one are: a backup that RestoreVaultBackup can put back
// (Backup, saved at BackupAt) and damaged files kept by an earlier restore
// (Broken). (review 2026-12-04 S-3)
type VaultBackupState struct {
	Backup   bool   `json:"backup,omitempty"`
	BackupAt string `json:"backupAt,omitempty"`
	Broken   int    `json:"broken,omitempty"`
}

// GetVaultBackups reports the copies of an earlier vault beside the vault
// file (names and counts only; nothing is decrypted).
func (a *App) GetVaultBackups() VaultBackupState {
	bak, at, broken := vault.Backups(a.vaultPath)
	st := VaultBackupState{Backup: bak, Broken: broken}
	if bak {
		st.BackupAt = at.Format("2006-01-02 15:04")
	}
	return st
}

// CreateVault initializes a new encrypted inventory with a master password.
// A copy of an earlier vault beside it stops it (errVaultBackupsExist).
func (a *App) CreateVault(password string) error { return a.createVault(password, false) }

// CreateVaultDiscardingBackups creates a new vault after deleting the copies
// of an earlier one — only when the user chose to discard them on the lock
// screen. (review 2026-12-04 S-3)
func (a *App) CreateVaultDiscardingBackups(password string) error {
	return a.createVault(password, true)
}

func (a *App) createVault(password string, discard bool) error {
	if password == "" {
		return fmt.Errorf("master password required")
	}
	// The lock screen only offers this when no vault exists; an existing one
	// is replaced through 初期化 (which asks for the master password), never
	// by a call that happens to arrive while locked.
	if vault.Exists(a.vaultPath) {
		return fmt.Errorf("vault already exists")
	}
	// A .bak or .broken-* of a vault deleted by hand (or lost) may be the
	// last copy of every device: it is never deleted unasked. Discarded at
	// the user's choice, it goes: it opens with its old password and must
	// not stay beside the new vault. (review 2026-12-04 S-3)
	if bak, _, broken := vault.Backups(a.vaultPath); !discard && (bak || broken > 0) {
		return errVaultBackupsExist
	}
	if err := vault.RemoveBackups(a.vaultPath); err != nil {
		return fmt.Errorf("以前の vault の控え（.bak / .broken-*）を削除できませんでした: %v", err)
	}
	// The samples are named in the UI's language: an English UI used to
	// open on 「サンプルグループ」 and 「【サンプル】Cisco_ルータ」.
	lang := a.uiLang()
	inv := &model.Inventory{
		Version:           1,
		Settings:          model.DefaultSettings(),
		CommandSets:       model.LocalizeSampleSets(model.DefaultCommandSets(), lang),
		CommandSetSeedGen: model.CommandSetSeedGen,
		DeviceGroups:      []model.DeviceGroup{{Name: model.SampleGroupName(lang), Created: model.NowCreated()}},
		CustomProfiles:    profile.Defaults(),
		ProfilesSeeded:    true,
		ProfileSeedGen:    profile.SeedGen,
	}
	if err := vault.Save(a.vaultPath, password, inv); err != nil {
		return err
	}
	registerProfiles(a.profiles, inv)
	a.mu.Lock()
	a.password, a.inv = password, inv
	a.readOnly, a.unlockInfo = false, UnlockInfo{}
	a.disarmPinSealLocked()
	a.schedInv = nil    // the vault itself again
	a.pendingPins = nil // a new vault starts with no pins from an old one
	a.lastDone = nil    // nor with the last batch's results (device names) of an old one
	a.runRecent = nil   // nor with an old one's group names
	a.pinFileTaken = nil
	a.mu.Unlock()
	a.removePendingPinsFile() // nor the file of an old one's (hostkey_pending.go)
	return nil
}

// Unlock decrypts the inventory with the master password.
func (a *App) Unlock(password string) error {
	a.mu.Lock()
	a.unlockInfo = UnlockInfo{}
	a.mu.Unlock()
	inv, err := vault.Load(a.vaultPath, password)
	if err != nil {
		// No vault file but a backup that opens with this password: the
		// lock screen offers to restore it (RestoreVaultBackup handles a
		// missing vault). (review 2026-12-04 S-3)
		if errors.Is(err, os.ErrNotExist) {
			if _, at, berr := vault.LoadBackup(a.vaultPath, password); berr == nil {
				a.mu.Lock()
				a.unlockInfo.BackupAt = at.Format("2006-01-02 15:04")
				a.mu.Unlock()
				return errors.New("保管庫のファイルがありません（1 世代前の控えから復元できます）")
			}
		}
		// A vault that will not open with a password its previous
		// generation accepts is damaged, not mistyped: offer the backup
		// (RestoreVaultBackup) instead of only "wrong password".
		if backupWorthTrying(err) {
			if _, at, berr := vault.LoadBackup(a.vaultPath, password); berr == nil {
				a.mu.Lock()
				a.unlockInfo.BackupAt = at.Format("2006-01-02 15:04")
				a.mu.Unlock()
				return errors.New("保管庫のファイルが壊れています（1 世代前の控えから復元できます）")
			}
		}
		// Said in the UI's words (the page translates these): the raw
		// "wrong master password or corrupted vault" reached the Japanese
		// lock screen as it was.
		switch {
		case errors.Is(err, vault.ErrWrongPassword):
			return errors.New("パスワードが違うか、ファイルが壊れています")
		case strings.Contains(err.Error(), "not a PalaTerm vault file"):
			return errors.New("PalaTerm の vault ファイルではありません（data\\palaterm_vault.enc に別のファイルが置かれています）")
		}
		return err
	}
	inv.NormalizeGroups()
	lang := a.uiLang()
	seed := false
	// Saved by a newer PalaTerm in a format this one does not fully know:
	// saving here would drop what the newer one added, so the vault opens
	// read-only (the page asks whether to edit anyway: AllowOlderSave).
	newer := inv.Version > model.InventoryVersion
	info := UnlockInfo{Newer: newer, ReadOnly: newer, SavedBy: inv.SavedBy}
	// Two profiles sharing one key (a copy of a renamed copy, before
	// v1.9.10) get keys of their own; the first keeps the shared one.
	if fixed := inv.RekeyDuplicateProfiles(); len(fixed) > 0 {
		info.Rekeyed = fixed
		seed = true
	}
	// A log folder saved with quotes around it ("D:\logs", from Explorer's
	// パスのコピー) named no folder that could be made.
	if c := logstore.CleanRoot(inv.Settings.LogDir); c != inv.Settings.LogDir {
		inv.Settings.LogDir = c
		seed = true
	}
	// v1.7.3's per-host jump-host logins become the single own jump host.
	if inv.MigrateMyBastion() {
		seed = true
	}
	// Devices from before IDs get one now, saved at once: the terminal window
	// loads the vault on its own and must find the same IDs.
	for _, d := range inv.Devices {
		if d.ID == "" {
			inv.EnsureDeviceIDs()
			seed = true
			break
		}
	}
	// Seed the built-in command sets into vaults created before they existed.
	// A vault still holding only the pre-【サンプル】 sample sets (all names
	// untouched, so nothing user-made) is reseeded under the new names.
	if len(inv.CommandSets) == 0 || onlyLegacyDefaultSets(inv.CommandSets) {
		inv.CommandSets = model.LocalizeSampleSets(model.DefaultCommandSets(), lang)
		inv.CommandSetSeedGen = model.CommandSetSeedGen
		seed = true
	}
	// Sample sets added by a later release (ALAXALA_L2SW in generation 1) are
	// appended to an older vault once, by name: a set the user already has
	// under that name is left alone, and one deleted afterwards stays deleted
	// because the vault remembers the generation.
	if inv.CommandSetSeedGen < model.CommandSetSeedGen {
		// The sample sets' 待つ文字列 (generation 2) go onto the samples a
		// vault already has, where the user left the field empty.
		if inv.CommandSetSeedGen < model.SampleWaitsAddedIn {
			model.FillSampleWaits(inv.CommandSets)
		}
		have := map[string]bool{}
		for _, cs := range inv.CommandSets {
			have[cs.Name] = true
		}
		for _, cs := range model.CommandSetsAddedAfter(inv.CommandSetSeedGen) {
			// A vault whose samples are the English ones gets the new
			// sample in English too (either name present = already there).
			en := model.SampleSetNameEN(cs.Name)
			if !have[cs.Name] && !(en != "" && have[en]) {
				inv.CommandSets = append(inv.CommandSets, model.LocalizeSampleSets([]model.CommandSet{cs}, lang)...)
			}
		}
		inv.CommandSetSeedGen = model.CommandSetSeedGen
		seed = true
	}
	// A vault with no groups and no devices also gets the starter group.
	if len(inv.DeviceGroups) == 0 && len(inv.Devices) == 0 {
		inv.DeviceGroups = []model.DeviceGroup{{Name: model.SampleGroupName(lang), Created: model.NowCreated()}}
		seed = true
	}
	// Seed the default OS profiles into vaults created before profiles became
	// editable vault data (exactly once; user-made profiles keep their spot).
	if !inv.ProfilesSeeded {
		have := map[string]bool{}
		for _, p := range inv.CustomProfiles {
			have[p.Key] = true
		}
		var merged []profile.Profile
		for _, p := range profile.Defaults() {
			if !have[p.Key] {
				merged = append(merged, p)
			}
		}
		inv.CustomProfiles = append(merged, inv.CustomProfiles...)
		inv.ProfilesSeeded = true
		inv.ProfileSeedGen = profile.SeedGen
		seed = true
	}
	// Defaults added by a later release (ALAXALA AX in generation 1) go into
	// vaults seeded before them, once: the vault remembers the generation, so
	// deleting such a profile afterwards sticks like deleting any other
	// default. The new ones are placed before "generic" (the built-in order)
	// when it is still there, else at the end.
	if inv.ProfileSeedGen < profile.SeedGen {
		// Default answers to mid-command questions (generation 3) go onto
		// the default profiles that have none yet — an edited one keeps
		// whatever its owner put there.
		if inv.ProfileSeedGen < profile.AnswersAddedIn {
			for i := range inv.CustomProfiles {
				p := &inv.CustomProfiles[i]
				if len(p.Answers) == 0 {
					p.Answers = profile.DefaultAnswers(p.Key)
				}
			}
		}
		have := map[string]bool{}
		for _, p := range inv.CustomProfiles {
			have[p.Key] = true
		}
		var added []profile.Profile
		for _, p := range profile.AddedAfter(inv.ProfileSeedGen) {
			if !have[p.Key] {
				added = append(added, p)
			}
		}
		if len(added) > 0 {
			at := len(inv.CustomProfiles)
			for i, p := range inv.CustomProfiles {
				if p.Key == "generic" {
					at = i
					break
				}
			}
			merged := make([]profile.Profile, 0, len(inv.CustomProfiles)+len(added))
			merged = append(merged, inv.CustomProfiles[:at]...)
			merged = append(merged, added...)
			merged = append(merged, inv.CustomProfiles[at:]...)
			inv.CustomProfiles = merged
		}
		inv.ProfileSeedGen = profile.SeedGen
		seed = true
	}
	// The runner now waits for the operational prompt itself after the last
	// sending login step, so a trailing 「目印を待つだけ」 row is redundant —
	// drop such rows from profiles seeded before this change (idempotent; a
	// trailing expect that differs from the prompt is left alone).
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		for n := len(p.Login); n > 0; n = len(p.Login) {
			last := p.Login[n-1]
			if last.Sends() || last.Expect != p.Prompt {
				break
			}
			p.Login = p.Login[:n-1]
			seed = true
		}
	}
	// NEC IX has no ">" privilege level, so the escalation row copied from the
	// Cisco profiles waits for a prompt the device never prints. An
	// administrator reaches "#" directly and the row is merely skipped; a
	// monitor user lands on "%", where neither ">" nor the profile's "#" ever
	// appears, and the login fails after burning the whole command timeout.
	// Drop the row where it is still the built-in one; a row the user has
	// edited into something else is theirs.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key != "nec-ix" {
			continue
		}
		n := len(p.Login)
		if n == 0 {
			continue
		}
		if last := p.Login[n-1]; last.Expect == ">" && last.Send == "enable" {
			p.Login = p.Login[:n-1]
			seed = true
		}
	}
	// NEC IX keeps "terminal length 0" behind configure mode: run in operation
	// mode the device answers "% terminal -- Invalid command." and keeps
	// paging, so the first long output hangs the run at "--More--". It enters
	// with svintr-config because plain "configure" fails while another session
	// holds the mode. Upgrade profiles still carrying a built-in pager; one the
	// user has since edited (a pager of their own, or a MorePrompt) is left
	// exactly as they wrote it.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key != "nec-ix" || p.MorePrompt != "" {
			continue
		}
		pristine := len(p.Pager) == 1 && p.Pager[0].Send == "terminal length 0"
		// An intermediate build entered with "configure", which loses the pager
		// (and every show running-config) whenever someone else holds the mode.
		interim := len(p.Pager) == 2 && p.Pager[0].Send == "configure" && p.Pager[1].Send == "terminal length 0"
		if pristine || interim {
			p.MorePrompt = "--More--"
			p.Pager = []profile.Step{{Send: "svintr-config"}, {Send: "terminal length 0"}}
			// Logging out now has one extra mode to climb back out of.
			if len(p.Disconnect) == 1 && p.Disconnect[0].Send == "exit" {
				p.Disconnect = []profile.Step{{Send: "exit"}, {Send: "exit"}}
			}
			seed = true
		}
	}
	// NEC QX asks for the user name with "login:", not "Username:", so the
	// built-in row (copied from the Cisco profiles) never matched: over Telnet,
	// serial or a bastion the login stalled until the command timeout. Fix the
	// row where it is still the built-in one; one the user edited is theirs.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key != "nec-qx" || len(p.Login) == 0 {
			continue
		}
		if first := &p.Login[0]; first.Expect == "sername:" && first.Send == "{user}" {
			first.Expect = "ogin:"
			seed = true
		}
	}
	// QX's "screen-length disable" only exists in user view, but the pager is
	// sent after login, by then in system-view, so it was refused and output
	// kept paging. Move it into the login steps just before system-view, where
	// both the pager and the system-view row are still the built-in ones.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key != "nec-qx" || len(p.Pager) != 1 || p.Pager[0] != (profile.Step{Send: "screen-length disable"}) {
			continue
		}
		n := len(p.Login)
		if n == 0 || p.Login[n-1] != (profile.Step{Expect: ">", Send: "system-view"}) {
			continue
		}
		login := append([]profile.Step{}, p.Login[:n-1]...)
		p.Login = append(login, profile.Step{Expect: ">", Send: "screen-length disable"}, p.Login[n-1])
		p.Pager = nil
		seed = true
	}
	// Junos: the built-in prompt is "> " (with the space) since v1.9.26, so a
	// "| display xml" line ending in ">" is not taken for the prompt. A vault
	// seeded with the old ">" keeps its own copy of the profile: update it
	// where it is still the built-in value; one the user edited is theirs.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key == "juniper-junos" && p.Prompt == ">" {
			p.Prompt = "> "
			seed = true
		}
	}
	// Yamaha RTX over Telnet / serial asks for the login password before the
	// ">" the built-in first row waited for, so the login sat until the
	// command timeout. Put the password row first where the login still
	// starts with the built-in administrator row.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if p.Key != "yamaha-rtx" || len(p.Login) == 0 {
			continue
		}
		if p.Login[0] == (profile.Step{Expect: ">", Send: "administrator"}) {
			p.Login = append([]profile.Step{{Expect: "assword:", Send: "{password}"}}, p.Login...)
			seed = true
		}
	}
	// FortiGate / FortiAnalyzer: a VDOM-enabled unit refuses the pager
	// commands outside "config global", and every long show then stopped at
	// --More-- until the command timeout. The prompt is the net under them.
	for i := range inv.CustomProfiles {
		p := &inv.CustomProfiles[i]
		if (p.Key == "fortinet-fortios" || p.Key == "fortinet-analyzer") && p.MorePrompt == "" {
			p.MorePrompt = "--More--"
			seed = true
		}
	}
	// Vaults still on an earlier default log name move to the current one
	// (site, role and stage in the name); a template the user changed is theirs.
	if inv.Settings.LogNameTemplate == "" || logstore.IsOldDefaultTemplate(inv.Settings.LogNameTemplate) {
		inv.Settings.LogNameTemplate = logstore.DefaultTemplate
		seed = true
	}
	// The same for the run-folder name (log_{date}_{time}_{stage} before
	// v1.5.12). Empty already means the current default.
	if logstore.IsOldDefaultDirTemplate(inv.Settings.LogDirTemplate) {
		inv.Settings.LogDirTemplate = logstore.DefaultDirTemplate
		seed = true
	}
	// The key file remembered for pre-filling new devices: one moved or
	// deleted since would be saved into every new device, to fail at the
	// first connection ("no such file").
	if k := inv.Settings.LastKeyFile; k != "" {
		if _, err := os.Stat(k); err != nil {
			inv.Settings.LastKeyFile = ""
			seed = true
		}
	}
	if seed && !newer {
		if err := vault.Save(a.vaultPath, password, inv); err != nil {
			return err
		}
	}
	registerProfiles(a.profiles, inv)
	// Keys pinned while locked before PalaTerm last quit, sealed under this
	// password (hostkey_pending.go). pinFileMu is held until the file is
	// gone, so a write of the locked session's pins cannot bring it back.
	a.pinFileMu.Lock()
	filePins, havePinFile := a.readPendingPinsFile(password)
	a.mu.Lock()
	a.password, a.inv = password, inv
	a.readOnly = newer
	a.unlockInfo = info
	a.schedInv = nil // the vault itself again
	a.disarmPinSealLocked()
	// Keys a batch pinned while the vault was locked (see runHostKeys).
	pins := a.pendingPins
	a.pendingPins = nil
	if len(pins) > 0 {
		if inv.KnownHostKeys == nil {
			inv.KnownHostKeys = map[string]string{}
		}
		for addr, fp := range pins {
			inv.KnownHostKeys[addr] = fp
		}
	}
	// The file's, and those taken in before the last lock but never saved
	// (pinFileTaken): only where the vault has no key.
	taken := a.pinFileTaken
	if havePinFile || taken != nil {
		inv.KnownHostKeys = mergeFilePins(inv.KnownHostKeys, taken)
		inv.KnownHostKeys = mergeFilePins(inv.KnownHostKeys, filePins)
		a.pinFileTaken = mergeFilePins(maps.Clone(taken), filePins)
		if a.pinFileTaken == nil {
			a.pinFileTaken = map[string]string{} // an empty file: still removed at the save
		}
	}
	save := a.pinFileTaken != nil
	a.mu.Unlock()
	if save {
		// Saved now; the save removes the file once the vault holds them
		// (saveVaultLocked). A vault opened read-only, or a failed save,
		// keeps the file until a later save succeeds.
		_ = a.persist()
	}
	a.pinFileMu.Unlock()
	if len(pins) > 0 {
		a.persistSoon()
	}
	// Read the log folder once in the background, so the 実行履歴 tab opens
	// from the cache (see history.List) instead of reading every run folder.
	go func() {
		defer recoverGo("ListRunHistory")
		_, _ = a.ListRunHistory()
	}()
	return nil
}

// onlyLegacyDefaultSets reports whether every command set carries a name from
// the first (2026-08-27, pre-【サンプル】) built-in seeding, meaning reseeding
// loses nothing user-made.
func onlyLegacyDefaultSets(sets []model.CommandSet) bool {
	legacy := map[string]bool{
		"FortiGate 状態取得":               true,
		"Cisco IOSルータ 状態取得":            true,
		"Cisco Catalyst L2SW 状態取得":     true,
		"Cisco Catalyst L3SW 状態取得":     true,
		"ProCurve/ArubaOS-Switch 状態取得": true,
		"Yamaha RTX 状態取得":              true,
		"汎用スイッチ show一式":                true,
	}
	for _, cs := range sets {
		if !legacy[cs.Name] {
			return false
		}
	}
	return len(sets) > 0
}

// Lock forgets the password and inventory from memory — all but what the
// enabled 予約 need to run while locked (schedCopy).
func (a *App) Lock() {
	// The GUI windows are logged-in sessions: they close with the vault.
	// So do the log, diff and screen windows: a device's configuration
	// stays readable in them otherwise, lock or no lock.
	closeGUIWindows()
	closeCmdsetWindows()
	closeViewerWindows()
	a.flushPersist()
	a.mu.Lock()
	if a.inv != nil {
		a.schedInv = schedCopy(a.inv)
		// The key the host keys pinned while locked are sealed with
		// (hostkey_pending.go), from the password while it is still known.
		a.armPinSealLocked(a.password)
	}
	a.password, a.inv = "", nil
	// What the last Unlock found (rekeyed profile names, who saved the
	// vault) is the open vault's to tell, not the lock screen's.
	a.unlockInfo = UnlockInfo{}
	// A file read before the lock is not applied after it: the answer to
	// its name conflict, and the bundle the import screen was showing, go
	// with the vault they were read for.
	a.pendingImport, a.importPath, a.listPath = nil, "", ""
	a.importSig = ""
	a.mu.Unlock()
	// So does the device list last read for 一覧の取り込み (passwords in
	// it) — after the vault is closed: a read in progress keeps its file
	// only while the vault is open (readList), so it is either refused or
	// forgotten here.
	forgetBook()
	// The balloons shown before the lock (a 予約's name, a device that was
	// skipped) stay in Windows' notification history with the icon; a
	// re-added icon starts with an empty history.
	trayRefresh()
}

// locked reports that no vault is open. The bindings the page can reach
// only after unlocking refuse with errVaultLocked while it is: the lock screen
// is the only thing it should get at.
func (a *App) locked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inv == nil
}

var errVaultLocked = errors.New("ロック中です。解錠してから操作してください")

// Unlocked tells a page that reloaded itself (the language switch) whether
// the vault is still open, so it can go straight back in instead of asking
// for the master password the backend never forgot.
func (a *App) Unlocked() bool { return !a.locked() }

// ChangeMasterPassword re-encrypts the vault under a new master password
// after verifying the current one.
func (a *App) ChangeMasterPassword(current, next string) error {
	if next == "" {
		return fmt.Errorf("新しいマスターパスワードを入力してください")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return errVaultLocked
	}
	if current != a.password {
		return fmt.Errorf("現在のマスターパスワードが違います")
	}
	if err := a.saveVaultLocked(next); err != nil {
		return err
	}
	// The save just kept the old file as the backup — still readable with the
	// old password, which may be the reason for the change. Drop it; the
	// next save makes a new one under the new password.
	rmErr := vault.RemoveBackups(a.vaultPath)
	a.password = next
	// Open terminal windows unlock and reconnect with the master password;
	// they get the new one too (the old one may be why it was changed).
	a.sendToTerminals(termPWLine + " " + base64.StdEncoding.EncodeToString([]byte(next)))
	if rmErr != nil {
		// The change itself is done (the vault is re-saved); what remains is
		// a copy under the old password, which the user must know about.
		return fmt.Errorf("パスワードは変更しましたが、旧パスワードで開ける控え（.bak / .broken-*）を削除できませんでした: %v。ウイルス対策ソフトが掴んでいる場合は、しばらくしてからもう一度パスワードを変更してください", rmErr)
	}
	return nil
}

// ResetVault permanently deletes the encrypted vault — every device, command
// set, group, and OS profile — after verifying the master password, so an
// unattended unlocked window can't be wiped casually. Log files and exported
// CSV/JSON files are left untouched. The UI reloads afterwards and lands on
// the create screen.
func (a *App) ResetVault(current string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if current != a.password {
		a.mu.Unlock()
		return fmt.Errorf("現在のマスターパスワードが違います")
	}
	a.password, a.inv = "", nil
	a.readOnly, a.unlockInfo = false, UnlockInfo{}
	a.disarmPinSealLocked()
	a.schedInv = nil
	a.pendingPins = nil // nothing of the old vault goes into the next one
	a.lastDone = nil    // nor the last batch's results (its device names, errors, log paths)
	a.runRecent = nil   // nor its group names
	a.pinFileTaken = nil
	a.pendingImport, a.importPath, a.listPath = nil, "", ""
	a.importSig = ""
	a.mu.Unlock()
	// The GUI windows are logged into the devices just deleted: they close
	// with the vault, as at Lock. So do the terminal windows — each holds
	// the old master password and a session on a device of the vault being
	// deleted — and the log, diff and screen windows showing its logs.
	closeGUIWindows()
	closeCmdsetWindows()
	closeViewerWindows()
	a.sendToTerminals(termCloseLine)
	forgetBook()
	// The host keys its locked rounds pinned (hostkey_pending.go).
	a.removePendingPinsFile()
	a.resetSchedFiles() // the old vault's schedule names, device names and log paths in data\
	if err := os.Remove(a.vaultPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	// "Everything is deleted" must include the backup (the old credentials
	// under the old password) and any half-written temporary file.
	if err := vault.RemoveBackups(a.vaultPath); err != nil {
		return fmt.Errorf("vault は削除しましたが、控え（.bak / .broken-*）を削除できませんでした: %v。data フォルダの残りを手で削除してください", err)
	}
	return nil
}

func (a *App) persist() error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// Safety net: whatever path added a device, it is saved with an ID.
	a.inv.EnsureDeviceIDs()
	// Whatever path deleted a device, its import record goes with it.
	a.inv.PruneImportRecords()
	err := a.saveVaultLocked(a.password)
	// The command-set windows show what was just saved (whatever path
	// changed a set: the editor, a rename, an import, a delete) — not what
	// failed to save: a window the operator types from must match the vault.
	if err == nil {
		a.syncCmdsetWindowsLocked()
	}
	a.mu.Unlock()
	return err
}

// ---- Inventory reads ----

// GetInventory returns a copy of the decrypted inventory (locked => nil).
// A copy, taken under the lock: Wails turns the result into JSON after this
// returns, and walking the live maps then raced a batch pinning a host key —
// a concurrent map read and write stops the whole process.
func (a *App) GetInventory() *model.Inventory {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return nil
	}
	return a.inv.Clone()
}

// ListProfiles returns the available OS profiles for dropdowns, in the
// user-arranged vault order (OSタイプ設定 rows and dropdowns match).
func (a *App) ListProfiles() []profile.Profile {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		// The registry still holds the vault's profiles for the schedules
		// that run while locked; the page gets nothing until it unlocks.
		return []profile.Profile{}
	}
	out := make([]profile.Profile, len(a.inv.CustomProfiles))
	copy(out, a.inv.CustomProfiles)
	return out
}

// registerProfiles loads the vault's profiles (seeded defaults + user-made)
// into reg, quoting the plain-text waits into literal regexps.
func registerProfiles(reg *profile.Registry, inv *model.Inventory) {
	for _, p := range inv.CustomProfiles {
		reg.Add(profile.Quote(p))
	}
}

// SaveProfile creates or updates an OS profile (the seeded defaults are as
// editable as user-made ones). Prompts and expects are plain strings
// (matched as-is, partial match).
func (a *App) SaveProfile(p profile.Profile) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return fmt.Errorf("プロファイル名は必須です")
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return fmt.Errorf("プロンプト（コマンド完了の目印）は必須です")
	}
	// Control characters and credential variables in the answers are refused
	// there, for every path a profile comes in by (file imports too).
	if err := model.CheckProfileSends(p); err != nil {
		return err
	}
	isNew := p.Key == ""
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// A new profile (追加, 複製) gets a key no profile has: a profile renamed
	// since keeps its old key ("custom:X_copy" for one now called "Y"), and
	// a new "X_copy" must not replace it.
	if isNew {
		p.Key = a.freeProfileKeyLocked(p.Name)
	}
	// Every name is checked before anything changes, and the snapshot is
	// taken before the replace: a refused name or a failed save used to
	// leave the new version in memory (review 2026-12-04 A-6).
	for i := range a.inv.CustomProfiles {
		q := &a.inv.CustomProfiles[i]
		if q.Key != p.Key && strings.EqualFold(q.Name, p.Name) {
			a.mu.Unlock()
			return fmt.Errorf("同名のプロファイル「%s」が既にあります", q.Name)
		}
	}
	snap := a.snapshotLocked()
	found := false
	for i := range a.inv.CustomProfiles {
		q := &a.inv.CustomProfiles[i]
		if q.Key == p.Key {
			*q = p
			found = true
		}
	}
	if !found {
		a.inv.CustomProfiles = append(a.inv.CustomProfiles, p)
	}
	a.mu.Unlock()
	a.profiles.Add(profile.Quote(p))
	if err := a.persistOr(snap, nil); err != nil {
		// The registry as the inventory now has it (review 2026-12-04 B).
		a.unregisterImported(&p)
		return err
	}
	return nil
}

// freeProfileKeyLocked (caller holds a.mu) is the key a new profile called
// name gets: one no profile has (see profile.FreeKey).
func (a *App) freeProfileKeyLocked(name string) string {
	taken := map[string]bool{}
	for i := range a.inv.CustomProfiles {
		taken[a.inv.CustomProfiles[i].Key] = true
	}
	return profile.FreeKey(name, func(k string) bool { return taken[k] })
}

// DeleteProfile removes an OS profile. The exported JSON files under
// export\os-profiles\ are never touched, so a deleted profile can always be
// restored via ファイル読込.
func (a *App) DeleteProfile(key string) error {
	if strings.TrimSpace(key) == "" {
		return errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// Every device on it, not the first: the operator sees how much there
	// is to change, and what to do (review 2026-11-07 B-C4).
	var using []string
	for _, d := range a.inv.Devices {
		if d.OSType == key {
			using = append(using, d.Name)
		}
	}
	if n := len(using); n > 0 {
		a.mu.Unlock()
		if n > 5 {
			using = append(using[:5], "…")
		}
		return fmt.Errorf("機器 %d 台がこの OS タイプを使用中のため削除できません（%s）。機器の OS タイプを変えてから削除してください", n, strings.Join(using, ", "))
	}
	snap := a.snapshotLocked()
	var gone *profile.Profile
	out := a.inv.CustomProfiles[:0:0]
	for _, p := range a.inv.CustomProfiles {
		if p.Key != key {
			out = append(out, p)
		} else {
			q := p
			gone = &q
		}
	}
	a.inv.CustomProfiles = out
	a.mu.Unlock()
	a.profiles.Remove(key)
	if err := a.persistOr(snap, nil); err != nil {
		if gone != nil {
			a.profiles.Add(profile.Quote(*gone))
		}
		return err
	}
	return nil
}

// CopyProfile duplicates a profile under "<名前>_copy" (then _copy2, …) and
// returns the new name.
func (a *App) CopyProfile(key string) (string, error) {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return "", errVaultLocked
	}
	var src *profile.Profile
	existing := map[string]bool{}
	for i := range a.inv.CustomProfiles {
		existing[strings.ToLower(a.inv.CustomProfiles[i].Name)] = true
		if a.inv.CustomProfiles[i].Key == key {
			p := a.inv.CustomProfiles[i]
			src = &p
		}
	}
	if src == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("プロファイルが見つかりません")
	}
	newName := src.Name + "_copy"
	for i := 2; existing[strings.ToLower(newName)]; i++ {
		newName = fmt.Sprintf("%s_copy%d", src.Name, i)
	}
	dup := *src
	dup.Name = newName
	// Not "custom:"+newName: a copy renamed since may hold that key.
	dup.Key = a.freeProfileKeyLocked(newName)
	dup.Login = append([]profile.Step(nil), src.Login...)
	dup.Pager = append([]profile.Step(nil), src.Pager...)
	dup.Disconnect = append([]profile.Step(nil), src.Disconnect...)
	dup.Answers = append([]profile.Step(nil), src.Answers...)
	snap := a.snapshotLocked()
	a.inv.CustomProfiles = append(a.inv.CustomProfiles, dup)
	a.mu.Unlock()
	a.profiles.Add(profile.Quote(dup))
	if err := a.persistOr(snap, nil); err != nil {
		a.profiles.Remove(dup.Key)
		return "", err
	}
	return newName, nil
}

// ListSerialPorts returns COM ports currently present.
func (a *App) ListSerialPorts() []string {
	ports, err := session.ListSerialPorts()
	if err != nil {
		return nil
	}
	return ports
}

// ---- Device CRUD (keyed by the internal Device.ID) ----

// errDeviceNameTaken is the refusal for a name already used in the group.
func errDeviceNameTaken(group, name string) error {
	if group == "" {
		return fmt.Errorf("機器名「%s」はグループ未設定の機器に既にあります", name)
	}
	return fmt.Errorf("機器名「%s」はグループ「%s」に既にあります", name, group)
}

// SaveDevice inserts (no ID, or an ID nobody has) or updates (by ID) a
// device after validation. A name only has to be unique within its group;
// the check runs when the name or group changes, so a device left as it was
// always saves.
func (a *App) SaveDevice(d model.Device) error {
	// Trimmed as RenameDevice and the table editor trim: "lab-sw1 " beside
	// "lab-sw1" would be two devices to the schedules and the log names.
	d.Name, d.Group = strings.TrimSpace(d.Name), strings.TrimSpace(d.Group)
	d.Site, d.Role = strings.TrimSpace(d.Site), strings.TrimSpace(d.Role)
	if err := d.Validate(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if err := a.inv.ValidateIn(&d); err != nil {
		a.mu.Unlock()
		return err
	}
	snap := a.snapshotLocked()
	idx := -1
	if d.ID != "" {
		for i := range a.inv.Devices {
			if a.inv.Devices[i].ID == d.ID {
				idx = i
				break
			}
		}
	}
	if idx < 0 || a.inv.Devices[idx].Name != d.Name || a.inv.Devices[idx].Group != d.Group {
		if a.inv.DeviceNameTaken(d.Group, d.Name, d.ID) {
			a.snapDropLocked(snap)
			a.mu.Unlock()
			return errDeviceNameTaken(d.Group, d.Name)
		}
	}
	var stopped []SchedLogEntry
	if idx >= 0 {
		if old := a.inv.Devices[idx]; old.Group == d.Group && old.Name != d.Name {
			renameSchedDevice(a.inv, d.Group, old.Name, d.Name)
		}
		// Moved to another group (renamed or not): a schedule naming it
		// would run on whatever takes the name in the old group.
		stopped = stopLeaving(a.inv, a.inv.Devices[idx:idx+1], []model.Device{d})
		// A GUI pin names the address: a device moved to another one starts
		// over there (trust on first use), the old pin goes.
		if old := a.inv.Devices[idx]; old.GUICertKey() != d.GUICertKey() {
			delete(a.inv.KnownGUICerts, old.GUICertKey())
		}
		a.inv.Devices[idx] = d
	} else {
		if d.ID == "" {
			d.ID = model.NewDeviceID()
		}
		a.inv.Devices = append(a.inv.Devices, d)
	}
	a.ensureGroupExists(d.Group)
	// Remember the key path (typed or picked) for pre-filling next time.
	if d.KeyFile != "" {
		a.inv.Settings.LastKeyFile = d.KeyFile
	}
	a.mu.Unlock()
	return a.persistOr(snap, stopped)
}

// invSnapshot is the inventory as a binding found it, to put back when the
// save fails: memory and the vault must agree, or the page shows a change
// that is gone at the next unlock, and a 実行記録 line would say a schedule
// stopped for a change never kept. The host keys are not part of it: a
// batch may pin one meanwhile (saved by persistSoon on its own).
type invSnapshot struct {
	of   *model.Inventory // the inventory the copy was taken of
	copy *model.Inventory
	seq  uint64 // a.snapSeq when taken
	// saves is a.saveSeq when taken: a save since then (any, a change made
	// under the same lock after the snapshot) wrote this change to the vault.
	saves uint64
}

// snapshotLocked (caller holds a.mu, a.inv != nil) copies the inventory
// before the binding changes it.
func (a *App) snapshotLocked() invSnapshot {
	a.snapSeq++
	return invSnapshot{of: a.inv, copy: a.inv.Clone(), seq: a.snapSeq, saves: a.saveSeq}
}

// persistOr saves the vault; a failed save puts the inventory back as snap
// had it (the same inventory still open: a lock and unlock in between
// loaded a fresh one, left alone) and returns the error. The 実行記録 lines
// of the schedules the change stopped are written only after a successful
// save (review 2026-11-07 A-4 / F-A-5 / F-B-6).
func (a *App) persistOr(snap invSnapshot, stopped []SchedLogEntry) error {
	if err := a.persist(); err != nil {
		a.mu.Lock()
		// Put back only when no other change has begun since the snapshot
		// (a later snapshot): putting it back would also undo that change,
		// which may be saved — and reported saved — by its own save.
		// (review 2026-12-04 B)
		// A change that began earlier and failed meanwhile left itself in
		// memory for this one to undo (snapBase): put back to before it too —
		// saves failing one over the other left the first in memory, never
		// saved (review 2026-12-04 2nd B).
		a.snapEndedLocked(snap.seq)
		if a.inv != nil && a.inv == snap.of && a.saveSeq == snap.saves {
			if b := a.snapBase; a.snapSeq != snap.seq && (b == nil || b.of != a.inv) {
				s := snap
				a.snapBase = &s
			}
			var back *model.Inventory
			if b := a.snapBase; b != nil && b.of == a.inv && a.endedBetweenLocked(b.seq, a.snapSeq+1) {
				// Every change begun since has ended, failed: back to the vault.
				back, a.snapBase = b.copy, nil
			} else if a.snapSeq == snap.seq {
				back = snap.copy
			}
			if back != nil {
				keys := a.inv.KnownHostKeys
				*a.inv = *back
				a.inv.KnownHostKeys = keys
			}
		}
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.snapEndedLocked(snap.seq)
	a.mu.Unlock()
	a.logStopped(stopped)
	return nil
}

// snapEndedLocked records that the change snapshot seq began has ended its
// save (caller holds a.mu). Only the recent ones are kept: one too old to
// be found counts as still saving, and the failed save then puts back
// only its own change, as before.
func (a *App) snapEndedLocked(seq uint64) {
	if a.snapDone == nil {
		a.snapDone = map[uint64]bool{}
	}
	a.snapDone[seq] = true
	for k := range a.snapDone {
		if k+snapDoneKeep < a.snapSeq {
			delete(a.snapDone, k)
		}
	}
}

const snapDoneKeep = 64

// snapDropLocked ends a change that saves nothing after all (refused, or
// nothing changed) without calling persistOr (caller holds a.mu). Left
// unrecorded, it would count as still saving: a failed save overlapping it
// could then not put back an earlier failed change (endedBetweenLocked),
// left in memory but never saved (review 2026-12-04 3rd B).
func (a *App) snapDropLocked(snap invSnapshot) {
	a.snapEndedLocked(snap.seq)
}

// endedBetweenLocked: every change begun after snapshot from and before
// snapshot to has ended its save (caller holds a.mu).
func (a *App) endedBetweenLocked(from, to uint64) bool {
	if to-from > snapDoneKeep {
		return false
	}
	for s := from + 1; s < to; s++ {
		if !a.snapDone[s] {
			return false
		}
	}
	return true
}

// ensureGroupExists adds a group entry if the name is new (caller holds a.mu).
func (a *App) ensureGroupExists(name string) {
	if name == "" {
		return
	}
	for i := range a.inv.DeviceGroups {
		if a.inv.DeviceGroups[i].Name == name {
			return
		}
	}
	a.inv.DeviceGroups = append(a.inv.DeviceGroups, model.DeviceGroup{Name: name, Created: model.NowCreated()})
}

// DeleteDevice removes one device by ID.
func (a *App) DeleteDevice(id string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	idx := a.inv.DeviceIndex(id)
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("機器が見つかりません")
	}
	snap := a.snapshotLocked()
	delete(a.inv.KnownGUICerts, a.inv.Devices[idx].GUICertKey())
	// A schedule naming it would run on the next device given its name.
	stopped := stopLeaving(a.inv, a.inv.Devices[idx:idx+1], nil)
	a.inv.Devices = append(a.inv.Devices[:idx], a.inv.Devices[idx+1:]...)
	a.mu.Unlock()
	return a.persistOr(snap, stopped)
}

// DevicePatch is a bulk edit from the device list: each non-nil field is set
// on every selected device; nil leaves it as it is.
type DevicePatch struct {
	Group         *string `json:"group,omitempty"`
	Site          *string `json:"site,omitempty"`
	Role          *string `json:"role,omitempty"`
	OSType        *string `json:"osType,omitempty"`
	CommandSet    *string `json:"commandSet,omitempty"`
	UseGroupCreds *bool   `json:"useGroupCreds,omitempty"`
	UseMyBastion  *bool   `json:"useMyBastion,omitempty"`
	CLI           *bool   `json:"cli,omitempty"`       // CLI を使う (Device.CLIOff = !CLI)
	GUI           *bool   `json:"gui,omitempty"`       // GUI を使う
	TermColor     *string `json:"termColor,omitempty"` // 端末の色 ("" = none)
	Encoding      *string `json:"encoding,omitempty"`  // 文字コード ("" = UTF-8, "sjis")
	// The devices' own credentials (a password rotated on fifty devices at
	// once), and one jump-host hop's (BastionHop is 1-based; devices
	// without that hop are left as they are).
	Username        *string `json:"username,omitempty"`
	Password        *string `json:"password,omitempty"`
	EnablePassword  *string `json:"enablePassword,omitempty"`
	BastionHop      *int    `json:"bastionHop,omitempty"`
	BastionUsername *string `json:"bastionUsername,omitempty"`
	BastionPassword *string `json:"bastionPassword,omitempty"`
	// BastionHost narrows the hop edit to the devices whose hop is this
	// host: hop 1 may be one jump host on some devices and another on the
	// rest, and one password set on all of them is a mistake. nil or "" =
	// every device with that hop.
	BastionHost *string `json:"bastionHost,omitempty"`
	// Bastion1 is a whole first hop for the selected devices (一括変更 →
	// 踏み台を設定: a customer's shared jump host put on thirty devices at
	// once). Bastion1Mode says where it goes: "replace" sets it on every
	// selected device (a hop 1 already there is replaced, later hops
	// stay), "fill" only on the devices that have no hop at all. BastionMode
	// is the device's way through its chain ("" = typed on the hops,
	// "tunnel"); nil keeps it. The hop goes through the same checks as a
	// device saved from its editor (Device.Validate / Inventory.ValidateIn
	// per device), all or none like the rest of the patch.
	Bastion1     *model.Bastion `json:"bastion1,omitempty"`
	Bastion1Mode string         `json:"bastion1Mode,omitempty"`
	BastionMode  *string        `json:"bastionMode,omitempty"`
}

// UpdateReport says what a bulk edit touched: how many devices, and — for a
// jump-host credential — how many of them had that hop (the others were
// left alone, which the toast must say: "50 台を変更しました" over a hop
// set on 12 of them hid a rotation that missed 38).
type UpdateReport struct {
	Devices    int `json:"devices"`
	HopApplied int `json:"hopApplied"`
	HopMissing int `json:"hopMissing"`
	// HopOther: devices with that hop on another host than BastionHost
	// (left as they are).
	HopOther int `json:"hopOther"`
	// Hop1Set / Hop1Kept: devices that got Bastion1, and devices whose own
	// hop 1 was kept (Bastion1Mode "fill").
	Hop1Set  int `json:"hop1Set"`
	Hop1Kept int `json:"hop1Kept"`
}

// bastion1Patch checks a DevicePatch's first-hop part before any device is
// touched: the mode must be one of the two, the hop needs a host, and an
// SSH hop a user name (the editor asks for the same; a hop without one
// fails at the login of every device it was put on).
func bastion1Patch(p DevicePatch) (model.Bastion, error) {
	var b model.Bastion
	if p.Bastion1 == nil {
		return b, nil
	}
	if p.Bastion1Mode != "replace" && p.Bastion1Mode != "fill" {
		return b, fmt.Errorf("踏み台の入れ方が不正です: %q（replace / fill）", p.Bastion1Mode)
	}
	b = *p.Bastion1
	b.Host, b.Username = strings.TrimSpace(b.Host), strings.TrimSpace(b.Username)
	if b.Method == "" {
		b.Method = model.BastionSSH
	}
	if b.Host == "" {
		return b, errors.New("踏み台のホストは必須です")
	}
	if b.Method == model.BastionSSH && b.Username == "" {
		return b, errors.New("踏み台（SSH）のユーザー名は必須です")
	}
	return b, nil
}

// UpdateDevices applies p to the devices with the given IDs, all or none:
// a move into a group that already has one of the names (or two selected
// devices sharing a name) is refused whole, naming them.
func (a *App) UpdateDevices(ids []string, p DevicePatch) (UpdateReport, error) {
	var rep UpdateReport
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return rep, errVaultLocked
	}
	sel := map[string]bool{}
	for _, id := range ids {
		sel[id] = true
	}
	hopEdit := p.BastionHop != nil && (p.BastionUsername != nil || p.BastionPassword != nil)
	hop1, err := bastion1Patch(p)
	if err != nil {
		a.mu.Unlock()
		return rep, err
	}
	next := append([]model.Device(nil), a.inv.Devices...)
	for i := range next {
		d := &next[i]
		if !sel[d.ID] {
			continue
		}
		// The first hop goes in before the hop-credential edit below, so a
		// patch carrying both sets the hop and then its credentials.
		if p.Bastion1 != nil {
			d.NormalizeBastions()
			hops := append([]model.Bastion(nil), d.Bastions...)
			if len(hops) > 0 && p.Bastion1Mode == "fill" {
				rep.Hop1Kept++
			} else {
				if len(hops) > 0 {
					hops[0] = hop1
				} else {
					hops = []model.Bastion{hop1}
				}
				d.Bastions = hops
				rep.Hop1Set++
			}
		}
		if p.BastionMode != nil {
			d.BastionMode = model.BastionMode(*p.BastionMode) // checked by ValidateIn below
		}
		if p.Group != nil {
			d.Group = strings.TrimSpace(*p.Group)
		}
		if p.Site != nil {
			d.Site = strings.TrimSpace(*p.Site)
		}
		if p.Role != nil {
			d.Role = strings.TrimSpace(*p.Role)
		}
		if p.OSType != nil {
			d.OSType = *p.OSType
		}
		if p.CommandSet != nil {
			d.CommandSet = *p.CommandSet
		}
		if p.UseGroupCreds != nil {
			d.UseGroupCreds = *p.UseGroupCreds && d.Group != ""
		}
		if p.UseMyBastion != nil {
			d.UseMyBastion = *p.UseMyBastion
		}
		if p.CLI != nil {
			d.CLIOff = !*p.CLI
		}
		if p.GUI != nil {
			d.GUIOn = *p.GUI
		}
		if p.Encoding != nil {
			d.Encoding = *p.Encoding // checked and normalised by Validate below
		}
		if p.TermColor != nil {
			d.TermColor = *p.TermColor // checked and normalised by ValidateIn below
		}
		if p.Username != nil {
			d.Username = strings.TrimSpace(*p.Username)
		}
		if p.Password != nil {
			d.Password = *p.Password
		}
		if p.EnablePassword != nil {
			d.EnablePassword = *p.EnablePassword
		}
		rep.Devices++
		if hopEdit {
			// A fresh slice: the copy in next shares the hops with a.inv
			// until the save goes through (all or none).
			hops := append([]model.Bastion(nil), d.Bastions...)
			i := *p.BastionHop - 1
			has := i >= 0 && i < len(hops) && hops[i].Host != ""
			if has && p.BastionHost != nil && *p.BastionHost != "" && !strings.EqualFold(hops[i].Host, strings.TrimSpace(*p.BastionHost)) {
				rep.HopOther++
			} else if has {
				if p.BastionUsername != nil {
					hops[i].Username = strings.TrimSpace(*p.BastionUsername)
				}
				if p.BastionPassword != nil {
					hops[i].Password = *p.BastionPassword
				}
				d.Bastions = hops
				rep.HopApplied++
			} else {
				rep.HopMissing++
			}
		}
		if err := a.inv.ValidateIn(d); err != nil {
			a.mu.Unlock()
			return UpdateReport{}, fmt.Errorf("%s: %w", d.Name, err)
		}
		// A device moved out of every group has no group defaults to use.
		if d.Group == "" {
			d.UseGroupCreds = false
		}
	}
	if p.Group != nil {
		seen := map[string]bool{}
		var clash []string
		for _, d := range next {
			k := d.Group + "\x00" + d.Name
			if seen[k] {
				clash = append(clash, d.Name)
			}
			seen[k] = true
		}
		if len(clash) > 0 {
			a.mu.Unlock()
			return UpdateReport{}, fmt.Errorf("移動先のグループに同じ機器名があるため移動できません: %s", strings.Join(clash, ", "))
		}
	}
	// A schedule naming a device that leaves its group would keep the name
	// and run on whatever gets it next: stop it, and say so in the record
	// (once the save went through).
	snap := a.snapshotLocked()
	stopped := stopLeaving(a.inv, a.inv.Devices, next)
	a.inv.Devices = next
	if p.Group != nil {
		a.ensureGroupExists(strings.TrimSpace(*p.Group))
	}
	a.mu.Unlock()
	if err := a.persistOr(snap, stopped); err != nil {
		return UpdateReport{}, err
	}
	return rep, nil
}

// DeleteDevices removes the devices with the given IDs; returns how many.
func (a *App) DeleteDevices(ids []string) (int, error) {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return 0, errVaultLocked
	}
	sel := map[string]bool{}
	for _, id := range ids {
		sel[id] = true
	}
	snap := a.snapshotLocked()
	out := make([]model.Device, 0, len(a.inv.Devices)) // a.inv.Devices is read below
	n := 0
	for _, d := range a.inv.Devices {
		if sel[d.ID] {
			n++
			delete(a.inv.KnownGUICerts, d.GUICertKey())
			continue
		}
		out = append(out, d)
	}
	// A schedule naming one would run on the next device given its name.
	stopped := stopLeaving(a.inv, a.inv.Devices, out)
	a.inv.Devices = out
	a.mu.Unlock()
	if err := a.persistOr(snap, stopped); err != nil {
		return 0, err
	}
	return n, nil
}

// SetAllDevicesEnabled checks or unchecks the devices with the given IDs in
// one shot (the run tab's header check, a Shift-click range). An empty list
// changes nothing: the header check is drawn with no rows under it too (a
// filter matching none, an empty group), and it used to mean "every device
// of every group".
func (a *App) SetAllDevicesEnabled(enabled bool, ids []string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if len(ids) == 0 {
		a.mu.Unlock()
		return nil
	}
	only := make(map[string]bool, len(ids))
	for _, id := range ids {
		only[id] = true
	}
	snap := a.snapshotLocked()
	for i := range a.inv.Devices {
		if only[a.inv.Devices[i].ID] {
			a.inv.Devices[i].Enabled = enabled
		}
	}
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// CopyDevice duplicates a device (by ID) in its own group under a name free
// there ("<名前>_copy", then _copy2, …) and returns that name.
func (a *App) CopyDevice(id string) (string, error) {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return "", errVaultLocked
	}
	idx := a.inv.DeviceIndex(id)
	if idx < 0 {
		a.mu.Unlock()
		return "", fmt.Errorf("機器が見つかりません")
	}
	dup := a.inv.Devices[idx]
	newName := dup.Name + "_copy"
	for i := 2; a.inv.DeviceNameTaken(dup.Group, newName, ""); i++ {
		newName = fmt.Sprintf("%s_copy%d", dup.Name, i)
	}
	dup.ID = model.NewDeviceID()
	dup.Name = newName
	dup.Bastions = append([]model.Bastion(nil), dup.Bastions...)
	dup.AltRoutes = model.CloneAltRoutes(dup.AltRoutes)
	snap := a.snapshotLocked()
	a.inv.Devices = append(a.inv.Devices, dup)
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err != nil {
		return "", err
	}
	return newName, nil
}

// RenameDevice changes a device's name in place, e.g. from the inline name
// cell in the device list. The new name must be free within the group.
func (a *App) RenameDevice(id, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("名前は必須です")
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	idx := a.inv.DeviceIndex(id)
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("機器が見つかりません")
	}
	d := &a.inv.Devices[idx]
	if d.Name == newName {
		a.mu.Unlock()
		return nil
	}
	if a.inv.DeviceNameTaken(d.Group, newName, d.ID) {
		a.mu.Unlock()
		return errDeviceNameTaken(d.Group, newName)
	}
	snap := a.snapshotLocked()
	renameSchedDevice(a.inv, d.Group, d.Name, newName)
	d.Name = newName
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// DeviceNameExists reports whether name is already taken in group by a
// device other than exceptID (the UI's check before saving).
func (a *App) DeviceNameExists(name, group, exceptID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return false
	}
	return a.inv.DeviceNameTaken(group, name, exceptID)
}

// ---- Device groups (named device selections) ----

// SaveDeviceGroup inserts or updates a device group by name (the page's
// edit of a group; a new group goes through CreateDeviceGroup, which
// refuses a name already taken instead of replacing that group).
func (a *App) SaveDeviceGroup(g model.DeviceGroup) error {
	return a.saveDeviceGroup(g, false)
}

// CreateDeviceGroup adds a group; a name another group has is refused (as
// CopyDeviceGroup and RenameDeviceGroup refuse it).
func (a *App) CreateDeviceGroup(g model.DeviceGroup) error {
	return a.saveDeviceGroup(g, true)
}

func (a *App) saveDeviceGroup(g model.DeviceGroup, create bool) error {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		return fmt.Errorf("グループ名は必須です")
	}
	if model.ReservedName(g.Name) {
		return errors.New(model.ReservedNameMsg)
	}
	if err := g.ValidateCreds(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if create && a.inv.Group(g.Name) != nil {
		a.mu.Unlock()
		return fmt.Errorf("同名のグループ「%s」が既にあります", g.Name)
	}
	snap := a.snapshotLocked()
	found := false
	for i := range a.inv.DeviceGroups {
		if a.inv.DeviceGroups[i].Name == g.Name {
			// The page's copy may lack it (or be stale): the stored one stays.
			g.Created = a.inv.DeviceGroups[i].Created
			a.inv.DeviceGroups[i] = g
			found = true
			break
		}
	}
	if !found {
		g.Created = model.NowCreated()
		a.inv.DeviceGroups = append(a.inv.DeviceGroups, g)
	}
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// CopyDeviceGroup duplicates a group — its default credentials and every
// one of its devices — under newName. Names only have to be unique within a
// group, so the copies keep their names unless suffix is given (then each
// gets it appended). Returns the device count.
func (a *App) CopyDeviceGroup(name, newName, suffix string) (int, error) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return 0, fmt.Errorf("グループ名は必須です")
	}
	if model.ReservedName(newName) {
		return 0, errors.New(model.ReservedNameMsg)
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return 0, errVaultLocked
	}
	src := a.inv.Group(name)
	if src == nil {
		a.mu.Unlock()
		return 0, fmt.Errorf("グループ「%s」が見つかりません", name)
	}
	if a.inv.Group(newName) != nil {
		a.mu.Unlock()
		return 0, fmt.Errorf("同名のグループ「%s」が既にあります", newName)
	}
	var copies []model.Device
	for _, d := range a.inv.Devices {
		if d.Group != name {
			continue
		}
		c := d
		c.ID = model.NewDeviceID()
		c.Name = d.Name + suffix
		c.Group = newName
		c.Bastions = append([]model.Bastion(nil), d.Bastions...)
		c.AltRoutes = model.CloneAltRoutes(d.AltRoutes)
		copies = append(copies, c)
	}
	g := *src
	g.Name = newName
	g.Members = nil
	g.Created = model.NowCreated()
	snap := a.snapshotLocked()
	a.inv.DeviceGroups = append(a.inv.DeviceGroups, g)
	a.inv.Devices = append(a.inv.Devices, copies...)
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err != nil {
		return 0, err
	}
	return len(copies), nil
}

// DeleteDeviceGroup removes a device group. Its devices are kept but
// ungrouped; one whose name an ungrouped device already has gets "_2" (or
// the next free number), since names must stay unique within a group — the
// ungrouped devices count as one. Returns those renames ("old → new").
func (a *App) DeleteDeviceGroup(name string) ([]string, error) {
	// "" is the ungrouped devices, not a group: deleting it would stop
	// every 「グループ未設定」 schedule and drop that table draft.
	if strings.TrimSpace(name) == "" {
		return nil, errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return nil, errVaultLocked
	}
	snap := a.snapshotLocked()
	out := a.inv.DeviceGroups[:0:0]
	for _, g := range a.inv.DeviceGroups {
		if g.Name != name {
			out = append(out, g)
		}
	}
	a.inv.DeviceGroups = out
	renamed := []string{}
	arrived := map[string]bool{} // the names the group's devices have once ungrouped
	for i := range a.inv.Devices {
		d := &a.inv.Devices[i]
		if d.Group != name {
			continue
		}
		// Ungrouped, it has no group defaults to log in with (as UpdateDevices
		// does when a device is moved out of every group).
		d.Group, d.UseGroupCreds = "", false
		if a.inv.DeviceNameTaken("", d.Name, d.ID) {
			n := 2
			for a.inv.DeviceNameTaken("", fmt.Sprintf("%s_%d", d.Name, n), d.ID) {
				n++
			}
			nn := fmt.Sprintf("%s_%d", d.Name, n)
			renamed = append(renamed, d.Name+" → "+nn)
			d.Name = nn
		}
		arrived[d.Name] = true
	}
	// The group's table draft was read against devices that are now
	// ungrouped (and maybe renamed): it would only come back as conflicts.
	delete(a.inv.GridDrafts, name)
	stopped := stopSchedules(a.inv, name, nil, fmt.Sprintf("グループ「%s」が削除されたため停止しました", name))
	// The devices now ungrouped would silently join the 「グループ未設定」
	// schedules — every one on the whole of it, and one naming a device
	// (gone) whose name an arrival now has: those stop too, and say why.
	if len(arrived) > 0 {
		why := fmt.Sprintf("グループ「%s」の削除で機器が「グループ未設定」へ移ったため停止しました", name)
		for i := range a.inv.Schedules {
			sc := &a.inv.Schedules[i]
			if !sc.Enabled || !sc.Ungrouped {
				continue
			}
			hit := sc.Names == nil
			for _, n := range sc.Names {
				hit = hit || arrived[n]
			}
			if hit {
				sc.Enabled = false
				stopped = append(stopped, SchedLogEntry{ScheduleID: sc.ID, Schedule: sc.Name, Kind: "stopped", Message: why})
			}
		}
	}
	a.mu.Unlock()
	if err := a.persistOr(snap, stopped); err != nil {
		return nil, err
	}
	return renamed, nil
}

// RenameDeviceGroup renames a group and updates its devices' Group field.
func (a *App) RenameDeviceGroup(oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("新しいグループ名を入力してください")
	}
	if model.ReservedName(newName) {
		return errors.New(model.ReservedNameMsg)
	}
	// "" would move every ungrouped device into newName.
	if strings.TrimSpace(oldName) == "" {
		return errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// Renaming onto another group would merge the two, and with it any
	// device names they share.
	if newName != oldName && a.inv.Group(newName) != nil {
		a.mu.Unlock()
		return fmt.Errorf("同名のグループ「%s」が既にあります", newName)
	}
	snap := a.snapshotLocked()
	for i := range a.inv.DeviceGroups {
		if a.inv.DeviceGroups[i].Name == oldName {
			a.inv.DeviceGroups[i].Name = newName
		}
	}
	for i := range a.inv.Devices {
		if a.inv.Devices[i].Group == oldName {
			a.inv.Devices[i].Group = newName
		}
	}
	renameSchedGroup(a.inv, oldName, newName)
	renameGridDrafts(a.inv, oldName, newName)
	renameFillGroup(a.inv, oldName, newName)
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// ---- Command sets ----

// errNameEmpty refuses a delete or rename by an empty name: by name, "" is
// the default (every schedule's 「各機器のセット」, the ungrouped devices),
// never one item.
var errNameEmpty = errors.New("名前が空です")

// checkCommandSet trims the set's name and refuses an empty one or a command
// with control characters — the same for a set saved and one created, so no
// "" or "bk " set is made by either. A negative wait is refused here only
// (and only while the set's waits are used): it runs as no wait, and the
// runs keep taking a set saved before this check.
func checkCommandSet(cs *model.CommandSet) error {
	cs.Name = strings.TrimSpace(cs.Name)
	if cs.Name == "" {
		return fmt.Errorf("セット名は必須です")
	}
	if model.ReservedName(cs.Name) {
		return errors.New(model.ReservedNameMsg)
	}
	if err := model.CheckCommands(cs.Commands); err != nil {
		return err
	}
	if cs.Default != nil {
		cs.Default.Wait = strings.TrimSpace(cs.Default.Wait)
		if err := model.CheckCommandText(cs.Default.Wait); err != nil {
			return fmt.Errorf("全行の待ち方の待つ文字列に%w", err)
		}
	}
	if cs.PauseOff {
		return nil
	}
	if d := cs.Default; d != nil && (d.PauseSec < 0 || d.SerialSec < 0) {
		return fmt.Errorf("全行の待ち方の秒がマイナスです（0 以上で指定してください）")
	}
	return model.CheckCommandPauses(cs.Commands)
}

// SaveCommandSet inserts or updates a command set by name.
func (a *App) SaveCommandSet(cs model.CommandSet) error {
	if err := checkCommandSet(&cs); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked()
	found := false
	for i := range a.inv.CommandSets {
		if a.inv.CommandSets[i].Name == cs.Name {
			// The linked list stays: only its own bindings change it.
			cs.Fill = a.inv.CommandSets[i].Fill
			a.inv.CommandSets[i] = cs
			found = true
			break
		}
	}
	if !found {
		cs.Fill = nil
		a.inv.CommandSets = append(a.inv.CommandSets, cs)
	}
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// CreateCommandSet adds a new set and refuses a name already in use: the
// editor's 「＋ セットを追加」 used to save through SaveCommandSet, which
// replaces by name, so a typo of an existing name silently overwrote that
// set's commands on every device that used it.
func (a *App) CreateCommandSet(cs model.CommandSet) error {
	return a.CreateCommandSetFrom(cs, "")
}

// CreateCommandSetFrom is CreateCommandSet for a 複製: the new set takes
// the list read into the set named fillFrom ("" for none). The values are
// the vault's, never the page's: a Fill the page sends is dropped, so the
// path 読み直す reads stays one a dialog picked.
func (a *App) CreateCommandSetFrom(cs model.CommandSet, fillFrom string) error {
	if err := checkCommandSet(&cs); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	for i := range a.inv.CommandSets {
		if a.inv.CommandSets[i].Name == cs.Name {
			a.mu.Unlock()
			return fmt.Errorf("「%s」は既にあります", cs.Name)
		}
	}
	cs.Fill = nil
	if fillFrom != "" {
		src := setNamed(a.inv, fillFrom)
		if src == nil || src.Fill == nil {
			a.mu.Unlock()
			return fmt.Errorf("複製元「%s」が読み込んだ一覧ファイルが見つかりません。変数の値の「✕ 外す」を押してから保存し、そのあとで一覧ファイルを読み込んでください", fillFrom)
		}
		cs.Fill = src.Fill.Clone()
	}
	snap := a.snapshotLocked()
	a.inv.CommandSets = append(a.inv.CommandSets, cs)
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// RenameCommandSet gives a command set a new name and points every device
// that used the old name at the new one, so the assignment survives the
// rename. Devices refer to sets by name (CSV, bundles and the run tab all
// do), which is why the set editor could not simply save under a new name:
// that would have left the devices on a set that no longer existed.
func (a *App) RenameCommandSet(oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("セット名は必須です")
	}
	if model.ReservedName(newName) {
		return errors.New(model.ReservedNameMsg)
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if oldName == newName {
		a.mu.Unlock()
		return nil
	}
	idx := -1
	for i := range a.inv.CommandSets {
		if a.inv.CommandSets[i].Name == newName {
			a.mu.Unlock()
			return fmt.Errorf("「%s」は既にあります", newName)
		}
		if a.inv.CommandSets[i].Name == oldName {
			idx = i
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("コマンドセット「%s」が見つかりません", oldName)
	}
	snap := a.snapshotLocked()
	a.inv.CommandSets[idx].Name = newName
	renameSchedSet(a.inv, oldName, newName)
	renameCmdsetWindow(oldName, newName)
	for i := range a.inv.Devices {
		if a.inv.Devices[i].CommandSet == oldName {
			a.inv.Devices[i].CommandSet = newName
		}
	}
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err != nil {
		renameCmdsetWindow(newName, oldName)
		return err
	}
	return nil
}

// CopyCommandSet duplicates a command set under a new unique name and returns
// that name.
func (a *App) CopyCommandSet(name string) (string, error) {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return "", errVaultLocked
	}
	var src *model.CommandSet
	existing := map[string]bool{}
	for i := range a.inv.CommandSets {
		existing[a.inv.CommandSets[i].Name] = true
		if a.inv.CommandSets[i].Name == name {
			cs := a.inv.CommandSets[i]
			src = &cs
		}
	}
	if src == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("コマンドセット「%s」が見つかりません", name)
	}
	newName := name + "_copy"
	for i := 2; existing[newName]; i++ {
		newName = fmt.Sprintf("%s_copy%d", name, i)
	}
	dup := *src
	dup.Name = newName
	dup.Commands = append([]model.Command(nil), src.Commands...)
	if src.Default != nil {
		d := *src.Default
		dup.Default = &d
	}
	dup.Fill = src.Fill.Clone()
	snap := a.snapshotLocked()
	a.inv.CommandSets = append(a.inv.CommandSets, dup)
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err != nil {
		return "", err
	}
	return newName, nil
}

// DeleteCommandSet removes a command set by name. A schedule set to run it
// would fail every time from then on ("command set not found"): it stops,
// and the 実行記録 says why (a rename is followed instead, RenameCommandSet).
func (a *App) DeleteCommandSet(name string) error {
	// "" is no set's name, but it is every schedule's 「各機器のセット」:
	// stopSchedSet would stop them all.
	if strings.TrimSpace(name) == "" {
		return errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked()
	out := a.inv.CommandSets[:0:0]
	for _, cs := range a.inv.CommandSets {
		if cs.Name != name {
			out = append(out, cs)
		}
	}
	a.inv.CommandSets = out
	stopped := stopSchedSet(a.inv, name)
	a.mu.Unlock()
	return a.persistOr(snap, stopped)
}

// SaveSettings replaces the run-wide settings.
// SaveMyBastions sets the user's own jump host chain (自分の踏み台), the
// first hops of every device marked 自分の踏み台を使う. Rows without a host
// are dropped; none left removes it.
func (a *App) SaveMyBastions(chain []model.Bastion) error {
	var out []model.Bastion
	for _, b := range chain {
		b.Host, b.Username = strings.TrimSpace(b.Host), strings.TrimSpace(b.Username)
		b.KeyFile, b.JumpCommand = strings.TrimSpace(b.KeyFile), strings.TrimSpace(b.JumpCommand)
		b.Mine = false
		if b.Method == "" {
			b.Method = model.BastionSSH
		}
		if b.AuthMethod != model.AuthPublicKey {
			b.KeyFile, b.KeyPassphrase = "", ""
		}
		if b.Host != "" {
			out = append(out, b)
		} else if b.Username != "" || b.Password != "" || b.KeyFile != "" || b.JumpCommand != "" {
			return fmt.Errorf("自分の踏み台%d段目のホストが空です（この段を使わないなら「削除」してください）", len(out)+1)
		}
	}
	if err := model.ValidateMyBastions(out); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// A device reaching its jump hosts by SSH tunnel needs every hop SSH,
	// the own ones included: refused here, not on every connection later.
	for i, b := range out {
		if b.Method == model.BastionSSH {
			continue
		}
		var tun []string
		for _, d := range a.inv.Devices {
			if d.UseMyBastion && !d.CLIOff && d.BastionMode == model.BastionViaTunnel {
				tun = append(tun, d.Name)
			}
		}
		if len(tun) > 0 {
			a.mu.Unlock()
			if len(tun) > 5 {
				tun = append(tun[:5], "…")
			}
			return fmt.Errorf("自分の踏み台%d段目が Telnet ですが、自分の踏み台を SSH トンネルで通る機器があります（%s）。トンネルではすべて SSH にしてください", i+1, strings.Join(tun, ", "))
		}
		break
	}
	snap := a.snapshotLocked()
	a.inv.MyBastions = out
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

func (a *App) SaveSettings(s model.Settings) error {
	// Before anything touches the disk (CheckRoot makes the folder).
	if a.locked() {
		return errVaultLocked
	}
	// The log folder as it can be used: no quotes or spaces around it, and
	// one that can be created and written now — refused here with the
	// reason, not found out by every run afterwards.
	s.LogDir = logstore.CleanRoot(s.LogDir)
	if s.LogDir == "" {
		s.LogDir = "logs"
	}
	if err := logstore.CheckRoot(s.LogDir); err != nil {
		return err
	}
	// The numbers, within the bounds the form states — here too, so no
	// blank or mistyped field saves a value that runs every device at once
	// or never locks (review 2026-11-07 B-A9) — and the name templates, as
	// a sample name (B-B6).
	if err := checkSettingsRanges(s); err != nil {
		return err
	}
	if err := logstore.CheckTemplates(s.LogNameTemplate, s.LogDirTemplate); err != nil {
		return err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// The form never shows LastKeyFile or the 予約 tab's keep-awake; keep
	// them instead of blanking them.
	s.LastKeyFile = a.inv.Settings.LastKeyFile
	s.ScheduleKeepAwake = a.inv.Settings.ScheduleKeepAwake
	// Stage words: trimmed, defaults stored as empty, and checked before
	// they can produce a bad file name or a mislabelled history row.
	s.StageTokenBefore, s.StageTokenWork, s.StageTokenAfter = strings.TrimSpace(s.StageTokenBefore), strings.TrimSpace(s.StageTokenWork), strings.TrimSpace(s.StageTokenAfter)
	s.StageTokenSchedule = strings.TrimSpace(s.StageTokenSchedule)
	s.StageTokenNone = strings.TrimSpace(s.StageTokenNone)
	if err := s.StageTokens().Validate(); err != nil {
		a.mu.Unlock()
		return err
	}
	if err := s.ValidateWorkJoinHours(); err != nil {
		a.mu.Unlock()
		return err
	}
	if s.StageTokenBefore == logstore.DefaultStageTokens.Before {
		s.StageTokenBefore = ""
	}
	if s.StageTokenWork == logstore.DefaultStageTokens.Work {
		s.StageTokenWork = ""
	}
	if s.StageTokenAfter == logstore.DefaultStageTokens.After {
		s.StageTokenAfter = ""
	}
	if s.StageTokenSchedule == logstore.DefaultStageTokens.Schedule {
		s.StageTokenSchedule = ""
	}
	if s.StageTokenNone == logstore.DefaultStageTokens.None {
		s.StageTokenNone = ""
	}
	snap := a.snapshotLocked()
	a.inv.Settings = s
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// The bounds of the settings form's numbers (the page refuses the same).
const (
	maxParallelLimit = 200
	maxAutoLockMin   = 1440
	maxTimeoutSec    = 3600
)

// checkSettingsRanges refuses a number outside its bounds: the parallel
// count (0 = no limit), the auto-lock minutes (0 = the default), and the
// timeouts (at least a second — a zero connect timeout is no timeout).
func checkSettingsRanges(s model.Settings) error {
	if s.MaxParallel < 0 || s.MaxParallel > maxParallelLimit {
		return fmt.Errorf("並列実行数は 0〜%d で入力してください（0 = 制限なし）", maxParallelLimit)
	}
	if s.AutoLockMin < 0 || s.AutoLockMin > maxAutoLockMin {
		return fmt.Errorf("自動ロックまでの分数は 0〜%d で入力してください", maxAutoLockMin)
	}
	if s.ConnectTimeout < 1 || s.ConnectTimeout > maxTimeoutSec {
		return fmt.Errorf("接続タイムアウトは 1〜%d 秒で入力してください", maxTimeoutSec)
	}
	if s.CommandTimeout < 1 || s.CommandTimeout > maxTimeoutSec {
		return fmt.Errorf("コマンドタイムアウトは 1〜%d 秒で入力してください", maxTimeoutSec)
	}
	if s.LoginTimeout < 0 || s.LoginTimeout > maxTimeoutSec {
		return fmt.Errorf("ログイン待ちは 0〜%d 秒で入力してください（0 = コマンドタイムアウトと同じ）", maxTimeoutSec)
	}
	if s.AltRouteWait < 0 || s.AltRouteWait > maxTimeoutSec {
		return fmt.Errorf("予備の経路へ切り替えるまでの待ちは 1〜%d 秒で入力してください", maxTimeoutSec)
	}
	if err := s.ValidatePasteLineDelay(); err != nil {
		return err
	}
	return nil
}

// ---- Execution ----

// RunRequest is what the run tab sends to start a batch.
type RunRequest struct {
	Names []string `json:"names"` // devices to run, by name within the group (checkbox state is left alone)
	// Group is the group shown in the run tab: only its devices run (names
	// are unique within a group, not across groups). Recorded in the run
	// summary. Ungrouped picks the devices without a group instead.
	Group     string `json:"group"`
	Ungrouped bool   `json:"ungrouped,omitempty"`
	Stage     string `json:"stage"`  // "" / before / during / after
	DryRun    bool   `json:"dryRun"` // connect + login only, no commands, no logs
	// CommandSet, when set, is run on every target in place of its own
	// assigned set — for this run only; nothing is saved. AdHoc, commands
	// typed in the run tab, wins over it.
	CommandSet string          `json:"commandSet,omitempty"`
	AdHoc      []model.Command `json:"adHoc,omitempty"`
	// Direct reaches every device without its jump hosts, for this run only
	// (踏み台を使わずに接続: on site, on the devices' own network).
	Direct bool `json:"direct,omitempty"`
	// RetryDir is the folder of the batch a 失敗のみ再実行 retries: the
	// retried devices' logs go into it and its summary takes their new
	// results (history.AddRetry), so the cycle stays one run. It must be
	// a PalaTerm run folder directly under the log root, with a summary
	// of the same group and stage, not a 予約's and not an interactive
	// folder; anything else falls back to a new folder (RunDone.RetryFallback).
	RetryDir string `json:"retryDir,omitempty"`
	// Merge: a row's ⚡ or a ↻ of the unfinished rows — what GetRunStatus
	// keeps is the last batch with these rows over it (keptRunDone), not
	// these rows alone. The run itself is the same.
	Merge bool `json:"merge,omitempty"`
	// Keep: a ▶ over rows that stay on the run table (状態: エラー, then ▶
	// for the failed rows) — what GetRunStatus keeps is this batch with
	// the last batch's other rows under it, each failed one with the
	// batch it failed in (keptRunDone). The run itself is the same.
	Keep bool `json:"keep,omitempty"`
	// IDs: the device ID behind each name of the batch, set by the
	// backend when the batch starts (whatever the page sent): the run
	// tab ties its rows to them (RunDone.IDs).
	IDs map[string]string `json:"ids,omitempty"`
}

// AdHocSetName names the commands typed in the run tab for one run (in the
// run summary and the change warning).
const AdHocSetName = "（今回のみ入力したコマンド）"

// RunDone is the "run:done" payload: the per-device results plus the folder
// the logs were written to ("" for a dry run).
type RunDone struct {
	Results []runpkg.DeviceResult `json:"results"`
	RunDir  string                `json:"runDir,omitempty"`
	DryRun  bool                  `json:"dryRun,omitempty"`
	// Request is what the batch was started with (group, stage, command
	// set or typed commands, names): the run tab rebuilds itself from it
	// after a lock, since nothing of a batch is kept in the page's storage.
	Request *RunRequest `json:"request,omitempty"`
	// Error: the batch stopped on an internal error (a panic, logged in
	// data\error.log) instead of finishing.
	Error string `json:"error,omitempty"`
	// RetryFallback: the request named a RetryDir the batch could not use
	// (RetryFallbackWhy says why, in Japanese), so the logs went to a new
	// folder (RunDir) instead.
	RetryFallback    bool   `json:"retryFallback,omitempty"`
	RetryFallbackWhy string `json:"retryFallbackWhy,omitempty"`
	// Marks: the rows a ⚡ left over a real batch, in the copy GetRunStatus
	// keeps (keptRunDone); never in the run:done event.
	Marks map[string]RunRowMark `json:"marks,omitempty"`
	// IDs: the device ID behind each row's name, as the batch that ran
	// the row knew it. The run tab re-runs a row (↻, 鍵を許可して再実行)
	// only on that device: a failed row's device renamed and another
	// device given its name used to get the batch's commands (review
	// 2026-12-05).
	IDs map[string]string `json:"ids,omitempty"`
}

// RunWith runs with the full set of per-run choices (stage, dry run, group,
// command set for this run).
func (a *App) RunWith(req RunRequest) error {
	return a.run(req)
}

// runSnapshot (caller holds a.mu) is the inventory a batch runs on: a deep
// copy, so editing a command set or device while the batch is going cannot
// change what the waiting devices are sent — a shallow copy shared the
// command-set array with the vault, and deleting a set shifted another into
// the slot a queued device pointed at. It holds only the request's devices,
// with group credentials filled in and any per-run command set applied.
func (a *App) runSnapshot(req RunRequest) (*model.Inventory, error) {
	return snapshotOf(a.inv, req)
}

// snapshotOf is runSnapshot over any inventory: the vault, or — for a 予約
// firing while the vault is locked — the copy kept for the schedules.
func snapshotOf(inv *model.Inventory, req RunRequest) (*model.Inventory, error) {
	if req.Group == "" && !req.Ungrouped {
		return nil, fmt.Errorf("実行するグループを選んでください")
	}
	snap := inv.Clone()
	var want map[string]bool
	if req.Names != nil {
		want = make(map[string]bool, len(req.Names))
		for _, n := range req.Names {
			want[n] = true
		}
	}
	var sel []model.Device
	for _, d := range snap.Devices {
		if d.Group != req.Group {
			continue
		}
		if d.CLIOff {
			continue // GUI only: nothing to log into
		}
		if want != nil {
			if !want[d.Name] {
				continue
			}
			d.Enabled = true
		}
		if req.Direct {
			d = d.WithoutBastions()
		}
		sel = append(sel, snap.ResolveCredentials(d))
	}
	override := req.CommandSet
	if len(req.AdHoc) > 0 {
		var cmds []model.Command
		for _, c := range req.AdHoc {
			if c.Text = strings.TrimSpace(c.Text); c.Text != "" {
				cmds = append(cmds, c)
			}
		}
		if len(cmds) == 0 {
			return nil, fmt.Errorf("今回実行するコマンドを入力してください")
		}
		if err := model.CheckCommands(cmds); err != nil {
			return nil, err
		}
		snap.CommandSets = append(snap.CommandSets, model.CommandSet{Name: AdHocSetName, Commands: cmds})
		override = AdHocSetName
	} else if override != "" {
		found := false
		for _, cs := range snap.CommandSets {
			if cs.Name == override {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("コマンドセット「%s」が見つかりません", override)
		}
	}
	if override != "" {
		for i := range sel {
			sel[i].CommandSet = override
		}
	}
	// A set saved before control characters were refused (or edited in the
	// vault by hand) may still hide "show clock\rreload": checked again here,
	// for every run and every 予約 firing, not only when a set is saved.
	checked := map[string]bool{}
	for _, d := range sel {
		if checked[d.CommandSet] {
			continue
		}
		checked[d.CommandSet] = true
		for _, cs := range snap.CommandSets {
			if cs.Name == d.CommandSet {
				if err := model.CheckCommands(cs.Commands); err != nil {
					return nil, fmt.Errorf("コマンドセット「%s」: %w", cs.Name, err)
				}
			}
		}
	}
	snap.Devices = sel
	return snap, nil
}

func (a *App) run(req RunRequest) error {
	// The stage is one of the fixed four, or a word typed in the run tab
	// (作業タイミング: 今回だけ入力) — checked against the vault's stage
	// words below, once the vault is known to be open.
	custom := !model.Stage(req.Stage).Valid()
	if custom {
		if err := logstore.ValidateWord("作業タイミング", req.Stage); err != nil {
			return err
		}
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if custom {
		st, err := a.inv.Settings.StageTokens().CustomStage(req.Stage)
		if err != nil {
			a.mu.Unlock()
			return err
		}
		req.Stage = st
	}
	snap, err := a.runSnapshot(req)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	if _, err := fillSets(snap, req); err != nil {
		a.mu.Unlock()
		return err
	}
	if a.runActive {
		err := a.busyErrLocked()
		a.mu.Unlock()
		return err
	}
	if a.swapping {
		a.mu.Unlock()
		return errSwapping
	}
	ctx, cancel := a.beginRunLocked("")
	a.mu.Unlock()
	// A retry into the original folder, when that folder qualifies; the
	// request keeps RetryDir either way (the page rebuilds from it).
	retryDir, retryWhy := a.retryDir(req)

	go func() {
		emit := func(ev runpkg.Event) {
			runtime.EventsEmit(a.ctx, "run:event", ev)
		}
		done := a.execBatch(ctx, cancel, snap, req, "", retryDir, emit)
		if req.RetryDir != "" && retryDir == "" {
			done.RetryFallback, done.RetryFallbackWhy = true, retryWhy
		}
		runtime.EventsEmit(a.ctx, "run:done", done)
	}()
	return nil
}

// retryDir is the folder a 失敗のみ再実行 (req.RetryDir) writes into — "" with
// the reason when the folder does not qualify and the batch takes a new
// one: it must lie directly under the log root, hold a summary PalaTerm
// wrote for a batch (not a 予約's folder, not an interactive work folder,
// not a dry run) of the request's group and stage. Nothing outside the log
// root is ever written to.
func (a *App) retryDir(req RunRequest) (string, string) {
	if req.RetryDir == "" || req.DryRun {
		return "", ""
	}
	root, err := filepath.Abs(a.logRoot())
	if err != nil {
		return "", err.Error()
	}
	dir, err := filepath.Abs(filepath.Clean(req.RetryDir))
	if err != nil {
		return "", err.Error()
	}
	if !strings.EqualFold(filepath.Dir(dir), root) || filepath.Base(dir) == "." || filepath.Base(dir) == ".." {
		return "", "再実行先のフォルダがログフォルダの直下にないため、新しいフォルダに保存します"
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", "再実行先のフォルダが見つからないため、新しいフォルダに保存します"
	}
	sum, ok := history.Read(dir)
	if !ok {
		return "", "再実行先のフォルダに PalaTerm の実行記録がないため、新しいフォルダに保存します"
	}
	if sum.Schedule != "" || isSchedDir(dir) {
		return "", "再実行先が予約のフォルダのため、新しいフォルダに保存します"
	}
	if sum.Interactive {
		return "", "再実行先が対話接続の作業フォルダのため、新しいフォルダに保存します"
	}
	if sum.DryRun {
		return "", "再実行先が接続確認（ドライラン）の記録のため、新しいフォルダに保存します"
	}
	if sum.Group != req.Group || sum.Stage != req.Stage {
		return "", "再実行先のフォルダのグループまたは作業タイミングが今回の実行と違うため、新しいフォルダに保存します"
	}
	return dir, ""
}

// isSchedDir reports whether dir is one of the folders the 予約 keep
// (data\schedule-dirs.json), whatever its summary says.
func isSchedDir(dir string) bool {
	recs := map[string]schedDirRec{}
	readJSONFile(schedDirsPath(), &recs)
	for _, r := range recs {
		if strings.EqualFold(filepath.Clean(r.Dir), filepath.Clean(dir)) {
			return true
		}
	}
	return false
}

// busyErrLocked (caller holds a.mu) says why a second batch cannot start.
func (a *App) busyErrLocked() error {
	if a.runSched != "" {
		return fmt.Errorf("予約「%s」の一括実行中です。終わるまでお待ちください（予約タブで中止できます）", a.runSched)
	}
	return fmt.Errorf("一括実行中です。完了または中止を待ってください")
}

// beginRunLocked (caller holds a.mu and has checked !runActive) claims the
// one batch slot. sched names the 予約 running it ("" = started by hand).
func (a *App) beginRunLocked(sched string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(a.ctx)
	a.runCancel = cancel
	a.runActive = true
	a.runSched = sched
	a.runReq = nil
	return ctx, cancel
}

// execBatch runs a claimed batch to the end and frees the slot: the part a
// run started by hand and one started by a 予約 share.
//
// dir is a 予約's own folder ("" = a new run folder): its rounds all go
// there, and the folder's summary counts them (history.AddRound). With
// sched empty, dir is the folder of the batch a 失敗のみ再実行 retries
// (see retryDir): the retried devices' results replace theirs in its
// summary (history.AddRetry).
func (a *App) execBatch(ctx context.Context, cancel context.CancelFunc, snap *model.Inventory, req RunRequest, sched, dir string, emit runpkg.EmitFunc) (done RunDone) {
	defer cancel()
	// A panic in the batch must not take the whole app (and with it every
	// terminal window) down: it is logged, the batch slot is freed so the
	// next run can start, and the page is told the batch ended in an error.
	defer func() {
		if r := recover(); r != nil {
			msg := logPanic("execBatch", r)
			a.runner.HostKeys = a.hostKeys()
			a.mu.Lock()
			a.runActive = false
			a.runSched = ""
			a.runReq = nil
			a.runProg = runCounts{}
			a.runLast = nil
			done = RunDone{DryRun: req.DryRun, Error: msg}
			if sched == "" {
				a.lastDone = &done
			}
			a.mu.Unlock()
		}
	}()
	// No idle sleep until the batch ends (done, 中止 or error).
	defer keepSystemAwake()()
	started := time.Now()
	// The batch checks host keys against a copy taken now, not the vault:
	// the vault can be locked mid-run (ロック), and a locked vault knows no
	// keys — every device would have looked new, a replaced one included.
	a.runner.HostKeys = &runHostKeys{mem: newMemHostKeys(snap.KnownHostKeys), app: a}
	// The lock screen's counts (GetRunCounts) follow the batch's events.
	a.mu.Lock()
	a.runProg, a.runSeen, a.runLast = runCounts{Running: true, Total: len(snap.Devices)}, nil, nil
	ids := runRowIDs(snap)
	if sched == "" {
		r := req
		r.IDs = ids
		a.runReq = &r
	}
	a.mu.Unlock()
	counted := func(ev runpkg.Event) {
		a.noteRunEvent(ev)
		emit(ev)
	}
	retry := sched == "" && dir != "" && req.RetryDir != ""
	logStage := ""
	if !retry {
		logStage = schedLogStage(dir, req.Stage) // a retry's files are named as the original batch's were
	}
	// Checked when the run was started (run); a device whose values cannot
	// be filled in here is left out by the runner (FillMissingMsg).
	devSets, _ := fillSets(snap, req)
	results, runDir := a.runner.RunBatchOpts(ctx, snap, runpkg.Options{Stage: model.Stage(req.Stage), DryRun: req.DryRun, Group: req.Group, Dir: dir, LogStage: logStage, DeviceSets: devSets, NoAltRoutes: sched != ""}, counted)
	// Back to the vault before the next batch may start (runActive below):
	// restored later, it could undo the next batch's own copy.
	a.runner.HostKeys = a.hostKeys()
	if runDir != "" {
		mode := summaryNew
		switch {
		case retry:
			mode = summaryRetry
		case dir != "":
			mode = summaryRound
		}
		writeRunSummary(runDir, snap, req, sched, mode, started, results)
	}
	done = RunDone{Results: results, RunDir: runDir, DryRun: req.DryRun}
	a.mu.Lock()
	a.runActive = false
	a.runSched = ""
	a.runReq = nil
	a.runProg = countsOf(results)
	a.runLast = nil // the results say it all now (RunDone)
	if sched == "" {
		r := req
		r.IDs = ids
		done.Request = &r
		done.IDs = ids
		a.lastDone = keptRunDone(a.lastDone, done, req)
	}
	a.mu.Unlock()
	return done
}

// runCounts is what GetRunCounts tells the lock screen: whether a batch is
// running, how far it is, and — once it ended — how it went. Numbers only:
// no device, group or schedule name reaches a locked page.
type runCounts struct {
	Running  bool `json:"running"`
	Done     int  `json:"done"`
	Total    int  `json:"total"`
	Failed   int  `json:"failed"`
	Finished bool `json:"finished"` // a batch ended since the app started
}

// countsOf is the counts of a finished batch.
func countsOf(results []runpkg.DeviceResult) runCounts {
	c := runCounts{Finished: true, Total: len(results), Done: len(results)}
	for _, r := range results {
		if !r.Success {
			c.Failed++
		}
	}
	return c
}

// noteRunEvent keeps runProg up to date from the batch's events: a
// device's final event (done / error / canceled) counts it once, however
// many final events it sends (a device stopped alone reports twice).
func (a *App) noteRunEvent(ev runpkg.Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Every event: the last one per device is what a reloaded page gets
	// (GetRunStatus.Events). A device's final event stays its last (a
	// device stopped alone reports twice, both final).
	if a.runLast == nil {
		a.runLast = map[string]runpkg.Event{}
	}
	a.runLast[ev.Device] = ev
	failed := false
	switch ev.Phase {
	case runpkg.PhaseDone:
	case runpkg.PhaseError, runpkg.PhaseCanceled:
		failed = true
	default:
		return
	}
	if a.runSeen[ev.Device] {
		return
	}
	if a.runSeen == nil {
		a.runSeen = map[string]bool{}
	}
	a.runSeen[ev.Device] = true
	a.runProg.Done++
	if failed {
		a.runProg.Failed++
	}
}

// GetRunCounts is the running (or last) batch in numbers, for the lock
// screen: usable while locked, since it names nothing.
func (a *App) GetRunCounts() runCounts {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.runProg
	c.Running = a.runActive
	return c
}

// summaryMode says how writeRunSummary treats a summary already in the
// folder: replaced (a new run), added as a round (a 予約's folder), or
// merged as a retry (the retried devices' rows replaced).
type summaryMode int

const (
	summaryNew summaryMode = iota
	summaryRound
	summaryRetry
)

// writeRunSummary records the batch in its log folder for the 実行履歴 tab.
// Best effort: a summary that cannot be written costs the history row, not
// the logs. With summaryRound (a 予約's folder) the round is added to the
// summary already there instead of replacing it; with summaryRetry the
// retried devices' rows are replaced in it.
func writeRunSummary(runDir string, inv *model.Inventory, req RunRequest, sched string, mode summaryMode, started time.Time, results []runpkg.DeviceResult) {
	byName := map[string]model.Device{}
	for _, d := range inv.Devices {
		byName[d.Name] = d
	}
	s := history.Summary{
		App:        "PalaTerm " + appVersion,
		StartedAt:  started.Format(time.RFC3339),
		FinishedAt: time.Now().Format(time.RFC3339),
		Group:      req.Group,
		Stage:      req.Stage,
		DryRun:     req.DryRun,
		Schedule:   sched,
		Devices:    []history.DeviceSummary{},
	}
	for _, r := range results {
		d := byName[r.Device]
		ds := history.DeviceSummary{
			Name: r.Device, Host: d.Host, Site: d.Site, CommandSet: d.CommandSet,
			Success: r.Success, Canceled: r.Canceled, Error: r.Error,
			ElapsedSec: r.Elapsed.Seconds(), Warnings: r.Warnings,
		}
		if r.LogPath != "" {
			ds.LogFile = filepath.Base(r.LogPath)
		}
		s.Devices = append(s.Devices, ds)
	}
	switch mode {
	case summaryRound:
		if prev, ok := history.Read(runDir); ok {
			s = history.AddRound(prev, s)
		}
	case summaryRetry:
		if prev, ok := history.Read(runDir); ok {
			s = history.AddRetry(prev, s)
		}
	}
	_ = history.Write(runDir, s)
}

// DangerWarning lists the commands in one device's command set that would
// change the device (see package guard).
type DangerWarning struct {
	Device     string      `json:"device"`
	CommandSet string      `json:"commandSet"`
	Hits       []guard.Hit `json:"hits"`
}

// CheckDangerousCommands scans what a run would send — each target's own
// command set, or the set / typed commands chosen for this run — for
// configuration-changing commands, so the run tab can warn before starting.
// Devices sharing a command set are each listed (the user reads it per
// device), but the scan itself runs once per set.
func (a *App) CheckDangerousCommands(req RunRequest) []DangerWarning {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []DangerWarning{}
	if a.inv == nil {
		return out
	}
	snap, err := a.runSnapshot(req)
	if err != nil {
		return out
	}
	return dangerOf(snap)
}

// dangerOf lists, per device of a run snapshot, the commands of its set
// that change the device. A set that fills in values is read with the
// device's values in — what is sent, not what is written: a line that is
// only {{CMD}} changes the device when its value does. (A device whose
// values cannot be filled in is not run; its lines are read as written.)
func dangerOf(snap *model.Inventory) []DangerWarning {
	out := []DangerWarning{}
	sets := map[string]*model.CommandSet{}
	for i := range snap.CommandSets {
		sets[snap.CommandSets[i].Name] = &snap.CommandSets[i]
	}
	scanned := map[string][]guard.Hit{}
	for _, d := range snap.Devices {
		if d.CommandSet == "" {
			continue
		}
		cs := sets[d.CommandSet]
		if cs != nil && cs.Fill != nil && model.HasFill(cs.Commands) {
			if cmds, err := expandFor(cs, cs.Fill.RowsFor(d.Name)); err == nil {
				if hits := guard.Check(commandTexts(cmds)); len(hits) > 0 {
					out = append(out, DangerWarning{Device: d.Name, CommandSet: d.CommandSet, Hits: hits})
				}
				continue
			}
		}
		hits, ok := scanned[d.CommandSet]
		if !ok {
			if cs != nil {
				hits = guard.Check(commandTexts(cs.Commands))
			}
			scanned[d.CommandSet] = hits
		}
		if len(hits) > 0 {
			out = append(out, DangerWarning{Device: d.Name, CommandSet: d.CommandSet, Hits: hits})
		}
	}
	return out
}

func commandTexts(cmds []model.Command) []string {
	texts := make([]string, len(cmds))
	for i, c := range cmds {
		texts[i] = c.Text
	}
	return texts
}

// ---- 作業サイクル（対話接続の作業フォルダ） ----

// workCyclePath is data\work-cycle.json: the time each group's work cycle
// was last cut by hand (CutWorkCycle), group name → RFC3339. Beside the
// 予約's files; no device names in it.
func workCyclePath() string { return filepath.Join(exeDir(), "data", "work-cycle.json") }

// workCutAt is when group's work cycle was last cut by hand (zero: never).
// Read by the terminal processes too (see workRunDir).
func workCutAt(group string) time.Time {
	cuts := map[string]string{}
	if !readJSONFile(workCyclePath(), &cuts) {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, cuts[group])
	if err != nil {
		return time.Time{}
	}
	return t
}

// CutWorkCycle closes group's current work folder by hand: the next
// terminal window of the group starts a new folder instead of joining
// it (the 作業前 / 作業後 batches do the same on their own).
func (a *App) CutWorkCycle(group string) error {
	defer recoverBound(a.ctx, "CutWorkCycle")
	if a.locked() {
		return errVaultLocked
	}
	cuts := map[string]string{}
	readJSONFile(workCyclePath(), &cuts)
	cuts[group] = time.Now().Format(time.RFC3339)
	return writeJSONAtomic(workCyclePath(), cuts)
}

// WorkCycleInfo is the work folder the next terminal window of group would
// join (history.WorkCycle; empty fields when it would start a new one, or
// while the vault is locked).
func (a *App) WorkCycleInfo(group string) history.WorkCycle {
	defer recoverBound(a.ctx, "WorkCycleInfo")
	if a.locked() {
		return history.WorkCycle{}
	}
	a.mu.Lock()
	var s model.Settings
	if a.inv != nil {
		s = a.inv.Settings
	}
	a.mu.Unlock()
	join := s.WorkJoin()
	if join <= 0 {
		return history.WorkCycle{}
	}
	_, wc, _ := history.FindWorkDir(a.logRoot(), s.StageTokens(), group, time.Now(), join, workCutAt(group))
	return wc
}

// ---- 実行履歴 ----

// ListRunHistory returns past batches (newest first) found under the log
// folder: one row per log_<timestamp>[_<stage>] sub-folder.
func (a *App) ListRunHistory() ([]history.Run, error) {
	defer recoverBound(a.ctx, "ListRunHistory")
	if a.locked() {
		return nil, errVaultLocked
	}
	a.mu.Lock()
	var tok logstore.StageTokens
	if a.inv != nil {
		tok = a.inv.Settings.StageTokens()
	}
	a.mu.Unlock()
	runs, err := history.List(a.logRoot(), tok)
	if runs == nil {
		runs = []history.Run{}
	}
	return runs, err
}

// DiffLogFiles compares two saved logs (A = before, B = after) and returns
// the counts for the whole logs and for their configuration listings (see
// history.Summarize). Both must sit under the log folder.
func (a *App) DiffLogFiles(pathA, pathB string, opts history.DiffOpts) (*history.DiffSummary, error) {
	defer recoverBound(a.ctx, "DiffLogFiles")
	if a.locked() {
		return nil, errVaultLocked
	}
	for _, p := range []string{pathA, pathB} {
		if err := a.underLogRoot(p); err != nil {
			return nil, err
		}
	}
	ba, err := os.ReadFile(pathA)
	if err != nil {
		return nil, err
	}
	bb, err := os.ReadFile(pathB)
	if err != nil {
		return nil, err
	}
	r := history.Summarize(string(ba), string(bb), opts)
	return &r, nil
}

// ---- Checklists (expected configuration lines) ----

// SaveChecklist inserts or updates a checklist by name.
func (a *App) SaveChecklist(cl model.Checklist) error {
	cl.Name = strings.TrimSpace(cl.Name)
	if cl.Name == "" {
		return fmt.Errorf("チェックリスト名を入力してください")
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	// A failed save puts the list back (review 2026-12-04 B).
	snap := a.snapshotLocked()
	found := false
	for i := range a.inv.Checklists {
		if a.inv.Checklists[i].Name == cl.Name {
			a.inv.Checklists[i] = cl
			found = true
		}
	}
	if !found {
		a.inv.Checklists = append(a.inv.Checklists, cl)
	}
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// ChecklistExists reports whether a checklist of that name is there (the
// page's check before creating one, so a typo does not replace another).
func (a *App) ChecklistExists(name string) bool {
	name = strings.TrimSpace(name)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return false
	}
	for _, c := range a.inv.Checklists {
		if c.Name == name {
			return true
		}
	}
	return false
}

// RenameChecklist renames a checklist in one save (the page used to delete
// the old one and save the new, and a failed save lost both). A name
// another checklist has is refused.
func (a *App) RenameChecklist(oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("チェックリスト名を入力してください")
	}
	if strings.TrimSpace(oldName) == "" {
		return errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	if oldName == newName {
		a.mu.Unlock()
		return nil
	}
	idx := -1
	for i := range a.inv.Checklists {
		if a.inv.Checklists[i].Name == newName {
			a.mu.Unlock()
			return fmt.Errorf("同名のチェックリスト「%s」が既にあります", newName)
		}
		if a.inv.Checklists[i].Name == oldName {
			idx = i
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("チェックリスト「%s」がありません", oldName)
	}
	snap := a.snapshotLocked() // a failed save puts the name back (review 2026-12-04 B)
	a.inv.Checklists[idx].Name = newName
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// DeleteChecklist removes a checklist.
func (a *App) DeleteChecklist(name string) error {
	if strings.TrimSpace(name) == "" {
		return errNameEmpty
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked() // a failed save puts it back (review 2026-12-04 B)
	kept := a.inv.Checklists[:0]
	for _, c := range a.inv.Checklists {
		if c.Name != name {
			kept = append(kept, c)
		}
	}
	a.inv.Checklists = kept
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// ParseChecklistText reads a checklist typed like a configuration excerpt
// (indented lines belong to the margin line above them).
func (a *App) ParseChecklistText(text string) []history.CheckLine {
	out := history.ParseChecklist(text)
	if out == nil {
		out = []history.CheckLine{}
	}
	return out
}

// FormatChecklistLines is the inverse of ParseChecklistText.
func (a *App) FormatChecklistLines(lines []history.CheckLine) string {
	return history.FormatChecklist(lines)
}

// ChecklistTemplate gives the lines a family of device prints for a common
// setting from its values (see history.ChecklistTemplate).
func (a *App) ChecklistTemplate(family, kind string, values []string) []history.CheckLine {
	out := history.ChecklistTemplate(family, kind, values)
	if out == nil {
		out = []history.CheckLine{}
	}
	return out
}

// VerifyChecklist looks the named checklist's lines up in a saved log.
func (a *App) VerifyChecklist(name, afterPath string) (*history.ChecklistResult, error) {
	defer recoverBound(a.ctx, "VerifyChecklist")
	if a.locked() {
		return nil, errVaultLocked
	}
	if err := a.underLogRoot(afterPath); err != nil {
		return nil, err
	}
	a.mu.Lock()
	var lines []history.CheckLine
	found := false
	if a.inv != nil {
		for _, c := range a.inv.Checklists {
			if c.Name == name {
				found = true
				for _, l := range c.Lines {
					lines = append(lines, history.CheckLine{Text: l.Text, Block: l.Block})
				}
			}
		}
	}
	a.mu.Unlock()
	if !found {
		return nil, fmt.Errorf("チェックリスト「%s」がありません", name)
	}
	data, err := os.ReadFile(afterPath)
	if err != nil {
		return nil, err
	}
	r := history.VerifyChecklist(lines, string(data))
	return &r, nil
}

// ReportDeviceIn names the logs of one device for the HTML report.
type ReportDeviceIn struct {
	Name    string `json:"name"`
	PathA   string `json:"pathA"`
	PathB   string `json:"pathB"`
	Verdict string `json:"verdict"`
	Check   string `json:"check"`
	Error   string `json:"error"`
}

// ReportIn is what the comparison tab hands ExportCompareReport.
type ReportIn struct {
	Title    string           `json:"title"`
	RunA     string           `json:"runA"`
	RunB     string           `json:"runB"`
	Work     string           `json:"work"`
	Headline string           `json:"headline"`
	Lang     string           `json:"lang"`
	Devices  []ReportDeviceIn `json:"devices"`
}

// ExportCompareReport writes the single-file HTML report of a comparison
// to export\compare and returns its path.
func (a *App) ExportCompareReport(in ReportIn) (string, error) {
	defer recoverBound(a.ctx, "ExportCompareReport")
	if a.locked() {
		return "", errVaultLocked
	}
	if len(in.Devices) == 0 {
		return "", fmt.Errorf("書き出す機器がありません")
	}
	// The report is made to be shared: a typed secret value in the page's
	// check text goes in masked (maskSecretLine).
	ri := history.ReportInput{Title: in.Title, RunA: in.RunA, RunB: in.RunB, Work: in.Work, Headline: maskSecretLine(in.Headline), Lang: in.Lang}
	for _, d := range in.Devices {
		rd := history.ReportDevice{Name: d.Name, Verdict: d.Verdict, Check: maskSecretLine(d.Check), Error: maskSecretLine(d.Error)}
		if rd.Error == "" {
			for _, p := range []string{d.PathA, d.PathB} {
				if err := a.underLogRoot(p); err != nil {
					return "", err
				}
			}
			// A read error names the file, not the OS's message with
			// its absolute path (the report leaves this PC). In the
			// report's language: the page does not translate the file.
			cannotRead := "ログを読めません: "
			if in.Lang == "en" {
				cannotRead = "Cannot read the log: "
			}
			ba, err := os.ReadFile(d.PathA)
			if err != nil {
				rd.Error = cannotRead + filepath.Base(d.PathA)
			}
			bb, err := os.ReadFile(d.PathB)
			if err != nil {
				rd.Error = cannotRead + filepath.Base(d.PathB)
			}
			rd.LogA, rd.LogB = string(ba), string(bb)
		}
		ri.Devices = append(ri.Devices, rd)
	}
	dir := filepath.Join(exeDir(), "export", "compare")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return writeNewFile(dir, "compare_"+time.Now().Format("20060102_150405"), ".html", history.ReportHTML(ri))
}

// DeviceVersion is one capture of a device across the runs (the history
// tab's 機器ごとの版): its log, whether it holds a configuration listing,
// and whether that listing differs from the version before it.
type DeviceVersion struct {
	Dir         string `json:"dir"`
	RunName     string `json:"runName"`
	StartedAt   string `json:"startedAt"`
	Stage       string `json:"stage,omitempty"`
	Group       string `json:"group,omitempty"`
	External    bool   `json:"external,omitempty"`
	Status      string `json:"status"`
	LogPath     string `json:"logPath"`
	File        string `json:"file"`
	Size        int64  `json:"size"`
	HasConfig   bool   `json:"hasConfig"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Changed     bool   `json:"changed"`
}

// fpCache remembers a log's configuration fingerprint by its size and
// modification time: the versions dialog reads every log of a device, and
// a log that did not change needs no second read.
var fpCache = struct {
	sync.Mutex
	m map[string]fpEnt
}{m: map[string]fpEnt{}}

type fpEnt struct {
	size  int64
	mtime time.Time
	fp    string
}

func configFingerprintOf(path string, st os.FileInfo) string {
	fpCache.Lock()
	e, ok := fpCache.m[path]
	fpCache.Unlock()
	if ok && e.size == st.Size() && e.mtime.Equal(st.ModTime()) {
		return e.fp
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	fp := history.ConfigFingerprint(string(data))
	fpCache.Lock()
	fpCache.m[path] = fpEnt{st.Size(), st.ModTime(), fp}
	fpCache.Unlock()
	return fp
}

// DeviceVersions lists every log of the named device across the runs,
// newest first (at most 500), with the configuration fingerprint of each
// and whether it differs from the next older version that has one.
func (a *App) DeviceVersions(name string) ([]DeviceVersion, error) {
	defer recoverBound(a.ctx, "DeviceVersions")
	return a.deviceVersions(name, "", false)
}

// DeviceVersionsIn is DeviceVersions for the device of one group: the logs
// of a device of the same name in another group are not its versions
// (review 2026-11-07 C-A6). group "" is the ungrouped devices.
func (a *App) DeviceVersionsIn(group, name string) ([]DeviceVersion, error) {
	defer recoverBound(a.ctx, "DeviceVersionsIn")
	return a.deviceVersions(name, group, true)
}

func (a *App) deviceVersions(name, group string, byGroup bool) ([]DeviceVersion, error) {
	if a.locked() {
		return nil, errVaultLocked
	}
	a.mu.Lock()
	var tok logstore.StageTokens
	twin := false // an ungrouped device of the same name besides this one
	if a.inv != nil {
		tok = a.inv.Settings.StageTokens()
		for _, d := range a.inv.Devices {
			if group != "" && d.Group == "" && d.Name == name {
				twin = true
				break
			}
		}
	}
	a.mu.Unlock()
	runs, err := history.List(a.logRoot(), tok)
	if err != nil {
		return nil, err
	}
	var out []DeviceVersion
	var stats []os.FileInfo
	for _, r := range runs {
		// A run with no group (a folder dropped into the log folder, a
		// run of ungrouped devices) stays in every group's list of the
		// name, as it did when versions were listed by name alone —
		// unless an ungrouped device of the name exists (see
		// history.VersionRunOf).
		if byGroup && !history.VersionRunOf(r, group, twin) {
			continue
		}
		for _, d := range r.Devices {
			if d.Name != name || d.LogPath == "" {
				continue
			}
			// A summary file's logFile may point outside its folder (one
			// written by hand): nothing outside the log folder is read.
			if a.underLogRoot(d.LogPath) != nil {
				continue
			}
			st, err := os.Stat(d.LogPath)
			if err != nil {
				continue
			}
			// A work folder holds a session per entry, each with its own
			// start: that is the version's time, so two sessions of one
			// device in one folder sort by when they were taken.
			at := r.StartedAt
			if d.StartedAt != "" {
				at = d.StartedAt
			}
			out = append(out, DeviceVersion{Dir: r.Dir, RunName: r.Name, StartedAt: at, Stage: r.Stage, Group: r.Group, External: r.External, Status: d.Status, LogPath: d.LogPath, File: filepath.Base(d.LogPath), Size: st.Size()})
			stats = append(stats, st)
		}
	}
	// The fingerprints: a few logs at a time (hundreds of large logs in an
	// external folder, read one after the other, held the page for
	// seconds); a log that did not change comes from the cache.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range out {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-slots }()
			defer recoverGo("DeviceVersions fingerprint")
			out[i].Fingerprint = configFingerprintOf(out[i].LogPath, stats[i])
			out[i].HasConfig = out[i].Fingerprint != ""
		}(i)
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	if len(out) > 500 {
		out = out[:500]
	}
	prev := ""
	for i := len(out) - 1; i >= 0; i-- {
		if !out[i].HasConfig {
			continue
		}
		out[i].Changed = prev != "" && out[i].Fingerprint != prev
		prev = out[i].Fingerprint
	}
	if out == nil {
		out = []DeviceVersion{}
	}
	return out, nil
}

// GenerateCommands makes the commands that take the device of two saved
// logs from B back to A ("rollback") or from A to B ("forward"); see
// history.GenerateCommands. osType is the device's profile key when the
// caller knows it. Nothing is sent anywhere: the result is shown, copied,
// saved as a command set or put into the run tab's 今回だけ入力.
func (a *App) GenerateCommands(pathA, pathB, direction, osType string) (*history.CmdGen, error) {
	defer recoverBound(a.ctx, "GenerateCommands")
	if a.locked() {
		return nil, errVaultLocked
	}
	for _, p := range []string{pathA, pathB} {
		if err := a.underLogRoot(p); err != nil {
			return nil, err
		}
	}
	ba, err := os.ReadFile(pathA)
	if err != nil {
		return nil, err
	}
	bb, err := os.ReadFile(pathB)
	if err != nil {
		return nil, err
	}
	if direction != "forward" {
		direction = "rollback"
	}
	g := history.GenerateCommands(string(ba), string(bb), direction, osType)
	if g.Lines == nil {
		g.Lines = []history.CmdLine{}
	}
	return &g, nil
}

// OpenRunFolder opens one run's folder in Explorer (log folder only).
func (a *App) OpenRunFolder(dir string) error {
	if a.locked() {
		return errVaultLocked
	}
	if err := a.underLogRoot(dir); err != nil {
		return err
	}
	// A file is shown selected in its folder, never handed to Explorer to
	// open (run) — the page names the path (review 2026-12-04 B).
	return openInExplorer(dir)
}

// logRoot is the absolute log folder from the settings (locked: logs/).
func (a *App) logRoot() string {
	a.mu.Lock()
	dir := "logs"
	if a.inv != nil && a.inv.Settings.LogDir != "" {
		dir = a.inv.Settings.LogDir
	}
	a.mu.Unlock()
	return logstore.ResolveRoot(dir)
}

// underLogRoot refuses a path outside the configured log folder, so the
// history tab's file arguments cannot be pointed at arbitrary files.
func (a *App) underLogRoot(p string) error {
	return underRoot(a.logRoot(), p, "ログフォルダの外は開けません")
}

// underRoot is the error msg when p does not lie under root (both made
// absolute), nil when it does: the one check behind every path the page
// hands back to be opened.
func underRoot(root, p, msg string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// CancelRun aborts an in-progress run.
// RunStatus tells a page reloaded mid-run (the ロック button reloads it)
// whether the batch is still going, and the last batch's results in case it
// finished while nobody was listening.
type RunStatus struct {
	Active  bool        `json:"active"`
	Request *RunRequest `json:"request,omitempty"` // the active batch's request (started by hand)
	Last    *RunDone    `json:"last,omitempty"`
	// Events is each device's last event of the active batch (the same
	// shape as run:event), by device name: a page reloaded mid-run draws
	// the rows where they are instead of all 順番待ち (review 2026-11-07
	// B-A10).
	Events map[string]runpkg.Event `json:"events,omitempty"`
}

// GetRunStatus returns the RunStatus (it needs no unlocked vault).
func (a *App) GetRunStatus() RunStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return RunStatus{} // the last results name devices: after unlocking
	}
	// Active is about a batch started by hand: a 予約 runs apart from the run tab.
	st := RunStatus{Active: a.runActive && a.runSched == "", Last: a.lastDone}
	if st.Active && a.runReq != nil {
		r := *a.runReq
		st.Request = &r
	}
	if st.Active && len(a.runLast) > 0 {
		st.Events = make(map[string]runpkg.Event, len(a.runLast))
		for k, v := range a.runLast {
			st.Events[k] = v
		}
	}
	return st
}

// DiscardLastRun forgets the last batch's results: the run tab's 結果を
// クリア, so a lock and unlock after it does not bring the rows back
// (review 2026-11-07 B-B1). A batch still running is not touched.
func (a *App) DiscardLastRun() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastDone = nil
}

func (a *App) CancelRun() {
	// The lock screen cannot stop a batch (a 予約's night run included).
	if a.locked() {
		return
	}
	a.cancelRun()
}

// cancelRun stops the running batch (CancelRun, and the main window's
// exit, locked or not).
func (a *App) cancelRun() {
	a.mu.Lock()
	c := a.runCancel
	a.mu.Unlock()
	if c != nil {
		c()
	}
}

// CancelDevice stops one device of the running batch (the run table's 中止
// on its row); the other devices go on. False when nothing is running.
func (a *App) CancelDevice(name string) bool {
	a.mu.Lock()
	active := a.runActive && a.inv != nil
	a.mu.Unlock()
	return active && a.runner.CancelDevice(name)
}

// ---- Convenience ----

// PickKeyFile opens a file dialog for choosing an SSH private key. The chosen
// path is remembered in Settings.LastKeyFile so the device editor can pre-fill
// it next time. Returns "" if the dialog was cancelled.
// PickLogDir opens a folder picker for the log output directory.
// uiLang is the page's language (SetLang), for words the backend itself
// shows: the native file dialogs' titles and filter names.
func (a *App) uiLang() string {
	l, _ := uiLang.Load().(string)
	return l
}

// word picks the UI language's word for a native dialog.
func (a *App) word(ja, en string) string {
	if a.uiLang() == "en" {
		return en
	}
	return ja
}

func (a *App) PickLogDir() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: a.word("ログ保存フォルダを選択", "Choose the log folder"),
	})
}

// dialogDir turns a wished-for starting folder of a file dialog into one the
// dialog can open. The runtime refuses to open a dialog whose default folder
// is missing ("default directory … does not exist"), which left the user
// with no way to pick another key once the folder of the last one was moved
// or deleted (the device save records that key's folder). The nearest
// existing ancestor is used instead; "" lets the dialog pick its own place.
func dialogDir(want string) string {
	for d := want; d != ""; {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return ""
}

func (a *App) PickKeyFile() (string, error) {
	a.mu.Lock()
	def := ""
	if a.inv != nil && a.inv.Settings.LastKeyFile != "" {
		def = filepath.Dir(a.inv.Settings.LastKeyFile)
	}
	a.mu.Unlock()
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            a.word("秘密鍵ファイルを選択", "Choose the private key file"),
		DefaultDirectory: dialogDir(def),
		Filters: []runtime.FileFilter{
			{DisplayName: a.word("秘密鍵 (id_*;*.pem;*.key)", "Private keys (id_*;*.pem;*.key)"), Pattern: "id_*;*.pem;*.key"},
			{DisplayName: a.word("すべてのファイル", "All files"), Pattern: "*.*"},
		},
	})
	if err != nil || path == "" {
		return "", err
	}
	a.rememberKeyFile(path)
	return path, nil
}

// rememberKeyFile stores the last used private-key path (best effort).
func (a *App) rememberKeyFile(path string) {
	if path == "" {
		return
	}
	a.mu.Lock()
	if a.inv == nil || a.inv.Settings.LastKeyFile == path {
		a.mu.Unlock()
		return
	}
	a.inv.Settings.LastKeyFile = path
	a.mu.Unlock()
	_ = a.persist()
}

// OpenLogDir opens the log output folder in the system file manager.
func (a *App) OpenLogDir() error {
	if a.locked() {
		return errVaultLocked
	}
	abs := a.logRoot()
	_ = os.MkdirAll(abs, 0o755)
	return startExplorer(abs)
}

// OpenGrepWindow opens the grep window over the log folder, or over the one
// run folder dir of it ("" = the whole folder): every log file searched for
// a text at once, the hits listed by file (PalaTerm.exe --grep).
func (a *App) OpenGrepWindow(dir string) error {
	if a.locked() {
		return errVaultLocked
	}
	root := a.logRoot()
	_ = os.MkdirAll(root, 0o755)
	if dir == "" {
		return spawnWindow(nil, "--grep", root)
	}
	if err := a.underLogRoot(dir); err != nil {
		return err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("フォルダがありません: %s", dir)
	}
	return spawnWindow(nil, "--grep", root, dir)
}

// StrictVerify picks the setting lines typed in the work logs and reports
// whether each is present in the after log (see history.StrictVerify). A
// work done over several sessions (a reconnect) has one log per session:
// each is read on its own, in the order given (oldest first), and the
// settings of all of them are checked together. All files must lie under
// the log folder.
func (a *App) StrictVerify(workPaths []string, beforePath, afterPath string) (*history.StrictResult, error) {
	defer recoverBound(a.ctx, "StrictVerify")
	if a.locked() {
		return nil, errVaultLocked
	}
	read := func(p string) (string, error) {
		if err := a.underLogRoot(p); err != nil {
			return "", err
		}
		b, err := os.ReadFile(p)
		return string(b), err
	}
	var work []string
	for _, p := range workPaths {
		w, err := read(p)
		if err != nil {
			return nil, err
		}
		work = append(work, w)
	}
	bf, err := read(beforePath)
	if err != nil {
		return nil, err
	}
	af, err := read(afterPath)
	if err != nil {
		return nil, err
	}
	r := history.StrictVerifyLogs(work, bf, af)
	// The typed lines go to the page (and from there to the CSV, the HTML
	// report and the clipboard): a secret value typed in the work — one
	// the log masking did not know — is masked here.
	for i := range r.Commands {
		c := &r.Commands[i]
		c.Line, c.Match = maskSecretLine(c.Line), maskSecretLine(c.Match)
	}
	return &r, nil
}

// maskSecretLine hides the value after a secret word in one line
// (history.MaskSecretLine): "username ops password <value>" shows as
// "username ops password ●●●". Lines without one come back as they are.
func maskSecretLine(s string) string {
	if s == "" {
		return s
	}
	return history.MaskSecretLine(s)
}

// ExportCompareResult writes the run history comparison, as the UI shows
// it (rows, the first one the header), to export\compare\compare_<date>_<time>.csv
// and returns the file.
func (a *App) ExportCompareResult(rows [][]string) (string, error) {
	defer recoverBound(a.ctx, "ExportCompareResult")
	if a.locked() {
		return "", errVaultLocked
	}
	if len(rows) < 2 {
		return "", fmt.Errorf("書き出す行がありません")
	}
	// A typed secret value (StrictVerify's lines) goes out masked.
	for i := range rows {
		for j := range rows[i] {
			rows[i][j] = maskSecretLine(rows[i][j])
		}
	}
	text, err := csvio.ExportTable(rows)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(exeDir(), "export", "compare")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return writeNewFile(dir, "compare_"+time.Now().Format("20060102_150405"), ".csv", text)
}

// writeNewFile writes text to dir\<base><ext> and returns the path. Two
// exports within the same second get _2, _3 … rather than one overwriting
// the other (the file is created O_EXCL, so a name that appears in between
// is never taken either).
func writeNewFile(dir, base, ext, text string) (string, error) {
	path := filepath.Join(dir, base+ext)
	for n := 2; ; n++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = f.WriteString(text)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				os.Remove(path) // no half-written CSV left to be taken for a whole one
				return "", err
			}
			return path, nil
		}
		if !os.IsExist(err) || n > 100 {
			return "", err
		}
		path = filepath.Join(dir, fmt.Sprintf("%s_%d%s", base, n, ext))
	}
}

// OpenDiffWindow compares two saved logs in their own window (PalaTerm.exe
// --diff). Both files must lie under the log folder.
func (a *App) OpenDiffWindow(pathA, pathB, label string) error {
	if a.locked() {
		return errVaultLocked
	}
	for _, p := range []string{pathA, pathB} {
		if err := a.underLogRoot(p); err != nil {
			return err
		}
		if _, err := os.Stat(p); err != nil {
			return err
		}
	}
	return spawnWindow(nil, "--diff", pathA, pathB, label)
}

// OpenLogWindow shows a saved log in its own window (PalaTerm.exe --view).
// Only files under the log folder are opened. The log of a device still
// running is written out first and opens following its growth, the way an
// interactive window's log does.
func (a *App) OpenLogWindow(path string) error {
	if a.locked() {
		return errVaultLocked
	}
	if err := a.underLogRoot(path); err != nil {
		return err
	}
	var env []string
	if a.runner.FlushLive(path) {
		env = []string{"PALATERM_VIEW_LIVE=1"}
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return spawnWindow(env, "--view", path)
}

// OpenWatchWindow shows a batch device's log replayed into a read-only
// terminal (PalaTerm.exe --watch) that follows it as it grows: the device's
// screen, as a Tera Term macro window shows it. Same rule as OpenLogWindow:
// only files under the log folder.
func (a *App) OpenWatchWindow(path string) error {
	if a.locked() {
		return errVaultLocked
	}
	if err := a.underLogRoot(path); err != nil {
		return err
	}
	a.runner.FlushLive(path)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return spawnWindow(nil, "--watch", path)
}

// ---- Interactive terminal (single-device manual operation) ----

// termMsg is the payload for term:data events (data is base64-encoded bytes).
type termMsg struct {
	Device string `json:"device"`
	Data   string `json:"data"`
}

// termClosed is the payload for term:closed events.
type termClosed struct {
	Device  string `json:"device"`
	Error   string `json:"error,omitempty"`
	LogPath string `json:"logPath,omitempty"`
	// Kind says what Error is, so the page need not read the Japanese:
	// "hostkey" (a host key differs from the pinned one), "masterpw" (the
	// master password typed in the window is wrong), "" (anything else).
	Kind string `json:"kind,omitempty"`
	// Takeover: the automatic login failed but the line is still open, and
	// the window offers to hand it to the keyboard (Term.Takeover).
	Takeover bool `json:"takeover,omitempty"`
	// AtJump: that open line is on a jump host's shell, not the device (the
	// jump failed), and the window says so.
	AtJump bool `json:"atJump,omitempty"`
	// AtJumpLogin: that open line is at a jump host's own login or password
	// prompt (the hop's login failed): neither the device nor a shell.
	AtJumpLogin bool `json:"atJumpLogin,omitempty"`
	// Again: the session was closed to be opened again at once (再接続
	// pressed while the line was back on the jump host): the window stays
	// at 接続中… instead of offering a reconnect.
	Again bool `json:"again,omitempty"`
}

// SpawnTerminal opens the interactive terminal for a device in a separate,
// independent OS window (a child PalaTerm process). Several can run at once, and
// each window resizes freely. The master password is handed to the child on
// stdin so it never appears in the process arguments. manual opens the line
// without the automatic login (see Term.manual).
//
// direct opens it without the device's jump hosts (踏み台を使わずに接続).
func (a *App) SpawnTerminal(id string, manual, direct bool) error {
	_, err := a.spawnTerminal(id, manual, direct, 0, nil)
	return err
}

// SpawnTerminalVia is SpawnTerminal by one of the device's other routes
// (予備の経路, 1-based): its address and jump hosts for this window only.
func (a *App) SpawnTerminalVia(id string, manual bool, route int) error {
	if route < 1 {
		return fmt.Errorf("予備の経路が見つかりません")
	}
	_, err := a.spawnTerminal(id, manual, false, route, nil)
	return err
}

// spawnTerminal is SpawnTerminal with extra environment for the child
// (並べて接続: its grid cell and 同時入力 on, see broadcast.go).
//
// route > 0 opens it by that other route of the device (ViaRoute); the
// caller has made sure the device has it, or means "the usual way if not".
func (a *App) spawnTerminal(id string, manual, direct bool, route int, extra []string) (*termChild, error) {
	a.mu.Lock()
	locked := a.inv == nil
	pw := a.password
	label, cliOff, noHost, noRoute := "", false, false, false
	if !locked {
		if i := a.inv.DeviceIndex(id); i >= 0 {
			d := a.inv.Devices[i]
			label = d.Name
			cliOff = d.CLIOff
			noRoute = route > len(d.AltRoutes)
			// No address of its own but other routes: the window goes on
			// to them, as a batch does.
			others := route == 0 && !direct && !manual && len(d.AltRoutes) > 0
			d = d.ViaRoute(route)
			noHost = d.HostMissing() && !others
		}
	}
	a.mu.Unlock()
	if locked {
		return nil, errVaultLocked
	}
	if label == "" {
		return nil, fmt.Errorf("機器が見つかりません")
	}
	if cliOff {
		return nil, fmt.Errorf("この機器は CLI を使わない設定です（機器の編集で「CLI を使う」をオンにしてください）")
	}
	// No address yet: no window is opened for a connection that cannot be made.
	if noRoute {
		return nil, fmt.Errorf("予備の経路が見つかりません")
	}
	if noHost {
		return nil, errors.New(model.HostMissingMsg)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"--connect", id, "--label", label}
	if manual {
		args = append(args, "--manual")
	}
	if direct {
		args = append(args, "--direct")
	}
	if route > 0 {
		args = append(args, "--route", fmt.Sprint(route))
	}
	cmd := exec.Command(exe, args...)
	// The window's place in the cascade: five sessions opened in a row used
	// to land on exactly the same spot, one hiding the next. A window of
	// 並べて接続 has its grid cell instead.
	env := append([]string{fmt.Sprintf("%s=%d", cascadeEnv, a.openTerminals())}, extra...)
	cmd.Env = childEnv(env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// The child never writes the vault; it reports what it needs persisted
	// — the user allowing a changed host key, a host key first seen there —
	// on stdout, and the main window applies it. 同時入力 and 並べ直す come up the same way
	// (broadcast.go).
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	tieToMainWindow(cmd.Process.Pid)
	trackChild(cmd.Process)
	// stdin stays open after the password: it is how the main window asks the
	// terminal to lock (LockTerminals).
	// The password goes first, then the window is registered: a LOCK line
	// written in between would be read as the password.
	_, _ = io.WriteString(stdin, pw+"\n")
	a.termsMu.Lock()
	a.termSeq++
	child := newTermChild(stdin, a.termSeq)
	child.name = label
	a.terms[cmd] = child
	a.termsMu.Unlock()
	go func() {
		defer recoverGo("terminal window stdout")
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1024*1024) // relayed keys (bcastChunk) fit
		for sc.Scan() {
			a.termLine(cmd, sc.Text())
		}
		// Scan stops short of EOF on a line over its buffer (ErrTooLong):
		// read on to the end regardless, or the child blocks on a full
		// pipe, Wait never returns and the window stays counted as open.
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
		a.termsMu.Lock()
		delete(a.terms, cmd)
		a.termsMu.Unlock()
		child.out.close()
		_ = stdin.Close()
		a.sendBcastCounts()
	}()
	return child, nil
}

// termLockLine is what LockTerminals writes to a terminal window's stdin.
const termLockLine = "LOCK"

// LockTerminals locks every open terminal window (the ロック button): each
// covers its screen until the master password is typed there. The sessions
// stay connected. The idle auto-lock does not call this — a terminal in use
// would lock because the main window sat idle; terminals time out on their
// own inactivity instead.
func (a *App) LockTerminals() { a.sendToTerminals(termLockLine) }

// termPWLine prefixes the new master password (base64) sent to the terminal
// windows after ChangeMasterPassword.
const termPWLine = "PW"

// termCloseLine asks a terminal window to end its session and quit (main
// window exit), so it writes its log summary before it is ended.
const termCloseLine = "CLOSE"

// sendToTerminals writes one line to every open terminal window's stdin.
func (a *App) sendToTerminals(line string) {
	a.termsMu.Lock()
	defer a.termsMu.Unlock()
	for _, c := range a.terms {
		c.put(line)
	}
}

// openTerminals counts the terminal windows still running.
func (a *App) openTerminals() int {
	a.termsMu.Lock()
	defer a.termsMu.Unlock()
	return len(a.terms)
}

// SetLang tells the backend the UI language ("ja" / "en") for the few
// messages it shows itself (the close confirmation).
func (a *App) SetLang(lang string) {
	a.mu.Lock()
	a.lang = lang
	uiLang.Store(lang)
	a.mu.Unlock()
}

// QuitRequest is what app:quit-request asks about: the terminal windows that
// close with the main window and whether a batch would be cut short.
type QuitRequest struct {
	Terminals int  `json:"terminals"`
	Running   bool `json:"running"`
}

// beforeClose holds the main window's close while terminal windows are open
// (they close with it, see winjob.go) or a batch runs (it stops with the
// process: × used to end a batch by hand without a word) and asks in the
// page, styled like the rest of the app: ConfirmQuit finishes the close.
func (a *App) beforeClose(ctx context.Context) bool {
	saveMainPlacement()
	a.mu.Lock()
	quitting, trayQuit, running := a.quitting, a.trayQuit, a.runActive
	// The tray's 終了 counts for this close only: cancelled at the
	// open-terminals question, the next × goes to the tray again.
	a.trayQuit = false
	a.mu.Unlock()
	// × while a 予約 is still to fire: into the tray, not closed (the
	// schedules run only while this process does).
	if !quitting && !trayQuit && a.hasPendingSchedules() {
		a.hideToTray()
		return true
	}
	n := a.openTerminals()
	if quitting || (n == 0 && !running) {
		return false
	}
	runtime.EventsEmit(ctx, "app:quit-request", QuitRequest{Terminals: n, Running: running})
	return true
}

// ConfirmQuit is the answer "quit" to app:quit-request.
func (a *App) ConfirmQuit() {
	a.mu.Lock()
	a.quitting = true
	ctx := a.ctx
	a.mu.Unlock()
	if ctx != nil {
		runtime.Quit(ctx)
	}
}

// termEventClearHostKey is the stdout line a terminal window prints when the
// user accepted a changed host key, followed by the device ID.
const termEventClearHostKey = "PALATERM clear-hostkey"

// termEventPinHostKey is the stdout line a terminal window prints when it
// accepted a host key on first sight: "<base64 name> <base64 fingerprint>"
// (the fingerprint has a space in it). See pinChildHostKey.
const termEventPinHostKey = "PALATERM pin-hostkey"

// childPinLine is the line for a host key first seen in a terminal window.
func childPinLine(addr, fp string) string {
	return termEventPinHostKey + " " + base64.StdEncoding.EncodeToString([]byte(addr)) + " " + base64.StdEncoding.EncodeToString([]byte(fp))
}

// parseChildPinLine reads childPinLine's fields back (the part after the
// prefix); ok is false for anything else.
func parseChildPinLine(rest string) (addr, fp string, ok bool) {
	f := strings.Fields(rest)
	if len(f) != 2 {
		return "", "", false
	}
	a, err1 := base64.StdEncoding.DecodeString(f[0])
	b, err2 := base64.StdEncoding.DecodeString(f[1])
	if err1 != nil || err2 != nil || len(a) == 0 || len(b) == 0 || len(a) > 4096 || len(b) > 512 {
		return "", "", false
	}
	return string(a), string(b), true
}

// childHostKeys is a terminal window's host-key store: the window's own
// pins (memHostKeys), and a key first seen here reported to the main
// window, which records it in the vault where it has none (A-3).
type childHostKeys struct {
	mem  *memHostKeys
	emit func(string)
}

func (c *childHostKeys) GetHostKey(addr string) string { return c.mem.GetHostKey(addr) }

func (c *childHostKeys) SetHostKey(addr, fp string) {
	c.mem.SetHostKey(addr, fp)
	if c.emit != nil {
		c.emit(childPinLine(addr, fp))
	}
}

// ---- command set file export / import (旧 Show_Command_Pattern_*.list 相当) ----

// appVersion is recorded in bundle manifests. The About screen has its own
// copy (APP_VERSION in frontend/dist/app.js) and the exe resource lives in
// build/windows/winres.json — bump all three together.
const appVersion = "1.10.19"

// FileImport is what reading one command-set or OS-profile file did. When a
// set / profile of that name is already there (and differs), nothing was
// changed yet: Conflict names it and the page asks 置き換える / 別名で追加 /
// やめる, answered by ResolveFileImport. AltName is the name 別名で追加
// would use.
type FileImport struct {
	Name     string `json:"name"`
	Imported bool   `json:"imported"`
	Same     bool   `json:"same,omitempty"` // already there exactly so: nothing to do
	Conflict string `json:"conflict,omitempty"`
	AltName  string `json:"altName,omitempty"`
	// Ambiguous: lines of a command set file whose last numbers may be
	// pauses or part of the command; nothing is imported until the page
	// says how each goes (ResolveCommandSetLines) or drops the file
	// (ResolveFileImport "cancel") (2nd final review 2026-12-04 A-2).
	Ambiguous []bundle.AmbiguousLine `json:"ambiguous,omitempty"`
	// ChangeSteps: an OS profile file's steps that type a line read as a
	// change to the device (bundle.ChangeSteps; review 2026-12-10), for
	// the page to show.
	ChangeSteps []string `json:"changeSteps,omitempty"`
}

// pendingImport is a read file waiting for the answer to its conflict, or
// (text) a command set file waiting for how its ambiguous lines are read.
type pendingImport struct {
	set  *model.CommandSet
	prof *profile.Profile
	text string // with set: re-read with the answer (ResolveCommandSetLines)
}

// Answers to a FileImport conflict.
const (
	importReplace = "replace" // 置き換える
	importRename  = "rename"  // 別名で追加
)

// freeName is name, or name_2, name_3, … — the first that taken refuses.
func freeName(name string, taken func(string) bool) string {
	out := name
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s_%d", name, i)
	}
	return out
}

// importSetLocked (caller holds a.mu) puts set into the vault as choice says:
// "" adds it only when no set has its name, importReplace replaces that
// set's commands, importRename adds it under a free name.
func (a *App) importSetLocked(set model.CommandSet, choice string) FileImport {
	idx := -1
	for i := range a.inv.CommandSets {
		if a.inv.CommandSets[i].Name == set.Name {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.inv.CommandSets = append(a.inv.CommandSets, set)
		return FileImport{Name: set.Name, Imported: true}
	}
	cur := &a.inv.CommandSets[idx]
	taken := func(n string) bool {
		for i := range a.inv.CommandSets {
			if a.inv.CommandSets[i].Name == n {
				return true
			}
		}
		return false
	}
	switch choice {
	case importReplace:
		// Default (全行の待ち方) too: it was left as it was (review 2026-12-04 B).
		cur.Commands, cur.PauseOff, cur.Default = set.Commands, set.PauseOff, set.Default
		return FileImport{Name: set.Name, Imported: true}
	case importRename:
		set.Name = freeName(set.Name, taken)
		a.inv.CommandSets = append(a.inv.CommandSets, set)
		return FileImport{Name: set.Name, Imported: true}
	}
	if cur.PauseOff == set.PauseOff && reflect.DeepEqual(normCommands(cur.Commands), normCommands(set.Commands)) &&
		reflect.DeepEqual(cur.Default, set.Default) {
		return FileImport{Name: set.Name, Imported: true, Same: true}
	}
	return FileImport{Name: set.Name, Conflict: cur.Name, AltName: freeName(set.Name, taken)}
}

func normCommands(c []model.Command) []model.Command {
	if len(c) == 0 {
		return nil
	}
	return c
}

// importProfileLocked (caller holds a.mu) is importSetLocked for an OS
// profile. The profile it would replace is the one of the same name, else
// the one with the same key — but only if that one still is the file's
// profile under another name: a profile keeps its key when renamed, so a key
// alone can point at a different profile ("custom:X_copy" now called "Y"),
// which is never replaced; the file's then comes in under a fresh key.
// Replacing keeps the existing key, so the devices on it stay on it; a
// deleted default comes back under its own key.
func (a *App) importProfileLocked(p profile.Profile, choice string) (FileImport, *profile.Profile) {
	target := -1
	for i := range a.inv.CustomProfiles {
		if strings.EqualFold(a.inv.CustomProfiles[i].Name, p.Name) {
			target = i
			break
		}
	}
	keyTaken := false
	for i := range a.inv.CustomProfiles {
		q := a.inv.CustomProfiles[i]
		if q.Key != p.Key {
			continue
		}
		keyTaken = true
		if target < 0 && profile.SameExceptName(q, p) {
			target = i
		}
	}
	nameTaken := func(n string) bool {
		for i := range a.inv.CustomProfiles {
			if strings.EqualFold(a.inv.CustomProfiles[i].Name, n) {
				return true
			}
		}
		return false
	}
	add := func(p profile.Profile) (FileImport, *profile.Profile) {
		if keyTaken || p.Key == "" {
			p.Key = a.freeProfileKeyLocked(p.Name)
		}
		a.inv.CustomProfiles = append(a.inv.CustomProfiles, p)
		return FileImport{Name: p.Name, Imported: true}, &p
	}
	if target < 0 {
		return add(p)
	}
	cur := &a.inv.CustomProfiles[target]
	switch choice {
	case importReplace:
		p.Key = cur.Key
		*cur = p
		return FileImport{Name: p.Name, Imported: true}, &p
	case importRename:
		p.Name = freeName(p.Name, nameTaken)
		keyTaken = true // the original's key is the original's
		return add(p)
	}
	if cur.Name == p.Name && profile.SameExceptName(*cur, p) {
		return FileImport{Name: cur.Name, Imported: true, Same: true}, nil
	}
	return FileImport{Name: p.Name, Conflict: cur.Name, AltName: freeName(p.Name, nameTaken)}, nil
}

// ResolveFileImport answers the conflict the last ImportCommandSetFile /
// ImportOSProfileFile reported: importReplace, importRename, or anything
// else to drop the file.
func (a *App) ResolveFileImport(choice string) (FileImport, error) {
	a.mu.Lock()
	pend := a.pendingImport
	a.pendingImport = nil
	if a.inv == nil {
		a.mu.Unlock()
		return FileImport{}, errVaultLocked
	}
	// A file still waiting for how its lines are read (pend.text) has no
	// set to import yet: any answer here drops it.
	if pend == nil || pend.text != "" || (choice != importReplace && choice != importRename) {
		a.mu.Unlock()
		return FileImport{}, nil
	}
	var res FileImport
	var changed *profile.Profile
	snap := a.snapshotLocked() // a failed save puts it back (review 2026-12-04 B)
	if pend.set != nil {
		res = a.importSetLocked(*pend.set, choice)
	} else {
		res, changed = a.importProfileLocked(*pend.prof, choice)
		res.ChangeSteps = bundle.ChangeSteps(*pend.prof)
	}
	a.mu.Unlock()
	if changed != nil {
		a.profiles.Add(profile.Quote(*changed))
	}
	if err := a.persistOr(snap, nil); err != nil {
		a.unregisterImported(changed)
		return FileImport{}, err
	}
	return res, nil
}

// ImportCommandSetFile reads one "コマンド,リモート秒,シリアル秒" file into a
// command set named after the file; a set of that name already there is
// only replaced once the user says so (FileImport). Legacy
// Show_Command_Pattern .list files import as-is. This is the single-file
// path; a whole bundle goes through PickImportFile.
func (a *App) ImportCommandSetFile() (FileImport, error) {
	defer recoverBound(a.ctx, "ImportCommandSetFile")
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            a.word("コマンドセットのファイルを読み込む", "Import a command set file"),
		DefaultDirectory: dialogDir(filepath.Join(exeDir(), "export", "command-sets")),
		Filters: []runtime.FileFilter{
			{DisplayName: a.word("コマンドセット (*.csv;*.list;*.txt)", "Command sets (*.csv;*.list;*.txt)"), Pattern: "*.csv;*.list;*.txt"},
			{DisplayName: a.word("すべてのファイル", "All files"), Pattern: "*.*"},
		},
	})
	if err != nil || path == "" {
		return FileImport{}, err
	}
	data, err := readFileLimited(path, maxJSONImport)
	if err != nil {
		return FileImport{}, err
	}
	set, amb, err := bundle.ParseCommandSetWith(string(data), nil)
	if err != nil {
		return FileImport{}, err
	}
	set.Name = strings.TrimSpace(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if set.Name == "" {
		set.Name = "imported"
	}
	if len(amb) > 0 {
		// The page asks how each line goes before anything is imported.
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.inv == nil {
			return FileImport{}, errVaultLocked
		}
		a.pendingImport = &pendingImport{set: &model.CommandSet{Name: set.Name}, text: string(data)}
		return FileImport{Name: set.Name, Ambiguous: amb}, nil
	}
	return a.importReadSet(set)
}

// ResolveCommandSetLines answers the Ambiguous lines the last
// ImportCommandSetFile reported: pauseLines are the line numbers whose last
// two numbers are their pauses, the others' are part of the command. The
// set then imports as ImportCommandSetFile would have (a name conflict is
// asked about as before).
func (a *App) ResolveCommandSetLines(pauseLines []int) (FileImport, error) {
	defer recoverBound(a.ctx, "ResolveCommandSetLines")
	a.mu.Lock()
	pend := a.pendingImport
	a.pendingImport = nil
	locked := a.inv == nil
	a.mu.Unlock()
	if locked {
		return FileImport{}, errVaultLocked
	}
	if pend == nil || pend.set == nil || pend.text == "" {
		return FileImport{}, nil
	}
	choice := map[int]bool{}
	for _, n := range pauseLines {
		choice[n] = true
	}
	set, _, err := bundle.ParseCommandSetWith(pend.text, choice)
	if err != nil {
		return FileImport{}, err
	}
	set.Name = pend.set.Name
	return a.importReadSet(set)
}

// importReadSet imports a command set read from a file (ImportCommandSetFile,
// ResolveCommandSetLines): added, or a name conflict left for the page.
func (a *App) importReadSet(set model.CommandSet) (FileImport, error) {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return FileImport{}, errVaultLocked
	}
	snap := a.snapshotLocked() // a failed save takes it out again (review 2026-12-04 B)
	res := a.importSetLocked(set, "")
	a.pendingImport = nil
	if res.Conflict != "" {
		a.pendingImport = &pendingImport{set: &set}
	}
	if !res.Imported || res.Same {
		a.snapDropLocked(snap)
		a.mu.Unlock()
		return res, nil
	}
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err != nil {
		return FileImport{}, err
	}
	return res, nil
}

// ImportOSProfileFile reads one exported profile JSON (see
// importProfileLocked): added when nothing is in the way, else the page asks
// before anything is replaced (FileImport). Re-importing a deleted default
// restores it under its original key, so devices that referenced it work
// again.
func (a *App) ImportOSProfileFile() (FileImport, error) {
	defer recoverBound(a.ctx, "ImportOSProfileFile")
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            a.word("OSタイププロファイルのファイルを読み込む", "Import an OS profile file"),
		DefaultDirectory: dialogDir(filepath.Join(exeDir(), "export", "os-profiles")),
		Filters: []runtime.FileFilter{
			{DisplayName: a.word("OSプロファイル (*.json)", "OS profiles (*.json)"), Pattern: "*.json"},
			{DisplayName: a.word("すべてのファイル", "All files"), Pattern: "*.*"},
		},
	})
	if err != nil || path == "" {
		return FileImport{}, err
	}
	data, err := readFileLimited(path, maxJSONImport)
	if err != nil {
		return FileImport{}, err
	}
	p, err := bundle.ParseProfileJSON(data)
	if err != nil {
		return FileImport{}, err
	}

	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return FileImport{}, errVaultLocked
	}
	snap := a.snapshotLocked() // a failed save takes it out again (review 2026-12-04 B)
	res, changed := a.importProfileLocked(p, "")
	res.ChangeSteps = bundle.ChangeSteps(p)
	a.pendingImport = nil
	if res.Conflict != "" {
		a.pendingImport = &pendingImport{prof: &p}
	}
	if changed == nil {
		a.snapDropLocked(snap)
		a.mu.Unlock()
		return res, nil
	}
	a.mu.Unlock()
	a.profiles.Add(profile.Quote(*changed))
	if err := a.persistOr(snap, nil); err != nil {
		a.unregisterImported(changed)
		return FileImport{}, err
	}
	return res, nil
}

// unregisterImported puts the runtime registry back after a file import of
// changed failed to save: the profile the restored inventory has under its
// key, or none (review 2026-12-04 B).
func (a *App) unregisterImported(changed *profile.Profile) {
	if changed == nil {
		return
	}
	var back *profile.Profile
	a.mu.Lock()
	if a.inv != nil {
		for i := range a.inv.CustomProfiles {
			if a.inv.CustomProfiles[i].Key == changed.Key {
				p := a.inv.CustomProfiles[i]
				back = &p
			}
		}
	}
	a.mu.Unlock()
	if back != nil {
		a.profiles.Add(profile.Quote(*back))
	} else {
		a.profiles.Remove(changed.Key)
	}
}

// ---- 一式 (bundle) export / import ----

// bundleDir is where ExportBundle writes: export\bundles\<グループ名>\, or
// export\bundles\all-devices\ for the whole inventory.
func bundleDir(group string) string {
	name := "all-devices"
	if group != "" {
		name = bundle.FileNameSafe(group)
	}
	return filepath.Join(exeDir(), "export", "bundles", name)
}

// BundleExportInfo is what a 一式書出 of a group would write over: the
// folder and, when a bundle is already there, when it was exported.
type BundleExportInfo struct {
	Dir        string `json:"dir"`
	Exists     bool   `json:"exists"`
	ExportedAt string `json:"exportedAt"`
	// Other: the export already there is another group's (two group names
	// that make the same folder name, "lab/A" and "lab_A"; or the whole
	// inventory's, OtherGroup ""), which the export would overwrite
	// (review 2026-11-07 B-6).
	Other      bool   `json:"other,omitempty"`
	OtherGroup string `json:"otherGroup,omitempty"`
}

// BundleExportTarget tells the page whether export\bundles\<group>\ holds an
// earlier export, so it can ask before devices.csv (perhaps open in Excel,
// half-edited) is overwritten.
func (a *App) BundleExportTarget(group string) BundleExportInfo {
	info := BundleExportInfo{Dir: bundleDir(group)}
	if a.locked() {
		return info
	}
	b, err := readFileLimited(filepath.Join(info.Dir, bundle.ManifestName), maxJSONImport)
	if err != nil {
		return info
	}
	info.Exists = true
	var m bundle.Manifest
	if json.Unmarshal(b, &m) == nil {
		info.ExportedAt = m.ExportedAt
		if m.Group != group {
			info.Other, info.OtherGroup = true, m.Group
		}
	}
	return info
}

// ExportBundle writes one group's devices together with the command sets and
// OS profiles they use — or, for group "", every device, set and profile —
// to export\bundles\<group>\ and returns that folder. The folder is the
// hand-over unit: copy it to another PalaTerm and pick its
// palaterm-bundle.json in 読込. devices.csv inside it is the same CSV as
// before, so Excel editing still works.
//
// noBastionCreds leaves the jump hosts' logins out (each person's own key;
// the receiver's 自分の踏み台認証 fills them in).
//
// noDeviceCreds leaves the devices' own logins and the groups' default
// credentials out too (a list handed to a colleague, who adds the
// passwords on their side: a read-in keeps the receiver's credentials
// where the file's are empty).
func (a *App) ExportBundle(group string, noBastionCreds, noDeviceCreds bool) (string, error) {
	defer recoverBound(a.ctx, "ExportBundle")
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return "", errVaultLocked
	}
	c := bundle.SelectWith(a.inv, group, noBastionCreds, noDeviceCreds)
	c.Lang = a.lang
	a.mu.Unlock()
	if group != "" && len(c.Devices) == 0 {
		return "", fmt.Errorf("グループ「%s」に機器がありません", group)
	}
	dir := bundleDir(group)
	if _, err := bundle.Write(dir, c, "PalaTerm "+appVersion); err != nil {
		return "", err
	}
	return dir, nil
}

// ImportPreview is what PickImportFile hands the UI to confirm before
// ApplyImport: the chosen file, what it contains and what applying it would do.
type ImportPreview struct {
	Path     string         `json:"path"`
	Kind     string         `json:"kind"`  // "bundle" | "csv"
	Group    string         `json:"group"` // group named in the manifest ("" = all devices / plain CSV)
	Sets     []string       `json:"sets"`
	Profiles []string       `json:"profiles"`
	Summary  bundle.Summary `json:"summary"`
}

// PickImportFile lets the user choose a bundle manifest or a bare devices CSV
// and returns a preview of applying it with the given options. Nothing is
// changed yet: the UI shows the counts, then calls ApplyImport with the same
// path and options. Returns nil when the dialog is cancelled.
func (a *App) PickImportFile(targetGroup string, overwriteShared bool) (*ImportPreview, error) {
	defer recoverBound(a.ctx, "PickImportFile")
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            a.word("一式の目録（palaterm-bundle.json）または機器CSVを読み込む", "Import a bundle (palaterm-bundle.json) or a device CSV"),
		DefaultDirectory: dialogDir(filepath.Join(exeDir(), "export", "bundles")),
		Filters: []runtime.FileFilter{
			{DisplayName: a.word("一式の目録 / 機器CSV", "Bundle manifest / device CSV"), Pattern: "palaterm-bundle.json;*.csv"},
			{DisplayName: a.word("すべてのファイル", "All files"), Pattern: "*.*"},
		},
	})
	if err != nil || path == "" {
		return nil, err
	}
	pv, err := a.previewImport(path, targetGroup, overwriteShared)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.importPath = path
	a.mu.Unlock()
	return pv, nil
}

// PreviewImportFile previews the file PickImportFile chose again with other
// options (the group to put the devices in, overwriting shared sets and
// profiles): the import screen shows the options next to what they do.
func (a *App) PreviewImportFile(path, targetGroup string, overwriteShared bool) (*ImportPreview, error) {
	defer recoverBound(a.ctx, "PreviewImportFile")
	if err := a.pickedImport(path); err != nil {
		return nil, err
	}
	return a.previewImport(path, targetGroup, overwriteShared)
}

// pickedImport refuses a path other than the one PickImportFile's dialog
// chose (the page hands it back for the preview and the apply): the only
// file these read is one the user picked, not any path the page names.
func (a *App) pickedImport(path string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if path == "" || a.importPath == "" || path != a.importPath {
		return fmt.Errorf("ファイルが選ばれていません（「読込」からファイルを選び直してください）")
	}
	return nil
}

func (a *App) previewImport(path, targetGroup string, overwriteShared bool) (*ImportPreview, error) {
	c, kind, err := readImportFile(path)
	if err != nil {
		return nil, err
	}
	pv := &ImportPreview{Path: path, Kind: kind, Group: c.Manifest.Group, Sets: []string{}, Profiles: []string{}}
	for _, s := range c.CommandSets {
		pv.Sets = append(pv.Sets, s.Name)
	}
	for _, p := range c.Profiles {
		pv.Profiles = append(pv.Profiles, p.Name)
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return nil, errVaultLocked
	}
	// Signed before the preview: it fills kept jump host logins into c.
	sig := importSig(c)
	pv.Summary = bundle.Preview(a.inv, c, bundle.Options{TargetGroup: targetGroup, OverwriteShared: overwriteShared})
	a.importSig = sig
	a.mu.Unlock()
	return pv, nil
}

// importSig names the content an import read — the manifest and every file
// it names, as parsed — so the apply can tell the files changed after the
// confirmation screen showed them (as 一覧の取り込み does: ruleSig).
func importSig(c bundle.Contents) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// errImportChanged: the file changed between the confirmation and 読み込む.
var errImportChanged = errors.New("確認画面を表示した後で、ファイルの内容が変わりました。もう一度「読込」からファイルを選び直してください")

// readImportFile loads a manifest (.json) as a bundle or anything else as a
// devices CSV.
func readImportFile(path string) (bundle.Contents, string, error) {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		c, err := bundle.Read(path)
		return c, "bundle", err
	}
	c, err := bundle.ReadDevicesCSV(path)
	return c, "csv", err
}

// ApplyImport merges the previewed file into the vault (rules: bundle.Apply)
// and returns what happened.
func (a *App) ApplyImport(path, targetGroup string, overwriteShared bool) (*bundle.Summary, error) {
	defer recoverBound(a.ctx, "ApplyImport")
	if err := a.pickedImport(path); err != nil {
		return nil, err
	}
	c, _, err := readImportFile(path)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return nil, errVaultLocked
	}
	// What the confirmation screen showed, or nothing: the file read again
	// here is applied only when it still reads the same (review 2026-12-10).
	if a.importSig == "" || importSig(c) != a.importSig {
		a.mu.Unlock()
		return nil, errImportChanged
	}
	snap := a.snapshotLocked()
	before := slices.Clone(a.inv.Devices)
	s, changed := bundle.Apply(a.inv, c, bundle.Options{TargetGroup: targetGroup, OverwriteShared: overwriteShared})
	// A 予約 on a group the bundle added devices to (or changed addresses
	// in) would log into devices nobody confirmed: it stops until it is
	// enabled again, and the 実行記録 says why.
	stopped := schedImportChanged(a.inv, before)
	a.mu.Unlock()
	for _, p := range changed {
		a.profiles.Add(profile.Quote(p))
	}
	if err := a.persistOr(snap, stopped); err != nil {
		// The registry follows the inventory back: a profile the bundle
		// brought in goes, one it replaced comes back (as the inventory
		// now has it: review 2026-12-04 B).
		for i := range changed {
			a.unregisterImported(&changed[i])
		}
		return nil, err
	}
	return &s, nil
}

// RunFailure is one failed row of the run tab as the table shows it.
type RunFailure struct {
	Device  string `json:"device"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// ExportRunFailures writes the run tab's failed devices to
// export\run-results\<group>_failed_<date>_<time>.csv (dryRun: connect-failed)
// and returns the file, so the failures can be sorted out from a table in
// Excel. The UI passes what it showed; the device details come from the
// inventory, credentials left out.
func (a *App) ExportRunFailures(group string, dryRun bool, rows []RunFailure) (string, error) {
	defer recoverBound(a.ctx, "ExportRunFailures")
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return "", errVaultLocked
	}
	byName := map[string]model.Device{}
	for _, d := range a.inv.Devices {
		if d.Group == group {
			byName[d.Name] = d
		}
	}
	lang := a.lang
	a.mu.Unlock()
	var out []csvio.RunResult
	for _, r := range rows {
		d, ok := byName[r.Device]
		if !ok {
			d = model.Device{Name: r.Device} // deleted since the run: name only
		}
		out = append(out, csvio.RunResult{Device: d, Status: r.Status, Message: r.Message})
	}
	if len(out) == 0 {
		return "", fmt.Errorf("失敗した機器がありません")
	}
	text, err := csvio.ExportRunResults(out, lang)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(exeDir(), "export", "run-results")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	kind := "failed"
	if dryRun {
		kind = "connect-failed"
	}
	base := kind + "_" + time.Now().Format("20060102_150405")
	if group != "" {
		base = bundle.FileNameSafe(group) + "_" + base
	}
	return writeNewFile(dir, base, ".csv", text)
}

// OpenExportFolder opens a folder under export\ in Explorer (offered after
// 一式書出). Anything outside export\ is refused.
func (a *App) OpenExportFolder(dir string) error {
	if a.locked() {
		return errVaultLocked
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := underRoot(filepath.Join(exeDir(), "export"), abs, "export フォルダの外は開けません"); err != nil {
		return err
	}
	// A file is shown selected in its folder, never opened (run)
	// (review 2026-12-04 B).
	return openInExplorer(abs)
}

// OpenExportFile opens a file written under export\ (a comparison's HTML
// report or CSV) in the program Windows has for it, straight from the
// 書き出し toast. Only a file under export\ is opened — the same rule as
// OpenExportFolder — never a folder or anything the page names elsewhere.
func (a *App) OpenExportFile(path string) error {
	if a.locked() {
		return errVaultLocked
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := underRoot(filepath.Join(exeDir(), "export"), abs, "export フォルダの外は開けません"); err != nil {
		return err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("ファイルが見つかりません: %s", filepath.Base(abs))
	}
	if st.IsDir() {
		return fmt.Errorf("ファイルではありません: %s", filepath.Base(abs))
	}
	// Only what PalaTerm writes there (the comparison report and CSVs, a
	// grep result): never a program or shortcut someone put in export\
	// (review 2026-11-23).
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".html", ".htm", ".csv", ".txt":
	default:
		return fmt.Errorf("この種類のファイルは開けません: %s", filepath.Base(abs))
	}
	return openWithDefaultApp(abs)
}

// maxJSONImport / maxCSVImport bound what a file the user picked is read up
// to (a command set, a profile, a bundle manifest / a devices CSV): the
// same limits as 一覧の取り込み's rule files and lists.
const (
	maxJSONImport = 4 << 20
	maxCSVImport  = 64 << 20
)

// readFileLimited reads path whole, refusing one over max bytes before
// (by its size) and while (by the read) reading it.
func readFileLimited(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > max {
		return nil, fmt.Errorf("ファイルが大きすぎます（%d MB まで）: %s", max>>20, filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("ファイルが大きすぎます（%d MB まで）: %s", max>>20, filepath.Base(path))
	}
	return data, nil
}

// ReorderDeviceGroups sets the display order of groups to match the given list
// of names (any groups not listed keep their relative order at the end).
func (a *App) ReorderDeviceGroups(order []string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	snap := a.snapshotLocked()
	sort.SliceStable(a.inv.DeviceGroups, func(i, j int) bool {
		pi, oki := pos[a.inv.DeviceGroups[i].Name]
		pj, okj := pos[a.inv.DeviceGroups[j].Name]
		if oki && okj {
			return pi < pj
		}
		if oki != okj {
			return oki
		}
		return false
	})
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// reorderSlots rewrites the relative order of the items whose key is listed
// in order, leaving every other item exactly where it is: the listed items'
// current slots are refilled left-to-right in the requested order. This lets
// a scoped view (e.g. one group's devices) reorder its own rows without
// disturbing the rest of the slice.
func reorderSlots[T any](items []T, keyOf func(T) string, order []string) {
	want := map[string]int{}
	for i, k := range order {
		want[k] = i
	}
	byKey := map[string]T{}
	var slots []int
	for i := range items {
		if _, ok := want[keyOf(items[i])]; ok {
			byKey[keyOf(items[i])] = items[i]
			slots = append(slots, i)
		}
	}
	if len(slots) != len(order) {
		return // stale view: keys changed underneath; keep the stored order
	}
	for i, k := range order {
		items[slots[i]] = byKey[k]
	}
}

// ReorderDevices rewrites the relative order of the listed devices (by ID;
// typically one group's rows) without moving any other device.
func (a *App) ReorderDevices(order []string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked()
	reorderSlots(a.inv.Devices, func(d model.Device) string { return d.ID }, order)
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// ReorderCommandSets rewrites the command-set list order.
func (a *App) ReorderCommandSets(order []string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked()
	reorderSlots(a.inv.CommandSets, func(s model.CommandSet) string { return s.Name }, order)
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

// ReorderProfiles rewrites the OS profile list order (by key). Dropdowns
// follow this order too (see ListProfiles).
func (a *App) ReorderProfiles(order []string) error {
	a.mu.Lock()
	if a.inv == nil {
		a.mu.Unlock()
		return errVaultLocked
	}
	snap := a.snapshotLocked()
	reorderSlots(a.inv.CustomProfiles, func(p profile.Profile) string { return p.Key }, order)
	a.mu.Unlock()
	return a.persistOr(snap, nil)
}

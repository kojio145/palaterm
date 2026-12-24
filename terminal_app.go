package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/kojio145/palaterm/internal/history"
	"github.com/kojio145/palaterm/internal/logstore"
	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
	runpkg "github.com/kojio145/palaterm/internal/runner"
	"github.com/kojio145/palaterm/internal/session"
	"github.com/kojio145/palaterm/internal/vault"
)

// Term is the backend for a standalone single-device terminal window, launched
// as "PalaTerm.exe --connect <device>". Each launch is its own OS window (its own
// taskbar entry, freely resizable), so several can run at once. The master
// password arrives on stdin from the parent; if absent, the window prompts.
type Term struct {
	ctx       context.Context
	// inputStop ends watchInputKinds at the first FocusReady.
	inputStop     chan struct{}
	inputStopOnce sync.Once
	deviceArg string // device ID to connect to (a name from older callers)
	label     string // what the window shows for the device: its name
	// manual opens the transport and hands it straight to the keyboard: no
	// profile login, no pager step, no jump-host traversal — the console the
	// way Tera Term opens one. For initial setup over serial, a device with
	// no password yet, or any screen the OS profile does not anticipate.
	manual bool
	// direct leaves the device's jump hosts out (踏み台を使わずに接続).
	direct    bool
	// route > 0 reaches the device by that other route of it (予備の経路).
	route int
	vaultPath string
	profiles  *profile.Registry
	runner    *runpkg.Runner
	pwCh      chan string

	mu       sync.Mutex
	send     func(string) error
	resizeFn func(cols, rows int) error
	// cols/rows is the screen size the page last reported (Resize), the
	// size the pseudo-terminal is opened at; sizeKnown closes at the first
	// report so a connect can wait for it. sentCols/sentRows is the size the
	// device has: the pty's, then each window-change forwarded. pagerOff is
	// set once the profile's pager-off command has gone: from then on
	// window-changes are not forwarded (see Resize).
	cols, rows         int
	sizeKnown          chan struct{}
	sizeOnce           sync.Once
	sentCols, sentRows int
	pagerOff           bool
	closeFn            func() error
	logDir             string // Settings.LogDir once the vault is open ("" => logs/)
	slog               *logstore.Stream
	lastLog            string        // the last session's log file (its folder is what ログフォルダ opens)
	pasteOpen          bool          // a paste-confirmation window is showing
	pw                 string        // master password, kept for a reconnect
	dev                *model.Device // the device once the vault is open
	hostKeys           *memHostKeys  // this window's pins (seeded from the vault)
	// pending is a session whose automatic login failed but whose line is
	// still open, waiting for the user to take it over (Takeover) or drop it
	// (Discard). The transcript shown with the error is what they decide on.
	pending    *runpkg.Expecter
	pendingSet model.Settings
	pendingDev *model.Device
	// cancelLogin stops an automatic login in progress (SwitchToManual);
	// switched records that it was asked for, so connect hands the line over
	// instead of reporting the cancellation as a failure. connecting is true
	// while connect runs: a switch asked for outside that (right after the
	// login finished) is not kept for the next Reconnect.
	cancelLogin context.CancelFunc
	switched    bool
	connecting  bool
	// closeDone is closed when the live session's onClose has run (log
	// closed, summary written): what closeSession waits for.
	closeDone chan struct{}
	// locked covers the window until the master password is typed (the main
	// window's ロック, or this window's own idle time); keys are not sent
	// meanwhile. autoLockMin is the vault's idle setting (0 = off).
	locked      bool
	autoLockMin int
	rightClick  string // Settings.RightClickPaste() once the vault is open
	lang        string
	exp         *runpkg.Expecter // the live session's line (SendBreak)
	// atJump: the live session's output came back to the jump host's shell
	// (the device ended its session, the line to the jump host still up):
	// Reconnect closes it and logs in again. again marks that close, so its
	// term:closed says so (termClosed.Again).
	atJump     bool
	again      bool
	pasteProc  *os.Process    // the open paste-confirmation window (ended on Lock)
	pasteIn    io.WriteCloser // its stdin (pasteLineDump before Lock ends it)
	pasteInMu  sync.Mutex     // one writer on it at a time (the request, then Lock's line)
	pasteGone  chan struct{}  // closed once it has ended (Lock waits on it)
	pasteSent  pasteReq       // what it was handed (kept if it cannot say what it holds)
	pasteDraft *pasteDraft    // the paste a Lock closed, for after the unlock (memory only)
	// pasteSpare is a paste window started hidden ahead of the paste while
	// this is the terminal window last in use (Focused); spareStarting: its
	// process is being started; spareGen counts drops, so one that was
	// starting through a drop is not kept.
	pasteSpare    *pasteProc
	spareStarting bool
	spareGen      int
	unlockFails   int        // wrong passwords in a row at the lock screen
	quitting      bool       // quitForParent: close without asking
	bc            bcastState // 同時入力 (term_bcast.go)
	inQ           *lineQueue // INPUT waiting to be sent (bcastSend)
	placeQ        *lineQueue // grid places waiting to be made (doPlace)
	placed        bool       // a PLACE came before startup: it wins over the start place
	sendMu        sync.Mutex // one send at a time: here and the relay in the same order
	tiled         bool       // placed in a grid: its size is not remembered
	unlockMu      sync.Mutex // serialises Unlock attempts
	// replacedKeys are the stale pins dropped by AllowHostKeyChange, by
	// address. The main window removes them from the vault a moment later,
	// but connect reads the vault again right away; until the vault stops
	// holding these exact fingerprints, connect leaves them out again.
	replacedKeys map[string]string
	// hkMismatch names the endpoint whose host key the last connection
	// attempt refused ("" when it failed for another reason): what
	// AllowHostKeyChange is allowed to drop depends on it.
	hkMismatch string
	// win is the size this window opened at (the remembered one, else the
	// default) with the terminal window's floor: what fit shrinks to the
	// screen. The default alone let a remembered size larger than the
	// screen stand, as the default fitted.
	win winSize
}

// noteMismatch records which host key, if any, err refused (see hkMismatch).
func (t *Term) noteMismatch(err error) {
	t.mu.Lock()
	t.hkMismatch = session.MismatchedHostKey(err)
	t.mu.Unlock()
}

// errLocked refuses what a locked window must not do.
var errLocked = fmt.Errorf("ロック中です。マスターパスワードでロックを解除してください")

// isLocked reports the lock (see Lock).
func (t *Term) isLocked() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.locked
}

// NewTerm builds the terminal-window backend and starts reading the password
// line from stdin in the background.
func NewTerm(device, label string, manual, direct bool) *Term {
	reg := profile.NewRegistry()
	if label == "" {
		label = device
	}
	t := &Term{
		deviceArg: device,
		label:     label,
		manual:    manual,
		direct:    direct,
		vaultPath: defaultVaultPath(),
		profiles:  reg,
		runner:    runpkg.New(reg),
		pwCh:      make(chan string, 1),
		sizeKnown: make(chan struct{}),
		inputStop: make(chan struct{}),
		win:       termWin,
	}
	// 並べて接続 may open the window with 同時入力 on (設定 tab).
	t.bc.join = os.Getenv(bcastEnv) == "1"
	t.inQ = newLineQueue(t.bcastSend)
	t.placeQ = newLineQueue(t.doPlace)
	go func() {
		defer recoverGo("terminal window stdin")
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 64*1024), 1024*1024) // INPUT lines (bcastChunk)
		if sc.Scan() {
			t.pwCh <- sc.Text()
		}
		// The parent keeps the pipe open: LOCK (its ロック), PW <base64> (the
		// master password was changed), CLOSE (PalaTerm is quitting).
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == termLockLine:
				t.Lock()
			case strings.HasPrefix(line, termPWLine+" "):
				if pw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, termPWLine+" ")); err == nil && len(pw) > 0 {
					t.mu.Lock()
					t.pw, t.unlockFails = string(pw), 0
					t.mu.Unlock()
				}
			case line == termCloseLine:
				// The main window is closing and already asked: no
				// "disconnect?" question here.
				t.closeAndQuit()
			case strings.HasPrefix(line, termLineInput+" "):
				t.bcastIn(strings.TrimPrefix(line, termLineInput+" "))
			case strings.HasPrefix(line, termLineBcN+" "):
				t.bcastCounts(strings.TrimPrefix(line, termLineBcN+" "))
			case strings.HasPrefix(line, termLineBcNames+" "):
				t.bcastNamesLine(strings.TrimPrefix(line, termLineBcNames+" "))
			case line == termLineBcOff:
				t.SetBroadcast(false) // the main window's 同時入力をすべてオフ
			case line == termLineSpareOff:
				t.dropPasteSpare() // another terminal window is in use
			case strings.HasPrefix(line, termLinePlace+" "):
				if r, ok := parseRect(strings.TrimPrefix(line, termLinePlace+" ")); ok {
					// Flagged and queued under one lock, as startup reads
					// the flag and queues its own place under it: a place
					// of startup's queued after this one would stand.
					t.mu.Lock()
					t.placed = true
					t.placeAt(r)
					t.mu.Unlock()
				}
			}
		}
	}()
	return t
}

func (t *Term) startup(ctx context.Context) {
	go keepKeyboardOnWebview(ctx)
	// Tells a mouse move from a key until the first login is done
	// (FocusReady, review 2026-12-04 2nd B).
	go watchInputKinds(t.inputStop)
	go t.watchForeground(ctx)
	cell, ok := parseRect(os.Getenv(tileEnv))
	// The flag and the queue under one lock (see PLACE in NewTerm): a
	// 並べ直す that reached the window while it was starting keeps its
	// place, queued already, over the grid cell.
	t.mu.Lock()
	t.ctx = ctx
	placed := t.placed
	if !placed && ok {
		t.placeAt(cell) // 並べて接続: its grid cell
		placed = true
	}
	win := t.win
	t.mu.Unlock()
	if !placed {
		win.fit(ctx)
		placeNearParent(ctx, win)
	}
	t.bcastReport()
}

// openSize is want opened at w×h (the remembered size, see loadWinSize):
// the size fit compares with the screen, with want's floor kept. A zero
// side keeps the default.
func openSize(want winSize, w, h int) winSize {
	if w > 0 {
		want.W = w
	}
	if h > 0 {
		want.H = h
	}
	return want
}

// domReady brings this window to the front and gives the WebView2 the
// keyboard. A window spawned from the main window's "接続" button appeared
// behind it (or without keyboard focus), so the first keystrokes went to the
// main window and the user had to click into the terminal before typing
// (2026-10-10). The paste and diff windows already do the same.
func (t *Term) domReady(ctx context.Context) { go focusOwnWindow() }

// Focus is called by the page once the session is connected: a second nudge
// for the case where the window became visible only after domReady.
func (t *Term) Focus() { go focusOwnWindow() }

// FocusReady is Focus for a login that has just finished, sinceOpenMs after
// the window opened: a login that took longer than 2 s while the user is
// typing or clicking in another window flashes the taskbar button instead
// of taking the keyboard (busyElsewhere). So does a quicker one when the
// input since this window opened was in a window other than the main one
// (busyAtLoginDone, review 2026-12-04 A-15). Otherwise it is Focus.
func (t *Term) FocusReady(sinceOpenMs int) {
	t.stopInputWatch()
	if pid, idle, ok := foregroundInput(); ok && busyAtLoginDone(sinceOpenMs, pid, uint32(os.Getpid()), uint32(os.Getppid()), idle, foregroundKeyIdle(idle)) {
		go flashOwnWindow()
		return
	}
	go focusOwnWindow()
}

// logFailLive: a failed write of stream is told to the window only while it
// is the session's live log (cur, t.slog). Pure, for the tests.
func logFailLive(cur, stream *logstore.Stream) bool {
	return stream != nil && cur == stream
}

// stopInputWatch ends watchInputKinds (once; a Term made without NewTerm,
// as in the tests, has none).
func (t *Term) stopInputWatch() {
	if t.inputStop != nil {
		t.inputStopOnce.Do(func() { close(t.inputStop) })
	}
}

func (t *Term) shutdown(ctx context.Context) {
	t.endPasteWindow()
	t.mu.Lock()
	c, p := t.closeFn, t.pending
	t.pending, t.pasteDraft = nil, nil
	t.mu.Unlock()
	if c != nil {
		_ = c()
	}
	if p != nil {
		_ = p.Close()
	}
}

// TermStart is returned by Start to tell the UI whether a password is needed.
type TermStart struct {
	NeedPassword bool   `json:"needPassword"`
	Name         string `json:"name"`
	Manual       bool   `json:"manual"` // opened with --manual: no login to switch away from
}

// Start begins the session using the stdin password if it arrived; otherwise it
// asks the UI to prompt (StartWithPassword).
func (t *Term) Start() TermStart {
	select {
	case pw := <-t.pwCh:
		t.startConnect(pw)
		return TermStart{NeedPassword: false, Name: t.label, Manual: t.manual}
	case <-time.After(500 * time.Millisecond):
		return TermStart{NeedPassword: true, Name: t.label, Manual: t.manual}
	}
}

// StartWithPassword connects using a password entered in the window.
func (t *Term) StartWithPassword(pw string) { t.startConnect(pw) }

// startConnect runs connect in the background, unless one is running or a
// session is up: Enter twice in the password box used to start two
// connects, the second's session replacing the first's (its log stream
// left open, its session never closed). True when it started one.
func (t *Term) startConnect(pw string) bool {
	t.mu.Lock()
	if t.connecting || t.send != nil {
		t.mu.Unlock()
		return false
	}
	t.connecting = true // connect sets it again; claimed here so a second call sees it
	t.mu.Unlock()
	go t.connect(pw)
	return true
}

// termReady carries device info to the UI once connected.
type termReady struct {
	Device string `json:"device"`
	Group  string `json:"group,omitempty"` // the device's group, for the title ("lab / lab-sw1")
	Host   string `json:"host"`
	Conn   string `json:"conn"`
	Manual bool   `json:"manual"` // opened without automatic login
	Hops   int    `json:"hops"`   // jump hosts on the way (0 = direct)
	// Takeover: a failed automatic login continued by hand (手動で続ける):
	// the state reads 手動 as a manual window's, while the next Reconnect
	// still logs in automatically.
	Takeover bool `json:"takeover,omitempty"`
	// Route names the other route (予備の経路) the window went in by.
	Route string `json:"route,omitempty"`
}

// closedKind is termClosed.Kind for err (see termClosed).
func closedKind(err error) string {
	if err != nil && session.MismatchedHostKey(err) != "" {
		return "hostkey"
	}
	return ""
}

// termWinState names the terminal window's remembered size
// (%LOCALAPPDATA%\PalaTerm\term-window.json, see loadWinSize).
const termWinState = "term-window"

// loadTermWinSize is the size the last terminal window was closed at
// (logical pixels), within sane bounds.
func loadTermWinSize() (int, int, bool) { return loadWinSize(termWinState, termWin) }

// rememberSize stores the window's current size for the next one.
func (t *Term) rememberSize() {
	if t.ctx == nil {
		return
	}
	t.mu.Lock()
	tiled := t.tiled
	t.mu.Unlock()
	if !sizeWorthKeeping(tiled, runtime.WindowIsMaximised(t.ctx), runtime.WindowIsMinimised(t.ctx)) {
		return
	}
	w, h := runtime.WindowGetSize(t.ctx)
	saveWinSize(termWinState, termWin, w, h)
}

// sizeWorthKeeping says whether the window's size now is one to open the
// next window at: not a grid cell's (tiled), not the whole screen of a
// maximised window (the next window opened that big, as a plain window,
// and ran off a smaller screen), not a minimised one's.
func sizeWorthKeeping(tiled, maximised, minimised bool) bool {
	return !tiled && !maximised && !minimised
}

// pagerFreezesWindow says whether, once the profile's pager-off steps have
// gone, window-changes must stop reaching the device (see Resize). A
// network device sets its paging from the terminal size: Cisco IOS answers
// every window-change with terminal length = rows, undoing "terminal length
// 0". A shell's pager setting (export PAGER=cat …) is an environment
// variable, which no window-change touches — and a Linux host needs the
// window-changes for vim, less and htop to size themselves. Only the
// shell-style steps are told apart; a device command not in the list below
// is treated as a device pager, as every pager was before.
func pagerFreezesWindow(steps []profile.Step) bool {
	for _, st := range steps {
		cmd := strings.TrimSpace(st.Send)
		if cmd == "" {
			cmd = strings.TrimSpace(st.SendRaw)
		}
		if cmd == "" {
			continue
		}
		if shellPagerStep(cmd) {
			continue
		}
		return true
	}
	return false
}

// devicePagerWords are the pager-off commands of network devices known to
// size their paging from the terminal (Cisco IOS / NX-OS / ASA, Juniper,
// NetScreen, Comware, ProCurve, Yamaha, Alaxala, NEC, FortiOS, PAN-OS,
// Extreme, Brocade, Nokia, Avaya …): named here so a reader can see which
// ones the freeze is for. The decision above is by exclusion (a shell
// setting is the only kind let through), so a command missing from this
// list is still frozen, as before.
var devicePagerWords = []string{
	"terminal length", "terminal pager", "terminal more", "terminal datadump", "terminal no-more",
	"screen-length", "screen length", "no page", "console lines", "console page",
	"cli pager", "pager off", "pager disable", "output standard", "clipaging",
	"skip-page-display", "no more", "set length", "paging",
}

// shellPagerStep reports a pager step that is a shell setting, not a device
// command: an environment variable (export PAGER=cat, PAGER=cat, setenv,
// unset), an alias, or stty.
func shellPagerStep(cmd string) bool {
	low := strings.ToLower(cmd)
	for _, w := range devicePagerWords {
		if strings.Contains(low, w) {
			return false
		}
	}
	first, _, _ := strings.Cut(low, " ")
	switch first {
	case "export", "unset", "setenv", "alias", "stty":
		return true
	}
	// "PAGER=cat", "LESS=-FRX" … — a name=value at the start.
	name, _, ok := strings.Cut(cmd, "=")
	if !ok || name == "" {
		return false
	}
	for _, r := range name {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func (t *Term) connect(pw string) {
	t.mu.Lock()
	t.connecting = true
	t.mu.Unlock()
	// A panic while connecting closes this window's session with the
	// reason, instead of killing the window outright (logged in
	// data\error.log). Whatever way it ends, no switch to manual is left
	// over for the next connect.
	defer func() {
		t.mu.Lock()
		t.connecting, t.switched, t.cancelLogin = false, false, nil
		t.mu.Unlock()
		if r := recover(); r != nil {
			msg := logPanic("terminal connect", r)
			runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: msg})
		}
	}()
	inv, err := vault.Load(t.vaultPath, pw)
	if err != nil {
		runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: "マスターパスワードが違うか、vaultを開けません", Kind: "masterpw"})
		return
	}
	inv.NormalizeGroups()
	registerProfiles(t.profiles, inv)
	// Host key pinning: start from the vault's recorded fingerprints. This
	// child process never writes the vault (the main window owns it): a key
	// first seen here is held for this window's lifetime and reported to the
	// main window, which records it where the vault has none
	// (pinChildHostKey; review 2026-12-10 A-3). Every hop's key goes the
	// same way (one store for the whole chain).
	t.mu.Lock()
	hk := seedHostKeys(inv.KnownHostKeys, t.replacedKeys)
	t.mu.Unlock()
	t.runner.HostKeys = &childHostKeys{mem: hk, emit: childLine}
	var dev *model.Device
	noRoute := false
	if i := inv.DeviceIndex(t.deviceArg); i >= 0 {
		d := inv.Devices[i]
		// The route the window was opened by is gone (the device was edited
		// since): not the usual route in its place, under the route's title.
		noRoute = t.route > len(d.AltRoutes)
		if t.route > 0 {
			d = d.ViaRoute(t.route)
		}
		if t.direct {
			d = d.WithoutBastions()
		}
		d = inv.ResolveCredentials(d)
		dev = &d
	}
	// The page measures its screen right after it loads (doFit → Resize);
	// the pty is opened at that size so the device's paging is set from the
	// real screen once, before the profile turns it off. A connect that
	// comes first (the stdin password arrives at once) waits a moment.
	select {
	case <-t.sizeKnown:
	case <-time.After(700 * time.Millisecond):
	}
	t.mu.Lock()
	t.runner.TermCols, t.runner.TermRows = t.cols, t.rows
	t.sentCols, t.sentRows = t.cols, t.rows
	t.pagerOff = false
	t.pw, t.dev, t.hostKeys = pw, dev, hk
	t.autoLockMin = inv.Settings.AutoLockMin
	if t.autoLockMin <= 0 {
		t.autoLockMin = model.DefaultAutoLockMin
	}
	if inv.Settings.AutoLockOff {
		t.autoLockMin = 0
	}
	t.rightClick = inv.Settings.RightClickPaste()
	t.mu.Unlock()
	if dev == nil {
		runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: "機器が見つかりません"})
		return
	}
	if noRoute {
		runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: "予備の経路が見つかりません"})
		return
	}
	// The device's 端末の色, shown from the start of the login — and its
	// group, for the title of a window whose connection never gets to
	// term:ready (failed, stopped at a jump host).
	runtime.EventsEmit(t.ctx, "term:device", map[string]string{"tint": dev.TermColor, "group": dev.Group})

	// Tick elapsed/total seconds to the UI while connecting, so a slow or
	// failing connection shows progress instead of a silent wait.
	//
	// Connect() covers the dial AND the login, so the bound is the sum of the
	// two timeouts. With only the connect timeout as the total, a console that
	// opened instantly and then never answered counted up to "39/10秒" — past
	// the end of its own gauge — before the login timeout finally fired.
	total := inv.Settings.ConnectTimeout
	if total <= 0 {
		total = 20
	}
	total += int(inv.Settings.LoginWait().Seconds())
	progressDone := make(chan struct{})
	var progressOnce sync.Once
	stopProgress := func() { progressOnce.Do(func() { close(progressDone) }) }
	defer stopProgress() // a panic below must not leave the ticker running
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		start := time.Now()
		for {
			select {
			case <-progressDone:
				return
			case <-tick.C:
				runtime.EventsEmit(t.ctx, "term:progress", map[string]int{
					"elapsed": int(time.Since(start).Seconds()), "total": total,
				})
			}
		}
	}()

	if t.manual {
		exp, err := t.runner.Open(context.Background(), dev, inv.Settings)
		stopProgress()
		t.noteMismatch(err)
		if err != nil {
			runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: err.Error(), Kind: closedKind(err)})
			return
		}
		t.attach(exp, dev, inv.Settings, false, false)
		return
	}

	// The automatic login can be abandoned from the window (SwitchToManual):
	// cancelling this context stops the login steps where they are and
	// Connect returns the still-open session, which then goes to the keyboard.
	ctx, cancel := context.WithCancel(context.Background())
	t.mu.Lock()
	t.cancelLogin = cancel
	// 「手動に切り替え」 pressed before this point (while the vault was
	// opening) counts too: cancel right away so Connect gives the line
	// back as soon as it is up.
	if t.switched {
		cancel()
	}
	t.mu.Unlock()
	// The device's output is shown as it arrives, login included (view
	// only: keys go nowhere until attach), so a login that stalls shows
	// where it is waiting — a jump host's prompt, "Password:", a banner —
	// without switching to manual first.
	// The device by its other routes (予備の経路), tried below when the
	// usual one is down; their jump hosts' passwords are masked from the
	// start, like the usual route's.
	var alts []model.Device
	secrets := runpkg.SecretsOf(dev)
	for n := 1; n <= len(dev.AltRoutes); n++ {
		v := inv.ResolveCredentials(dev.ViaRoute(n))
		alts = append(alts, v)
		secrets = append(secrets, runpkg.SecretsOf(&v)...)
	}
	tee := func(b []byte) {
		runtime.EventsEmit(t.ctx, "term:data", termMsg{Device: t.label,
			Data: base64.StdEncoding.EncodeToString([]byte(runpkg.RedactAll(string(b), secrets)))})
	}
	// With another route to go on to, a jump left unanswered gives this
	// one up early (Settings.AltRouteWait); the last route waits as always.
	set := inv.Settings
	if len(alts) > 0 {
		set.JumpGiveUp = set.AltRouteWaitDur()
	}
	exp, prof, err := t.runner.ConnectTee(ctx, dev, set, tee)
	// The usual route is down and the device has others (予備の経路): they
	// are tried in their order, as a batch does (runner/altroute.go). Not
	// when the route was chosen for the window (ViaRoute / 踏み台を使わない
	// leave none), and not once 手動に切り替え was pressed. The window says
	// which route it went in by: a line here, and the header (term:ready).
	first, via := err, ""
	for i := range alts {
		t.mu.Lock()
		sw := t.switched
		t.mu.Unlock()
		if sw || !runpkg.RouteDown(ctx, dev, exp, err) {
			break
		}
		if exp != nil {
			exp.Close()
			exp = nil
		}
		dev, via = &alts[i], alts[i].Via
		// The page writes the line (in its language): term:route.
		runtime.EventsEmit(t.ctx, "term:route", via)
		if set.JumpGiveUp = 0; i+1 < len(alts) {
			set.JumpGiveUp = set.AltRouteWaitDur()
		}
		exp, prof, err = t.runner.ConnectTee(ctx, dev, set, tee)
		t.mu.Lock()
		t.dev = dev
		t.mu.Unlock()
	}
	if via != "" && err != nil {
		// Every route failed: the usual route's reason is said too, as a
		// batch says it.
		err = runpkg.AltRouteFailed(err, via, first)
	}
	stopProgress()
	t.noteMismatch(err)
	t.mu.Lock()
	t.cancelLogin = nil
	// A completed login has sent the profile's pager-off command (when it
	// has one): the window-changes that follow must not undo it — on a
	// device that sizes its paging from the terminal (pagerFreezesWindow).
	t.pagerOff = err == nil && !t.switched && pagerFreezesWindow(prof.Pager)
	switched := t.switched
	t.switched = false
	t.mu.Unlock()
	cancel()
	if switched {
		// Cancelled mid-dial (before any session existed): open the line
		// afresh, with no login, which is what was asked for. If the line
		// itself cannot be opened, say so plainly — "manual" cannot help
		// there: SSH authenticates while opening the connection, so wrong
		// credentials or an unreachable host fail before any screen exists.
		shown := exp != nil // the login so far is on screen (tee)
		if exp == nil {
			if err != nil && !errors.Is(err, context.Canceled) {
				runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: manualUnavailable(dev, err), Kind: closedKind(err)})
				return
			}
			exp, err = t.runner.Open(context.Background(), dev, inv.Settings)
			t.noteMismatch(err)
			if err != nil {
				runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: manualUnavailable(dev, err), Kind: closedKind(err)})
				return
			}
		}
		t.manual = true
		t.attach(exp, dev, inv.Settings, shown, false)
		return
	}
	if err != nil {
		if exp == nil {
			runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: err.Error(), Kind: closedKind(err)})
			return
		}
		// What the device said is already on screen above the error line
		// (the tee): the reader sees which prompt it was really at.
		// The line itself is still open: the device is sitting at whatever
		// screen the profile could not get past — an initial-setup dialog, a
		// forced password change, a prompt nobody wrote a profile for. The
		// user can see it now, and is the one who knows what to type. Keep
		// the session and offer the keyboard instead of hanging up.
		t.mu.Lock()
		if t.pending != nil {
			t.pending.Close()
		}
		t.pending, t.pendingDev, t.pendingSet = exp, dev, inv.Settings
		t.mu.Unlock()
		runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, Error: err.Error(), Kind: closedKind(err), Takeover: true, AtJump: runpkg.AtJumpHost(err), AtJumpLogin: runpkg.AtJumpLogin(err)})
		return
	}
	t.attach(exp, dev, inv.Settings, true, false)
}

// HostKeyChangeBlocked says why the host key that the last connection
// attempt refused cannot be allowed from this window: it is a jump host's
// (shared by every device behind it; model.ReplacedHostKeyNames). "" when
// it is the device's own key, which 機器を交換したので許可して再接続 may
// drop. The page hides that button on a reason and shows where to go
// instead — the button used to lead round in a circle: allow, refused for
// the same reason, allow again.
func (t *Term) HostKeyChangeBlocked() string {
	t.mu.Lock()
	dev, mismatched := t.dev, t.hkMismatch
	t.mu.Unlock()
	if dev == nil || mismatched == "" {
		return ""
	}
	if _, err := dev.ReplacedHostKeyNames(mismatched); err != nil {
		return err.Error()
	}
	return ""
}

// SwitchToManual abandons the automatic login that is running and hands the
// line to the keyboard as it is — the 「手動に切り替え」 button shown while
// connecting. The user can see the device is at a screen no profile will get
// past; this spares them the timeout.
func (t *Term) SwitchToManual() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	if !t.connecting {
		// Nothing to switch away from (the login just finished, or there is
		// no connect): a flag kept now would open the next Reconnect in
		// manual mode unasked.
		t.mu.Unlock()
		return nil
	}
	t.switched = true
	cancel := t.cancelLogin
	t.mu.Unlock()
	// No login running yet (the vault is still opening): the request is
	// remembered and honoured the moment connect reaches the login.
	if cancel != nil {
		cancel()
	}
	return nil
}

// manualUnavailable explains a 「手動に切り替え」 that could not be honoured
// because the line itself never opened. The raw dial error alone reads as
// if the switch had failed; the point is that there is no screen to hand
// over, and for SSH that the credentials are checked while opening.
func manualUnavailable(dev *model.Device, err error) string {
	why := "回線がつながっていないため、手動に切り替えられません"
	if dev.Conn == model.ConnSSH || len(dev.ActiveBastions()) > 0 {
		why += "（SSH はユーザー名・パスワード・鍵の確認を回線を開くときに行うため、合っていないと手動でも入れません）"
	}
	return why + ": " + err.Error()
}

// Takeover hands a session whose automatic login failed to the keyboard, as
// it is. The answer to the 「手動で続ける」 button.
func (t *Term) Takeover() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	exp, dev, settings := t.pending, t.pendingDev, t.pendingSet
	t.pending, t.pendingDev = nil, nil
	t.mu.Unlock()
	if exp == nil {
		return fmt.Errorf("引き継げる接続がありません")
	}
	t.attach(exp, dev, settings, true, true)
	return nil
}

// Discard hangs up a session held for Takeover. The answer to 「閉じる」.
func (t *Term) Discard() {
	if t.isLocked() {
		return
	}
	t.mu.Lock()
	exp := t.pending
	t.pending, t.pendingDev = nil, nil
	t.mu.Unlock()
	if exp != nil {
		exp.Close()
	}
	runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label})
}

// attach starts the session log and hands the open session to the terminal.
// shown says the transcript so far is already on screen (the login streamed
// as it ran, or a failed login being taken over): it then goes to the log
// only, not to the screen again. takeover: a failed login continued by hand
// (termReady.Takeover).
func (t *Term) attach(exp *runpkg.Expecter, dev *model.Device, settings model.Settings, shown, takeover bool) {
	d := *dev
	// The transcript goes to one file, named at connect time by the same
	// template as a batch log with the stage "work", in the group's work
	// folder — the one the group's other windows of this work cycle use
	// (history.FindWorkDir), or a new one (<time>_<group>_work) — so the
	// cycle shows in 実行履歴 as one run with a session per device. It is
	// written as it arrives (Tera Term style) with the passwords masked —
	// see logstore.Stream.
	started := time.Now()
	runDir := workRunDir(settings, d.Group, started)
	logPath := filepath.Join(runDir, filepath.Base(logstore.Path(settings.LogDir, settings.LogNameTemplate,
		logstore.Fields{Host: d.Name, IP: d.Host, OS: d.OSType, Group: d.Group, Site: d.Site, Role: d.Role, Stage: logstore.StageWork, Tokens: settings.StageTokens()}, started)))
	// The name is taken now with an empty file (O_EXCL), as a batch's is
	// (logstore.Claim): two windows to one device opened at once both found
	// the name free and wrote into one file (review 2026-12-10). Removed at
	// the close if nothing was logged. A file that cannot be created keeps
	// the old way: the first write reports the error.
	claimed := false
	if p, err := logstore.ClaimPath(logPath); err == nil {
		logPath, claimed = p, true
	} else {
		logPath = logstore.UniquePath(logPath)
	}
	// The session is recorded in the folder's summary now, not only at the
	// end: the group's next window (並べて接続 opens them all at once) finds
	// the folder by its summary and joins it. The entry is completed at
	// the close (EndedAt), or taken out again if nothing was logged.
	entry := history.DeviceSummary{Name: d.Name, Host: d.Host, Site: d.Site, Success: true,
		LogFile: filepath.Base(logPath), StartedAt: started.Format(time.RFC3339)}
	session := func(e history.DeviceSummary) history.Summary {
		return history.Summary{
			App: "PalaTerm " + appVersion, StartedAt: started.Format(time.RFC3339), FinishedAt: time.Now().Format(time.RFC3339),
			Group: d.Group, Stage: logstore.StageWork, Interactive: true, Devices: []history.DeviceSummary{e},
		}
	}
	_ = history.Update(runDir, func(prev history.Summary, ok bool) (history.Summary, bool) {
		if !ok {
			return session(entry), true
		}
		return history.AddSession(prev, session(entry)), true
	})
	var secrets []string
	if settings.MaskLogSecrets {
		secrets = runpkg.SecretsOf(&d)
	}
	slog := logstore.NewStream(logPath, secrets)
	// A write that fails stops the recording for the rest of the session:
	// the window says so instead of reading 記録中 on (review 2026-12-04
	// A-16).
	//
	// OnFail runs on a goroutine of its own and could be heard after the
	// session's term:closed — even after the next session's term:ready,
	// whose window then read ログ記録失敗 (review 2026-12-04 2nd B). It is
	// told only while this stream is still the live one, and under t.mu,
	// so it goes out before onClose's term:closed; past that, onClose's
	// own Close error says it (before term:closed).
	slog.OnFail(func(err error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if logFailLive(t.slog, slog) {
			runtime.EventsEmit(t.ctx, "term:log-failed", err.Error())
		}
	})
	sink := func(b []byte) {
		slog.Write(b)
		runtime.EventsEmit(t.ctx, "term:data", termMsg{Device: t.label, Data: base64.StdEncoding.EncodeToString(b)})
	}
	closeDone := make(chan struct{})
	t.mu.Lock()
	t.logDir = settings.LogDir
	t.slog = slog
	t.closeDone = closeDone
	t.mu.Unlock()
	// ended: onClose has run. It can run inside StartInteractive itself
	// (the session was already over — a takeover of a login the device
	// had hung up on), before the live fields below are set: they must not
	// then be set, nor 接続済み shown over 切断 (review 2026-11-23).
	ended := false
	onClose := func() {
		defer close(closeDone)
		t.mu.Lock()
		ended = true
		if p, _ := slog.Flush(); p != "" {
			t.lastLog = p // ログフォルダ opens this session's folder after the disconnect too
		}
		t.slog = nil
		// Not live any more: closing the window needs no confirmation, and
		// Reconnect may open the session again.
		t.send, t.resizeFn, t.closeFn, t.exp = nil, nil, nil, nil
		t.atJump = false
		again := t.again
		t.again = false
		t.mu.Unlock()
		t.bcastReport() // no longer takes keys from the other windows
		p, lerr := slog.Close()
		if lerr != nil {
			// Before term:closed, so its [ログ保存] line can say the file
			// stops part way (A-16); OnFail's may come after it.
			runtime.EventsEmit(t.ctx, "term:log-failed", lerr.Error())
		}
		if p == "" {
			if fi, err := os.Stat(logPath); claimed && err == nil && fi.Size() == 0 {
				_ = os.Remove(logPath) // the empty file claimed at connect time
			}
			// Nothing was logged: the session recorded at connect time
			// comes out of the summary again, and a folder left with no
			// session at all is dropped, or it shows in 実行履歴 as a run
			// with no devices. (Remove only succeeds on an empty folder.)
			_ = history.Update(runDir, func(prev history.Summary, ok bool) (history.Summary, bool) {
				if !ok {
					return prev, false
				}
				out := history.DropSession(prev, entry)
				if len(out.Devices) == 0 {
					_ = os.Remove(filepath.Join(runDir, history.SummaryName))
					return out, false
				}
				return out, true
			})
			_ = os.Remove(runDir)
		}
		if p != "" {
			done := entry
			done.LogFile = filepath.Base(p)
			done.EndedAt = time.Now().Format(time.RFC3339)
			done.ElapsedSec = time.Since(started).Seconds()
			_ = history.Update(runDir, func(prev history.Summary, ok bool) (history.Summary, bool) {
				if !ok {
					return session(done), true
				}
				return history.AddSession(prev, session(done)), true
			})
		}
		runtime.EventsEmit(t.ctx, "term:closed", termClosed{Device: t.label, LogPath: p, Again: again})
	}
	var send func(string) error
	var resize func(cols, rows int) error
	var closeFn func() error
	if shown {
		send, resize, closeFn = t.runner.StartInteractiveShown(exp, sink, func(b []byte) { slog.Write(b) }, onClose)
	} else {
		send, resize, closeFn = t.runner.StartInteractive(exp, sink, onClose)
	}
	// A multi-line paste goes out a line at a time on a console (see
	// pacedSend); keys typed one by one are not held.
	send = pacedSend(send, settings.PasteLineDelay(d.Conn))
	// Through jump hosts, the device ending its session leaves the line on
	// the jump host's shell; on a console (serial, a console server's port)
	// it leaves the line on the device's login prompt. The window is told,
	// and offers 再接続.
	// The other way, the user logged in again by hand (or went on to
	// another host) and the output rests there: the window says so no
	// more, and takes 同時入力 again (review 2026-12-04 A-1, A-3).
	atLogin := exp.AtLoginWatch()
	exp.OnJumpChange(func() {
		t.mu.Lock()
		t.atJump = true
		t.mu.Unlock()
		t.bcastReport() // takes no keys from the other windows there (A-1)
		runtime.EventsEmit(t.ctx, "term:jump-back", map[string]bool{"login": atLogin})
	}, func() {
		t.mu.Lock()
		was := t.atJump
		t.atJump = false
		t.mu.Unlock()
		if !was {
			return
		}
		t.bcastReport()
		runtime.EventsEmit(t.ctx, "term:jump-left", map[string]bool{"login": atLogin})
	})
	t.mu.Lock()
	if ended {
		t.mu.Unlock()
		return
	}
	t.send, t.resizeFn, t.closeFn, t.exp = send, resize, closeFn, exp
	t.atJump = false
	cols, rows := t.cols, t.rows
	t.mu.Unlock()
	// The screen may have changed while the login ran (並べて接続 placing
	// the window): tell the device, where Resize still allows it.
	_ = t.Resize(cols, rows)
	t.bcastReport() // takes keys from the other windows now
	// A serial device record has no host; the title shows the port and baud
	// actually opened instead ("COM3 @ 9600"), so an auto-detected port is
	// never a mystery.
	host := d.Host
	if tr := exp.Transport(); tr != "" {
		host = tr
	}
	runtime.EventsEmit(t.ctx, "term:ready", termReady{Device: t.label, Group: d.Group, Host: host, Conn: string(d.Conn), Manual: t.manual, Hops: len(d.ActiveBastions()), Takeover: takeover, Route: d.Via})
}

// workRunDir is the folder a terminal session of group logs into: the
// group's current work folder when there is one to join (Settings.WorkJoin,
// history.FindWorkDir, the manual cut of CutWorkCycle), otherwise a new
// folder claimed as every run's is. Decided here, in the terminal process,
// from the disk alone — a reconnect in the same window lands in the same
// folder as long as the cycle is open.
func workRunDir(settings model.Settings, group string, now time.Time) string {
	if join := settings.WorkJoin(); join > 0 {
		root := logstore.ResolveRoot(settings.LogDir)
		if dir, _, ok := history.FindWorkDir(root, settings.StageTokens(), group, now, join, workCutAt(group)); ok {
			return dir
		}
	}
	return logstore.ClaimRunDir(settings.LogDir, settings.LogDirTemplate, group, logstore.StageWork, settings.StageTokens(), now)
}

// seedHostKeys builds a window's host-key store from the vault's pins,
// leaving out each pin the user has already let go (replaced: address ->
// the stale fingerprint) while the vault still holds that same fingerprint.
// Entries the vault no longer holds as-is are forgotten from replaced, so a
// later change of key at that address is caught again.
func seedHostKeys(known, replaced map[string]string) *memHostKeys {
	hk := newMemHostKeys(known)
	for addr, old := range replaced {
		if known[addr] == old {
			hk.Delete(addr)
		} else {
			delete(replaced, addr)
		}
	}
	return hk
}

// AllowHostKeyChange is the answer to the host-key-mismatch prompt: the
// user says the device was replaced. The device's own stale pin is dropped
// here, the main window is told to drop it from the vault (see
// SpawnTerminal), and the connection is tried again. A jump host's pin is
// never dropped this way (model.ReplacedHostKeyNames says why).
func (t *Term) AllowHostKeyChange() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	dev, hk, pw, mismatched := t.dev, t.hostKeys, t.pw, t.hkMismatch
	t.mu.Unlock()
	if dev == nil || hk == nil {
		return fmt.Errorf("機器が見つかりません")
	}
	names, err := dev.ReplacedHostKeyNames(mismatched)
	if err != nil {
		return err
	}
	t.mu.Lock()
	for _, addr := range names {
		if old := hk.GetHostKey(addr); old != "" {
			if t.replacedKeys == nil {
				t.replacedKeys = map[string]string{}
			}
			t.replacedKeys[addr] = old
		}
		hk.Delete(addr)
	}
	t.mu.Unlock()
	childLine(termEventClearHostKey + " " + dev.ID)
	t.startConnect(pw)
	return nil
}

// OpenLogWindow shows this session's log in a viewer window that follows
// the file as it grows. Whatever is still held back is written first.
// After the disconnect it opens the session's log as it was left (no
// following): the button used to answer 接続していません then, with the log
// of the session just ended a click away.
func (t *Term) OpenLogWindow() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	l, last := t.slog, t.lastLog
	t.mu.Unlock()
	if l == nil {
		if last == "" {
			return fmt.Errorf("接続していません")
		}
		if _, err := os.Stat(last); err != nil {
			return fmt.Errorf("前回のログが見つかりません: %s", last)
		}
		return spawnWindow(nil, "--view", last)
	}
	p, err := l.Flush()
	if err != nil {
		return err
	}
	if p == "" {
		return fmt.Errorf("まだログに書かれた内容がありません")
	}
	return spawnWindow([]string{"PALATERM_VIEW_LIVE=1"}, "--view", p)
}

// SetLogging stops (false) or resumes (true) recording the session to its
// log file. Recording is on from the moment of connection; stopping writes
// everything so far and ignores later output until started again, in the
// same file. Returns the file path ("" while nothing has been written).
func (t *Term) SetLogging(on bool) (string, error) {
	if t.isLocked() {
		return "", errLocked
	}
	t.mu.Lock()
	l := t.slog
	t.mu.Unlock()
	if l == nil {
		return "", fmt.Errorf("接続していません")
	}
	return l.SetPaused(!on)
}

// OpenPasteWindow shows the paste-confirmation window (a separate process,
// see paste_app.go) with text; whatever comes back confirmed is sent to the
// device as if typed, line endings normalised to CR, with a final Enter
// when the window's checkbox says so. One at a time per terminal.
//
// single: a one-line paste (confirmed only because 同時入力 is on): the
// window starts without 最後に Enter を送る unless withCR (Alt+V), as a
// one-line paste sends no Enter. Whether the text goes to the other windows
// is decided now, when the window says so (or does not), not when it is
// confirmed.
func (t *Term) OpenPasteWindow(textB64 string, withCR, single bool) error {
	raw, err := base64.StdEncoding.DecodeString(textB64)
	if err != nil {
		return err
	}
	return t.openPaste(string(raw), withCR, single)
}

// pasteDraft is a paste confirmation that Lock closed: the text as the
// window held it (edits included) and its 最後に Enter を送る, kept in memory
// — never on disk — until 再表示 or 破棄 after the unlock, or the window
// closes (M-13, 2026-11-01: a 20-line paste being read over was lost to
// the main window's ロック).
type pasteDraft struct {
	text   string
	cr     bool
	single bool
}

// pasteDumpWait bounds how long Lock waits for the paste window to say what
// it holds before ending it.
const pasteDumpWait = 1500 * time.Millisecond

// openPaste is OpenPasteWindow with the text decoded (also 再表示 of a
// draft).
func (t *Term) openPaste(raw string, withCR, single bool) error {
	t.mu.Lock()
	if t.locked {
		t.mu.Unlock()
		return errLocked
	}
	if t.pasteOpen {
		t.mu.Unlock()
		return fmt.Errorf("貼り付けの確認ウィンドウが既に開いています")
	}
	t.pasteOpen = true
	// Not from a window back on the jump host's shell (bcastOut would
	// drop it there, review 2026-12-04 A-1).
	relay := t.bc.join && !t.atJump
	t.mu.Unlock()
	peers := 0
	if relay {
		peers = t.bcastPeers()
	}
	req := pasteReq{Device: t.label, Text: raw, CR: withCR, Bcast: peers, Relay: relay, Single: single}
	// The spare when there is one and its page is up (it shows at once),
	// handed its text here; one still starting, or one whose pipe fails
	// (it has gone), is passed over for a new window.
	var p *pasteProc
	t.mu.Lock()
	sp := t.pasteSpare
	t.pasteSpare = nil
	t.mu.Unlock()
	if sp != nil {
		select {
		case <-sp.ready:
		default:
			sp.discard()
			sp = nil
		}
	}
	if sp != nil {
		sreq := req
		sreq.Parent = parentRectString()
		t.pasteInMu.Lock()
		err := json.NewEncoder(sp.in).Encode(sreq)
		t.pasteInMu.Unlock()
		if err == nil {
			p = sp
		} else {
			sp.discard()
		}
	}
	fresh := p == nil
	if fresh {
		var err error
		if p, err = startPasteProc(t.label, false); err != nil {
			t.pasteDone()
			return err
		}
	}
	cmd, stdin, stdout := p.cmd, p.in, p.rd
	t.mu.Lock()
	t.pasteProc = cmd.Process
	// The pipe stays open for Lock's pasteLineDump; Wait closes it.
	t.pasteIn, t.pasteGone, t.pasteSent = stdin, make(chan struct{}), req
	t.mu.Unlock()
	if fresh {
		go func() {
			defer recoverGo("paste window stdin")
			t.pasteInMu.Lock()
			defer t.pasteInMu.Unlock()
			_ = json.NewEncoder(stdin).Encode(req)
		}()
	}
	go func() {
		defer t.pasteDone()
		defer recoverGo("paste window stdout")
		var res pasteRes
		answered := false // a line came back (Submit, Cancel or Draft); none: the X, or Lock's Kill
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
		ok := sc.Scan()
		if ok && sc.Text() == pasteLineReady {
			ok = sc.Scan() // a spare's, read twice (its page reloaded)
		}
		if ok {
			answered = json.Unmarshal(sc.Bytes(), &res) == nil
		}
		// Sent as soon as the answer is read, before the window's process
		// has ended: keys typed right after 貼り付け reached the device
		// ahead of the text, while cmd.Wait waited (review 2026-12-04 B).
		// The send takes its turn (sendMu) here and runs on its own: a paced
		// paste on a console takes seconds, and the keyboard goes back to
		// this window meanwhile, as before. A lock that came first keeps it
		// as a draft, as below.
		s, sendOK := pasteText(res)
		t.mu.Lock()
		sent := sendOK && !t.locked && t.send != nil
		t.mu.Unlock()
		if sent {
			t.sendMu.Lock()
			go func() {
				defer t.sendMu.Unlock()
				defer recoverGo("paste send")
				_ = t.sendTextHeld(s, relay)
			}()
		}
		_ = cmd.Wait()
		if sent {
			focusOwnWindow()
			time.AfterFunc(300*time.Millisecond, func() { focusOwnWindow() })
			runtime.EventsEmit(t.ctx, "term:paste-done", true)
			return
		}
		t.mu.Lock()
		locked := t.locked
		t.mu.Unlock()
		if locked {
			// Ended by Lock (or confirmed in the same instant: nothing is
			// sent to a locked window). Kept for after the unlock — what
			// the window said it held, else what it was handed; a cancel
			// answered before the lock is a cancel.
			t.keepDraft(res, answered)
			return
		}
		// Hand the keyboard back to this window: closing the paste window
		// does not reliably re-activate the terminal underneath. The paste
		// window hands the foreground over before it closes
		// (handForegroundToParent), which also grants this attempt; a
		// second one a moment later wins against the window manager
		// activating whatever it picks once the paste window is gone.
		focusOwnWindow()
		time.AfterFunc(300*time.Millisecond, func() { focusOwnWindow() })
		if !sendOK {
			runtime.EventsEmit(t.ctx, "term:paste-done", false)
			return
		}
		// Nothing to send it on (the session ended while the window was
		// open, or the login is still going): kept as a draft and said so,
		// rather than dropped without a word (review 2026-11-23).
		t.mu.Lock()
		live := t.send != nil
		t.mu.Unlock()
		if !live {
			t.keepDraft(res, answered)
			runtime.EventsEmit(t.ctx, "term:paste-unsent", t.PasteDraftLines())
			runtime.EventsEmit(t.ctx, "term:paste-done", false)
			return
		}
		t.sendText(s, relay)
		runtime.EventsEmit(t.ctx, "term:paste-done", true)
	}()
	return nil
}

// pasteText is what a paste window's answer sends to the device: the text
// with its line endings as CR and, when asked, a final Enter. A cancel, or
// an empty text, sends nothing (false): a window whose Load timed out shows
// an empty box, and Enter in it must not reach the device as a bare Enter.
func pasteText(res pasteRes) (string, bool) {
	if !res.OK || res.Text == "" {
		return "", false
	}
	s := strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(res.Text)
	if res.CR && !strings.HasSuffix(s, "\r") {
		s += "\r"
	}
	return s, true
}

// pasteProc is a paste window's process and its pipes. rd reads its
// stdout: a spare's first line (pasteLineReady, which closes ready), then
// the answer. readDone is closed once that first line has been read (at
// once for a window that is not a spare).
type pasteProc struct {
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      io.ReadCloser
	rd       *bufio.Reader
	ready    chan struct{}
	readDone chan struct{}
}

// startPasteProc starts a paste window for device (spare: hidden, waiting
// for its text).
func startPasteProc(device string, spare bool) (*pasteProc, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"--paste", device}
	if spare {
		args = append(args, "--spare")
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = windowEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return newPasteProc(cmd, stdin, stdout, spare), nil
}

// newPasteProc wraps a started paste window; for a spare, its first line
// is waited for (ready).
func newPasteProc(cmd *exec.Cmd, in io.WriteCloser, out io.ReadCloser, spare bool) *pasteProc {
	p := &pasteProc{cmd: cmd, in: in, out: out, rd: bufio.NewReaderSize(out, 1024*1024),
		ready: make(chan struct{}), readDone: make(chan struct{})}
	if !spare {
		close(p.ready)
		close(p.readDone)
		return p
	}
	go func() {
		defer close(p.readDone)
		if line, err := p.rd.ReadString('\n'); err == nil && strings.TrimSpace(line) == pasteLineReady {
			close(p.ready)
		}
	}()
	return p
}

// discard ends a spare that was never handed a text: its stdin closing
// ends it (NewPaste), and it is waited for so nothing is left behind.
func (p *pasteProc) discard() {
	_ = p.in.Close()
	go func() {
		defer recoverGo("paste spare")
		<-p.readDone
		_, _ = io.Copy(io.Discard, p.rd)
		_ = p.cmd.Wait()
	}()
}

// spawnPasteSpare starts a spare paste window for device (replaced in
// tests).
var spawnPasteSpare = func(device string) (*pasteProc, error) { return startPasteProc(device, true) }

// watchForeground calls focused each time this window becomes the
// foreground one (the page's focus event does not come reliably when the
// window is activated again).
func (t *Term) watchForeground(ctx context.Context) {
	tk := time.NewTicker(150 * time.Millisecond)
	defer tk.Stop()
	was := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		h := ownTopLevelWindow()
		fg := h != 0 && foregroundWindow() == h
		if fg && !was {
			t.focused()
		}
		was = fg
	}
}

// focused: this window became the active one. The main window is told (the
// other terminal windows drop their spares, see termEventFocus), and a
// spare paste window is started here if there is none, so the next paste
// confirmation shows at once — one spare in all, with the window last in
// use.
func (t *Term) focused() {
	childLine(termEventFocus)
	t.respare()
}

// pasteSpareOn: whether a spare paste window is kept at all. A hidden
// window that starts takes the foreground from the terminal for some tens
// of milliseconds — Wails centres a new frame with a SetWindowPos that
// activates it, shown or not, and nothing done from this side stops that —
// and letters typed in the terminal just then are lost (probe 2026-11-16:
// 14 of 320 typed after a paste with it on, none with it off). So the
// spare is kept only in a build made with the Wails file in which a hidden
// frame is not activated (wailsLeavesHiddenFrames); in any other a paste
// window is started when asked for.
var pasteSpareOn = wailsLeavesHiddenFrames()

// respare starts the spare paste window unless one is there or starting,
// a paste window is open, or the window is locked or closing.
func (t *Term) respare() {
	if !pasteSpareOn {
		return
	}
	t.mu.Lock()
	if t.pasteSpare != nil || t.spareStarting || t.pasteOpen || t.locked || t.quitting {
		t.mu.Unlock()
		return
	}
	t.spareStarting = true
	gen := t.spareGen
	t.mu.Unlock()
	go func() {
		defer recoverGo("paste spare start")
		p, err := spawnPasteSpare(t.label)
		t.mu.Lock()
		t.spareStarting = false
		keep := err == nil && gen == t.spareGen && !t.locked && !t.quitting && !t.pasteOpen
		if keep {
			t.pasteSpare = p
		}
		t.mu.Unlock()
		if err == nil && !keep {
			p.discard()
		}
	}()
}

// dropPasteSpare ends the spare paste window (another terminal window is
// in use, or this one locked).
func (t *Term) dropPasteSpare() {
	t.mu.Lock()
	sp := t.pasteSpare
	t.pasteSpare = nil
	t.spareGen++
	t.mu.Unlock()
	if sp != nil {
		sp.discard()
	}
}

func (t *Term) pasteDone() {
	t.mu.Lock()
	t.pasteOpen = false
	t.pasteProc, t.pasteIn = nil, nil
	if t.pasteGone != nil {
		close(t.pasteGone)
		t.pasteGone = nil
	}
	t.mu.Unlock()
	// The window took the foreground back before this (watchForeground saw
	// it while the paste window was still open): the next spare starts
	// now, if it is still the window in use.
	time.AfterFunc(pasteRespareAfter, func() {
		if h := ownTopLevelWindow(); h != 0 && foregroundWindow() == h {
			t.respare()
		}
	})
}

// pasteRespareAfter is how long after a paste window ends the next spare
// starts: once the terminal holds the foreground again.
const pasteRespareAfter = 600 * time.Millisecond

// keepDraft stores what a paste window ended by Lock held (see
// pasteDraft): its Draft answer, a Submit that arrived in the same instant,
// or — ended before it could answer — the text it was handed. An explicit
// Cancel keeps nothing.
func (t *Term) keepDraft(res pasteRes, answered bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sent := t.pasteSent
	t.pasteSent = pasteReq{}
	switch {
	case answered && (res.Draft || res.OK):
		if res.Text != "" {
			t.pasteDraft = &pasteDraft{text: res.Text, cr: res.CR, single: sent.Single}
		}
	case !answered && sent.Text != "":
		t.pasteDraft = &pasteDraft{text: sent.Text, cr: sent.CR, single: sent.Single}
	}
}

// PasteDraftLines is how many lines the paste a Lock closed has (0: none).
// The page asks after each unlock and offers 再表示 / 破棄.
func (t *Term) PasteDraftLines() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pasteDraft == nil {
		return 0
	}
	return len(strings.Split(strings.ReplaceAll(t.pasteDraft.text, "\r\n", "\n"), "\n"))
}

// ReopenPasteDraft is 再表示: the paste a Lock closed, back in a
// confirmation window — nothing is sent until it is confirmed there, as
// always. The draft is dropped as it is shown (kept only if the window
// could not open).
func (t *Term) ReopenPasteDraft() error {
	t.mu.Lock()
	d := t.pasteDraft
	t.pasteDraft = nil
	t.mu.Unlock()
	if d == nil {
		return fmt.Errorf("ロック前の貼り付け内容はもうありません")
	}
	if err := t.openPaste(d.text, d.cr, d.single); err != nil {
		t.mu.Lock()
		if t.pasteDraft == nil {
			t.pasteDraft = d
		}
		t.mu.Unlock()
		return err
	}
	return nil
}

// DropPasteDraft is 破棄 (also the window closing).
func (t *Term) DropPasteDraft() {
	t.mu.Lock()
	t.pasteDraft = nil
	t.mu.Unlock()
}

// Send forwards keystrokes (base64) to the device, and with 同時入力 on to
// the other windows too.
func (t *Term) Send(dataB64 string) error {
	raw, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return err
	}
	return t.sendText(string(raw), true)
}

// SendReply forwards what is this device's alone, never relayed by 同時入力:
// the terminal's own answer to a query from the device (cursor position,
// device attributes), a mouse report, and a paste confirmed in a dialog
// opened while 同時入力 was off.
func (t *Term) SendReply(dataB64 string) error {
	raw, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return err
	}
	return t.sendText(string(raw), false)
}

// sendText sends s to the device and, when relay is allowed and 同時入力 is
// on, to the other windows first: a slow line here (a 9600-baud console)
// no longer holds the others back, and a session that drops halfway does
// not keep them from getting it. One at a time, so every device gets the
// keys in the same order.
func (t *Term) sendText(s string, relay bool) error {
	t.sendMu.Lock()
	defer t.sendMu.Unlock()
	return t.sendTextHeld(s, relay)
}

// sendTextHeld is sendText with sendMu held by the caller.
func (t *Term) sendTextHeld(s string, relay bool) error {
	t.mu.Lock()
	send, locked := t.send, t.locked
	t.mu.Unlock()
	if send == nil || locked || s == "" {
		return nil
	}
	if relay {
		t.bcastOut(s)
	}
	return send(s)
}

// Resize takes the page's screen size: before the connect it is the size
// the pseudo-terminal will be opened at; during a session it is forwarded
// to the device as a window-change — unless the profile's pager-off
// command has gone. Cisco IOS answers every window-change by setting
// "terminal length" to the new row count, which brought the --More--
// paging back right after the automatic login had turned it off (field
// report, 2026-10-29): the device keeps the size it was opened at, and
// the pager stays off. A size the device already has is not sent again.
func (t *Term) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	t.sizeOnce.Do(func() { close(t.sizeKnown) })
	r := t.resizeFn
	if r == nil || t.pagerOff || (cols == t.sentCols && rows == t.sentRows) {
		t.mu.Unlock()
		return nil
	}
	t.sentCols, t.sentRows = cols, rows
	t.mu.Unlock()
	return r(cols, rows)
}

// SetClipboard puts text selected in the terminal on the OS clipboard
// (Tera Term-style copy on select). Done in Go because the browser Clipboard
// API inside WebView2 is not reliably available to the page.
func (t *Term) SetClipboard(text string) error {
	if t.isLocked() {
		return errLocked
	}
	return runtime.ClipboardSetText(t.ctx, text)
}

// GetClipboard returns the OS clipboard text for the paste-confirmation
// dialog (Alt+V / right-click / toolbar), read in Go for the same reason
// SetClipboard writes in Go.
func (t *Term) GetClipboard() (string, error) {
	if t.isLocked() {
		return "", errLocked
	}
	return runtime.ClipboardGetText(t.ctx)
}

// OpenLogDir opens this session's log folder in Explorer (the run folder
// its log is written to), or — before anything was logged — the log root
// the main window's ログフォルダを開く uses. The root alone left the user
// hunting for the right 日時_グループ_work folder.
func (t *Term) OpenLogDir() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	dir, l, last := t.logDir, t.slog, t.lastLog
	t.mu.Unlock()
	if l != nil {
		if p, _ := l.Flush(); p != "" {
			last = p
		}
	}
	if last != "" {
		if fi, err := os.Stat(filepath.Dir(last)); err == nil && fi.IsDir() {
			return startExplorer(filepath.Dir(last))
		}
	}
	if dir == "" {
		dir = "logs"
	}
	abs := logstore.ResolveRoot(dir)
	_ = os.MkdirAll(abs, 0o755)
	return startExplorer(abs)
}

// Lock covers the window (the main window's ロック, or the page's own idle
// timer). The session stays up; keys are dropped until Unlock.
func (t *Term) Lock() {
	t.mu.Lock()
	t.locked = true
	ctx, pp, in, gone := t.ctx, t.pasteProc, t.pasteIn, t.pasteGone
	t.mu.Unlock()
	t.dropPasteSpare()
	t.bcastReport()
	// The lock screen first: what follows may take a moment.
	if ctx != nil {
		runtime.EventsEmit(ctx, "term:lock")
	}
	// A paste confirmation left open would otherwise still send to the device
	// from its own window, lock or no lock. It is asked for what it holds
	// (it answers with Draft and ends; keepDraft keeps it for after the
	// unlock), then ended if it did not go by itself.
	if pp != nil {
		if in != nil {
			t.pasteInMu.Lock()
			_, _ = io.WriteString(in, pasteLineDump+"\n")
			t.pasteInMu.Unlock()
		}
		if gone != nil {
			select {
			case <-gone:
			case <-time.After(pasteDumpWait):
			}
		}
		_ = pp.Kill()
	}
	// The log viewer opened from this window shows the session: it goes
	// with the lock too.
	closeViewerWindows()
}

// endPasteWindow ends the paste confirmation this window opened, if one is
// open: it outlived the terminal window it belonged to, and 貼り付け there
// had nowhere to go (review 2026-12-04 B). For shutdown and closeAndQuit.
func (t *Term) endPasteWindow() {
	t.mu.Lock()
	pp := t.pasteProc
	t.mu.Unlock()
	if pp != nil {
		_ = pp.Kill()
	}
}

// IsLocked lets the page show the lock screen for a lock that arrived before
// it was listening for term:lock.
func (t *Term) IsLocked() bool { return t.isLocked() }

// Unlock lifts the lock when pw is the master password.
//
// The main window's unlock goes through the vault's key derivation and is
// slow by nature; this compares against the password in memory, so wrong
// guesses are slowed down here instead: 1 s after the first, growing by a
// second each time up to 5 s.
func (t *Term) Unlock(pw string) bool {
	// One attempt at a time, its delay included: calls made in parallel from
	// the page would otherwise each be checked at once.
	t.unlockMu.Lock()
	defer t.unlockMu.Unlock()
	t.mu.Lock()
	if t.pw != "" && subtle.ConstantTimeCompare([]byte(pw), []byte(t.pw)) == 1 {
		t.locked, t.unlockFails = false, 0
		gone := t.pasteGone
		t.mu.Unlock()
		t.bcastReport()
		// A paste window the lock is still closing (Lock asked it for its
		// text a moment ago): its draft is kept once it has ended, and the
		// page asks for it right after this returns.
		if gone != nil {
			select {
			case <-gone:
			case <-time.After(pasteDumpWait):
			}
		}
		// Unlocked in place: the window stays the active one, so
		// watchForeground does not start the spare the lock dropped.
		if h := ownTopLevelWindow(); h != 0 && foregroundWindow() == h {
			t.respare()
		}
		return true
	}
	t.unlockFails++
	wait := time.Duration(min(t.unlockFails, 5)) * time.Second
	t.mu.Unlock()
	time.Sleep(wait)
	return false
}

// AutoLockMinutes is the vault's idle-lock setting for this window (0 = off,
// also before the vault is open).
func (t *Term) AutoLockMinutes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.autoLockMin
}

// RightClickPaste is what a right-click in the terminal does: "paste"
// (also before the vault is open), "menu" or "off". Read when the window
// opens, so a changed setting applies to windows opened after it.
func (t *Term) RightClickPaste() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rightClick == "" {
		return "paste"
	}
	return t.rightClick
}

// Reconnect opens the session again after it ended (a reloaded device, a
// dropped line), with the same device and mode — Tera Term's reconnect. A
// session whose line came back to the jump host's shell (atJump) is closed
// first, and the login runs again from the first jump host.
func (t *Term) Reconnect() error {
	if t.isLocked() {
		return errLocked
	}
	t.mu.Lock()
	pw, live, atJump := t.pw, t.send != nil, t.atJump
	t.mu.Unlock()
	if pw == "" {
		return fmt.Errorf("ロック中です。本体で解錠してから再接続してください")
	}
	if live {
		if !atJump {
			return nil
		}
		t.mu.Lock()
		t.again = true
		t.mu.Unlock()
		t.closeSession(termCloseWait)
		if !t.startConnect(pw) {
			return fmt.Errorf("前の接続を閉じきれませんでした。もう一度「再接続」を押してください")
		}
		return nil
	}
	t.startConnect(pw)
	return nil
}

// SendBreak sends a serial break (Tera Term's Alt+B): on a Cisco during
// boot, the way into ROMMON for password recovery.
func (t *Term) SendBreak() error {
	t.mu.Lock()
	e, locked := t.exp, t.locked
	t.mu.Unlock()
	if e == nil || locked {
		return fmt.Errorf("接続していません")
	}
	return e.Break()
}

// SetLang tells the backend the UI language for its own close dialog.
func (t *Term) SetLang(lang string) {
	t.mu.Lock()
	t.lang = lang
	uiLang.Store(lang)
	t.mu.Unlock()
}

// beforeClose asks before closing a window whose session is still up, the
// way Tera Term does: a stray click on × used to drop a device in the middle
// of a configuration change.
func (t *Term) beforeClose(ctx context.Context) bool {
	t.rememberSize()
	t.mu.Lock()
	live := t.send != nil && !t.quitting
	t.mu.Unlock()
	if !live {
		return false
	}
	// The question is asked in the window itself, styled like the rest of it
	// (Windows' own Yes/No box looked out of place): the close is held here,
	// and ConfirmClose finishes it if the user says so.
	runtime.EventsEmit(ctx, "term:close-request")
	return true
}

// ConfirmClose is the answer "disconnect and close" to term:close-request:
// the session ends the normal way (log closed, summary written), then the
// window closes without asking again.
func (t *Term) ConfirmClose() { t.closeAndQuit() }

// termCloseWait bounds the wait for onClose when the window is quitting: a
// log that will not flush must not keep the window on screen.
const termCloseWait = 3 * time.Second

// closeAndQuit ends the session the normal way — the log closed and its
// 実行履歴 summary written — then quits the window without the "disconnect?"
// question (ConfirmClose, and CLOSE from the main window). It waits for
// onClose to finish: a fixed pause used to cut a slow Flush or history.Write
// short and leave a run with no devices in the history.
func (t *Term) closeAndQuit() {
	t.mu.Lock()
	t.quitting = true
	t.pasteDraft = nil
	ctx := t.ctx
	t.mu.Unlock()
	t.endPasteWindow()
	t.closeSession(termCloseWait)
	if ctx != nil {
		runtime.Quit(ctx)
	}
}

// closeSession is Close waited for: it returns once the session's onClose
// has run, or after wait. At once when no session was ever attached.
func (t *Term) closeSession(wait time.Duration) {
	t.mu.Lock()
	c, done := t.closeFn, t.closeDone
	t.mu.Unlock()
	if c != nil {
		_ = c()
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(wait):
	}
}

// Close ends the session.
func (t *Term) Close() {
	t.mu.Lock()
	c := t.closeFn
	t.mu.Unlock()
	if c != nil {
		_ = c()
	}
}

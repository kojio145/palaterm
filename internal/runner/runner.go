// Package runner orchestrates connecting to devices, running their login
// automation and command sets, and saving logs — one device at a time or many
// in parallel.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kojio145/palaterm/internal/logstore"
	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
	"github.com/kojio145/palaterm/internal/session"
)

// Phase identifies where a device run currently is.
type Phase string

const (
	PhaseQueued     Phase = "queued"
	PhaseConnecting Phase = "connecting"
	PhaseLogin      Phase = "login"
	PhaseRunning    Phase = "running"
	PhaseSaving     Phase = "saving"
	PhaseDone       Phase = "done"
	PhaseError      Phase = "error"
	// PhaseCanceled: the run was stopped by the user before this device
	// finished — either it never started, or it was cut off mid-way. Kept
	// apart from PhaseError so the UI can offer "re-run what was cut off"
	// without lumping it in with devices that actually failed.
	PhaseCanceled Phase = "canceled"
)

// Event is a progress update emitted during a run. During PhaseRunning, Done
// counts commands completed so far out of Total (Total is 0 when the device
// has no command set).
type Event struct {
	Device  string `json:"device"`
	Phase   Phase  `json:"phase"`
	Message string `json:"message"`
	Done    int    `json:"done,omitempty"`
	Total   int    `json:"total,omitempty"`
	// WaitSec counts down the configured pause after a command, so a run that
	// looks frozen on a 10-second 待機 says how much of it is left.
	WaitSec int `json:"waitSec,omitempty"`
	// LogPath is the device's log file, written as the output arrives: on
	// every event from the start of the connection (ログ表示 works while the
	// device runs), and on the last one the file kept ("" = none: nothing
	// was read).
	LogPath string `json:"logPath,omitempty"`
}

// DeviceResult is the outcome of one device run.
type DeviceResult struct {
	Device     string        `json:"device"`
	Success    bool          `json:"success"`
	Error      string        `json:"error,omitempty"`
	LogPath    string        `json:"logPath,omitempty"`
	Elapsed    time.Duration `json:"elapsed"`
	Transcript string        `json:"-"`
	// Output is what the device showed, for a 接続確認のみ that failed: a
	// dry run writes no log, so the row's "出力" is the only way to see the
	// hop's banner or the prompt the login stopped at. Masked, trimmed to
	// the last few thousand characters, and never written to disk.
	Output string `json:"output,omitempty"`
	// Canceled is set when the batch was stopped (中止) before this device
	// completed. Success is false; Error says whether it never ran or was
	// interrupted.
	Canceled bool `json:"canceled,omitempty"`
	// Warnings name the commands the device refused ("show foo → % Invalid
	// input detected at '^' marker."); the run itself still succeeded.
	Warnings []string `json:"warnings,omitempty"`
	// Route names the other route (予備の経路) the device was reached by,
	// chosen for the run or gone on to because the usual one was down;
	// empty for the usual route.
	Route string `json:"route,omitempty"`
}

// CanceledMsg / CanceledNotRunMsg are the messages a stopped run leaves on
// its devices (the UI translates them).
const (
	CanceledMsg       = "中止しました"
	CanceledNotRunMsg = "中止しました（未実行）"
	// CanceledDeviceMsg: this device alone was stopped (CancelDevice), the
	// rest of the batch went on.
	CanceledDeviceMsg = "この機器だけ中止しました"
)

// finishPhase picks the terminal phase for a failed device: canceled when the
// run was stopped, error otherwise.
func finishPhase(ctx context.Context, res *DeviceResult) Phase {
	if ctx.Err() != nil {
		res.Canceled = true
		res.Error = CanceledMsg
		return PhaseCanceled
	}
	return PhaseError
}

// EmitFunc receives progress events; may be nil.
type EmitFunc func(Event)

// Runner executes device workflows.
type Runner struct {
	profiles *profile.Registry

	// HostKeys pins SSH host keys (TOFU). nil accepts any key (tests only).
	HostKeys session.HostKeyStore
	// TermCols and TermRows size the SSH pseudo-terminal: an interactive
	// window sets them to its own screen before it connects (0: the
	// default, see session.DialOpts).
	TermCols, TermRows int

	// live: the logs of the devices running now, by path (see FlushLive).
	live sync.Map

	// Stopping one device of a batch (CancelDevice): the running ones by
	// name, and the ones asked to stop before their turn came. devStop is
	// nil outside a batch.
	devMu     sync.Mutex
	devCancel map[string]context.CancelFunc
	devStop   map[string]bool

	// OnPanic, when set, is told of a panic recovered inside one device's
	// run (the device fails, the batch goes on): the app writes it to
	// data\error.log, where a panic that ended the batch already went
	// (review 2026-11-07 F-C-3). where names the place, p is the panic.
	OnPanic func(where string, p any)
}

// notePanic hands a recovered panic to OnPanic (nil-safe, and a panic in
// the hook itself is swallowed: the device's own recovery must finish).
func (r *Runner) notePanic(where string, p any) {
	if r == nil || r.OnPanic == nil {
		return
	}
	defer func() { _ = recover() }()
	r.OnPanic(where, p)
}

// CancelDevice stops one device of the running batch and lets the others go
// on: a device in progress is cut off like 中止 cuts off the whole batch, a
// device still waiting for its turn is not started. False when no batch is
// running.
func (r *Runner) CancelDevice(name string) bool {
	r.devMu.Lock()
	defer r.devMu.Unlock()
	if c, ok := r.devCancel[name]; ok {
		c()
		return true
	}
	if r.devStop == nil {
		return false
	}
	r.devStop[name] = true
	return true
}

// claimDevice gives a batch device its own context (CancelDevice cancels
// it), unless it was already asked to stop. release ends the claim.
func (r *Runner) claimDevice(ctx context.Context, name string) (dctx context.Context, release func(), stopped bool) {
	r.devMu.Lock()
	defer r.devMu.Unlock()
	if r.devStop[name] {
		return ctx, func() {}, true
	}
	dctx, cancel := context.WithCancel(ctx)
	if r.devCancel == nil {
		r.devCancel = map[string]context.CancelFunc{}
	}
	r.devCancel[name] = cancel
	return dctx, func() {
		r.devMu.Lock()
		delete(r.devCancel, name)
		r.devMu.Unlock()
		cancel()
	}, false
}

// FlushLive writes out what a running device's log still holds back and
// reports whether path is such a log (it is still growing: a viewer opened
// on it should follow it).
func (r *Runner) FlushLive(path string) bool {
	v, ok := r.live.Load(path)
	if ok {
		v.(*logstore.Stream).Flush()
	}
	return ok
}

// New returns a Runner using the given profile registry.
func New(profiles *profile.Registry) *Runner {
	return &Runner{profiles: profiles}
}

// dialOpts builds the per-device security options for a dial.
func (r *Runner) dialOpts(dev *model.Device) session.DialOpts {
	return session.DialOpts{
		HostKey:  session.VerifyHostKey(r.HostKeys),
		HostKeys: r.HostKeys,
		Legacy:   dev.LegacyAlgos,
		Cols:     r.TermCols,
		Rows:     r.TermRows,
	}
}

func (r *Runner) emit(emit EmitFunc, dev string, phase Phase, msg string) {
	if emit != nil {
		emit(Event{Device: dev, Phase: phase, Message: msg})
	}
}

// Options tune one batch beyond the vault's Settings.
type Options struct {
	// Stage labels the run (before / during / after the maintenance work).
	// It goes into the run folder and log file names.
	Stage model.Stage
	// Group is the group the run was started for (named in the log folder).
	Group string
	// DryRun connects and logs in only: no command set is sent, nothing is
	// written to disk. The result says whether each device is reachable with
	// its credentials — a rehearsal for the real batch.
	DryRun bool
	// Dir, when set, is the folder the logs go to instead of a new run
	// folder: a 予約 keeps every round in one folder of its own.
	Dir string
	// LogStage, when set, is the word {stage} becomes in the log file names
	// instead of Stage's: a 予約 run with no stage is named "予約" rather
	// than the plain capture's 指定なし word ("Current").
	LogStage string
	// DeviceSets are the sets with their values filled in (変数), by
	// device name: such a device runs its own instead of the set it names.
	// A device whose set fills in values and that has none here is not
	// connected to (a 予約, a device the linked list lacks): the set's
	// {{name}} lines would reach the device as they are.
	DeviceSets map[string]*model.CommandSet
	// NoAltRoutes keeps every device on its usual route: its other routes
	// (予備の経路) are not tried when that one is down — a 予約, which runs
	// with no one watching which way it went in.
	NoAltRoutes bool

	// gate is the device's jump host shared with other devices of the
	// batch (hopgate.go), nil for none: set per device by RunBatchOpts.
	gate *hopGate
	// alts are the device's other routes, tried in order when its usual
	// one is down (altroute.go): set per device by RunBatchOpts.
	alts []altDevice
}

// FillMissingMsg is the result of a device left out because its command
// set fills in values (変数) and the run has none for it.
const FillMissingMsg = "変数のあるコマンドセットですが、この機器の変数の値がないため実行しませんでした（コマンドセットが読み込んだ一覧ファイルに、この機器の行があるか確かめてください）"

// logStage is what the log file names call the run's stage.
func (o Options) logStage() model.Stage {
	if o.LogStage != "" {
		return model.Stage(o.LogStage)
	}
	return o.Stage
}

// RunDevice connects to one device, drives login + commands, and writes a log.
func (r *Runner) RunDevice(ctx context.Context, dev *model.Device, set *model.CommandSet, s model.Settings, runDir string, now time.Time, emit EmitFunc) DeviceResult {
	return r.runDevice(ctx, dev, set, s, runDir, now, emit, Options{})
}

func (r *Runner) runDevice(ctx context.Context, dev *model.Device, set *model.CommandSet, s model.Settings, runDir string, now time.Time, emit EmitFunc, opts Options) (res DeviceResult) {
	start := time.Now()
	res = DeviceResult{Device: dev.Name}
	if opts.DryRun {
		set = nil
	}
	final := emit
	// live is the device's log; logDone once finishLog has closed it.
	var live *liveLog
	logDone := false
	// A bug hit while driving this device fails this device, not the batch:
	// unrecovered, a panic in one device's goroutine ends the whole program,
	// terminal windows included. Its log is closed with what it had read.
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		r.notePanic("runDevice "+dev.Name, p)
		res.Success = false
		res.Error = fmt.Sprintf("%s: %v", internalErrMsg, p)
		if live != nil && !logDone {
			r.finishLog(&res, live, dev, s, runDir, now, opts.logStage())
		}
		res.Elapsed = time.Since(start)
		safeEmit(final, Event{Device: dev.Name, Phase: PhaseError, Message: res.Error, LogPath: res.LogPath})
	}()

	cmdTimeout := time.Duration(s.CommandTimeout) * time.Second
	if cmdTimeout <= 0 {
		cmdTimeout = 30 * time.Second
	}
	// A set that types a password into a command line ("{enable}" on its
	// own, "ping {password}…") gets it echoed by the device: that log is
	// masked whatever the setting says (the setting's reason — a password
	// that doubles as a community string — does not cover a typed one).
	if len(set.SecretCommands()) > 0 {
		s.MaskLogSecrets = true
	}

	// The log is written as the output arrives, so ログ表示 shows a device
	// still running and a batch cut short (quit, power cut, sleep) leaves
	// what it had read. A file that cannot be created stops the device here,
	// before anything is sent to it: a run whose output is lost did not do
	// its job, and a configuration command set would have changed the
	// device with no record of what it said.
	if !opts.DryRun {
		var lerr error
		if live, lerr = r.startLog(dev, s, runDir, now, opts.logStage(), opts.alts); lerr != nil {
			res.Error = fmt.Sprintf("%s（%v）", logUnwritableMsg, lerr)
			res.Elapsed = time.Since(start)
			if final != nil {
				final(Event{Device: dev.Name, Phase: PhaseError, Message: res.Error})
			}
			return res
		}
	}
	var tee func([]byte)
	if live != nil {
		tee = live.stream.Write
		emit = live.tag(emit)
	}

	// A jump host other devices of the batch go through too: the device
	// waits there once that jump host has turned one away (connectVia).
	gate := opts.gate
	// With another route to go on to, a jump left unanswered gives this
	// one up early (Settings.AltRouteWait); the last route waits as always.
	wait := s.AltRouteWaitDur()
	if len(opts.alts) > 0 {
		s.JumpGiveUp = wait
	}
	exp, prof, pagerWarn, err, held := r.connectVia(ctx, dev, s, emit, tee, gate)
	defer func() {
		if held {
			gate.leaveOf(dev)
		}
	}()
	// The usual route is down and the device has others: they are tried in
	// their order, and the row and the log say which one it went in by.
	res.Route = dev.Via
	if first := err; err != nil {
		tried := false
		for i := range opts.alts {
			if !routeDown(ctx, dev, exp, err) {
				break
			}
			// The usual route's jump host is left: its place is another's
			// (the session there closed first, so the place really is free).
			if exp != nil {
				exp.Close()
				exp = nil
			}
			a := &opts.alts[i]
			if held {
				gate.leaveOf(dev)
				held = false
				// On to the same jump host: it gets the moment a retry
				// gets to let the closed session go (hopSettle).
				if a.gate == gate && !sleepCtx(ctx, hopSettle) {
					break // 中止: nothing more is dialed
				}
			}
			tried = true
			r.emit(emit, dev.Name, PhaseConnecting, altRouteMsg(a.label))
			if tee != nil {
				tee([]byte("\r\n" + altRouteMark(a.label) + "\r\n"))
			}
			// The other route's jump host has its gate too (a backup router
			// many devices fall back to at once).
			dev, res.Route, gate = &a.dev, a.label, a.gate
			if s.JumpGiveUp = 0; i+1 < len(opts.alts) {
				s.JumpGiveUp = wait
			}
			exp, prof, pagerWarn, err, held = r.connectVia(ctx, dev, s, emit, tee, gate)
		}
		switch {
		case !tried:
		case err == nil:
			res.Warnings = append(res.Warnings, AltRouteWarn(res.Route, first))
		default:
			err = AltRouteFailed(err, res.Route, first)
		}
	}
	if exp != nil {
		defer exp.Close()
	}
	if pagerWarn != "" {
		res.Warnings = append(res.Warnings, pagerWarn)
	}
	if err != nil {
		res.Error = err.Error() + lastShown(ctx, exp, dev, err.Error())
		ph := finishPhase(ctx, &res)
		if exp != nil {
			res.Transcript = resultTranscript(exp, live)
		}
		if opts.DryRun {
			res.Output = dryRunOutput(exp, dev)
		} else {
			logDone = true
			r.finishLog(&res, live, dev, s, runDir, now, opts.logStage())
		}
		res.Elapsed = time.Since(start)
		if final != nil {
			final(Event{Device: dev.Name, Phase: ph, Message: res.Error, LogPath: res.LogPath})
		}
		return res
	}

	vars := profile.Vars{User: dev.Username, Password: dev.Password, Enable: dev.EnablePassword}

	// The live log keeps every byte; memory keeps only the tail. Kept whole,
	// a batch of long outputs stayed in memory until the next run.
	if live != nil {
		exp.KeepTail(transcriptKeep)
	}

	// Run the command set, reporting per-command progress (Done/Total feeds
	// the UI's per-device progress bar and overall ETA).
	total := 0
	if set != nil {
		total = len(set.Commands)
	}
	if emit != nil {
		emit(Event{Device: dev.Name, Phase: PhaseRunning, Message: setName(set), Done: 0, Total: total})
	}
	// atQuestion: the command that timed out left the device on a question
	// taking free text (see atFreeQuestion).
	atQuestion := false
	// lastMark: where the output of the last command sent starts (-1: none
	// sent), for the question check after a 中止.
	lastMark := -1
	if set != nil {
		for i, cmd := range set.Commands {
			if err := ctx.Err(); err != nil {
				res.Error = err.Error()
				break
			}
			if emit != nil {
				emit(Event{Device: dev.Name, Phase: PhaseRunning, Message: cmd.Text, Done: i, Total: total})
			}
			before := exp.Mark()
			lastMark = before
			if err := r.sendCommand(ctx, exp, prof, profile.Expand(cmd.Text, vars), cmd.Wait, cmdTimeout); err != nil {
				res.Error = fmt.Sprintf("command %q: %v", cmd.Text, err)
				// A timeout says nothing by itself; what the device was showing
				// tells a question waiting for an answer from a long output.
				if errors.Is(err, ErrExpectTimeout) {
					if cmd.Wait != "" {
						res.Error += fmt.Sprintf("（待つ文字列 %q が出ませんでした）", cmd.Wait)
					}
					if last := lastLine(exp.Since(before)); last != "" {
						res.Error += fmt.Sprintf("（機器の最後の表示: %q。確認を求めているなら OSタイプ画面の「確認への自動応答」に登録、出力が長いだけなら設定の「コマンドタイムアウト」を延ばしてください）", RedactSecrets(last, dev))
					}
					atQuestion = atFreeQuestion(exp)
				}
				break
			}
			// The device answered, but possibly with a refusal ("% Invalid
			// input", "command not found"): the run still counts as done,
			// with a warning naming the command, so a log missing what it was
			// supposed to show is noticed now and not at the next outage.
			if line := rejectedLine(exp.Since(before)); line != "" {
				// The device's line may repeat a typed secret ("bash: Secr3t:
				// command not found" after an unanswered su), and warnings go
				// to the run table and the history file: passwords are always
				// blanked here, whatever the log mask setting.
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s → %s", cmd.Text, RedactSecrets(line, dev)))
			}
			if p := pauseFor(cmd, dev.Conn); p > 0 && !set.PauseOff {
				if !countdown(ctx, p, func(left int) {
					if emit != nil {
						emit(Event{Device: dev.Name, Phase: PhaseRunning, Message: cmd.Text,
							Done: i, Total: total, WaitSec: left})
					}
				}) {
					res.Error = ctx.Err().Error()
					break
				}
			}
			if emit != nil {
				emit(Event{Device: dev.Name, Phase: PhaseRunning, Message: cmd.Text, Done: i + 1, Total: total})
			}
		}
	}

	// Clean logout (best effort), then unwind each bastion layer. Left on a
	// question taking free text, the logout's "exit" would be its answer (a
	// file name, a new password): the question is cancelled first, and
	// when it does not go, nothing is typed and the line is just closed
	// (review 2026-12-04 B).
	//
	// A run stopped (中止) can leave the device on such a question as well:
	// stopped while waiting on it, or in the pause after a command whose
	// 待つ文字列 was the question itself (the answer being the next line).
	// The output since that command tells, its tail being what the device
	// is showing (the pending buffer may have been consumed by the wait).
	// The Ctrl+C's wait for the prompt cannot use the stopped context, which
	// would end it at once and leave the line closed with no logout at all
	// (review 2026-12-04 final2 B).
	qctx := ctx
	if !atQuestion && ctx.Err() != nil && lastMark >= 0 && !exp.Closed() {
		// Only when the output has stopped: a long show cut off at a ":"
		// (an IPv6 address, a time) is still flowing, and is no question
		// (review 2026-12-04 3rd B-3).
		before := exp.Since(lastMark)
		time.Sleep(questionSettle)
		tail := exp.Since(lastMark)
		atQuestion = tail == before && endsOnFreeQuestion(tail)
		qctx = context.WithoutCancel(ctx)
	}
	if !atQuestion || r.cancelQuestion(qctx, exp, prof) {
		r.disconnect(ctx, exp, prof, vars, typedHops(dev))
	} else if isSerial(exp) {
		// Closing a COM port logs nobody out: the console stays logged in,
		// on the question, for whoever plugs in next. Said, not hidden.
		res.Warnings = append(res.Warnings, SerialLeftAtQuestionMsg)
	}

	res.Transcript = resultTranscript(exp, live)
	res.Success = res.Error == ""
	if !opts.DryRun {
		logDone = true
		r.finishLog(&res, live, dev, s, runDir, now, opts.logStage())
		res.Success = res.Error == ""
	}
	res.Elapsed = time.Since(start)

	if final != nil {
		if res.Success {
			msg := res.LogPath
			if opts.DryRun {
				msg = DryRunOKMsg
			}
			final(Event{Device: dev.Name, Phase: PhaseDone, Message: msg, LogPath: res.LogPath})
		} else {
			final(Event{Device: dev.Name, Phase: finishPhase(ctx, &res), Message: res.Error, LogPath: res.LogPath})
		}
	}
	return res
}

// wakeSerial coaxes a console line into showing where it stands.
//
// A serial console, unlike a network session, is not opened — it is joined. It
// printed its prompt whenever it last had something to say, possibly days ago,
// and says nothing at all to a program that only listens. The login steps then
// wait out their timeout for a prompt that already came and went, and the run
// ends with an empty log and a timeout naming the wrong thing.
//
// Enter makes it repeat itself: a login prompt, or the shell prompt of a
// session someone left logged in. It is retried a few times because some
// consoles spend the first keystroke waking up and print nothing for it.
//
// The line is erased first, because it may not be empty. Someone who typed
// half a command and walked away leaves it in the input buffer, and a bare
// Enter runs it — on the bench "show ru" came back as
// "% ru -- Invalid command.", and a half-typed line in config mode would be
// worse than a wasted round trip.
//
// Backspaces do the erasing, for the one property nothing else had: they
// cannot submit. Ctrl+U, the readline way, did nothing at all on the NEC IX router we tested.
// Ctrl+C, the network-CLI way, does abandon the line at a command prompt — but
// at a login prompt the same device treats it as Enter, so each attempt to be
// careful cost an extra failed login, and the stale prompts it left behind
// made the profile's own expects match the wrong one. Backspace at a login
// prompt just erases a half-typed username, which is the same thing it means
// everywhere else.
func wakeSerial(ctx context.Context, exp *expecter, prof profile.Profile) {
	const (
		tries = 3
		wait  = time.Second
	)
	for i := 0; i < tries; i++ {
		// A run stopped during the wait below types nothing more: the next
		// round's backspaces and Enter went out after the stop (review
		// 2026-12-10 B-1).
		if ctx.Err() != nil {
			return
		}
		if err := exp.SendRaw(eraseLine); err != nil {
			return
		}
		// Send, not SendRaw: the console counts CR and LF as two Enters, and
		// the transport's own line ending is what gets that right.
		if err := exp.Send(""); err != nil {
			return
		}
		// Seen rather than Expect: the reply is the login banner the profile's
		// own steps are about to match against, so it must not be consumed.
		//
		// A reply is printable text, not a bell. NEC IX answers every
		// backspace on an empty line with BEL (0x07), so the erase above
		// comes back as 120 bells before the Enter's real answer ("Password:"
		// on a console sitting at its login prompt). Counting the bells as the
		// console answering moved on before "Password:" arrived: the stale-
		// login clearing saw nothing to clear, the profile's "login:" wait
		// timed out, and the password was typed as the answer to an empty
		// username — "認証に失敗" on a console with perfectly good credentials.
		if waitSeen(ctx, exp, consoleText, wait) {
			clearStaleLogin(ctx, exp, prof)
			return
		}
	}
}

// eraseLine backs over anything typed on the current line. The width is a
// guess at "longer than any half-typed command", and overshooting is free:
// backspace at the start of an empty line does nothing at all.
var eraseLine = strings.Repeat("\b", 120)

// consoleText is what counts as the console having answered: a printable
// character. Whitespace is the echo of our own Enter, and BEL (0x07) is what
// NEC IX sends for every backspace that has nothing to erase.
const consoleText = `[^\s\x07]`

// clearStaleLogin abandons a half-finished login that was already on the
// console when we joined.
//
// A console is shared and has no session: whoever used it last may have typed
// a username and walked away, leaving a password prompt that belongs to an
// attempt we know nothing about. Answering it with our password fails, and the
// run then reports bad credentials for credentials that are perfectly good.
// An empty Enter lets that stale attempt fail on its own so the device returns
// to its login prompt, which the profile can drive from the start.
//
// This only applies when the profile supplies a username: a device whose
// console asks for a password and nothing else is at its real prompt, not a
// stale one, and must not have it thrown away.
func clearStaleLogin(ctx context.Context, exp *expecter, prof profile.Profile) {
	sendsUsername := false
	for _, st := range prof.Login {
		if strings.Contains(st.Send, "{user}") {
			sendsUsername = true
			break
		}
	}
	if !sendsUsername || !exp.Seen(rePassword) || exp.Seen(reLogin) {
		return
	}
	if err := exp.Send(""); err != nil {
		return
	}
	waitSeen(ctx, exp, reLogin, 3*time.Second)
}

// waitSeen polls until pattern is present in the unconsumed output, without
// consuming it, and reports whether it turned up before the deadline.
func waitSeen(ctx context.Context, exp *expecter, pattern string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if exp.Seen(pattern) {
			return true
		}
		if exp.Closed() {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
	return false
}

// disconnectSettle bounds the wait for a hop to finish answering one logout
// step. Teardown is best effort, so this stays short.
const disconnectSettle = 2 * time.Second

// disconnect logs out and unwinds the jump-host chain, letting each step land
// before sending the next.
//
// Logout steps are pure sends with no prompt of their own to key off, and a
// device changing mode reprints its prompt while it works. Fired back to back,
// the second "exit" lands inside that reprint and loses characters: NEC IX
// received it as "e" + prompt + "t" and answered "% t -- Ambiguous command.",
// leaving the session logged in and the jump host's inner session dangling.
//
// The settle happens BEFORE each send rather than after, so the final logout —
// which is answered by a closed connection, never a prompt — costs nothing.
// typedHops is how many jump hosts the session sits inside as shells, each
// left with an "exit": none through a tunnel, where nothing was typed on them.
func typedHops(dev *model.Device) int {
	if dev.Tunneled() {
		return 0
	}
	return len(dev.ActiveBastions())
}

func (r *Runner) disconnect(ctx context.Context, exp *expecter, prof profile.Profile, vars profile.Vars, hops int) {
	// A step's SendRaw goes out as it is, no line ending (a Ctrl+D, the
	// telnet escape): with one added, the device back at its login prompt
	// got an empty Enter, an empty user name in its authentication log.
	type logout struct {
		text string
		raw  bool
	}
	sends := make([]logout, 0, len(prof.Disconnect)+hops)
	for _, st := range prof.Disconnect {
		if !st.Sends() {
			continue
		}
		if st.SendRaw != "" {
			sends = append(sends, logout{profile.Expand(st.SendRaw, vars), true})
			continue
		}
		sends = append(sends, logout{profile.Expand(st.Send, vars), false})
	}
	// One "exit" per jump host, to leave the shell we typed the jump command on.
	for i := 0; i < hops; i++ {
		sends = append(sends, logout{"exit", false})
	}

	for i, s := range sends {
		if i > 0 {
			_ = r.waitPrompt(ctx, exp, prof, disconnectSettle)
		}
		var err error
		if s.raw {
			err = exp.SendRaw(s.text)
		} else {
			err = exp.Send(s.text)
		}
		if err != nil {
			return // the far end is already gone; nothing left to unwind
		}
	}
}

// reChoiceQuestion is a question offering its answers ("[confirm]",
// "[yes/no]", "(y/n)", "[y]"): "exit" typed there is refused or taken as
// no, as it always was.
var reChoiceQuestion = regexp.MustCompile(`(?i)\[confirm\]|[\[(][ \t]*y(es)?[ \t]*(/|,|or)[ \t]*no?[ \t]*[\])]|\[[yn]\]`)

// atFreeQuestion reports that the output ends in a question that takes any
// text ("Destination filename [startup-config]?", "New password:"), not a
// choice (reChoiceQuestion): a word typed there is its answer.
func atFreeQuestion(exp *expecter) bool {
	return exp.Seen(reQuestionTail) && !reChoiceQuestion.MatchString(currentLine(exp.Pending()))
}

var reQuestionTailRe = regexp.MustCompile(reQuestionTail)

// questionSettle is how long a stopped run looks for more output before
// taking its tail as a question the device waits on.
var questionSettle = 300 * time.Millisecond

// endsOnFreeQuestion is atFreeQuestion for output already consumed: text
// whose last line is a question taking free text.
func endsOnFreeQuestion(text string) bool {
	if len(text) > seenTail {
		cut := len(text) - seenTail
		for cut < len(text) && !utf8.RuneStart(text[cut]) {
			cut++
		}
		text = text[cut:]
	}
	return reQuestionTailRe.MatchString(text) && !reChoiceQuestion.MatchString(currentLine(text))
}

// cancelQuestion sends Ctrl+C to a device left on a free-text question and
// reports whether its prompt came back. No Enter is typed while waiting:
// at a question still open, that would answer it.
//
// A serial console gets a second Ctrl+C and a longer wait: when it does not
// come back, the line cannot be ended by closing it (isSerial), and the
// console stays logged in on the question (review 2026-12-04 final2 B).
func (r *Runner) cancelQuestion(ctx context.Context, exp *expecter, prof profile.Profile) bool {
	tries, wait := 1, disconnectSettle
	if isSerial(exp) {
		tries, wait = 2, serialCancelSettle
	}
	for i := 0; i < tries; i++ {
		if err := exp.SendRaw("\x03"); err != nil {
			return false
		}
		switch exp.Expect(ctx, "(?:"+prof.Prompt+")"+tailPad, wait) {
		case nil:
			return true
		case ErrExpectTimeout:
		default:
			return false // closed, or the context ended
		}
	}
	return false
}

// serialCancelSettle is how long a serial console gets to show its prompt
// after each Ctrl+C.
var serialCancelSettle = 4 * time.Second

// SerialLeftAtQuestionMsg is the warning of a serial console left on a
// question Ctrl+C did not cancel: nothing was typed, and it stays logged in.
const SerialLeftAtQuestionMsg = "質問の表示が Ctrl+C で戻らなかったため、ログアウトせずにシリアルを閉じました（コンソールはログインしたままです。次に使う前に確認してください）"

// isSerial reports that the line is a serial console (it describes itself,
// "COM3 @ 9600"): closing it ends no session on the device.
func isSerial(exp *expecter) bool {
	return exp.Transport() != ""
}

// Connect dials the device (through any jump-host chain), runs the OS profile
// login and pager-disable, and returns an OPEN expecter positioned at the
// operational prompt plus the resolved profile. The caller owns exp and must
// Close it. On failure exp may be non-nil (holding the partial transcript).
//
// RunDevice uses this before executing a command set; the interactive terminal
// uses it and then hands the session to raw pass-through.
func (r *Runner) Connect(ctx context.Context, dev *model.Device, s model.Settings, emit EmitFunc) (*expecter, profile.Profile, error) {
	exp, prof, _, err := r.connect(ctx, dev, s, emit, nil)
	return exp, prof, err
}

// ConnectTee is Connect with tee getting every byte the device sends from
// the first one on: the interactive window shows the login as it happens,
// so a login that stalls shows where (a hop's prompt, "Password:", a
// banner) without switching to manual. Hand the session over with
// StartInteractiveShown, the output so far being on screen already.
func (r *Runner) ConnectTee(ctx context.Context, dev *model.Device, s model.Settings, tee func([]byte)) (*expecter, profile.Profile, error) {
	exp, prof, _, err := r.connect(ctx, dev, s, nil, tee)
	return exp, prof, err
}

// connectVia is connect through gate, the jump host's gate when other
// devices of the batch go through the same one (nil: none; hopgate.go). The
// device waits there once that jump host has turned one away; turned away
// itself while others were on it (or just after one left), it tries once
// more after one of them has finished — nothing has reached the device,
// and a refused login is never tried twice (turnedAwayByHop). held: the
// place at the gate is still taken, and the caller gives it back
// (gate.leaveOf) when the device is done.
func (r *Runner) connectVia(ctx context.Context, dev *model.Device, s model.Settings, emit EmitFunc, tee func([]byte), gate *hopGate) (exp *expecter, prof profile.Profile, pagerWarn string, err error, held bool) {
	prof = r.profiles.Get(dev.OSType)
	if gate == nil {
		exp, prof, pagerWarn, err = r.connect(ctx, dev, s, emit, tee)
		return exp, prof, pagerWarn, err, false
	}
	// A panic in here (runDevice recovers it) gives the place back: the
	// caller has not taken it over yet.
	defer func() {
		if p := recover(); p != nil {
			if held {
				gate.leaveOf(dev)
			}
			panic(p)
		}
	}()
	if held = gate.enter(ctx, func() { r.emit(emit, dev.Name, PhaseQueued, hopWaitMsg(gate.host)) }); !held {
		// 中止 while it waited for the jump host: nothing is dialed (the
		// dial would go out all the same, see dialCtx).
		if err = context.Cause(ctx); err == nil {
			err = context.Canceled
		}
		return nil, prof, "", err, false
	}
	// through: the jump host let the device in (hopGate.passed).
	through := func() {
		if err == nil || (exp != nil && exp.pastHops()) {
			gate.passed(dev)
		}
	}
	exp, prof, pagerWarn, err = r.connect(ctx, dev, s, emit, tee)
	if !turnedAwayByHop(ctx, dev, exp, err) {
		through()
		return exp, prof, pagerWarn, err, true
	}
	again, lowered := gate.turnedAway()
	if !again {
		return exp, prof, pagerWarn, err, true
	}
	held = false
	if exp != nil {
		exp.Close()
	}
	if lowered {
		r.emit(emit, dev.Name, PhaseQueued, hopBusyMsg(gate.host))
	} else {
		r.emit(emit, dev.Name, PhaseQueued, hopLateMsg(gate.host))
	}
	if held = gate.reenter(ctx); !held {
		// 中止 while it waited: the first try's (closed) session is what
		// the result shows.
		gate.giveBack(lowered)
		return exp, prof, pagerWarn, err, false
	}
	if tee != nil {
		if lowered {
			tee([]byte("\r\n" + hopRetryMark + "\r\n"))
		} else {
			tee([]byte("\r\n" + hopLateMark + "\r\n"))
		}
	}
	exp, prof, pagerWarn, err = r.connect(ctx, dev, s, emit, tee)
	switch {
	case turnedAwayByHop(ctx, dev, exp, err):
		gate.failedAgain(lowered)
	case ctx.Err() == nil && (err == nil || (exp != nil && !AtJumpLogin(err))):
		gate.confirmed(lowered) // past the dial: the jump host let it in
	default:
		gate.giveBack(lowered) // stopped, or the dial failed otherwise: nothing learned
	}
	through()
	return exp, prof, pagerWarn, err, true
}

// connect is Connect with tee getting a copy of every byte read (see
// newExpecterTee): a batch device's live log. warn names a pager-disable
// command the device refused ("" when none): the run goes on (--More-- is
// answered as it comes), but the refusal is worth a word in the result.
func (r *Runner) connect(ctx context.Context, dev *model.Device, s model.Settings, emit EmitFunc, tee func([]byte)) (exp *expecter, prof profile.Profile, warn string, err error) {
	prof = r.profiles.Get(dev.OSType)
	connTimeout := time.Duration(s.ConnectTimeout) * time.Second
	if connTimeout <= 0 {
		connTimeout = 20 * time.Second
	}
	cmdTimeout := time.Duration(s.CommandTimeout) * time.Second
	if cmdTimeout <= 0 {
		cmdTimeout = 30 * time.Second
	}

	// Each wait of the login — a jump host's prompts, the credential
	// questions, the first prompt — is bounded by the login wait, which is
	// the command timeout unless set apart (v1.9.34).
	loginTimeout := s.LoginWait()

	bastions := dev.ActiveBastions()
	sess, err := r.dialTransport(ctx, dev, bastions, connTimeout, emit)
	if err != nil {
		return nil, prof, "", err
	}
	// A Shift_JIS device is read and written through a converter, so the
	// expecter, the log and the window see UTF-8 (a UTF-8 device: no wrap).
	sess = session.Transcode(sess, dev.Encoding)
	exp = newExpecterTee(sess, tee)

	if dev.Conn == model.ConnSerial {
		wakeSerial(ctx, exp, prof)
	}

	// hop is the jump to the device, typed on the last jump host's shell:
	// the login below must not end on that shell (see landing).
	var hop *landing
	if len(bastions) > 0 && !dev.Tunneled() {
		// A late host-key question of a jump is answered while the logins
		// run (up to the login wait), not after connect returns — on a
		// failed hop too.
		defer exp.watchHostKey(time.Time{})
		if hop, err = r.traverseBastions(ctx, exp, bastions, dev, loginTimeout); err != nil {
			return exp, prof, "", &hopError{err}
		}
		// Another route follows this one (予備の経路): a jump that stays
		// unanswered is not waited out to the end of the login wait.
		if s.JumpGiveUp > 0 {
			if err := awaitJumpAnswer(ctx, exp, dev.Host, min(s.JumpGiveUp, loginTimeout)); err != nil {
				return exp, prof, "", fmt.Errorf("機器へのジャンプに失敗: %w", err)
			}
		}
	}

	vars := profile.Vars{User: dev.Username, Password: dev.Password, Enable: dev.EnablePassword}

	r.emit(emit, dev.Name, PhaseLogin, prof.Name)
	// Over direct SSH the transport already authenticated, so the profile's
	// {user}/{password} steps are skipped outright; through a bastion (or on
	// Telnet/serial) the prompts arrive in-stream and the steps run.
	skipCreds := (len(bastions) == 0 || dev.Tunneled()) && dev.Conn == model.ConnSSH
	if err := r.runSteps(ctx, exp, prof.Login, vars, loginTimeout, skipCreds, prof.Prompt); err != nil {
		return exp, prof, "", loginFailure(err, "login", hop, dev, prof, exp)
	}
	// Login lists need no trailing expect-only prompt row: when the last step
	// sent something (or the list is empty), wait for the operational prompt
	// here. A profile that still ends with its own expect row keeps the old
	// behavior — no second wait that would hang.
	if n := len(prof.Login); n == 0 || prof.Login[n-1].Sends() {
		if err := r.waitPrompt(ctx, exp, prof, loginTimeout); err != nil {
			return exp, prof, "", loginFailure(err, "login: waiting for prompt", hop, dev, prof, exp)
		}
	}
	// Logged in — but into what? A prompt identical to the jump host's means
	// the jump fell back to it, and the command set must not run there.
	if jerr := hop.check(exp); jerr != nil {
		return exp, prof, "", fmt.Errorf("機器へのジャンプに失敗: %w", jerr)
	}
	if hop != nil {
		exp.setJumpPrompt(hop.prompt) // a terminal window watches for it (OnBackAtJump)
	} else {
		exp.setLoginWatch() // the device's login prompt coming back (a console: OnBackAtJump)
	}

	warn, err = r.disablePager(ctx, exp, prof, vars, dev, emit, cmdTimeout)
	return exp, prof, warn, err
}

// disablePager sends the profile's pager-off commands (non-fatal: some
// devices have none). A refusal used to flash by as a login-phase message
// and vanish under the first command's; it comes back as warn instead. A
// line that dropped, or a run stopped, is not the device refusing the
// command: that is err, and the first command must not be typed into it.
func (r *Runner) disablePager(ctx context.Context, exp *expecter, prof profile.Profile, vars profile.Vars, dev *model.Device, emit EmitFunc, timeout time.Duration) (warn string, err error) {
	for _, st := range prof.Pager {
		before := exp.Mark()
		if err := r.sendCommand(ctx, exp, prof, profile.Expand(st.Send, vars), "", timeout); err != nil {
			if errors.Is(err, ErrClosed) || ctx.Err() != nil {
				return "", err
			}
			r.emit(emit, dev.Name, PhaseLogin, "ページャ解除を飛ばしました: "+err.Error())
			return fmt.Sprintf("ページャ解除コマンド「%s」が通りませんでした（%v）。出力の途中停止は --More-- への応答で続けます", st.Send, err), nil
		}
		if line := rejectedLine(exp.Since(before)); line != "" {
			return fmt.Sprintf("ページャ解除コマンド「%s」を機器が受け付けませんでした: %s", st.Send, RedactSecrets(line, dev)), nil
		}
	}
	return "", nil
}

// loginFailure explains a login that did not reach the operational prompt,
// whichever step it stopped on: which of them happens to be the one that
// times out depends on the profile, so a diagnosis attached to only one of
// them disappears the moment a profile changes shape. what names the step
// in the plain error when no explanation fits.
func loginFailure(err error, what string, hop *landing, dev *model.Device, prof profile.Profile, exp *expecter) error {
	// A jump that failed late (a timed-out connection) is the reason,
	// whatever step the login happened to be on.
	if jerr := hop.failed(exp); jerr != nil {
		return fmt.Errorf("機器へのジャンプに失敗: %w", jerr)
	}
	transcript := exp.Transcript()
	if hint := wrongPortHint(dev, transcript); hint != "" {
		return errors.New(hint)
	}
	if hint := silentDeviceHint(dev, transcript); hint != "" {
		return errors.New(hint)
	}
	if backAtLogin(transcript) {
		return errors.New(errAuthRefused)
	}
	if hint := enableRefusedHint(prof, transcript); hint != "" {
		return errors.New(hint)
	}
	if hint := promptMismatchHint(prof, transcript); hint != "" {
		return errors.New(hint)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// enableRefusedHint names the commonest login failure after a wrong
// password: the enable (privilege) password missing or wrong. The profile
// sent {enable} and the device is sitting at "Password:" again, waiting
// for a better answer — which used to end as "login: waiting for prompt:
// expect timeout（機器の最後の表示: "Password:"）", a riddle.
func enableRefusedHint(prof profile.Profile, transcript string) string {
	sendsEnable := false
	for _, st := range prof.Login {
		if strings.Contains(st.Send, "{enable}") {
			sendsEnable = true
			break
		}
	}
	if !sendsEnable {
		return ""
	}
	tail := transcript
	if len(tail) > 200 {
		tail = tail[len(tail)-200:]
	}
	if !reAtPassword.MatchString(reEscape.ReplaceAllString(tail, "")) {
		return ""
	}
	return "enable（昇格）パスワードが受け付けられませんでした。機器の編集画面の enable パスワード（グループ既定を使う機器はグループの既定）を確認してください"
}

var reAtPassword = regexp.MustCompile(`(?i)password:\s*\z`)

// dialTransport opens the device's transport: the serial port, the direct
// SSH/Telnet connection, or — behind a jump-host chain — the connection to
// the first hop. Nothing is read or sent; the caller owns the session.
func (r *Runner) dialTransport(ctx context.Context, dev *model.Device, bastions []model.Bastion, connTimeout time.Duration, emit EmitFunc) (session.Session, error) {
	// No address yet (saved empty, to be filled in later): nothing is
	// dialed — an empty host would be this PC itself, or the hop's.
	if dev.Conn != model.ConnSerial && strings.TrimSpace(dev.Host) == "" {
		return nil, errors.New(model.HostMissingMsg)
	}
	if err := missingHopLogin(dev, bastions); err != nil {
		return nil, err
	}
	var sess session.Session
	var err error
	if len(bastions) > 0 && dev.Tunneled() {
		r.emit(emit, dev.Name, PhaseConnecting, fmt.Sprintf("踏み台%d段経由（SSH トンネル） %s", len(bastions), dev.Host))
		sess, err = dialCtx(ctx, func() (session.Session, error) {
			return session.DialTunnel(bastions, dev, connTimeout, r.dialOpts(dev))
		})
	} else if len(bastions) > 0 {
		r.emit(emit, dev.Name, PhaseConnecting, fmt.Sprintf("踏み台%d段経由 %s", len(bastions), dev.Host))
		sess, err = dialCtx(ctx, func() (session.Session, error) {
			return session.DialBastionHead(&bastions[0], connTimeout, r.dialOpts(dev))
		})
	} else {
		r.emit(emit, dev.Name, PhaseConnecting, fmt.Sprintf("%s %s", dev.Conn, dev.Host))
		sess, err = dialCtx(ctx, func() (session.Session, error) { return session.DialDirect(dev, connTimeout, r.dialOpts(dev)) })
	}
	if err != nil {
		// A dial that fails on a method/port pairing that cannot work is worth
		// saying so about: the transport error alone reads as an unreachable
		// device. Nothing has been received yet, so the port is the evidence.
		if hint := wrongPortHint(dev, ""); hint != "" && len(bastions) == 0 {
			return nil, fmt.Errorf("%w — %s", err, errors.New(hint))
		}
		// Otherwise the plain reason first ("dial tcp 192.0.2.11:22: i/o
		// timeout" told a first-time user nothing), the raw error after it.
		if hint := dialHint(err, dev, bastions); hint != "" {
			return nil, fmt.Errorf("%s（%w）", hint, err)
		}
		return nil, headHopError(err, dev, bastions)
	}
	return sess, nil
}

// headHopError names the first jump host in a host-key refusal of it. The
// hop is dialed by this PC when commands are typed on it, and its refusal
// read like the device's own: the run tab offered 「鍵を許可して再実行」,
// which drops the device's pin and leaves the hop's — the same refusal
// again, as often as the button was pressed. Named like a tunnel's hop
// (「踏み台1段目（…）: ホストキーが…」), it gets the jump-host button instead.
func headHopError(err error, dev *model.Device, bastions []model.Bastion) error {
	if len(bastions) == 0 || dev.Tunneled() || session.MismatchedHostKey(err) == "" {
		return err
	}
	return fmt.Errorf("踏み台1段目（%s）: %w", bastions[0].Host, err)
}

// dialHint says in plain words why a network connection could not be
// opened, and what to check. "" for a serial port, and for failures that
// already carry their own explanation (authentication, ciphers, host key).
func dialHint(err error, dev *model.Device, bastions []model.Bastion) string {
	if dev.Conn == model.ConnSerial && len(bastions) == 0 {
		return ""
	}
	target := dev.Host
	if len(bastions) > 0 && !dev.Tunneled() {
		target = fmt.Sprintf("踏み台1段目（%s）", bastions[0].Host)
	} else if len(bastions) > 0 {
		target = fmt.Sprintf("踏み台経由の %s", dev.Host)
	}
	s := err.Error()
	// session.sshDialError already put the reason in front of the raw
	// error ("理由（ssh dial …）"): nothing to add.
	if strings.Contains(s, "（ssh dial ") {
		return ""
	}
	switch {
	// The TCP connection was made and the SSH handshake then failed: not
	// an unreachable device (review 2026-11-07 F-A-4).
	case strings.Contains(s, "handshake failed") && session.HandshakeDropped(s):
		return fmt.Sprintf("%s: %s", target, session.HintHandshakeDropped)
	case strings.Contains(s, "handshake failed") && session.HandshakeTimedOut(s):
		return fmt.Sprintf("%s: %s", target, session.HintHandshakeTimedOut)
	case strings.Contains(s, "i/o timeout") || strings.Contains(s, "timed out") || errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("%s に接続できません（応答がありません）。アドレスとポート、この PC からその機器へ通信できるか（VPN・踏み台の要否）を確認してください", target)
	case strings.Contains(s, "connection refused") || strings.Contains(s, "actively refused"):
		return fmt.Sprintf("%s に接続を拒否されました。ポート番号と、機器側で SSH / Telnet が有効か（アクセス制限がないか）を確認してください", target)
	case strings.Contains(s, "no such host") || strings.Contains(s, "lookup ") || strings.Contains(s, "GetAddrInfoW"):
		return fmt.Sprintf("%s のホスト名を解決できません。アドレスのつづりと DNS を確認してください", target)
	case strings.Contains(s, "unreachable") || strings.Contains(s, "no route"):
		return fmt.Sprintf("%s へのネットワーク経路がありません。この PC のネットワーク（VPN・踏み台の要否）を確認してください", target)
	}
	return ""
}

// dryRunOutput is what a failed 接続確認のみ shows for the device: the end
// of the transcript, escape sequences out, passwords masked.
func dryRunOutput(exp *expecter, dev *model.Device) string {
	if exp == nil {
		return ""
	}
	out := reEscape.ReplaceAllString(exp.Transcript(), "")
	out = strings.ReplaceAll(out, "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	if r := []rune(out); len(r) > 6000 {
		out = "…" + string(r[len(r)-6000:])
	}
	return RedactSecrets(out, dev)
}

// missingHopLogin refuses an SSH hop this PC logs into itself (the first
// one, or every one through a tunnel) that has no username — what a device
// list shared without jump-host logins looks like before the user has
// registered their own (自分の踏み台認証). An SSH login as "" would only
// fail later as a bare authentication error.
func missingHopLogin(dev *model.Device, bastions []model.Bastion) error {
	// Hops are numbered as their editors show them: the own jump hosts in
	// Settings, the device's own from 1 after them.
	mine := 0
	for _, b := range bastions {
		if b.Mine {
			mine++
		}
	}
	for i, b := range bastions {
		if i > 0 && !dev.Tunneled() {
			break
		}
		if b.Mine && b.Host == "" {
			return errors.New("「自分の踏み台を使う」機器ですが、自分の踏み台が登録されていません。設定タブの「自分の踏み台」に登録してください")
		}
		if b.Mine && b.Method == model.BastionSSH && b.Username == "" {
			return fmt.Errorf("自分の踏み台%d段目のユーザー名がありません。設定タブの「自分の踏み台」に入力してください", i+1)
		}
		if b.Method == model.BastionSSH && b.Username == "" {
			return fmt.Errorf("踏み台%d段目（%s）のユーザー名がありません。機器の踏み台の欄に入力してください", i+1-mine, b.Host)
		}
	}
	return nil
}

// Open dials the device's transport and returns the expecter untouched:
// nothing is typed, no prompt is awaited, no jump host is traversed. It is
// the interactive terminal's 手動接続 — a plain console the way Tera Term
// opens one — for the situations the OS profile cannot anticipate: a
// factory-fresh device on the serial port still in its initial setup
// dialog, a device with no password yet, a first login that forces a
// password change, a prompt no profile knows. The caller owns exp and must
// Close it.
//
// Behind a jump-host chain only the first hop is connected; the user types
// the rest of the way, which is the point of the mode. Through an SSH tunnel
// there is nothing to type on the hops: the console opens on the device.
func (r *Runner) Open(ctx context.Context, dev *model.Device, s model.Settings) (*expecter, error) {
	connTimeout := time.Duration(s.ConnectTimeout) * time.Second
	if connTimeout <= 0 {
		connTimeout = 20 * time.Second
	}
	sess, err := r.dialTransport(ctx, dev, dev.ActiveBastions(), connTimeout, nil)
	if err != nil {
		return nil, err
	}
	return newExpecter(session.Transcode(sess, dev.Encoding)), nil
}

// StartInteractive hands a connected expecter over to raw pass-through mode:
// the login transcript is flushed to sink, and subsequent device output is
// streamed to sink. Returns a writer function for sending keystrokes and a
// closer. The caller must call the closer to release the session. onClose is
// called once the session ends — at once when it already has (see
// expecter.setOnClose), after the transcript has reached sink.
func (r *Runner) StartInteractive(exp *expecter, sink func([]byte), onClose func()) (send func(string) error, resize func(cols, rows int) error, closeFn func() error) {
	exp.StartRaw(sink)
	exp.setOnClose(onClose)
	return func(data string) error { return exp.SendRaw(data) },
		func(cols, rows int) error { return exp.Resize(cols, rows) },
		exp.Close
}

// StartInteractiveShown is StartInteractive for a session whose output so
// far is already on screen (ConnectTee, or a failed login being taken
// over): that part goes to logged only (see expecter.StartRawShown).
func (r *Runner) StartInteractiveShown(exp *expecter, sink, logged func([]byte), onClose func()) (send func(string) error, resize func(cols, rows int) error, closeFn func() error) {
	exp.StartRawShown(sink, logged)
	exp.setOnClose(onClose)
	return func(data string) error { return exp.SendRaw(data) },
		func(cols, rows int) error { return exp.Resize(cols, rows) },
		exp.Close
}

// dialCtx runs a blocking dial in a goroutine so cancellation (中止) takes
// effect immediately even mid-connect; the abandoned dial's session is closed
// whenever it eventually returns.
func dialCtx(ctx context.Context, dial func() (session.Session, error)) (session.Session, error) {
	type dres struct {
		sess session.Session
		err  error
	}
	ch := make(chan dres, 1)
	go func() {
		// A panic inside a dial is that device's error, not the program's end.
		defer func() {
			if p := recover(); p != nil {
				ch <- dres{nil, fmt.Errorf("%s: %v", internalErrMsg, p)}
			}
		}()
		s, e := dial()
		ch <- dres{s, e}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.sess != nil {
				_ = r.sess.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		return r.sess, r.err
	}
}

// sleepCtx waits d, returning false immediately if ctx is canceled first.
// countdown sleeps for sec seconds, reporting the seconds still to go once a
// second (starting at sec, so the UI never shows a stale count). It returns
// false if the context ended first.
func countdown(ctx context.Context, sec int, report func(left int)) bool {
	for left := sec; left > 0; left-- {
		report(left)
		if !sleepCtx(ctx, time.Second) {
			return false
		}
	}
	return true
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// sendCommand sends one command line and waits for the prompt to return,
// advancing through any pager prompts in the output. A non-empty wait (the
// command's 待つ文字列) replaces the prompt: the wait ends once the line the
// device is on contains it.
func (r *Runner) sendCommand(ctx context.Context, exp *expecter, prof profile.Profile, text, wait string, timeout time.Duration) error {
	// Clear stale prompts so we wait for the prompt that follows THIS command,
	// not one left buffered by the previous step.
	exp.Drain()
	// Not the text: it is the expanded command, which may carry a password
	// ({enable} on its own line), and this error goes to the run table, the
	// history file and the failed-devices CSV. The caller names the command.
	if err := sendKeys(exp, text); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	if wait != "" {
		return r.waitTailAnswering(ctx, exp, prof, waitTail(wait), timeout, prof.Answers)
	}
	return r.waitPromptAnswering(ctx, exp, prof, timeout, prof.Answers)
}

// sendKeys types a command line. A line with key tokens ({ctrl+c},
// {ctrl+^}x, {break}: model.KeySegments) goes out as the keys themselves,
// with no line ending unless it says {enter}; any other line is the command
// plus the transport's line ending. Either way the caller then waits for the
// prompt (or the line's 待つ文字列), as a Ctrl+C or Ctrl+Z ends on one too.
func sendKeys(exp *expecter, text string) error {
	segs, ok := model.KeySegments(text)
	if !ok {
		return exp.Send(text)
	}
	for _, sg := range segs {
		var err error
		switch sg.Kind {
		case model.KeySegEnter:
			err = exp.Send("")
		case model.KeySegBreak:
			err = exp.Break()
		default:
			err = exp.SendRaw(sg.Text)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// waitTail is the pattern for a command's 待つ文字列: the text, literally,
// at the end of the last (still open) line of the output — the same rule as
// the OS profile's prompt (see waitPromptAnswering). Anywhere on that line
// was too loose: "#" matched NEC IX's "PDEV#" column header while
// "show processes" was still printing, and the next command went too soon.
func waitTail(wait string) string {
	return regexp.QuoteMeta(wait) + tailPad
}

// tailPad closes a pattern matched as the tail of the output: trailing
// blanks, and the escape sequences a device may print after its prompt
// (ArubaOS-Switch ends the prompt line with cursor and attribute codes;
// the prompt is there all the same — review 2026-11-07 F-A-2).
const tailPad = `(?:[ \t]|\x1b\[[0-9;?]*[A-Za-z])*\z`

// maxAnswers bounds the questions answered for one command: a device that
// keeps asking (or an Expect that matches its own echo) must not loop.
const maxAnswers = 5

// rejectMarkers are what devices print when they refuse a command, matched
// case-insensitively on the output lines after the echoed command.
var rejectMarkers = []string{
	"% invalid", "invalid input detected", "invalid command", "% incomplete command",
	"% ambiguous command", "% unknown command", "% unrecognized command", "unknown command",
	"unrecognized command", "command not found", "command fail", "syntax error", "% error",
	// PAN-OS, FortiOS, VRP (review 2026-11-01)
	"invalid syntax", "command parse error", "unknown action", "error: wrong parameter", "error: unrecognized",
}

// rejectedLine returns the first line of a command's output that says the
// device refused it, or "". The first line is the echoed command itself and
// is skipped (a command may well contain the word "error").
//
// Only the first few lines after the echo count: a refusal is the device's
// immediate answer ("^" marker line, then "% Invalid input …"), while a long
// output such as show logging or journalctl can quote the same words from
// history and is not a refusal.
func rejectedLine(out string) string {
	const firstLines = 3
	seen := 0
	for i, l := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		if i == 0 || strings.TrimSpace(l) == "" {
			continue
		}
		if seen++; seen > firstLines {
			break
		}
		low := strings.ToLower(l)
		for _, m := range rejectMarkers {
			if strings.Contains(low, m) {
				return strings.TrimSpace(l)
			}
		}
	}
	return ""
}

// genericMore matches the pager markers vendors actually print — "--More--",
// "---- More ----", "--- more ---", "-- MORE --", "---(more 25%)---" — and
// backs up profiles that declare no MorePrompt of their own.
//
// The pager-disable command differs per OS and is easy to get wrong (NEC IX,
// for one, only accepts "terminal length 0" inside configure mode and answers
// "% terminal -- Invalid command." elsewhere). Without this net, one wrong
// command means every long output hangs until the command timeout and the
// whole device fails — a profile mistake should cost tidiness, not the run.
//
// Matched as the tail of the output only: a marker the device printed
// earlier and scrolled past (quoted in a log line, or already answered)
// is not one waiting now (review 2026-11-07 F-C-5). What follows on the
// marker's line (blanks, escape codes) is allowed. "more" must be the word,
// not the start of one: "--more-uplinks" in an interface description that
// happened to end a read was answered with a space (review 2026-11-23).
const genericMore = `(?i)-{2,}\s*\(?\s*more-*(?:[^a-z0-9\n-][^\n]*)?\s*\z`

// promptMismatchHint names the case where the login worked and the device is
// waiting at a prompt — just not the one this OS type expects.
//
// It happens when the account has a different privilege level than the profile
// assumes (a NEC IX monitor user sits at "%" where an administrator gets "#"),
// or when the device is set to the wrong OS type entirely. Both used to end as
// "waiting for prompt: expect timeout", which describes what the code was
// doing rather than what the device was showing — and the device was showing
// the answer the whole time.
func promptMismatchHint(prof profile.Profile, transcript string) string {
	tail := transcript
	const tailLen = 200
	if len(tail) > tailLen {
		tail = tail[len(tail)-tailLen:]
	}
	m := reIdlePrompt.FindStringSubmatch(tail)
	if m == nil {
		return "" // nothing prompt-shaped at the end: the device is not idle
	}
	want, err := regexp.Compile("(?:" + prof.Prompt + `)[ \t]*\z`)
	if err != nil || want.MatchString(tail) {
		return "" // the profile's own prompt: not a mismatch, some other fault
	}
	return fmt.Sprintf(
		"ログインはできましたが、機器は「%s」を表示していて、OSタイプ「%s」が待つプロンプト「%s」になりません。機器の権限レベル（昇格が必要か）と、機器の編集画面のOSタイプ設定を確認してください",
		m[1], prof.Name, prof.Prompt)
}

// silentDeviceHint names the case where the login timed out because nothing
// at all arrived from the device.
//
// Found on the bench with a console cable that was no longer plugged into
// anything: the port opened fine, so the run reached the login phase and sat
// there for the whole command timeout before ending as "login: waiting for
// prompt: expect timeout" — the same words as a wrong OS type or a refused
// password, none of which apply when the device never said a thing. An empty
// transcript is the evidence; the wording follows the transport, since a
// silent console and a silent network session have different things to check.
func silentDeviceHint(dev *model.Device, transcript string) string {
	if strings.TrimSpace(transcript) != "" {
		return ""
	}
	if dev.Conn == model.ConnSerial {
		return "コンソールから応答がありません。ケーブルの結線・COMポート・ボーレートと、機器の電源を確認してください"
	}
	return "接続はできましたが、機器から何も受信しませんでした。ポート番号と機器の状態を確認してください"
}

// reIdlePrompt matches a device sitting at some prompt, whatever level it is.
var reIdlePrompt = regexp.MustCompile(`([>%$#\]])[ \t]*\z`)

// errAuthRefused is what a device asking for a username again actually means.
const errAuthRefused = "認証に失敗しました。ユーザー名とパスワードを確認してください"

// backAtLogin reports that the device is sitting at its login prompt again.
//
// A refused password is the commonest way a run fails, and it used to surface
// as "login: waiting for \">\": expect timeout" — the profile's next step
// timing out on a prompt that was never going to come. That names the step we
// happened to be on, not the reason, and sends the reader looking at the OS
// profile instead of at the credentials.
//
// Only the tail counts, as it does for the operational prompt: every login
// transcript contains a login prompt near the top, and matching that would
// call any failure an auth failure.
func backAtLogin(transcript string) bool {
	const tailLen = 200
	tail := transcript
	if len(tail) > tailLen {
		tail = tail[len(tail)-tailLen:]
	}
	return reBackAtLogin.MatchString(tail)
}

var reBackAtLogin = regexp.MustCompile(`(?i)(login|username):\s*\z`)

// wrongPortHint names the mistake behind a failed connection when the method
// and the port disagree, so the run view says what to go and check instead of
// leaving a raw timeout or handshake error to be interpreted.
//
// It fires only on evidence, never as a guess on any failure: a Telnet client
// aimed at port 22 reads the SSH identification string the server opens with
// and then waits out the timeout for a login prompt that is never coming, and
// SSH on port 23 cannot complete a handshake at all. Both look like the device
// is at fault. transcript is what the device actually said (empty when the
// dial itself failed).
func wrongPortHint(dev *model.Device, transcript string) string {
	port := dev.EffectivePort()
	switch {
	case dev.Conn == model.ConnTelnet &&
		(strings.HasPrefix(strings.TrimSpace(transcript), "SSH-") || port == 22):
		return fmt.Sprintf(
			"接続方式=Telnet ですが、ポート%dはSSH用です。機器の編集画面でポートを23に直すか、接続方式をSSHに変更してください",
			port)
	case dev.Conn == model.ConnSSH && port == 23:
		return fmt.Sprintf(
			"接続方式=SSH ですが、ポート%dはTelnet用です。機器の編集画面でポートを22に直すか、接続方式をTelnetに変更してください",
			port)
	}
	return ""
}

// promptSettle is how long the prompt must remain the tail of the output
// before the device counts as idle. A single read can end exactly on a prompt
// character that is really mid-line, so re-checking after a beat costs
// milliseconds and keeps the next command out of a device still printing.
const promptSettle = 120 * time.Millisecond

// waitPrompt waits for the operational prompt, advancing through pager prompts.
func (r *Runner) waitPrompt(ctx context.Context, exp *expecter, prof profile.Profile, timeout time.Duration) error {
	return r.waitPromptAnswering(ctx, exp, prof, timeout, nil)
}

// waitPromptAnswering is waitPrompt that also replies to the questions in
// answers (Profile.Answers) when one is the tail of the output.
func (r *Runner) waitPromptAnswering(ctx context.Context, exp *expecter, prof profile.Profile, timeout time.Duration, answers []profile.Step) error {
	// The prompt counts only as the TAIL of what has arrived. Matched anywhere
	// in the stream, a prompt character inside a command's own output ends the
	// wait early: NEC IX's "show processes" prints a "PDEV#" column header, so
	// the run moved on mid-output and typed the next command into a device that
	// was still paging — which ate its first character, turning "show logging"
	// into "how logging".
	return r.waitTailAnswering(ctx, exp, prof, "(?:"+prof.Prompt+")"+tailPad, timeout, answers)
}

// waitTailAnswering waits until tail (a pattern anchored at the end of the
// output) matches, paging and answering the way waitPromptAnswering
// describes.
//
// timeout is how long the device may stay silent: a "show tech" that keeps
// printing for five minutes, or a console at 9600 bps, is not a device
// that stopped answering, and the wait used to run out while the output
// was still arriving (review 2026-11-07 F-A-1). An output that never ends
// is cut at cmdHardLimit (or timeout, when that is longer).
func (r *Runner) waitTailAnswering(ctx context.Context, exp *expecter, prof profile.Profile, tail string, timeout time.Duration, answers []profile.Step) error {
	answered := 0
	more := prof.MorePrompt
	if more == "" {
		more = genericMore
	}
	start := time.Now()
	hard := start.Add(max(timeout, cmdHardLimit))
	// quietSince: when the device last printed — the reply to a nudge
	// (its prompt again, moments after the Enter) aside, or every nudge
	// would stretch the wait by another timeout. pos is how much of the
	// transcript was there at the last look.
	quietSince, pos := start, exp.pos()
	// A device that prints something on its own after the prompt leaves the
	// tail on that line instead: ALAXALA AX logs "… Local authentication
	// succeeded." right after the first "#", and syslog-to-terminal does the
	// same on many others. The device is idle and ready, yet the wait here
	// would run out. So after a second of silence with no pager showing, a
	// bare Enter asks for the prompt again — twice at most, spaced apart, so
	// a device that is genuinely busy is not spammed.
	nudges := 0
	var nudgedAt time.Time
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Silent for timeout (since the command went out, or since the
		// device last printed), or past the hard limit.
		now := time.Now()
		if cur := exp.pos(); cur != pos {
			pos = cur
			if now.Sub(nudgedAt) > nudgeEcho {
				quietSince = now
			}
		}
		if now.After(hard) || now.Sub(quietSince) >= timeout {
			return ErrExpectTimeout
		}
		if exp.Seen(tail) {
			time.Sleep(promptSettle)
			if exp.Seen(tail) {
				exp.Drain() // nothing follows the tail; start the next wait clean
				return nil
			}
			continue
		}
		// A question the profile answers ("Destination filename
		// [startup-config]?"): reply once it has stayed the tail for a beat,
		// then wait on, clean, for whatever comes next.
		if a, ok := pendingAnswer(exp, answers); ok && answered < maxAnswers {
			time.Sleep(promptSettle)
			if a2, ok2 := pendingAnswer(exp, answers); ok2 && a2 == a {
				answered++
				exp.Drain()
				if a.SendRaw != "" {
					_ = exp.SendRaw(a.SendRaw)
				} else {
					_ = exp.Send(a.Send)
				}
				continue
			}
		}
		// Not idle. If a pager is showing, advance it; the short wait doubles
		// as this loop's poll interval. The marker and the last page can land
		// in one read, so re-check first: a space typed at a device that has
		// already returned to its prompt is echoed into the next command line.
		if err := exp.Expect(ctx, more, 150*time.Millisecond); err == nil && !exp.Seen(tail) {
			_ = exp.SendRaw(" ")
			continue
		} else if errors.Is(err, ErrClosed) && !exp.Seen(tail) {
			// The far end hung up: nothing more is coming. Waiting out the
			// timeout here spun the CPU and ended with advice to lengthen it.
			return ErrClosed
		}
		// Not when the device is asking something ("…[]?", "Password:"): an
		// Enter there answers it — and aborts a copy waiting for an address.
		// Nor at a confirmation the profile leaves unanswered ("[confirm]",
		// "[yes/no]", "(y/n)"): removing [confirm] from 確認への自動応答 must
		// mean it is not confirmed — the nudge's Enter used to confirm it anyway.
		if nudges < 2 && exp.Idle() >= promptNudgeAfter && time.Since(nudgedAt) >= promptNudgeAfter && !exp.Seen(reQuestionTail) {
			nudges++
			nudgedAt = time.Now()
			_ = exp.Send("")
		}
	}
}

// cmdHardLimit is the longest one command may run however steadily it
// prints: the ceiling of waitTailAnswering's silence timeout (a var for
// the tests).
var cmdHardLimit = 30 * time.Minute

// nudgeEcho is how long after a nudge Enter the device's reply to it (the
// echoed line break, its prompt again) is not taken for output of the
// command: it says nothing about the command still running.
const nudgeEcho = 500 * time.Millisecond

// pendingAnswer returns the answer whose (quoted) Expect is the tail of
// what has arrived.
//
// An answer that is just Enter means "take the default the device offers";
// a question offering none ("Address or name of remote host []?") is left
// alone — Enter there would only abort the command, so it waits for the
// command timeout like any question without an answer.
func pendingAnswer(exp *expecter, answers []profile.Step) (profile.Step, bool) {
	for _, a := range answers {
		if a.Expect == "" || !exp.Seen("(?:"+a.Expect+")"+tailPad) {
			continue
		}
		if a.Send == "" && a.SendRaw == "" && exp.Seen(`\[\]\?`+tailPad) {
			continue
		}
		return a, true
	}
	return profile.Step{}, false
}

// lastShown is what a failed connection adds to its error: the line the
// device (or jump host) was showing, so a 接続確認 that stops says where —
// at a hop's shell, at "Password:", at a banner — without opening the
// device in manual. Empty when nothing was received, when the run was
// stopped, or when msg already quotes it.
func lastShown(ctx context.Context, exp *expecter, dev *model.Device, msg string) string {
	if exp == nil || ctx.Err() != nil || strings.Contains(msg, "機器の最後の表示") {
		return ""
	}
	// Masked before it is cut: a password across the cut would show its half.
	last := lastLine(RedactSecrets(exp.Transcript(), dev))
	if last == "" {
		return ""
	}
	return fmt.Sprintf("（機器の最後の表示: %q）", last)
}

// reEscape matches terminal escape sequences (colors, cursor moves, title
// and charset switches, DCS / APC / PM / SOS strings), which mean nothing in
// an error message.
var reEscape = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|[\]P_^X][^\x07\x1b]*(?:\x07|\x1b\\)?|[()][0-9A-Za-z]|[=>78])`)

// cleanTerminal is text with its escape sequences (reEscape) and control
// characters (stripControls) out: what an error message may quote.
func cleanTerminal(text string) string {
	return stripControls(reEscape.ReplaceAllString(text, ""))
}

// stripControls drops the control characters of text — C0 but tab and the
// line breaks, DEL, the C1 range (U+0080–U+009F) and any byte that is not
// UTF-8 (an 8-bit CSI, 0x9B, arrives as one). A device's line quoted into
// an error message is written to the terminal window, where xterm would
// act on an 8-bit CSI or a DCS string the way it acts on an ESC sequence —
// clearing the screen under the real error (review 2026-11-01).
func stripControls(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		i += n
		switch {
		case r == utf8.RuneError && n == 1: // not UTF-8: a raw high byte
		case r == '\t' || r == '\r' || r == '\n':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || (0x80 <= r && r <= 0x9f):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// lastLine is the last non-blank line of out, trimmed and cut to 100 runes
// (for an error message), escape sequences and control characters removed.
func lastLine(out string) string {
	out = cleanTerminal(out)
	lines := strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if r := []rune(l); len(r) > 100 {
				l = string(r[:100]) + "…"
			}
			return l
		}
	}
	return ""
}

// reQuestionTail is output ending in a question: no nudge Enter there. The
// forms: "?" / ":" / "[confirm]" (IOS), "[y/n]" / "[yes/no]", "[yes,no]
// (no)" (Junos), "(y or n)" (PAN-OS), "(y/n)? [n]" (NX-OS), "(y,N)" (mkfs).
const reQuestionTail = `(?i)([?:]|\[confirm\]|\[y(es)?[/,]no?\](\s*\((yes|no)\))?|\(y(es)?\s*(/|,|or)\s*no?\)|\[[yn]\])[ \t]*\z`

// promptNudgeAfter is how long the far end must stay silent, with no prompt
// at the tail, before waitPrompt types a bare Enter to get the prompt back.
const promptNudgeAfter = time.Second

// expectAuth waits for a credential prompt and gives up early — the step is
// then skipped, as it is after the full wait — once the device has visibly
// moved past it:
//
//   - the next credential prompt is already on screen (SSH through a jump
//     host asks for no username, only "password:"), or
//   - for any step but the first, the operational prompt is there: at the
//     tail, or anywhere once the device has been silent for a second (ALAXALA
//     AX follows its first "#" with a log line of its own).
//
// The first step gets only the first rule: the buffer still holds the login
// banner then, and banners are full of "#". Each skipped wait was three
// seconds; a jump-host login to an ALAXALA had two of them.
//
// Otherwise the wait is short (authWait) only once the device is idle at
// some line of its own — a prompt the pattern does not name, a question. A
// device whose output ends on a line break, or that has said nothing since
// the last answer, is still working on it: a RADIUS or TACACS+ server takes
// its time over "Password:" (longer still on a failover), and the step
// skipped at three seconds left the password unsent and the prompt, when it
// came, mistaken for a refused enable password. Such a device gets the full
// timeout.
//
// A credential prompt is the line the device is on now — the tail of the
// output — not its words anywhere in it: a login banner saying "password:"
// in a sentence matched the step's wait and the next step's "already
// showing" check, and the password went to the user-name prompt (review
// 2026-11-01). Like the operational prompt, it must stay the tail for a
// beat (promptSettle): a banner line that merely ends in the words has more
// coming.
func (r *Runner) expectAuth(ctx context.Context, exp *expecter, pattern, next, ready string, pastFirst bool, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	giveUp := time.Now().Add(min(timeout, authWait))
	tail := ""
	if ready != "" {
		tail = tailOf(ready)
	}
	pattern = tailOf(pattern)
	if next != "" {
		next = tailOf(next)
	}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ErrExpectTimeout
		}
		err := exp.Expect(ctx, pattern, min(remaining, 100*time.Millisecond))
		if err == nil {
			time.Sleep(promptSettle)
			// What came after the words in the beat is only blanks or
			// escapes ("Password:" then " " in a read of its own, a slow
			// serial line): still the prompt. The match was consumed, so
			// going round again waited out the whole step and the password
			// was never sent (review 2026-11-23).
			if exp.Idle() >= promptSettle || exp.Seen(`\A`+tailPad) {
				return nil
			}
			continue // more came after the words: not the prompt
		}
		if !errors.Is(err, ErrExpectTimeout) {
			return err // context cancelled or closed
		}
		if next != "" && exp.Seen(next) {
			return ErrExpectTimeout
		}
		if time.Now().After(giveUp) && exp.Seen(reIdleLine) && exp.Idle() >= promptSettle {
			return ErrExpectTimeout
		}
		if !pastFirst || tail == "" {
			continue
		}
		if exp.Seen(tail) {
			time.Sleep(promptSettle)
			if exp.Seen(tail) {
				return ErrExpectTimeout
			}
			continue
		}
		if exp.Seen(ready) && exp.Idle() >= promptNudgeAfter {
			return ErrExpectTimeout
		}
	}
}

// authWait is how long an auth step waits for its prompt while the device
// sits idle at some other line (see expectAuth).
const authWait = 3 * time.Second

// reIdleLine is output that ends on a line the device left open — a prompt
// or a question of some kind, not a line break: where a device waits.
const reIdleLine = `\S[ \t]*\z`

// tailOf is pattern p as the tail of the output: the line the device is on
// now, trailing blanks allowed (the rule every prompt is matched by).
func tailOf(p string) string {
	return "(?:" + p + ")" + tailPad
}

// expectOrReady waits for pattern, reporting ready=true instead if the device
// reaches its operational prompt first. Both are polled in short slices so a
// step that will never match costs a fraction of a second rather than the full
// timeout; pattern is checked first each round, so a device that really does
// show it still takes the normal path.
//
// The operational prompt counts only as the tail of the output, settled for
// a beat: matched anywhere, the "#" of a "####" banner line after the login
// skipped the "enable" step, and the login then timed out at ">" with a
// hint about privilege levels (review 2026-11-01).
func (r *Runner) expectOrReady(ctx context.Context, exp *expecter, pattern, ready string, timeout time.Duration) (bool, error) {
	if ready == "" {
		return false, exp.Expect(ctx, pattern, timeout)
	}
	tail := tailOf(ready)
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, ErrExpectTimeout
		}
		err := exp.Expect(ctx, pattern, min(remaining, 300*time.Millisecond))
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, ErrExpectTimeout) {
			return false, err // context cancelled or closed
		}
		if exp.Seen(tail) {
			time.Sleep(promptSettle)
			if exp.Seen(tail) && exp.Idle() >= promptSettle {
				return true, nil
			}
		}
	}
}

// runSteps executes a step list (login / pager / disconnect).
//
// skipCreds is true when the transport itself already authenticated (direct
// SSH): steps sending {user}/{password} are then skipped outright. On every
// transport, auth steps ({user}/{password}/{enable}) whose prompt does not
// appear within a short wait are skipped without error — that is how one
// profile serves devices that ask for none, some, or all of the credentials.
//
// readyPrompt is the operational prompt for a login list (empty elsewhere). A
// non-auth step is abandoned as soon as that prompt is already on screen: the
// privilege-escalation row (wait ">" / send "enable") has no ">" to wait for
// on a device whose account logs straight in privileged, and without this it
// would burn the whole timeout and then fail the login outright.
func (r *Runner) runSteps(ctx context.Context, exp *expecter, steps []profile.Step, vars profile.Vars, timeout time.Duration, skipCreds bool, readyPrompt string) error {
	for i, st := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if skipCreds && st.Credential() {
			continue // transport-level auth already done (direct SSH)
		}
		if st.Expect != "" {
			var (
				ready bool
				err   error
			)
			if st.Auth() {
				// Auth steps wait only while the prompt may still be coming,
				// and give up early once the device has visibly moved past
				// it — see expectAuth.
				next := ""
				if i+1 < len(steps) && steps[i+1].Auth() {
					next = steps[i+1].Expect
				}
				err = r.expectAuth(ctx, exp, st.Expect, next, readyPrompt, i > 0, timeout)
			} else {
				ready, err = r.expectOrReady(ctx, exp, st.Expect, readyPrompt, timeout)
			}
			if err != nil {
				if st.Auth() {
					continue // prompt absent: device skips this question
				}
				return fmt.Errorf("waiting for %q: %w", unquoteMeta(st.Expect), err)
			}
			if ready {
				continue // already operational: this step has nothing to do
			}
		}
		if st.Sends() {
			if st.SendRaw != "" {
				if err := exp.SendRaw(profile.Expand(st.SendRaw, vars)); err != nil {
					return err
				}
			} else {
				// Send (possibly a bare newline when Enter is set).
				if err := exp.Send(profile.Expand(st.Send, vars)); err != nil {
					return err
				}
			}
		}
		if st.DelayMs > 0 {
			time.Sleep(time.Duration(st.DelayMs) * time.Millisecond)
		}
	}
	return nil
}

// unquoteMeta is the text a profile's wait string was before Quote
// (regexp.QuoteMeta): the error names what the user typed, not "\\[y/n\\]".
func unquoteMeta(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(`\.+*?()|[]{}^$`, s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// SecretsOf lists the passwords a transcript of dev must never show: its own,
// its enable password, and its bastions'.
func SecretsOf(dev *model.Device) []string {
	secrets := []string{dev.Password, dev.EnablePassword, dev.KeyPassphrase}
	for _, b := range dev.ActiveBastions() {
		secrets = append(secrets, b.Password, b.KeyPassphrase)
	}
	return secrets
}

// RedactSecrets masks the device's passwords (and its bastions') wherever
// they appear in transcript text — some devices echo input back, and a
// leaked prompt echo must not end up in a plaintext log file. Very short
// passwords are left alone: masking e.g. every "a" would destroy the log.
func RedactSecrets(text string, dev *model.Device) string {
	return RedactAll(text, SecretsOf(dev))
}

// RedactAll is RedactSecrets with the secrets given (a device and its
// other routes: SecretsOf of each).
func RedactAll(text string, secrets []string) string {
	// Longest first: a short secret that is part of a longer one must not
	// be replaced first and leave the longer one's tail in the text.
	secs := append([]string(nil), secrets...)
	sort.SliceStable(secs, func(i, j int) bool { return len(secs[i]) > len(secs[j]) })
	for _, sec := range secs {
		if len(sec) >= 4 {
			text = strings.ReplaceAll(text, sec, "****")
		}
	}
	return text
}

// liveLog is a running device's log: the file claimed for it and the
// stream filling it.
type liveLog struct {
	path   string
	stream *logstore.Stream
}

// tag adds the log's path to the device's progress events.
func (l *liveLog) tag(emit EmitFunc) EmitFunc {
	if emit == nil {
		return nil
	}
	return func(ev Event) {
		ev.LogPath = l.path
		emit(ev)
	}
}

// startLog claims the device's log file and starts its stream. An error
// (the file cannot be created) stops the device before it is connected to.
// Masking follows the setting, as saveLog's RedactSecrets does.
//
// alts are the device's other routes (予備の経路): their jump hosts'
// passwords are masked from the start too, since the log goes on in the
// same file when the device is reached by one of them.
func (r *Runner) startLog(dev *model.Device, s model.Settings, runDir string, now time.Time, stage model.Stage, alts []altDevice) (*liveLog, error) {
	path, err := logstore.Claim(runDir, s.LogNameTemplate, logFields(dev, s, stage), now)
	if err != nil {
		return nil, err
	}
	var secrets []string
	if s.MaskLogSecrets {
		secrets = SecretsOf(dev)
		for i := range alts {
			secrets = append(secrets, SecretsOf(&alts[i].dev)...)
		}
	}
	l := &liveLog{path: path, stream: logstore.NewStream(path, secrets)}
	r.live.Store(path, l.stream)
	return l, nil
}

// safeEmit sends a last event from a recovered panic: an emit that panics
// itself is given up on rather than allowed to end the program.
func safeEmit(emit EmitFunc, ev Event) {
	if emit == nil {
		return
	}
	defer func() { _ = recover() }()
	emit(ev)
}

// logUnwritableMsg is a device stopped before connecting because its log
// cannot be written (the UI translates it).
const logUnwritableMsg = "ログを書き込めないため、機器には接続しませんでした。設定タブの「ログ保存フォルダ」が書き込める場所か（ネットワークドライブの切断・権限・空き容量）、「ログファイル名テンプレート」を確認してください"

// internalErrMsg starts the error of a device stopped by a bug (a recovered
// panic); the panic's own words follow it.
const internalErrMsg = "内部エラーのため、この機器を中止しました"

// transcriptKeep is how much of a device's output a batch keeps in memory
// once its live log holds the whole of it (see expecter.KeepTail), and
// resultKeep how much of that the result carries on: the logs are on disk,
// and a large batch's results stay in memory until the next run.
const (
	transcriptKeep = 32 << 10
	resultKeep     = 8 << 10
)

// resultTranscript is the transcript a result keeps: all of it without a
// live log (saveLog writes it), otherwise only its last resultKeep bytes.
func resultTranscript(exp *expecter, live *liveLog) string {
	t := exp.Transcript()
	if live == nil || len(t) <= resultKeep {
		return t
	}
	cut := len(t) - resultKeep
	for cut < len(t) && !utf8.RuneStart(t[cut]) {
		cut++
	}
	return t[cut:]
}

// checkWritable makes sure dir exists and takes a new file, so a batch whose
// log folder cannot be written stops before it connects to anything.
func checkWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".palaterm-write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	cerr := f.Close()
	_ = os.Remove(name)
	return cerr
}

// finishLog closes the device's live log (or, without one, writes the
// transcript the old way). A file nothing was written to is removed: a
// device that never answered leaves no empty log, as before.
func (r *Runner) finishLog(res *DeviceResult, l *liveLog, dev *model.Device, s model.Settings, runDir string, now time.Time, stage model.Stage) {
	if l == nil {
		r.saveLog(res, dev, s, runDir, now, stage)
		return
	}
	r.live.Delete(l.path)
	p, err := l.stream.Close()
	if err != nil {
		msg := "ログを保存できませんでした: " + err.Error()
		if res.Error == "" {
			res.Error = msg
		} else {
			res.Error += "／" + msg
		}
	}
	if p == "" {
		_ = os.Remove(l.path)
		return
	}
	res.LogPath = p
}

func logFields(dev *model.Device, s model.Settings, stage model.Stage) logstore.Fields {
	return logstore.Fields{
		Host: dev.Name, IP: dev.Host, OS: dev.OSType, Group: dev.Group, Site: dev.Site, Role: dev.Role, Stage: string(stage), Tokens: s.StageTokens(),
	}
}

func (r *Runner) saveLog(res *DeviceResult, dev *model.Device, s model.Settings, runDir string, now time.Time, stage model.Stage) {
	if res.Transcript == "" {
		return
	}
	text := res.Transcript
	if s.MaskLogSecrets {
		text = RedactSecrets(text, dev)
	}
	path, err := logstore.Write(runDir, s.LogNameTemplate, logFields(dev, s, stage), text, now)
	if err != nil {
		// A run whose log could not be written (disk full, a file locked by
		// another program, a template producing a bad name) did not do its
		// job: say so instead of showing 完了 with nothing behind it.
		msg := "ログを保存できませんでした: " + err.Error()
		if res.Error == "" {
			res.Error = msg
		} else {
			res.Error += "／" + msg
		}
		return
	}
	res.LogPath = path
}

// DryRunOKMsg is the completion message of a device that passed a dry run
// (the UI translates it).
const DryRunOKMsg = "接続・ログイン OK（コマンドは送っていません）"

// RunBatch runs all enabled devices, bounded by Settings.MaxParallel.
func (r *Runner) RunBatch(ctx context.Context, inv *model.Inventory, emit EmitFunc) []DeviceResult {
	res, _ := r.RunBatchOpts(ctx, inv, Options{}, emit)
	return res
}

// RunBatchOpts is RunBatch with per-run options. It also returns the run
// folder the logs went to ("" for a dry run, which writes nothing).
func (r *Runner) RunBatchOpts(ctx context.Context, inv *model.Inventory, opts Options, emit EmitFunc) ([]DeviceResult, string) {
	now := time.Now()
	sets := indexSets(inv.CommandSets)

	var targets []*model.Device
	for i := range inv.Devices {
		if inv.Devices[i].Enabled {
			d := inv.Devices[i]
			targets = append(targets, &d)
			r.emit(emit, d.Name, PhaseQueued, "")
		}
	}

	if len(targets) == 0 {
		return nil, "" // nothing to run: no folder either (it showed in 実行履歴 as a run of no devices)
	}
	limit := inv.Settings.MaxParallel
	if limit <= 0 {
		limit = len(targets)
	}
	// A real run claims its folder now (created, so a concurrent run or
	// terminal cannot take the same name); a dry run writes nothing and
	// needs none.
	runDir := ""
	switch {
	case opts.DryRun:
	case opts.Dir != "":
		runDir = opts.Dir
		_ = os.MkdirAll(runDir, 0o755) // a failure shows as each device's log error
	default:
		runDir = logstore.ClaimRunDir(inv.Settings.LogDir, inv.Settings.LogDirTemplate, opts.Group, string(opts.Stage), inv.Settings.StageTokens(), now)
	}
	results := make([]DeviceResult, len(targets))
	// A log folder that cannot be written fails the batch here, before any
	// device is connected to (see logUnwritableMsg): the folder is the same
	// for every device, so is the answer.
	if !opts.DryRun {
		if err := checkWritable(runDir); err != nil {
			_ = os.Remove(runDir) // the folder just claimed, if it is empty
			msg := fmt.Sprintf("%s（%v）", logUnwritableMsg, err)
			for i, d := range targets {
				results[i] = DeviceResult{Device: d.Name, Error: msg}
				r.emit(emit, d.Name, PhaseError, msg)
			}
			return results, ""
		}
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	ports := serialLocks(targets)
	// The devices' other routes (予備の経路) count for the gates too: a
	// backup router that several devices fall back to at once.
	alts := map[*model.Device][]altDevice{}
	gated := append([]*model.Device(nil), targets...)
	if !opts.NoAltRoutes {
		for _, d := range targets {
			a := altDevices(inv, d)
			alts[d] = a
			for i := range a {
				gated = append(gated, &a[i].dev)
			}
		}
	}
	gates := hopGates(gated)
	for _, a := range alts {
		for i := range a {
			a[i].gate = gates[hopGateKey(&a[i].dev)]
		}
	}
	r.devMu.Lock()
	r.devStop = map[string]bool{}
	r.devMu.Unlock()
	defer func() {
		r.devMu.Lock()
		r.devStop = nil
		r.devMu.Unlock()
	}()

	for i, dev := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, d *model.Device) {
			defer wg.Done()
			defer func() { <-sem }()
			// runDevice recovers its own panics; this covers the rest of the
			// device's turn, so no bug here ends the program.
			defer func() {
				if p := recover(); p != nil {
					r.notePanic("RunBatch "+d.Name, p)
					msg := fmt.Sprintf("%s: %v", internalErrMsg, p)
					results[idx] = DeviceResult{Device: d.Name, Error: msg}
					safeEmit(emit, Event{Device: d.Name, Phase: PhaseError, Message: msg})
				}
			}()
			// Two devices on one COM port (a console server's ports typed
			// alike, a cable moved between devices) go one after the other:
			// opened together, the second read as "in use by another
			// program" (review 2026-11-07 F-A-6).
			if m := ports[serialPortKey(d)]; m != nil {
				if !m.TryLock() {
					r.emit(emit, d.Name, PhaseQueued, fmt.Sprintf("同じ COM ポート（%s）の機器が終わるのを待っています", d.SerialPort))
					m.Lock()
				}
				defer m.Unlock()
			}
			// A device whose turn comes after 中止 is reported as never run,
			// not as an error: nothing was attempted against it.
			if ctx.Err() != nil {
				results[idx] = DeviceResult{Device: d.Name, Canceled: true, Error: CanceledNotRunMsg}
				r.emit(emit, d.Name, PhaseCanceled, CanceledNotRunMsg)
				return
			}
			dctx, release, stopped := r.claimDevice(ctx, d.Name)
			defer release()
			if stopped {
				results[idx] = DeviceResult{Device: d.Name, Canceled: true, Error: CanceledNotRunMsg}
				r.emit(emit, d.Name, PhaseCanceled, CanceledNotRunMsg)
				return
			}
			var set *model.CommandSet
			if cs, ok := sets[d.CommandSet]; ok {
				set = cs
			}
			if ds, ok := opts.DeviceSets[d.Name]; ok {
				set = ds
			} else if set != nil && !opts.DryRun && model.HasFill(set.Commands) {
				results[idx] = DeviceResult{Device: d.Name, Error: FillMissingMsg}
				r.emit(emit, d.Name, PhaseError, FillMissingMsg)
				return
			}
			dopts := opts
			dopts.gate = gates[hopGateKey(d)]
			dopts.alts = alts[d]
			res := r.runDevice(dctx, d, set, inv.Settings, runDir, now, emit, dopts)
			// A set the device names that no longer exists (renamed or
			// deleted elsewhere): the login went through and nothing was
			// sent — said, not passed as a run (review 2026-11-07 F-B-3).
			if set == nil && d.CommandSet != "" && !opts.DryRun && res.Success {
				res.Warnings = append(res.Warnings, fmt.Sprintf("コマンドセット「%s」が見つからないためログインのみ", d.CommandSet))
			}
			if res.Canceled && ctx.Err() == nil {
				// Stopped alone: say so, the batch's 中止 was not pressed.
				res.Error = CanceledDeviceMsg
				if emit != nil {
					emit(Event{Device: d.Name, Phase: PhaseCanceled, Message: res.Error, LogPath: res.LogPath})
				}
			}
			results[idx] = res
		}(i, dev)
	}
	wg.Wait()
	if opts.DryRun {
		return results, ""
	}
	return results, runDir
}

func indexSets(sets []model.CommandSet) map[string]*model.CommandSet {
	m := make(map[string]*model.CommandSet, len(sets))
	for i := range sets {
		m[sets[i].Name] = &sets[i]
	}
	return m
}

func setName(s *model.CommandSet) string {
	if s == nil {
		return "（コマンドなし）"
	}
	return s.Name
}

// serialPortKey is the COM port a serial device opens ("" for the rest),
// case folded: "com3" and "COM3" are one port.
func serialPortKey(d *model.Device) string {
	if d.Conn != model.ConnSerial {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(d.SerialPort))
}

// serialLocks is one lock per COM port that two or more of the targets
// open: those devices run one after the other (see RunBatchOpts). A port
// one device opens, or an auto-detected one (""), needs none.
func serialLocks(targets []*model.Device) map[string]*sync.Mutex {
	n := map[string]int{}
	for _, d := range targets {
		if k := serialPortKey(d); k != "" {
			n[k]++
		}
	}
	out := map[string]*sync.Mutex{}
	for k, c := range n {
		if c > 1 {
			out[k] = &sync.Mutex{}
		}
	}
	return out
}

func pauseFor(cmd model.Command, conn model.ConnMethod) int {
	if conn == model.ConnSerial {
		return cmd.SerialSec
	}
	return cmd.PauseSec
}

package runner

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kojio145/palaterm/internal/session"
)

// ErrExpectTimeout means the pattern was not seen before the deadline.
var ErrExpectTimeout = errors.New("expect timeout")

// ErrClosed means the session ended before the pattern was seen: nothing
// more is coming, so waiting out the timeout would only spin — and a
// timeout's advice (タイムアウトを延ばす) would send the user the wrong way.
var ErrClosed = errors.New("機器との接続が切れました")

// Expecter is the handle callers outside this package hold on a session
// returned by Connect or Open: something to pass back into StartInteractive
// or Close, nothing more.
type Expecter = expecter

// expecter reads a session in the background, mirrors everything into a
// transcript, and lets callers wait for regexps against the live output.
type expecter struct {
	sess session.Session

	mu         sync.Mutex
	buf        strings.Builder // accumulated output since last match
	transcript strings.Builder // session log (only its tail once keepTail is set)
	closed     bool

	// keepTail, when set, bounds the transcript to about its last keepTail
	// bytes: a batch device whose live log keeps the full output need not
	// also hold hours of "show tech" in memory. dropped counts the bytes cut
	// from the front, so Mark/Since offsets stay absolute; head keeps the
	// first headKeep bytes after the latest Mark (a command's echo and the
	// device's first answer, which rejectedLine reads).
	keepTail int
	dropped  int
	headMark int
	head     strings.Builder
	readErr  error

	rawSink func([]byte) // when set, incoming bytes are forwarded here (interactive mode)
	tee     func([]byte) // when set, also gets every byte the transcript gets (a batch device's live log)
	onClose func()       // called once when the read loop ends (session closed)

	// The watch for the jump host's shell coming back (jumpback.go):
	// the prompt line of the jump host the device was reached from, the
	// latest output, whether it ended there, and who is told.
	jumpPrompt string
	jumpTail   string
	jumpBack   bool
	jumpFn     func()
	// The same watch on a session reached without jump hosts (a serial
	// console above all): the device's login prompt coming back (loginWatch,
	// see loggedOutAtLogin), told once the output has paused (loginSeq).
	loginWatch bool
	loginSeq   uint64

	lastData time.Time // when the last byte arrived (creation time until then)

	// eol ends a line sent to this transport. CRLF for Telnet; CR for SSH and
	// console, which reads CR and LF as two separate Enters.
	eol string

	// missPat / missLen: the pattern Expect last failed to find, and how much
	// of buf it had searched. The same pattern is polled every 100–150 ms
	// while a long output is awaited, and each poll used to run it over the
	// whole unconsumed output again (review 2026-11-01).
	missPat string
	missLen int

	// jumpCmd is the program words of the jump command last typed on a hop
	// (jumpToKey): what a hop's "command not found" must name to be the
	// jump failing (see jumpFailLine).
	jumpCmd string
	// hopHeadSSH / hopMark / hopMarked: see setHopHead, setHopMark.
	hopHeadSSH bool
	hopMark    int
	hopMarked  bool
	// hopsDone: the last jump host is passed (setHopsDone).
	hopsDone bool
	// jumped: a jump command was typed (setJumpTyped), the last one at jumpAt.
	jumped bool
	jumpAt int
	// jumpTime: when that jump command was typed.
	jumpTime time.Time
	// hostKeyUntil, until that time, has Expect answer the host-key
	// question of a hop's ssh that came too late for jumpToKey to see (see
	// watchHostKey). Zero: not watched.
	hostKeyUntil time.Time

	newData chan struct{}
}

func newExpecter(sess session.Session) *expecter {
	return newExpecterTee(sess, nil)
}

// newExpecterTee is newExpecter with tee set before the first read, so the
// copy misses nothing. tee is called from the read loop, in order.
func newExpecterTee(sess session.Session, tee func([]byte)) *expecter {
	e := &expecter{sess: sess, newData: make(chan struct{}, 1), eol: "\r\n", lastData: time.Now(), tee: tee}
	if le, ok := sess.(session.LineEnder); ok {
		e.eol = le.LineEnding()
	}
	go e.readLoop()
	return e
}

func (e *expecter) readLoop() {
	// A panic here (in a tee or a sink) would take the whole program down,
	// every other device and terminal with it: it ends this session instead,
	// which the waits then report as a closed connection and the terminal
	// window hears of through onClose, as it does of any other end.
	defer func() {
		if p := recover(); p != nil {
			oc := e.end(fmt.Errorf("内部エラー: %v", p))
			_ = e.sess.Close()
			if oc != nil {
				oc()
			}
		}
	}()
	tmp := make([]byte, 4096)
	for {
		n, err := e.sess.Read(tmp)
		if n > 0 {
			e.mu.Lock()
			e.lastData = time.Now()
			sink := e.rawSink
			if sink == nil {
				e.buf.Write(tmp[:n])
				e.trimBuf()
				e.record(tmp[:n])
			}
			e.mu.Unlock()
			if sink == nil && e.tee != nil {
				e.tee(tmp[:n])
			}
			if sink != nil {
				// Interactive mode: forward bytes straight to the UI terminal.
				chunk := make([]byte, n)
				copy(chunk, tmp[:n])
				sink(chunk)
				e.watchJump(chunk)
			} else {
				select {
				case e.newData <- struct{}{}:
				default:
				}
			}
		}
		if err != nil {
			if oc := e.end(err); oc != nil {
				oc()
			}
			return
		}
	}
}

// end marks the session over (nothing more will arrive), wakes the waits,
// and hands back the onClose to call — nil when none is set yet, in which
// case setOnClose calls it on arrival.
func (e *expecter) end(err error) func() {
	e.mu.Lock()
	e.closed = true
	e.readErr = err
	oc := e.onClose
	e.mu.Unlock()
	select {
	case e.newData <- struct{}{}:
	default:
	}
	return oc
}

// setOnClose registers fn to be called once when the read loop ends. On a
// session that has already ended it is called here, at once: the terminal
// window taking over a login that failed after the device hung up (three
// wrong passwords and the far end drops the line) otherwise never heard
// term:closed, and sat at "connected" with its log left open.
func (e *expecter) setOnClose(fn func()) {
	e.mu.Lock()
	e.onClose = fn
	closed := e.closed
	e.mu.Unlock()
	if closed && fn != nil {
		fn()
	}
}

// reCache holds every pattern compiled so far, by its text: Expect and Seen
// are polled dozens of times a second per device while a long output is
// awaited, each poll on the same few patterns.
var reCache sync.Map

func compilePattern(pattern string) (*regexp.Regexp, error) {
	if re, ok := reCache.Load(pattern); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	reCache.Store(pattern, re)
	return re, nil
}

// bufKeep is how much unconsumed output buf holds at most (its tail): a
// command's output is only ever examined at its tail (the prompt, a pager
// marker, a question) while the transcript keeps the whole of it, so there
// is no reason for buf to grow with a 10 MB "show tech". The cut waits
// until twice bufKeep, like the transcript's (record).
const bufKeep = 64 << 10

// missOverlap is how far back of a failed search Expect looks again: a
// match that straddles the old end (half a pager marker, then the rest)
// must still be found. Longer than any pattern Expect is given.
const missOverlap = 1 << 10

// trimBuf cuts buf to its tail once it is past twice bufKeep (caller holds
// mu). What Expect searched already is kept in step (missLen).
func (e *expecter) trimBuf() {
	if e.buf.Len() <= 2*bufKeep {
		return
	}
	s := e.buf.String()
	cut := len(s) - bufKeep
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	e.buf.Reset()
	e.buf.WriteString(s[cut:])
	e.missLen = max(0, e.missLen-cut)
}

// Expect waits until pattern matches the accumulated output or the timeout
// elapses. On match, the buffer is consumed up to and including the match so
// the next Expect starts fresh.
func (e *expecter) Expect(ctx context.Context, pattern string, timeout time.Duration) error {
	re, err := compilePattern(pattern)
	if err != nil {
		return err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		e.mu.Lock()
		cur := e.buf.String()
		// The same pattern again: what it missed last time it misses still,
		// so search only what arrived since (less an overlap).
		from := 0
		if pattern == e.missPat && e.missLen > missOverlap && e.missLen <= len(cur) {
			from = e.missLen - missOverlap
			for from > 0 && !utf8.RuneStart(cur[from]) {
				from--
			}
		}
		if loc := re.FindStringIndex(cur[from:]); loc != nil {
			remaining := cur[from+loc[1]:]
			e.buf.Reset()
			e.buf.WriteString(remaining)
			e.missPat, e.missLen = "", 0
			e.mu.Unlock()
			return nil
		}
		e.missPat, e.missLen = pattern, len(cur)
		yes := e.lateHostKey(cur)
		closed := e.closed
		e.mu.Unlock()

		if yes {
			_ = e.Send("yes")
			continue
		}
		if closed {
			return ErrClosed
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return ErrExpectTimeout
		case <-e.newData:
		}
	}
}

// reLateHostKey is OpenSSH's host-key question as the line the output is on
// now ("Are you sure you want to continue connecting (yes/no/[fingerprint])? ").
var reLateHostKey = regexp.MustCompile(`(?i)continue connecting \(yes/no[^\r\n]*\z`)

// watchHostKey has Expect answer "yes", once and until the given time, to
// the host-key question of a jump host's ssh (reLateHostKey). jumpToKey
// answers the question for the first moments after the jump command; a far
// end slow over its key exchange asks later, when the login steps are
// already waiting for its login prompt, and the question went unanswered
// until the login ran out of time (review 2026-12-10 A-2). The answer is
// given from inside the wait that reads the output then — whichever it is,
// a hop's login or the OS profile's steps — so no second reader takes
// output from it, and a wait that sees no such question runs as it always
// has. The question is dropped from the unconsumed output, as jumpToKey
// drops it. The zero time ends the watch.
func (e *expecter) watchHostKey(until time.Time) {
	e.mu.Lock()
	e.hostKeyUntil = until
	e.mu.Unlock()
}

// lateHostKey reports that cur, the unconsumed output, ends on the watched
// host-key question, and ends the watch (caller holds mu).
func (e *expecter) lateHostKey(cur string) bool {
	if e.hostKeyUntil.IsZero() {
		return false
	}
	if time.Now().After(e.hostKeyUntil) {
		e.hostKeyUntil = time.Time{}
		return false
	}
	if len(cur) > 512 {
		cur = cur[len(cur)-512:]
	}
	if !reLateHostKey.MatchString(cur) {
		return false
	}
	e.hostKeyUntil = time.Time{}
	e.buf.Reset()
	e.missPat, e.missLen = "", 0
	return true
}

// setJumpTyped notes the jump command typed on a hop, by its words that
// may name a program (without their directories, space separated): the
// first word alone missed "TERM=vt100 hopssh ops@jump1", whose "hopssh:
// command not found" then passed for a line of the far end (diff review
// 2026-12-10). Options, VAR=value, user@host and numbers name none.
func (e *expecter) setJumpTyped(cmd string) {
	var words []string
	for _, f := range strings.Fields(cmd) {
		f = f[strings.LastIndexAny(f, `/\`)+1:]
		if f == "" || strings.ContainsAny(f, "=@{}") || !unicode.IsLetter([]rune(f)[0]) {
			continue
		}
		words = append(words, f)
	}
	e.mu.Lock()
	e.jumpAt, e.jumped = e.dropped+e.transcript.Len(), true
	e.jumpTime = time.Now()
	e.jumpCmd = strings.Join(words, " ")
	e.mu.Unlock()
}

// jumpTyped is the words of the jump command last typed that may name a
// program, space separated ("" for none).
func (e *expecter) jumpTyped() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.jumpCmd
}

// Pending returns the output not yet consumed by an Expect (or a Drain).
func (e *expecter) Pending() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.buf.String()
}

// Closed reports whether the session has ended (nothing more will arrive).
func (e *expecter) Closed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

// headKeep is how much of a command's output Since still has after the
// transcript's front was cut: the echo and the first lines of the answer.
const headKeep = 4 << 10

// record appends b to the transcript (caller holds mu), cutting it back to
// its tail when keepTail is set. The cut waits until the transcript is twice
// keepTail, so the copy happens once per keepTail bytes, not on every read.
func (e *expecter) record(b []byte) {
	if e.keepTail > 0 {
		if room := headKeep - e.head.Len(); room > 0 {
			if len(b) < room {
				room = len(b)
			}
			e.head.Write(b[:room])
		}
	}
	e.transcript.Write(b)
	if e.keepTail <= 0 || e.transcript.Len() <= 2*e.keepTail {
		return
	}
	s := e.transcript.String()
	cut := len(s) - e.keepTail
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	e.transcript.Reset()
	e.transcript.WriteString(s[cut:])
	e.dropped += cut
}

// KeepTail bounds the transcript to about its last n bytes from now on (see
// keepTail). Mark and Since keep working across the cuts.
func (e *expecter) KeepTail(n int) {
	e.mu.Lock()
	e.keepTail = n
	e.mu.Unlock()
}

// Mark is the transcript's current end, for Since: what arrives from here on
// is, say, one command's output.
func (e *expecter) Mark() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.headMark = e.dropped + e.transcript.Len()
	e.head.Reset()
	return e.headMark
}

// setHopHead notes, before the jump hosts are walked, whether the first
// one was logged into by the transport (SSH) — its login cannot be what
// fails from here on.
func (e *expecter) setHopHead(ssh bool) {
	e.mu.Lock()
	e.hopHeadSSH, e.hopMarked, e.hopsDone, e.jumped = ssh, false, false, false
	e.mu.Unlock()
}

// setHopMark notes that the first jump host's shell is reached: what comes
// after it is the jumps (hopClean).
func (e *expecter) setHopMark() {
	e.mu.Lock()
	e.hopMark, e.hopMarked = e.dropped+e.transcript.Len(), true
	e.mu.Unlock()
}

// setHopsDone notes that every jump host let this session in: what fails
// from here on is the device, not a jump host that was full.
func (e *expecter) setHopsDone() {
	e.mu.Lock()
	e.hopsDone = true
	e.mu.Unlock()
}

// askedSinceJump reports that, since the last jump command was typed, a
// login, password or passphrase prompt (or a refusal of one) has shown: the
// jump reached a host — the next jump host or the device — whatever became
// of the login there.
func (e *expecter) askedSinceJump() bool {
	e.mu.Lock()
	jumped, at := e.jumped, e.jumpAt
	e.mu.Unlock()
	return jumped && reCredAsked.MatchString(e.Since(at))
}

// jumpUnanswered reports that the jump command last typed has had no
// answer: nothing has arrived since it but its own echo and the hop still
// trying (see jumpUnanswered below). A credential asked for is an answer
// whatever line it stands on: on a hop that does not echo, the first line
// "ops@192.0.2.1's password:" has the command's word in it.
func (e *expecter) jumpUnanswered() bool {
	e.mu.Lock()
	jumped, at, cmd := e.jumped, e.jumpAt, e.jumpCmd
	e.mu.Unlock()
	if !jumped {
		return false
	}
	text := e.Since(at)
	return !reCredAsked.MatchString(text) && jumpUnanswered(text, cmd)
}

// jumpAge is how long ago the jump command last typed was typed.
func (e *expecter) jumpAge() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return time.Since(e.jumpTime)
}

// reTrying is a hop's telnet saying it is on its way and no more — Linux
// "Trying 192.0.2.1...", Cisco IOS "Trying 192.0.2.1 ... " (which adds
// "Open" on that line once connected: not this).
var reTrying = regexp.MustCompile(`(?i)^trying\b.*\.\.\.$`)

// jumpUnanswered reports that text, what arrived since a jump command was
// typed, holds nothing of the far end: the command's echo (a first line
// with one of typed, the command's program words) and the hop's "Trying"
// lines only.
func jumpUnanswered(text, typed string) bool {
	first := true
	for _, line := range strings.FieldsFunc(cleanTerminal(text), func(r rune) bool { return r == '\r' || r == '\n' }) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		echo := false
		if first {
			for _, w := range strings.Fields(typed) {
				echo = echo || strings.Contains(line, w)
			}
		}
		first = false
		if !echo && !reTrying.MatchString(line) {
			return false
		}
	}
	return true
}

// pastHops reports that the jump to the device itself was begun.
func (e *expecter) pastHops() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.hopsDone
}

// reCredAsked is a credential asked for or turned down, anywhere in the
// output of the jumps.
var reCredAsked = regexp.MustCompile(`(?i)login:|username:|password|passphrase|permission denied|authentication fail|access denied|login incorrect|login invalid`)

// hopClean reports that no credential was asked for — so none sent, none
// refused — on the way through the jump hosts so far: before the first
// hop's shell that is so when the transport logged in (SSH); after it,
// when no login, password or passphrase prompt has shown since.
func (e *expecter) hopClean() bool {
	e.mu.Lock()
	marked, mark, ssh := e.hopMarked, e.hopMark, e.hopHeadSSH
	e.mu.Unlock()
	if !marked {
		return ssh
	}
	return !reCredAsked.MatchString(e.Since(mark))
}

// pos is how much output has arrived so far (an absolute offset, as
// Mark's), without Mark's side effect on head: a wait polling for new data.
func (e *expecter) pos() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dropped + e.transcript.Len()
}

// Since returns the output that arrived after mark. When the transcript's
// front has been cut since (KeepTail), it is the start of that output (its
// first headKeep bytes) and the kept tail, joined by a line holding "…".
func (e *expecter) Since(mark int) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.transcript.String()
	if off := mark - e.dropped; off >= 0 {
		if off > len(s) {
			return ""
		}
		return s[off:]
	}
	if mark == e.headMark && e.head.Len() > 0 {
		return e.head.String() + "\n…\n" + s
	}
	return s
}

// seenTail is how much of the unconsumed output a pattern anchored at its
// end (`\z`) is matched against: the prompt, a pager marker or a question
// is on the last line, not 5 MB back.
const seenTail = 8 << 10

// Seen reports whether pattern is currently present in the unconsumed output,
// without consuming it. It lets a caller notice that the device is already at
// its operational prompt while it is still waiting for some other pattern.
// A pattern anchored at the end of the output is matched against the tail
// of it only (seenTail).
func (e *expecter) Seen(pattern string) bool {
	re, err := compilePattern(pattern)
	if err != nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	cur := e.buf.String()
	if strings.HasSuffix(pattern, `\z`) && len(cur) > seenTail {
		cut := len(cur) - seenTail
		for cut < len(cur) && !utf8.RuneStart(cur[cut]) {
			cut++
		}
		cur = cur[cut:]
	}
	return re.MatchString(cur)
}

// Drain discards any pending unmatched output, so the next Expect only sees
// data that arrives afterward. The full transcript is unaffected. This clears
// stale prompts left by prior commands before a new command is sent.
func (e *expecter) Drain() {
	e.mu.Lock()
	e.buf.Reset()
	e.missPat, e.missLen = "", 0
	e.mu.Unlock()
}

// Idle reports how long the far end has been silent.
func (e *expecter) Idle() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return time.Since(e.lastData)
}

// Send writes s followed by this transport's line ending.
func (e *expecter) Send(s string) error {
	_, err := e.sess.Write([]byte(s + e.eol))
	return err
}

// SendRaw writes bytes verbatim (for control characters).
func (e *expecter) SendRaw(s string) error {
	_, err := e.sess.Write([]byte(s))
	return err
}

// StartRaw switches the expecter into interactive pass-through mode: the login
// transcript captured so far is flushed to sink (so the terminal opens showing
// the login banner and current prompt), and every subsequent byte is forwarded
// to sink instead of being buffered for Expect.
//
// The transcript reaches sink with mu still held: the read loop, which
// takes the sink under mu, cannot forward a newer chunk ahead of it (the
// screen and the log had the two once the wrong way round, review
// 2026-12-04 B). The sinks (the terminal window's log and screen) never
// call back into the expecter.
func (e *expecter) StartRaw(sink func([]byte)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	pending := e.transcript.String()
	e.buf.Reset()
	e.rawSink = sink
	if pending != "" {
		sink([]byte(pending))
	}
}

// StartRawShown is StartRaw for a session whose output so far is already on
// screen (streamed by a tee while the login ran): that part goes to logged
// only, everything after it to sink. Taken and switched in one step, so no
// byte is shown twice or lost in between.
// As in StartRaw, logged gets that part with mu held, ahead of any newer
// chunk the read loop hands sink.
func (e *expecter) StartRawShown(sink, logged func([]byte)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	pending := e.transcript.String()
	e.dropped += len(pending)
	e.transcript.Reset()
	e.buf.Reset()
	e.rawSink = sink
	if pending != "" && logged != nil {
		logged([]byte(pending))
	}
}

// Transcript returns the full captured output so far.
func (e *expecter) Transcript() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.transcript.String()
}

// TakeTranscript returns the captured output so far and forgets it, in one
// step, so nothing arriving in between is lost. The interactive terminal
// uses it when a failed automatic login is handed over to the user: the
// transcript was already shown on screen with the error, so StartRaw must
// not replay it there — but it still belongs in the session log, which the
// caller writes from the returned string.
func (e *expecter) TakeTranscript() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.transcript.String()
	e.dropped += len(s)
	e.transcript.Reset()
	return s
}

func (e *expecter) Close() error {
	return e.sess.Close()
}

// Transport names the open transport when it can describe itself (a serial
// session: "COM3 @ 9600"); "" otherwise.
func (e *expecter) Transport() string {
	if d, ok := e.sess.(session.Describer); ok {
		return d.Describe()
	}
	return ""
}

// Break sends a serial break when the transport is a serial line.
func (e *expecter) Break() error {
	if b, ok := e.sess.(session.Breaker); ok {
		return b.SendBreak()
	}
	return fmt.Errorf("ブレーク信号はシリアル接続でのみ送れます")
}

// Resize forwards a terminal resize to the underlying session if it supports
// one (SSH); otherwise it is a no-op.
func (e *expecter) Resize(cols, rows int) error {
	if r, ok := e.sess.(session.Resizer); ok {
		return r.Resize(cols, rows)
	}
	return nil
}

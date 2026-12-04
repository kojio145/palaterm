package runner

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// A terminal window logged in through jump hosts (by commands typed on
// them, not a tunnel) holds the line to the first jump host. When the device
// ends its session — its idle timeout, or exit — the line stays up on the
// last jump host's shell, so nothing tells the window the device is gone:
// it went on reading 接続済み with no 再接続 button (user report
// 2026-11-21). The window watches for the jump host's shell coming back:
//
//   - the last jump host's prompt line as the line the screen is on now,
//     when that prompt names something ("[ops@jump1 ~]$"): the device's
//     prompt was checked to differ from it at the login (landing.check);
//   - for a bare prompt ("$ ", "# "), which any host may show, the jump
//     host's own words for the session that ended as well ("Connection to
//     192.0.2.10 closed.", telnet's "Connection closed by foreign host.").

// reHopClosed is a jump host's line for a session to the next host that
// ended (OpenSSH, Linux telnet, a router's "[Connection to x closed by
// foreign host]"), at the start of a line.
var reHopClosed = regexp.MustCompile(`(?im)^[ \t\[]*connection (?:to \S+ )?closed\b`)

// jumpTailMax is how much of the latest output the watch keeps: enough for
// the closing line and the prompt after it.
const jumpTailMax = 1024

// backAtJump reports that tail, the latest output, ends on the shell of the
// jump host whose prompt line is prompt.
func backAtJump(tail, prompt string) bool {
	if prompt == "" {
		return false
	}
	line := currentLine(tail)
	if line == "" {
		return false
	}
	text := reEscape.ReplaceAllString(tail, "")
	if i := strings.LastIndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	if distinctPrompt(prompt) {
		if line == prompt {
			return true
		}
		// The same jump host's shell with its prompt changed since the
		// login ("cd /tmp": "[ops@jump1 tmp]$", "sudo -i": "[root@jump1 ~]#"),
		// once the session to the device has ended: its closing line is
		// asked for, as for a bare prompt (second final review 2026-12-04
		// A-1).
		return sameJumpHost(line, prompt) && rePromptEnd.MatchString(line) && reHopClosed.MatchString(text)
	}
	if line != prompt {
		return false
	}
	return reHopClosed.MatchString(text)
}

// rePromptEnd is the last character of a shell's or device's prompt line
// ("lab-sw1#", "lab-sw1>", "[ops@srv1 ~]$", "ops@host>", "[~lab]",
// a csh's "%"). A line the output rests on that does not end in one is a
// question (Username:, Password:, [sudo] password for ops:) or a log line
// that came between, not a place someone logged in to.
var rePromptEnd = regexp.MustCompile(`[#>$%\]]$`)

// reLoginTyped is a login name asked for, with what is typed so far
// ("Username: op", "lab1 login: ops"); rePassAsked a password or passphrase
// asked for (not echoed: the line ends on the question).
var (
	reLoginTyped = regexp.MustCompile(`(?i)(?:^|\s)(?:login|username|user name)\s*:\s*\S*$`)
	rePassAsked  = regexp.MustCompile(`(?i)(?:password|passcode|passphrase|パスワード)[^#>$%\]]*[:：]$`)
)

// atLoginStep reports that line, the line the output rests on, is a login
// still under way (a name or a password asked for).
func atLoginStep(line string) bool {
	if reLoginTyped.MatchString(line) && !reLastLogin.MatchString(line) {
		return true
	}
	return rePassAsked.MatchString(line) || rePressReturn.MatchString(line)
}

// reJumpUserHost finds "user@host" in a prompt line; reLeadHost a prompt's
// leading host name ("jump1#", "[jump1 ~]$", "jump1:~$").
var (
	reJumpUserHost = regexp.MustCompile(`[\w.-]+@([\w.-]+)`)
	reLeadHost     = regexp.MustCompile(`^\[?([A-Za-z0-9][\w.-]*)`)
)

// sameJumpHost reports that line is a prompt of the host whose prompt line
// at the login was prompt, its directory or user changed since: the same
// "@host" in it when prompt names a user@host, else the same leading host
// name. Another host ("[ops@srv1 ~]$", "jump1-sw#") is not it.
func sameJumpHost(line, prompt string) bool {
	if m := reJumpUserHost.FindStringSubmatch(prompt); m != nil {
		return regexp.MustCompile(`@` + regexp.QuoteMeta(m[1]) + `(?:[^\w.-]|$)`).MatchString(line)
	}
	m := reLeadHost.FindStringSubmatch(prompt)
	if m == nil || len(m[1]) < 2 {
		return false
	}
	return regexp.MustCompile(`^\[?` + regexp.QuoteMeta(m[1]) + `(?:[^\w.-]|$)`).MatchString(line)
}

// setJumpPrompt records the prompt line of the jump host the device was
// reached from (a login through jump hosts that worked).
func (e *expecter) setJumpPrompt(prompt string) {
	e.mu.Lock()
	e.jumpPrompt = prompt
	e.mu.Unlock()
}

// OnBackAtJump has fn called, from the read loop, each time the output of
// an interactive session comes back to the jump host's shell (backAtJump),
// or, on a session reached without jump hosts, rests on the device's login
// prompt (loggedOutAtLogin; AtLoginWatch tells which).
func (e *expecter) OnBackAtJump(fn func()) { e.OnJumpChange(fn, nil) }

// OnJumpChange is OnBackAtJump with left as well: called, from a timer, once
// the output that followed has come to rest on a line of its own that is
// not the jump host's shell or the login prompt — the user logged in again
// by hand, or went on from there to another host — so the window stops
// saying 踏み台に戻りました / ログイン画面に戻りました (review 2026-12-04 A-3).
// Each call reads the state as it is then (jumpBack), so the last one says
// what holds now.
func (e *expecter) OnJumpChange(back, left func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if back == nil {
		e.jumpFn = nil
		return
	}
	// deliver keeps "read the state" and "tell the window" together: the
	// read loop (back) and settleLeave's timer (left) call this from two
	// goroutines, and a timer that read "left" and was overtaken by the
	// read loop's back() delivered its left() last — the window dropped
	// 踏み台に戻りました and took 同時入力 again while the line sat on the
	// jump host (second final review 2026-12-04, B). Held across the call,
	// whichever reads second also delivers second, so the last word is the
	// state as it is. Not e.mu: back/left may take their own locks and
	// must not run under the expecter's.
	var deliver sync.Mutex
	e.jumpFn = func() {
		deliver.Lock()
		defer deliver.Unlock()
		e.mu.Lock()
		at := e.jumpBack
		e.mu.Unlock()
		if at {
			back()
		} else if left != nil {
			left()
		}
	}
}

// settleLeave has the window told that the output left the jump host's
// shell (or the login prompt) once it has rested loginSettle on a line
// that is not empty and that stay does not claim (a line still typed on the
// jump host's prompt): seq is the chunk that left it (review 2026-12-04
// A-3). An empty line (a console's log message ending in a new line while
// the device still waits at its login prompt) leaves it as it is.
func (e *expecter) settleLeave(seq uint64, stay func(line string) bool) {
	time.AfterFunc(loginSettle, func() {
		e.mu.Lock()
		line := currentLine(e.jumpTail)
		// Left only for a prompt line that is not still a login step
		// (second final review 2026-12-04 A-1: a name half typed at
		// Username:, a Password: question, a log line after Press RETURN
		// cleared 踏み台に戻りました / ログイン画面に戻りました and gave the
		// window back to 同時入力).
		clear := e.loginSeq == seq && e.jumpBack && e.jumpFn != nil && !e.closed &&
			line != "" && rePromptEnd.MatchString(line) && !atLoginStep(line) &&
			(stay == nil || !stay(line))
		if clear {
			e.jumpBack = false
		}
		fn := e.jumpFn
		e.mu.Unlock()
		if clear {
			fn()
		}
	})
}

// A serial console holds no session either: when the device logs the user
// out (its exec timeout, exit), the port stays open and the console just
// shows the login prompt again, so the window went on reading 接続済み
// with nothing to press, as through jump hosts. The same goes for a Telnet
// or SSH line to a console server's port. On a session reached without
// jump hosts the window watches for the device's login prompt instead:
//
//   - the line the screen is on now asking for the login name ("Username:",
//     "lab1 login:"), not a "Last login:" line;
//   - or the last line Cisco's "Press RETURN to get started." with nothing
//     after it.
//
// A password prompt alone does not count ("enable" asks for one too).
// Because a line may be cut anywhere between two chunks of output, the
// window is told only once the output has paused (loginSettle) on it.

// reLoginLine is a login prompt as the current line, spaces trimmed.
var reLoginLine = regexp.MustCompile(`(?i)(?:^|\s)(?:login|username|user name)\s*:$`)

// reLastLogin is a shell's "Last login: …", cut after its colon.
var reLastLogin = regexp.MustCompile(`(?i)\blast\s+login\s*:$`)

// rePressReturn is Cisco's console line after a session ended.
var rePressReturn = regexp.MustCompile(`(?i)^press return to get started\.?$`)

// loginSettle is how long the output must stay on a login prompt before the
// window is told.
var loginSettle = 400 * time.Millisecond

// loggedOutAtLogin reports that tail, the latest output, ends on the device's
// login prompt.
func loggedOutAtLogin(tail string) bool {
	text := reEscape.ReplaceAllString(tail, "")
	line := currentLine(text)
	if line != "" {
		return (reLoginLine.MatchString(line) && !reLastLogin.MatchString(line)) || rePressReturn.MatchString(line)
	}
	last := ""
	for _, l := range strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if l = strings.TrimSpace(l); l != "" {
			last = l
		}
	}
	return rePressReturn.MatchString(last)
}

// setLoginWatch has a terminal window watch for the device's login prompt
// coming back (a login without jump hosts by commands typed on them).
func (e *expecter) setLoginWatch() {
	e.mu.Lock()
	e.loginWatch = true
	e.mu.Unlock()
}

// AtLoginWatch reports that the watch is for the device's login prompt
// (loggedOutAtLogin) rather than a jump host's shell.
func (e *expecter) AtLoginWatch() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.jumpPrompt == "" && e.loginWatch
}

// watchJump is the read loop's step for a chunk of interactive output.
func (e *expecter) watchJump(chunk []byte) {
	e.mu.Lock()
	if e.jumpFn == nil || (e.jumpPrompt == "" && !e.loginWatch) {
		e.mu.Unlock()
		return
	}
	e.jumpTail += string(chunk)
	if len(e.jumpTail) > jumpTailMax {
		e.jumpTail = e.jumpTail[len(e.jumpTail)-jumpTailMax:]
	}
	if e.jumpPrompt == "" {
		e.watchLoginLocked()
		return
	}
	e.loginSeq++
	seq := e.loginSeq
	back := backAtJump(e.jumpTail, e.jumpPrompt)
	fire := back && !e.jumpBack
	// Off the jump host's shell: told only once the output rests elsewhere
	// (settleLeave), not at the first key typed on it (review 2026-12-04 A-3).
	leave := !back && e.jumpBack
	if back {
		e.jumpBack = true
	}
	prompt := e.jumpPrompt
	fn := e.jumpFn
	e.mu.Unlock()
	if fire {
		fn()
	}
	if leave {
		// Still the jump host: typing on its prompt, or its prompt changed
		// (cd, sudo -i) (second final review 2026-12-04 A-1).
		e.settleLeave(seq, func(line string) bool {
			return strings.HasPrefix(line, prompt) || (distinctPrompt(prompt) && sameJumpHost(line, prompt))
		})
	}
}

// watchLoginLocked is watchJump's step on a session without jump hosts,
// with e.mu held (it unlocks): the window is told when the output comes to
// rest on the device's login prompt, once each time it does.
func (e *expecter) watchLoginLocked() {
	e.loginSeq++
	seq := e.loginSeq
	back := loggedOutAtLogin(e.jumpTail)
	// Off the login prompt: jumpBack stays until the output rests elsewhere
	// (settleLeave), which tells the window too (review 2026-12-04 A-3).
	leave := !back && e.jumpBack
	arm := back && !e.jumpBack
	e.mu.Unlock()
	if leave {
		e.settleLeave(seq, nil)
	}
	if !arm {
		return
	}
	time.AfterFunc(loginSettle, func() {
		e.mu.Lock()
		fire := e.loginSeq == seq && !e.jumpBack && e.jumpFn != nil && !e.closed
		if fire {
			e.jumpBack = true
		}
		fn := e.jumpFn
		e.mu.Unlock()
		if fire {
			fn()
		}
	})
}

package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/session"
)

// A jump host that lets in fewer logins at once than the batch opens (a
// router's few VTY lines) turns the others away: they failed, and the run
// had to be started again for them. hopGate gives such a device one more
// try, once a device through the same jump host has finished (v1.10.15).
//
// Nothing is held back until a jump host has turned a device away: a batch
// through a jump host that takes them all runs as before. From then on the
// gate lets in as many devices as the jump host was seen to take — each
// refusal lowers the count by one — and the devices after them wait their
// turn. A second failure of the same device is its result, and gives the
// place back: it was not the jump host's limit (a device that is down).
//
// The user's own jump hosts (自分の踏み台) come second: a device with jump
// hosts of its own is gated by the nearest of those, one with none by the
// nearest of the user's (v1.10.17: one of them may be a router too).
type hopGate struct {
	mu    sync.Mutex
	cond  *sync.Cond
	host  string
	inUse int // devices connecting or running through the jump host
	limit int // 0 until the jump host turned one away
	// lowered counts the places taken off limit by refusals not (yet)
	// shown to be something else (failedAgain).
	lowered int
	// proved: a second try got through, so the limit is real. misses
	// counts the second tries that failed the same way before any did;
	// at maxGateMisses the gate is off for the rest of the batch — the
	// failures are something else (the jump host down, devices down), and
	// holding devices back for them only made the batch slow.
	proved bool
	misses int
	off    bool
	// left is when a device that had got through the jump host (through:
	// those still on it) last gave its place back (zero: none yet).
	// lateMisses counts the second tries after such a leave that failed
	// the same way in a row: at maxGateMisses there are no more of them.
	left       time.Time
	through    map[*model.Device]bool
	lateMisses int
}

// maxGateMisses: see hopGate.misses.
const maxGateMisses = 3

func newHopGate(host string) *hopGate {
	g := &hopGate{host: host}
	g.cond = sync.NewCond(&g.mu)
	return g
}

// enter takes a place, waiting for one while the gate is full (waiting is
// called once, before the wait). False when ctx ended first.
func (g *hopGate) enter(ctx context.Context, waiting func()) bool {
	return g.take(ctx, waiting, false)
}

// reenter is enter for the second try of a device the jump host turned
// away: it lets the jump host settle whether it had to wait or not (the
// place it takes may be one given back this instant).
func (g *hopGate) reenter(ctx context.Context) bool {
	return g.take(ctx, nil, true)
}

func (g *hopGate) take(ctx context.Context, waiting func(), settle bool) bool {
	stop := context.AfterFunc(ctx, func() {
		g.mu.Lock()
		g.cond.Broadcast()
		g.mu.Unlock()
	})
	defer stop()
	g.mu.Lock()
	if waiting != nil && g.limit > 0 && g.inUse >= g.limit && ctx.Err() == nil {
		// Said outside the lock: the callback is the caller's.
		g.mu.Unlock()
		waiting()
		g.mu.Lock()
	}
	waited := false
	for g.limit > 0 && g.inUse >= g.limit && ctx.Err() == nil {
		waited = true
		g.cond.Wait()
	}
	ok := ctx.Err() == nil
	if ok {
		g.inUse++
	}
	g.mu.Unlock()
	// The place just given back may not be free on the jump host yet (it
	// closes the session a moment after the line drops): a device that
	// waited for it goes in a beat later. One that did not wait is not held.
	if ok && (waited || settle) && !sleepCtx(ctx, hopSettle) {
		g.leave()
		return false
	}
	return ok
}

// hopSettle is how long a device that waited for a place lets the jump
// host close the session before it.
var hopSettle = 500 * time.Millisecond

// leave gives the place back (of a device that never got in: leaveOf).
func (g *hopGate) leave() {
	g.leaveOf(nil)
}

// leaveOf gives dev's place back.
func (g *hopGate) leaveOf(dev *model.Device) {
	g.mu.Lock()
	g.inUse--
	if dev != nil && g.through[dev] {
		delete(g.through, dev)
		g.left = time.Now()
	}
	g.cond.Broadcast()
	g.mu.Unlock()
}

// passed is called for a device that got through the jump host: its leave
// is one a refusal just after can be put down to (turnedAway). A device
// the jump host did not let in leaves no login behind.
func (g *hopGate) passed(dev *model.Device) {
	g.mu.Lock()
	if g.through == nil {
		g.through = map[*model.Device]bool{}
	}
	g.through[dev] = true
	g.mu.Unlock()
}

// hopLinger is how long after a device left a jump host a refusal there
// is still put down to that login (see turnedAway).
var hopLinger = 5 * time.Second

// turnedAway is called by a device the jump host did not let through, its
// place still held. With no other device there, and none that left a
// moment ago, it was not the limit (again false: no second try). Else the
// place is given back and the caller enters again for its second try.
//
// lowered: other devices were on the jump host, and the gate takes one
// device fewer. Not when the others had left already: a jump host lets a
// login go a moment after the line dropped, and a 接続確認 is through each
// device so fast that the next one came to a place not free yet (they
// failed, and passed when the check was run again: v1.10.17). That says
// nothing of how many the jump host takes at once.
func (g *hopGate) turnedAway() (again, lowered bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.off {
		return false, false
	}
	if g.inUse <= 1 {
		if g.left.IsZero() || time.Since(g.left) > hopLinger || g.lateMisses >= maxGateMisses {
			return false, false
		}
		g.inUse--
		g.cond.Broadcast()
		return true, false
	}
	if g.limit == 0 {
		g.limit = g.inUse
	}
	if g.limit > 1 {
		g.limit--
		g.lowered++
	}
	g.inUse--
	g.cond.Broadcast()
	return true, true
}

// failedAgain: the second try failed the same way, so the first was not
// the jump host's limit — the place it cost (lowered, as turnedAway said)
// is given back, and with no refusal left that a second try bore out, the
// gate is open again.
func (g *hopGate) failedAgain(lowered bool) {
	g.mu.Lock()
	if lowered {
		if g.lowered > 0 {
			g.lowered--
			g.limit++
		}
		if g.lowered == 0 {
			g.limit = 0
		}
	} else {
		// Not the login that had just left either (the jump host went
		// down): after a few of these in a row the devices fail at once
		// again, as they did. Nothing was said of the limit: the gate
		// itself stays as it is.
		g.lateMisses++
		g.cond.Broadcast()
		g.mu.Unlock()
		return
	}
	if !g.proved {
		if g.misses++; g.misses >= maxGateMisses {
			g.off, g.limit, g.lowered = true, 0, 0
		}
	}
	g.cond.Broadcast()
	g.mu.Unlock()
}

// giveBack returns the place a refusal took off the limit without a word
// on what it was: the device was stopped before its second try told.
// Nothing to return when the refusal took none (lowered false).
func (g *hopGate) giveBack(lowered bool) {
	if !lowered {
		return
	}
	g.mu.Lock()
	if g.lowered > 0 {
		g.lowered--
		g.limit++
	}
	if g.lowered == 0 {
		g.limit = 0
	}
	g.cond.Broadcast()
	g.mu.Unlock()
}

// confirmed: a second try was let through — the jump host does limit its
// logins, and the gate stays (lowered, as turnedAway said: a second try
// after a device had just left says nothing of the limit).
func (g *hopGate) confirmed(lowered bool) {
	g.mu.Lock()
	if lowered {
		g.proved = true
	}
	g.lateMisses = 0
	g.mu.Unlock()
}

// hopGateKey names the jump host a device is gated by: the last one of its
// chain that is not the user's own, or with none such the last of the
// user's ("" for no jump host).
func hopGateKey(d *model.Device) string {
	// Through an SSH tunnel nothing is typed on the hops, and a failure
	// does not say which end refused: not gated.
	if d.Conn == model.ConnSerial || d.Tunneled() {
		return ""
	}
	hops := d.ActiveBastions()
	for i := len(hops) - 1; i >= 0; i-- {
		if b := hops[i]; !b.Mine && strings.TrimSpace(b.Host) != "" {
			return strings.ToLower(model.HopAddr(strings.TrimSpace(b.Host), b.EffectivePort()))
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if b := hops[i]; strings.TrimSpace(b.Host) != "" {
			return strings.ToLower(model.HopAddr(strings.TrimSpace(b.Host), b.EffectivePort()))
		}
	}
	return ""
}

// hopGates is one gate per jump host that two or more of the targets go
// through (as serialLocks: a jump host of one device needs none).
func hopGates(targets []*model.Device) map[string]*hopGate {
	n := map[string]int{}
	for _, d := range targets {
		if k := hopGateKey(d); k != "" {
			n[k]++
		}
	}
	out := map[string]*hopGate{}
	for k, c := range n {
		if c > 1 {
			out[k] = newHopGate(k)
		}
	}
	return out
}

// hopBusyMsg / hopWaitMsg are the progress lines of a device waiting for
// its jump host (the UI translates them).
func hopBusyMsg(host string) string {
	return fmt.Sprintf("踏み台（%s）に同時に入れなかったため、ほかの機器が終わるのを待ってやり直します", host)
}

// hopLateMsg is hopBusyMsg with no other device on the jump host: the one
// before had only just left.
func hopLateMsg(host string) string {
	return fmt.Sprintf("踏み台（%s）に入れなかったため、少し置いてやり直します", host)
}

func hopWaitMsg(host string) string {
	return fmt.Sprintf("同じ踏み台（%s）の空きを待っています", host)
}

// hopRetryMark is the line between the two tries in the device's log.
const hopRetryMark = "--- PalaTerm: 踏み台に同時に入れなかったため、接続し直します ---"

// hopLateMark is hopRetryMark of a second try with no other device on the
// jump host (hopLateMsg).
const hopLateMark = "--- PalaTerm: 踏み台に入れなかったため、接続し直します ---"

// turnedAwayByHop reports a failed connect that a jump host's limit on
// logins at once explains, and that is safe to try again: no credential
// was refused, and nothing reached the device. exp is what connect
// returned (nil: the dial of the first jump host failed).
//
//   - the dial of the gated jump host itself, ended before the key exchange
//     was through or after the login had passed (session.NoCredentialRefused);
//   - a jump the hop reported as failed, or the line dropping on the way,
//     with no login, password or passphrase prompt shown since the first
//     hop's shell (expecter.hopClean).
//
// Never after a credential was asked for — the jump host's or the
// device's: a second wrong password is one step nearer a lockout.
func turnedAwayByHop(ctx context.Context, dev *model.Device, exp *expecter, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if exp == nil {
		// The first hop is the one dialed: it must be the gated one (not
		// a jump host in front of it).
		hops := dev.ActiveBastions()
		if len(hops) == 0 || session.MismatchedHostKey(err) != "" {
			return false
		}
		if strings.ToLower(model.HopAddr(strings.TrimSpace(hops[0].Host), hops[0].EffectivePort())) != hopGateKey(dev) {
			return false // a hop in front of the gated one
		}
		// A full jump host refuses or drops the connection (in whatever
		// words: refused, reset, aborted, EOF). One that does not answer
		// at all — a timeout, no route, no such name — is down, and a
		// second try would only double the wait.
		msg := strings.ToLower(err.Error())
		if session.HandshakeTimedOut(msg) {
			return false
		}
		for _, w := range []string{"no such host", "lookup ", "getaddrinfow", "unreachable", "no route", "did not properly respond", "no common algorithm", "unable to negotiate"} {
			if strings.Contains(msg, w) {
				return false
			}
		}
		return session.NoCredentialRefused(err)
	}
	// Past the last jump host it is the device that failed, not a jump host
	// that was full: tried again, a device that is down came back as "the
	// limit was not real" and let one more in than the jump host takes —
	// devices that were fine then failed on their second try (review
	// 2026-12-23).
	if AtJumpLogin(err) || !exp.hopClean() || exp.pastHops() {
		return false
	}
	var je *jumpError
	if errors.As(err, &je) {
		// What a hop says of an address or a command that is wrong, or of
		// a device that does not answer, is not its limit: a second try
		// would say the same (and wait out the timeout again).
		low := strings.ToLower(je.msg)
		for _, w := range []string{"could not resolve", "name or service not known", "unknown host", "no route", "unreachable", "timed out", "command not found", "bad port", "bad ip", "computer name", "invalid input", "host key verification", "no matching", "unable to negotiate"} {
			if strings.Contains(low, w) {
				return false
			}
		}
		return true
	}
	var he *hopError
	return errors.As(err, &he) && errors.Is(err, ErrClosed)
}

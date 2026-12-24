package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/session"
)

// A device may have other routes (予備の経路, model.Device.AltRoutes): the
// same device at another address, behind other jump hosts — a WAN router
// reached from its LAN side through the backup router while its own line is
// down. When the usual route cannot be got through, a batch tries them in
// their order, and says on the device's row and in its log which one it
// went in by.
//
// Only a route that is down is left for the next: one that reached a login
// and was refused is not (routeDown) — the next route would type the same
// password into the same device, one step nearer a lockout.

// altDevice is a device as reached by one of its other routes.
type altDevice struct {
	label string
	dev   model.Device
	// gate is this route's jump host's gate (hopgate.go), nil for none.
	gate *hopGate
}

// altDevices are d's other routes, each resolved as d itself was (the
// user's own jump hosts in front where the route asks for them). d is a
// device of a batch: resolved already, its AltRoutes as saved.
func altDevices(inv *model.Inventory, d *model.Device) []altDevice {
	var out []altDevice
	for n := 1; n <= len(d.AltRoutes); n++ {
		v := d.ViaRoute(n)
		if inv != nil {
			v = inv.ResolveCredentials(v)
		}
		out = append(out, altDevice{label: v.Via, dev: v})
	}
	return out
}

// altRouteMsg is the progress line, and altRouteMark the line in the log,
// of a device going on to another route.
func altRouteMsg(label string) string {
	return fmt.Sprintf("通常の経路で接続できなかったため、%s で接続します", label)
}

// AltRouteFailed is the failure of a device none of whose routes got
// through: err is the last route's (label), first the usual route's.
func AltRouteFailed(err error, label string, first error) error {
	return fmt.Errorf("%w（%s でも接続できませんでした。通常の経路: %v）", err, label, first)
}

// RouteDown is routeDown for a terminal window's connect (what ConnectTee
// returned).
func RouteDown(ctx context.Context, dev *model.Device, exp *expecter, err error) bool {
	return routeDown(ctx, dev, exp, err)
}

// awaitJumpAnswer is the wait of a device that has another route to go on
// to (wait: Settings.JumpGiveUp, the login wait at most) for the jump just
// typed on its last jump host to be answered — the hop's telnet still at
// "Trying 192.0.2.1..." (a Linux hop goes on for two minutes before it
// says "Connection timed out"), its ssh saying nothing. Anything of the far end or of the hop — a login
// prompt, a banner, "Connected", a host-key question, the hop's words for
// a failed jump — ends it with nil: the login goes on from there as it
// always did. Still nothing but the command's echo and the hop's "Trying"
// (jumpUnanswered) when wait has passed since the command went out, the
// route is given up as down, with a jumpError: the device has shown
// nothing and was sent nothing, and routeDown lets the next route go.
func awaitJumpAnswer(ctx context.Context, exp *expecter, target string, wait time.Duration) error {
	for exp.jumpUnanswered() && !exp.Closed() {
		// (The seconds said are those waited: the moments after the jump
		// command, jumpSeen, are waited whatever the setting.)
		if age := exp.jumpAge(); age >= wait && exp.jumpUnanswered() {
			return &jumpError{fmt.Sprintf("踏み台から %s へのジャンプに、%d 秒待っても応答がありませんでした", target, int(age/time.Second))}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

func altRouteMark(label string) string {
	return fmt.Sprintf("--- PalaTerm: 通常の経路で接続できなかったため、%s で接続します ---", label)
}

// AltRouteWarn is the warning a device that went in by another route keeps
// (shown on its row and kept with the run): first is why the usual route
// failed.
func AltRouteWarn(label string, first error) string {
	return fmt.Sprintf("通常の経路で接続できなかったため、%s で接続しました（通常の経路: %s）", label, first)
}

// routeDown reports a failed connect that says the route cannot be got
// through, with no login of the device refused: the address does not
// answer or refuses the connection, a jump host could not reach it, or a
// jump host on the way could not be reached. exp is what connect returned
// (nil: the dial itself failed).
//
// Never after the device asked for a credential, never for a jump host
// that refused its login, and never for a host key that changed.
func routeDown(ctx context.Context, dev *model.Device, exp *expecter, err error) bool {
	if err == nil || ctx.Err() != nil || dev.Conn == model.ConnSerial {
		return false
	}
	if session.MismatchedHostKey(err) != "" {
		return false
	}
	low := strings.ToLower(err.Error())
	for _, w := range []string{"host key verification", "permission denied", "too many authentication", "authentication fail", "unable to authenticate", "ホストキー"} {
		if strings.Contains(low, w) {
			return false
		}
	}
	if exp == nil {
		if err.Error() == model.HostMissingMsg {
			return true // no address on this route: the next one may have it
		}
		// Telnet dialed from this PC: nothing is sent before the stream.
		if len(dev.ActiveBastions()) == 0 && dev.Conn == model.ConnTelnet {
			return true
		}
		// Before the key exchange, or (ssh.go) logged in with no shell to
		// be had: no login was refused either way.
		return session.NoCredentialRefused(err)
	}
	if AtJumpLogin(err) {
		return false
	}
	// A jump — to the next jump host or to the device — that fell back to
	// the hop it was typed on: the hop said so, and the far end has not
	// asked for a login (a jump host that took a password and hung up is
	// not "down": the next route may go through it again).
	var je *jumpError
	var he *hopError
	if !errors.As(err, &je) && !errors.As(err, &he) {
		return false
	}
	return !exp.askedSinceJump()
}

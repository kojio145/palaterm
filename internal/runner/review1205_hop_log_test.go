package runner

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

// review 2026-12-05 D-2 (a regression of v1.10.11): a jump host that prints
// a line of its own right after its prompt — a network device logging to
// the terminal — never had a prompt character at the tail again, so the
// shell wait ran out the whole login wait and failed with
// 「ログイン後にプロンプトが出ませんでした: expect timeout」. v1.10.10 took the prompt the
// moment it showed.
//
// The wait now types a bare Enter at such a hop once it has fallen silent
// (hopQuietAfter) and takes the prompt shown again. Silence alone decides
// nothing: a MOTD that pauses after a line ending in a prompt character is
// waited out as in v1.10.11 (the second half of this file).

const hopLogWait = 8 * time.Second // the login wait the scripts run under

// hopShell plays a shell at prompt after the hop's login: each bare Enter
// typed gets the prompt again (counted in enters, when given); the first
// other line typed is returned.
func hopShell(dev *scriptedDevice, prompt string, enters *atomic.Int32) string {
	for {
		s := <-dev.sent
		if strings.TrimSpace(s) != "" {
			return s
		}
		if enters != nil {
			enters.Add(1)
		}
		dev.say("\r\n" + prompt)
	}
}

// telnetLogin plays a Telnet hop's login up to the password.
func telnetLogin(dev *scriptedDevice) {
	dev.say("login: ")
	<-dev.sent
	dev.say("\r\nPassword: ")
	<-dev.sent
}

// chattyTelnetHop plays a Telnet hop that logs after its prompt: lines,
// the first one after the given pause.
func chattyTelnetHop(dev *scriptedDevice, after time.Duration, lines ...string) {
	telnetLogin(dev)
	dev.say("\r\njump1# ")
	for _, l := range lines {
		time.Sleep(after)
		dev.say("\r\n" + l + "\r\n")
	}
}

var telnetHop = model.Bastion{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw"}

func TestReview1205TelnetHopLogsAfterPrompt(t *testing.T) {
	one := []string{"12/05 10:00:00 lab: login ok."}
	three := []string{"12/05 10:00:00 lab: login ok.", "12/05 10:00:00 lab: port 1 up.", "12/05 10:00:01 lab: port 2 up."}
	cases := []struct {
		name  string
		after time.Duration
		lines []string
	}{
		{"one line after 60 ms", 60 * time.Millisecond, one},
		{"one line after 500 ms", 500 * time.Millisecond, one},
		{"three lines 60 ms apart", 60 * time.Millisecond, three},
		{"three lines 500 ms apart", 500 * time.Millisecond, three},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			var enters atomic.Int32
			go func() {
				chattyTelnetHop(dev, c.after, c.lines...)
				hopShell(dev, "jump1# ", &enters)
			}()
			start := time.Now()
			if err := loginHop(context.Background(), exp, telnetHop, hopLogWait); err != nil {
				t.Fatalf("loginHop: %v", err)
			}
			took := time.Since(start)
			t.Logf("took %v, %d Enter", took.Round(10*time.Millisecond), enters.Load())
			// The lines, hopQuietAfter of silence, the Enter, the prompt
			// standing for a second: well short of the login wait.
			limit := time.Duration(len(c.lines))*c.after + hopQuietAfter + promptNudgeAfter + 1500*time.Millisecond
			if took > limit || took >= hopLogWait {
				t.Errorf("took %v, want under %v (the login wait is %v)", took, limit, hopLogWait)
			}
			if n := enters.Load(); n != 1 {
				t.Errorf("%d Enters typed, want 1", n)
			}
			if got := currentLine(exp.Transcript()); got != "jump1#" {
				t.Errorf("hop prompt = %q, want the prompt line", got)
			}
		})
	}
}

// The prompt and the log line in one read ("jump1# \r\n… login ok.\r\n"):
// seen as a line, not at the end of a read.
func TestReview1205PromptAndLogInOneRead(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		telnetLogin(dev)
		dev.say("\r\njump1# \r\n12/05 10:00:00 lab: login ok.\r\n")
		hopShell(dev, "jump1# ", nil)
	}()
	start := time.Now()
	if err := loginHop(context.Background(), exp, telnetHop, hopLogWait); err != nil {
		t.Fatalf("loginHop: %v", err)
	}
	t.Logf("took %v", time.Since(start).Round(10*time.Millisecond))
	if took := time.Since(start); took > hopQuietAfter+promptNudgeAfter+1500*time.Millisecond {
		t.Errorf("took %v", took)
	}
	if got := currentLine(exp.Transcript()); got != "jump1#" {
		t.Errorf("hop prompt = %q", got)
	}
}

// Through the chain: a Telnet first hop and an ssh second hop that both log
// after their prompts. The prompt kept for each next jump is the hop's
// prompt line, and the device's jump goes out.
func TestReview1205ChainOfHopsThatLog(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	typed := make(chan string, 4)
	go func() {
		chattyTelnetHop(dev, 60*time.Millisecond, "12/05 10:00:00 lab: login ok.")
		typed <- hopShell(dev, "jump1# ", nil) // ssh ops@192.0.2.12
		dev.say("ssh ops@192.0.2.12\r\nops@192.0.2.12's password: ")
		<-dev.sent
		dev.say("\r\njump2> ")
		time.Sleep(60 * time.Millisecond)
		dev.say("\r\n12/05 10:00:05 lab: session 2 opened.\r\n12/05 10:00:05 lab: login ok.\r\n")
		typed <- hopShell(dev, "jump2> ", nil) // telnet 192.0.2.21
		dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
	}()
	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	start := time.Now()
	to, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
	if err != nil {
		t.Fatalf("traverseBastions: %v", err)
	}
	t.Logf("took %v", time.Since(start).Round(10*time.Millisecond))
	if took := time.Since(start); took >= hopLogWait {
		t.Errorf("took %v: a whole login wait went by", took)
	}
	if to.prompt != "jump2>" {
		t.Errorf("last hop prompt = %q, want its prompt line", to.prompt)
	}
	if got := strings.TrimSpace(<-typed); got != "ssh ops@192.0.2.12" {
		t.Errorf("first jump typed %q", got)
	}
	if got := strings.TrimSpace(<-typed); got != "telnet 192.0.2.21" {
		t.Errorf("device jump typed %q", got)
	}
}

// The next hop taking the password and then closing lands on the first
// hop's prompt again, a log line after it: a failed jump, not hop 2.
func TestReview1205BackAtHopThatLogs(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		chattyTelnetHop(dev, 60*time.Millisecond, "12/05 10:00:00 lab: login ok.")
		hopShell(dev, "jump1# ", nil) // ssh ops@192.0.2.12
		dev.say("ssh ops@192.0.2.12\r\nops@192.0.2.12's password: ")
		<-dev.sent
		dev.say("\r\nlab: no more sessions.\r\njump1# ")
		time.Sleep(60 * time.Millisecond)
		dev.say("\r\n12/05 10:00:06 lab: session ended.\r\n")
		hopShell(dev, "jump1# ", nil)
	}()
	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
	if err == nil || !strings.Contains(err.Error(), "踏み台2段目へのジャンプに失敗") || !strings.Contains(err.Error(), "jump1#") {
		t.Fatalf("err = %v, want the jump to hop 2 failed, back on jump1#", err)
	}
}

// A hop entered with a key on the previous hop (its passphrase asked) that
// logs after its prompt.
func TestReview1205KeyedHopLogsAfterPrompt(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		dev.say("[ops@jump1 ~]$ ")
		<-dev.sent // ssh ops@192.0.2.12
		dev.say("ssh ops@192.0.2.12\r\nEnter passphrase for key '/home/ops/.ssh/id_ed25519': ")
		<-dev.sent
		dev.say("\r\njump2# ")
		time.Sleep(60 * time.Millisecond)
		dev.say("\r\n12/05 10:00:00 lab: login ok.\r\n")
		hopShell(dev, "jump2# ", nil) // telnet 192.0.2.21
		dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
	}()
	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", AuthMethod: model.AuthPublicKey, KeyPassphrase: "pp"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	start := time.Now()
	to, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
	if err != nil {
		t.Fatalf("traverseBastions: %v", err)
	}
	t.Logf("took %v", time.Since(start).Round(10*time.Millisecond))
	if took := time.Since(start); took >= hopLogWait {
		t.Errorf("took %v: a whole login wait went by", took)
	}
	if to.prompt != "jump2#" {
		t.Errorf("last hop prompt = %q, want its prompt line", to.prompt)
	}
}

// A wrong password still fails at once, and says so — also when the hop
// showed a prompt character and logged before asking again.
func TestReview1205RefusedLoginStillFailsAtOnce(t *testing.T) {
	for name, reply := range map[string]string{
		"asked again":                  "\r\nLogin incorrect\r\nlogin: ",
		"asked again after a log line": "\r\nlab: 1 failure #|\r\n12/05 10:00:00 lab: login failed.\r\nlogin: ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			go func() {
				telnetLogin(dev)
				// "|" ends a read: the "#" before it is a prompt character
				// at the end of one.
				for _, part := range strings.Split(reply, "|") {
					dev.say(part)
					time.Sleep(20 * time.Millisecond)
				}
			}()
			b := telnetHop
			b.Password = "bad"
			start := time.Now()
			err := loginHop(context.Background(), exp, b, hopLogWait)
			if err == nil || !strings.Contains(err.Error(), "ログインを拒否しました") {
				t.Fatalf("err = %v, want the login refused", err)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("took %v to say so", took)
			}
		})
	}
}

// No prompt line at all still ends as before; a prompt character consumed
// before the wait began is not one.
func TestReview1205NoPromptStillTimesOut(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		dev.say("lab banner #\r\nlogin: ")
		<-dev.sent
		dev.say("\r\nPassword: ")
		<-dev.sent
		dev.say("\r\nstarting the lab shell...\r\n")
		s := <-dev.sent
		t.Errorf("typed %q at a hop that showed no prompt line", s)
	}()
	err := loginHop(context.Background(), exp, telnetHop, 2500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "ログイン後にプロンプトが出ませんでした") {
		t.Fatalf("err = %v, want no prompt after the login", err)
	}
}

// No Enter at a question: a hop that shows a menu after a line ending in a
// prompt character is left alone.
func TestReview1205NoEnterAtAQuestion(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		telnetLogin(dev)
		dev.say("\r\nlab menu [1-3]\r\n1) shell\r\nChoice? ")
		s := <-dev.sent
		t.Errorf("typed %q at a question", s)
	}()
	err := loginHop(context.Background(), exp, telnetHop, 3*time.Second)
	if err == nil || !strings.Contains(err.Error(), "ログイン後にプロンプトが出ませんでした") {
		t.Fatalf("err = %v, want no prompt after the login", err)
	}
}

// ---- Still on its way in: v1.10.11's results kept ----
//
// The first fix for D-2 took a hop for settled once a read had ended in a
// prompt character and two seconds of silence followed. A MOTD does that
// too, and the jump command went out ahead of the hop's prompt, with a
// piece of the MOTD kept as that prompt (independent review 2026-12-05).

// slowTelnetHop plays a Telnet hop whose MOTD (parts; "|" ends a read)
// pauses for pause before the prompt. Enters typed meanwhile are answered
// as a shell answers type-ahead: the prompt again, once it is up.
func slowTelnetHop(dev *scriptedDevice, motd string, pause time.Duration, prompt string) {
	telnetLogin(dev)
	for _, part := range strings.Split(motd, "|") {
		dev.say(part)
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(pause)
	dev.say(prompt)
}

func TestReview1205MotdPausesBeforeThePrompt(t *testing.T) {
	frame := strings.Repeat(strings.Repeat("#", 78)+"\r\n", 70) // 5.6 KB: a read ends inside a line of "#"
	cases := []struct {
		name  string
		motd  string
		pause time.Duration
	}{
		{"progress line then 2.6 s", "\r\nStarting lab recorder ... [ OK ]|\r\n", 2600 * time.Millisecond},
		{"frame of # then 2.6 s", "\r\n" + frame, 2600 * time.Millisecond},
		{"23% then a line then 1.3 s", "\r\nLast login: lab\r\nMemory usage: 23%|\r\nSwap usage: 0%\r\n", 1300 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			var enters atomic.Int32
			shown := make(chan time.Time, 1)
			go func() {
				slowTelnetHop(dev, c.motd, c.pause, "lab notice: maintenance on Sunday\r\n[ops@jump1 ~]$ ")
				shown <- time.Now()
				hopShell(dev, "[ops@jump1 ~]$ ", &enters)
			}()
			if err := loginHop(context.Background(), exp, telnetHop, hopLogWait); err != nil {
				t.Fatalf("loginHop: %v", err)
			}
			done := time.Now()
			select {
			case at := <-shown:
				t.Logf("in %v after the prompt, %d Enter", done.Sub(at).Round(10*time.Millisecond), enters.Load())
			default:
				t.Fatal("taken for in before the hop's prompt showed")
			}
			if got := currentLine(exp.Transcript()); got != "[ops@jump1 ~]$" {
				t.Errorf("landed on %q, want the hop's prompt", got)
			}
		})
	}
}

// After such a hop the back-at-the-hop check is armed with its real prompt:
// a jump that silently falls back to it is stopped with that reason.
func TestReview1205SlowHopThenJumpFallsBack(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		slowTelnetHop(dev, "\r\nStarting lab recorder ... [ OK ]|\r\n", 2600*time.Millisecond, "[ops@jump1 ~]$ ")
		hopShell(dev, "[ops@jump1 ~]$ ", nil) // telnet 192.0.2.21
		dev.say("telnet 192.0.2.21\r\n[ops@jump1 ~]$ ")
	}()
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, []model.Bastion{telnetHop}, devm, hopLogWait)
	if err == nil || !strings.Contains(err.Error(), "踏み台のプロンプト") || !strings.Contains(err.Error(), "に戻りました") {
		t.Fatalf("err = %v, want back on the jump host's prompt", err)
	}
}

// The same hop, an SSH device on a password, the jump command dropped by
// the hop (its prompt again, nothing else): stopped, not read as a device
// entered with a key.
func TestReview1205SlowHopThenJumpDropped(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		slowTelnetHop(dev, "\r\nStarting lab recorder ... [ OK ]|\r\n", 2600*time.Millisecond, "[ops@jump1 ~]$ ")
		hopShell(dev, "[ops@jump1 ~]$ ", nil) // ssh ops@192.0.2.21
		dev.say("\r\n[ops@jump1 ~]$ ")
	}()
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnSSH, Username: "ops", Password: "pw"}
	to, err := (&Runner{}).traverseBastions(context.Background(), exp, []model.Bastion{telnetHop}, devm, hopLogWait)
	if err != nil {
		if !strings.Contains(err.Error(), "機器へのジャンプに失敗") {
			t.Fatalf("err = %v", err)
		}
		return
	}
	if to.keyed {
		t.Error("the hop's prompt was read as the device entered with a key")
	}
	if to.check(exp) == nil {
		t.Error("check let the hop's shell pass for the device")
	}
}

// The passphrase path: the hop's MOTD stops on "23%", goes on, and pauses
// 2.5 s before its prompt.
func TestReview1205KeyedHopMotdPauses(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	typed := make(chan string, 1)
	go func() {
		dev.say("[ops@jump1 ~]$ ")
		<-dev.sent // ssh ops@192.0.2.12
		dev.say("ssh ops@192.0.2.12\r\nEnter passphrase for key '/home/ops/.ssh/id_ed25519': ")
		<-dev.sent
		dev.say("\r\nLast login: lab\r\nMemory usage: 23%")
		time.Sleep(30 * time.Millisecond)
		dev.say("\r\nSwap usage: 0%\r\n")
		time.Sleep(2500 * time.Millisecond)
		dev.say("[ops@jump2 ~]$ ")
		typed <- hopShell(dev, "[ops@jump2 ~]$ ", nil) // telnet 192.0.2.21
		dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
	}()
	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", AuthMethod: model.AuthPublicKey, KeyPassphrase: "pp"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	to, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
	if err != nil {
		t.Fatalf("traverseBastions: %v", err)
	}
	if to.prompt != "[ops@jump2 ~]$" {
		t.Errorf("last hop prompt = %q, want the hop's own", to.prompt)
	}
	if got := strings.TrimSpace(<-typed); got != "telnet 192.0.2.21" {
		t.Errorf("device jump typed %q", got)
	}
}

// Hop 2 stops on "100%", then closes, and hop 1's prompt is back 2.5 s
// later: the jump failed, said at once — hop 2 was never reached, and the
// device's jump is not typed on hop 1.
func TestReview1205SecondHopClosesAfterPromptCharacter(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	closed := make(chan time.Time, 1)
	go func() {
		telnetLogin(dev)
		dev.say("\r\njump1# ")
		<-dev.sent // ssh ops@192.0.2.12
		dev.say("ssh ops@192.0.2.12\r\nops@192.0.2.12's password: ")
		<-dev.sent
		dev.say("\r\nlab check: 100%")
		time.Sleep(30 * time.Millisecond)
		dev.say("\r\nConnection to 192.0.2.12 closed.\r\n")
		closed <- time.Now()
		time.Sleep(2500 * time.Millisecond)
		dev.say("jump1# ")
		s := <-dev.sent
		if strings.TrimSpace(s) != "" {
			t.Errorf("typed %q on hop 1 after the jump to hop 2 failed", s)
		}
	}()
	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
	if err == nil || !strings.Contains(err.Error(), "踏み台2段目へのジャンプに失敗") {
		t.Fatalf("err = %v, want the jump to hop 2 failed", err)
	}
	if took := time.Since(<-closed); took > time.Second {
		t.Errorf("said %v after the hop closed, want at once", took)
	}
	time.Sleep(3 * time.Second) // nothing is typed on hop 1 afterwards
}

// A bare Enter that lands in a hop still on its way in (a MOTD pausing
// after a line that ends in a prompt character, more MOTD after it) does no
// harm: the hop is in on its real prompt, whether its shell answers the
// Enter with a second prompt or swallows it.
func TestReview1205EnterIntoAMotdDoesNoHarm(t *testing.T) {
	for name, echo := range map[string]bool{"second prompt": true, "swallowed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			var enters atomic.Int32
			go func() {
				telnetLogin(dev)
				dev.say("\r\nLast login: lab\r\nDisk usage: 41%\r\n")
				select {
				case <-dev.sent: // the Enter, typed into the pause
					enters.Add(1)
				case <-time.After(3 * time.Second):
				}
				time.Sleep(300 * time.Millisecond)
				dev.say("lab notice: maintenance on Sunday\r\n[ops@jump1 ~]$ ")
				if echo {
					dev.say("\r\n[ops@jump1 ~]$ ")
				}
			}()
			if err := loginHop(context.Background(), exp, telnetHop, hopLogWait); err != nil {
				t.Fatalf("loginHop: %v", err)
			}
			if enters.Load() != 1 {
				t.Errorf("%d Enters typed into the pause, want 1", enters.Load())
			}
			if got := currentLine(exp.Transcript()); got != "[ops@jump1 ~]$" {
				t.Errorf("landed on %q, want the hop's prompt", got)
			}
		})
	}
}

// Ordinary hops — no MOTD, a MOTD in one piece, a MOTD line by line every
// 200 ms, three hops in a row — get no Enter and take what they took in
// v1.10.11: the prompt standing for a second (atShell), per hop.
func TestReview1205OrdinaryHopsUnchanged(t *testing.T) {
	motd := []string{"Last login: lab", "Memory usage: 23%", "Swap usage: 0%", "lab notice: maintenance on Sunday"}
	say := func(dev *scriptedDevice, how, prompt string) {
		switch how {
		case "none":
			dev.say("\r\n" + prompt)
		case "one piece":
			dev.say("\r\n" + strings.Join(motd, "\r\n") + "\r\n" + prompt)
		case "every 200 ms":
			for _, l := range motd {
				dev.say("\r\n" + l)
				time.Sleep(200 * time.Millisecond)
			}
			dev.say("\r\n" + prompt)
		}
	}
	for _, how := range []string{"none", "one piece", "every 200 ms"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			go func() {
				telnetLogin(dev)
				say(dev, how, "jump1# ")
				s := <-dev.sent
				t.Errorf("typed %q at an ordinary hop", s)
			}()
			start := time.Now()
			if err := loginHop(context.Background(), exp, telnetHop, hopLogWait); err != nil {
				t.Fatalf("loginHop: %v", err)
			}
			took := time.Since(start)
			t.Logf("took %v", took.Round(10*time.Millisecond))
			limit := promptNudgeAfter + 400*time.Millisecond
			if how == "every 200 ms" {
				limit += time.Duration(len(motd)) * 200 * time.Millisecond
			}
			if took > limit {
				t.Errorf("took %v, want under %v", took, limit)
			}
			time.Sleep(300 * time.Millisecond)
		})
	}
	t.Run("three hops", func(t *testing.T) {
		t.Parallel()
		dev, sess := newScriptedDevice()
		exp := newExpecter(sess)
		defer exp.Close()
		typed := make(chan string, 8)
		next := func() { typed <- strings.TrimSpace(<-dev.sent) }
		go func() {
			telnetLogin(dev)
			say(dev, "one piece", "jump1# ")
			next() // ssh ops@192.0.2.12
			dev.say("ssh ops@192.0.2.12\r\nops@192.0.2.12's password: ")
			<-dev.sent
			say(dev, "one piece", "[ops@jump2 ~]$ ")
			next() // ssh ops@192.0.2.13
			dev.say("ssh ops@192.0.2.13\r\nops@192.0.2.13's password: ")
			<-dev.sent
			say(dev, "none", "hop3> ")
			next() // telnet 192.0.2.21
			dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
		}()
		bastions := []model.Bastion{
			{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
			{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
			{Host: "192.0.2.13", Method: model.BastionSSH, Username: "ops", Password: "pw3"},
		}
		devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
		start := time.Now()
		to, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, hopLogWait)
		if err != nil {
			t.Fatalf("traverseBastions: %v", err)
		}
		took := time.Since(start)
		t.Logf("took %v", took.Round(10*time.Millisecond))
		if took > 3*promptNudgeAfter+1200*time.Millisecond {
			t.Errorf("took %v for three hops", took)
		}
		if to.prompt != "hop3>" {
			t.Errorf("last hop prompt = %q", to.prompt)
		}
		for _, want := range []string{"ssh ops@192.0.2.12", "ssh ops@192.0.2.13", "telnet 192.0.2.21"} {
			if got := <-typed; got != want {
				t.Errorf("typed %q, want %q", got, want)
			}
		}
	})
}

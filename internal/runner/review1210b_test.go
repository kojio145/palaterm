package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
)

// Sixth final review 2026-12-10: the jump-host fixes. Lab values only
// (192.0.2.x, ops, lab, jump1).

// loginAfterJump runs what connect runs after the jump hosts: the OS
// profile's login steps, the wait for the prompt, the landing check.
func loginAfterJump(r *Runner, exp *expecter, hop *landing, prof profile.Profile, vars profile.Vars, timeout time.Duration) error {
	ctx := context.Background()
	if err := r.runSteps(ctx, exp, prof.Login, vars, timeout, false, prof.Prompt); err != nil {
		return err
	}
	if n := len(prof.Login); n == 0 || prof.Login[n-1].Sends() {
		if err := r.waitPrompt(ctx, exp, prof, timeout); err != nil {
			return err
		}
	}
	return hop.check(exp)
}

// sentWithin is the next thing the runner typed, "" when nothing came in d.
func sentWithin(dev *scriptedDevice, d time.Duration) (string, bool) {
	select {
	case s := <-dev.sent:
		return s, true
	case <-time.After(d):
		return "", false
	}
}

// A-1: the first SSH jump host prints a log line after its prompt, so the
// output ends on a line break. Its prompt was kept as "", and a jump that
// failed in words reJumpFailed does not know left the Telnet device's
// login on the hop's "jump1#": the command set would have run there.
func TestReview1210bFirstHopLogsThenJumpFallsBack(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	r := New(profile.NewRegistry())
	prof := r.profiles.Get("cisco-ios")
	const wait = 3 * time.Second
	go func() {
		dev.say("Welcome to jump1\r\njump1# ")
		time.Sleep(60 * time.Millisecond)
		dev.say("\r\n12/10 10:00:00 lab: login ok.\r\n")
		<-dev.sent // telnet 192.0.2.21
		dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\n")
		time.Sleep(3500 * time.Millisecond)
		dev.say("% lab: session could not be opened\r\njump1# ")
		hopShell(dev, "jump1# ", nil)
	}()
	bastions := []model.Bastion{{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops", Password: "pw"}}
	devm := &model.Device{Name: "lab-sw1", Host: "192.0.2.21", Conn: model.ConnTelnet, OSType: "cisco-ios", Username: "ops", Password: "pw"}
	to, err := r.traverseBastions(context.Background(), exp, bastions, devm, wait)
	if err != nil {
		t.Fatalf("traverseBastions: %v", err)
	}
	if to.prompt != "jump1#" {
		t.Errorf("hop prompt = %q, want its prompt line", to.prompt)
	}
	err = loginAfterJump(r, exp, to, prof, profile.Vars{User: "ops", Password: "pw"}, wait)
	if err == nil || !strings.Contains(err.Error(), "踏み台のプロンプトと同じため、中止しました") {
		t.Fatalf("err = %v, want the login stopped on the jump host's prompt", err)
	}
}

// The prompt of a hop is the line the output is on, as before; only an
// empty one is looked up among the lines above.
func TestReview1210bHopPrompt(t *testing.T) {
	for text, want := range map[string]string{
		// As currentLine, whenever that is not empty.
		"Welcome\r\njump1# ":                   "jump1#",
		"Welcome\r\n[ops@jump1 ~]$ ":           "[ops@jump1 ~]$",
		"jump1# \r\nlab: usage 23%\r\njump1# ": "jump1#",
		"Welcome\r\njump1# \r\nlab: login ok":  "lab: login ok",
		"\x1b[32mops@jump1\x1b[0m:~$ \x1b[0m":  "ops@jump1:~$",
		// Empty: the last line that ends in a prompt character.
		"Memory usage: 23%\r\njump1# \r\n12/10 10:00:00 lab: login ok.\r\n": "jump1#",
		"jump1# \x1b[K\r\n12/10 10:00:00 lab: login ok.\r\n":                "jump1#",
		"[ops@jump1 ~]$ \r\nlab: port 1 up.\r\nlab: port 2 up.\r\n\r\n":     "[ops@jump1 ~]$",
		"jump1> \r\n": "jump1>",
		"Welcome to jump1.\r\nlab: nothing to see.\r\n": "",
		"": "",
	} {
		if got := hopPrompt(text); got != want {
			t.Errorf("hopPrompt(%q) = %q, want %q", text, got, want)
		}
		if cur := currentLine(text); cur != "" && hopPrompt(text) != cur {
			t.Errorf("hopPrompt(%q) differs from currentLine %q", text, cur)
		}
	}
}

// A-2: the hop's ssh asks to accept the host key later than the three
// seconds jumpToKey watches (a far end slow over its key exchange). The
// question was left unanswered and the login ran out of time.
func TestReview1210bLateHostKeyQuestionOfDevice(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	r := New(profile.NewRegistry())
	prof := r.profiles.Get("cisco-ios")
	const wait = 8 * time.Second
	done := make(chan error, 1)
	go func() {
		bastions := []model.Bastion{{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops", Password: "pw"}}
		devm := &model.Device{Name: "lab-sw1", Host: "192.0.2.21", Conn: model.ConnSSH, OSType: "cisco-ios", Username: "ops", Password: "pw-lab"}
		to, err := r.traverseBastions(context.Background(), exp, bastions, devm, wait)
		if err != nil {
			done <- err
			return
		}
		done <- loginAfterJump(r, exp, to, prof, profile.Vars{User: "ops", Password: "pw-lab"}, wait)
	}()
	dev.say("[ops@jump1 ~]$ ")
	if got := dev.next(t); !strings.HasPrefix(got, "ssh ops@192.0.2.21") {
		t.Fatalf("sent %q, want the jump command", got)
	}
	dev.say("ssh ops@192.0.2.21\r\n")
	time.Sleep(3600 * time.Millisecond)
	dev.say("The authenticity of host '192.0.2.21 (192.0.2.21)' can't be established.\r\nED25519 key fingerprint is SHA256:lab0lab0lab0.\r\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ")
	got, ok := sentWithin(dev, 2*time.Second)
	if !ok || strings.TrimSpace(got) != "yes" {
		t.Fatalf("typed %q (%v), want yes to the late host-key question", got, ok)
	}
	dev.say("\r\nWarning: Permanently added '192.0.2.21' (ED25519) to the list of known hosts.\r\nops@192.0.2.21's password: ")
	if got := dev.next(t); strings.TrimSpace(got) != "pw-lab" {
		t.Fatalf("typed %q, want the password", got)
	}
	dev.say("\r\nlab-sw1#")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("login: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the login did not finish")
	}
	// Once only: the question again is not answered.
	dev.say("\r\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ")
	_ = exp.Expect(context.Background(), `never-lab`, 300*time.Millisecond)
	if s, ok := sentWithin(dev, 200*time.Millisecond); ok {
		t.Errorf("typed %q at a second question", s)
	}
}

// The same between two jump hosts: the wait that reads then is the hop's
// login, and it answers.
func TestReview1210bLateHostKeyQuestionOfHop(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	done := make(chan error, 1)
	go func() {
		bastions := []model.Bastion{
			{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops", Password: "pw1"},
			{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
		}
		devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
		_, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, 8*time.Second)
		done <- err
	}()
	dev.say("[ops@jump1 ~]$ ")
	if got := dev.next(t); !strings.HasPrefix(got, "ssh ops@192.0.2.12") {
		t.Fatalf("sent %q, want the jump command", got)
	}
	dev.say("ssh ops@192.0.2.12\r\n")
	time.Sleep(3600 * time.Millisecond)
	dev.say("The authenticity of host '192.0.2.12 (192.0.2.12)' can't be established.\r\nAre you sure you want to continue connecting (yes/no)? ")
	got, ok := sentWithin(dev, 2*time.Second)
	if !ok || strings.TrimSpace(got) != "yes" {
		t.Fatalf("typed %q (%v), want yes to the late host-key question", got, ok)
	}
	dev.say("\r\nops@192.0.2.12's password: ")
	if got := dev.next(t); strings.TrimSpace(got) != "pw2" {
		t.Fatalf("typed %q, want the hop's password", got)
	}
	dev.say("\r\n[ops@jump2 ~]$ ")
	if got := dev.next(t); !strings.HasPrefix(got, "telnet 192.0.2.21") {
		t.Fatalf("sent %q, want the jump to the device", got)
	}
	dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("traverseBastions: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("traverseBastions did not return")
	}
}

// The watch is on only after an SSH jump that showed nothing, until its
// time, and off again at the next jump: nothing else is ever answered.
func TestReview1210bHostKeyWatchIsNarrow(t *testing.T) {
	t.Parallel()
	const question = "\r\nAre you sure you want to continue connecting (yes/no/[fingerprint])? "
	ask := func(t *testing.T, arm func(*expecter), text string) (string, bool) {
		t.Helper()
		dev, sess := newScriptedDevice()
		exp := newExpecter(sess)
		defer exp.Close()
		arm(exp)
		dev.say(text)
		_ = exp.Expect(context.Background(), `never-lab`, 300*time.Millisecond)
		return sentWithin(dev, 100*time.Millisecond)
	}
	on := func(e *expecter) { e.watchHostKey(time.Now().Add(time.Minute)) }
	if s, ok := ask(t, on, question); !ok || strings.TrimSpace(s) != "yes" {
		t.Errorf("watched: typed %q (%v), want yes", s, ok)
	}
	for name, c := range map[string]struct {
		arm  func(*expecter)
		text string
	}{
		"not watched":          {func(*expecter) {}, question},
		"watch ended":          {func(e *expecter) { on(e); e.watchHostKey(time.Time{}) }, question},
		"past its time":        {func(e *expecter) { e.watchHostKey(time.Now().Add(-time.Second)) }, question},
		"not the tail":         {on, question + "\r\nlab-sw1#"},
		"another question":     {on, "\r\nOverwrite the lab file (yes/no)? "},
		"the words in a line":  {on, "\r\nlab: continue connecting (yes/no) was asked.\r\n"},
		"a login prompt alone": {on, "\r\nUsername: "},
	} {
		if s, ok := ask(t, c.arm, c.text); ok {
			t.Errorf("%s: typed %q", name, s)
		}
	}

	// A Telnet jump that shows nothing does not start the watch.
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	done := make(chan error, 1)
	go func() {
		done <- jumpTo(context.Background(), exp, "", model.BastionTelnet, "192.0.2.21", "ops", 0, false, 8*time.Second)
	}()
	dev.next(t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	dev.say(question)
	_ = exp.Expect(context.Background(), `never-lab`, 300*time.Millisecond)
	if s, ok := sentWithin(dev, 100*time.Millisecond); ok {
		t.Errorf("after a Telnet jump: typed %q", s)
	}
}

// A-3: a jump host whose prompt is followed by escape sequences (erase to
// the end of the line, a color reset) was never at its shell: the wait for
// the first hop ran out the whole login wait.
func TestReview1210bShellPromptWithEscapes(t *testing.T) {
	re, err := compilePattern(reShellTail)
	if err != nil {
		t.Fatal(err)
	}
	done, err := compilePattern(reShellDone)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{
		// As before.
		"jump1# ":               true,
		"jump1#":                true,
		"[ops@jump1 ~]$ ":       true,
		"jump1> \t":             true,
		"lab %":                 true,
		"[~lab]":                true,
		"jump1# show clock":     false,
		"Memory usage: 23%\r\n": false,
		"jump1# \r\n":           false,
		"Password: ":            false,
		// Escape sequences after the prompt.
		"jump1# \x1b[K":                       true,
		"jump1#\x1b[0m ":                      true,
		"\x1b[32mops@jump1\x1b[0m:~$ \x1b[0m": true,
		"jump1> \x1b[?25h\x1b[K":              true,
		"jump1# \x1b[Kshow":                   false,
		"jump1# \x1b[K\r\n":                   false,
	} {
		if got := re.MatchString(text); got != want {
			t.Errorf("reShellTail on %q = %v, want %v", text, got, want)
		}
		if got := done.MatchString(text); got != want {
			t.Errorf("reShellDone on %q = %v, want %v", text, got, want)
		}
	}
}

func TestReview1210bFirstHopPromptWithEscapes(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	type res struct {
		to  *landing
		err error
	}
	done := make(chan res, 1)
	go func() {
		bastions := []model.Bastion{{Host: "192.0.2.11", Method: model.BastionSSH, Username: "ops", Password: "pw"}}
		devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
		to, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, 8*time.Second)
		done <- res{to, err}
	}()
	dev.say("Welcome to jump1\r\n\x1b[32mops@jump1\x1b[0m:~$ \x1b[0m\x1b[K")
	// The prompt standing for a second, not the eight of the login wait.
	if got := dev.next(t); !strings.HasPrefix(got, "telnet 192.0.2.21") {
		t.Fatalf("sent %q, want the jump command", got)
	}
	dev.say("telnet 192.0.2.21\r\nTrying 192.0.2.21...\r\nUsername: ")
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.to.prompt != "ops@jump1:~$" {
			t.Errorf("hop prompt = %q", r.to.prompt)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("traverseBastions did not return")
	}
}

// B-1: a run stopped while the console is being woken types nothing more.
func TestReview1210bWakeSerialStopsTyping(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		wakeSerial(ctx, exp, profile.Profile{Prompt: "#"})
		close(done)
	}()
	dev.takeNudge() // the first round's backspaces and Enter
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("wakeSerial did not return")
	}
	if s, ok := sentWithin(dev, 200*time.Millisecond); ok {
		t.Errorf("typed %d bytes after the stop", len(s))
	}
}

// B-2: the jump host an error names is the one the jump was typed on, by
// its prompt — not the far end out of the jump command's echo.
func TestReview1210bErrorNamesTheHop(t *testing.T) {
	t.Parallel()
	for prompt, want := range map[string]string{
		"[ops@jump1 ~]$": "踏み台 ops@jump1",
		"ops@jump1:~$":   "踏み台 ops@jump1",
		"jump1#":         "踏み台",
		"$":              "踏み台",
		"":               "踏み台",
	} {
		if got := shellName(prompt); got != want {
			t.Errorf("shellName(%q) = %q, want %q", prompt, got, want)
		}
	}
	for _, c := range []struct{ prompt, want, not string }{
		{"[ops@jump1 ~]$ ", "踏み台 ops@jump1 で 192.0.2.21 へ", "踏み台 admin@"},
		{"jump1# ", "踏み台 で 192.0.2.21 へ", "踏み台 admin@"},
	} {
		dev, sess := newScriptedDevice()
		exp := newExpecter(sess)
		done := make(chan error, 1)
		dev.say(c.prompt)
		time.Sleep(100 * time.Millisecond)
		go func() {
			_, err := jumpToKey(context.Background(), exp, "", model.BastionSSH, "192.0.2.21", "admin", 0, model.AuthPassword, "", false, 5*time.Second)
			done <- err
		}()
		dev.next(t)
		dev.say("ssh admin@192.0.2.21\r\nEnter passphrase for key '/home/ops/.ssh/id_ed25519': ")
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), c.not) {
				t.Errorf("prompt %q: err = %v, want %q", c.prompt, err, c.want)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("jump did not return")
		}
		exp.Close()
	}
}

// B-3: "command not found" is the jump failing only on a line that names
// the jump command.
func TestReview1210bCommandNotFound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line  string
		typed string
		fail  bool
	}{
		{"bash: ssh: command not found", "ssh", true},
		{"-bash: ssh: command not found", "ssh", true},
		{"-bash: telnet: command not found", "telnet", true},
		{"zsh: command not found: ssh", "ssh", true},
		{"bash: ssh: command not found", "", true},
		{"bash: SSH: command not found", "", true},
		// The jump command is another program: its first word counts.
		{"bash: hopssh: command not found", "hopssh", true},
		{"zsh: command not found: hopssh", "hopssh", true},
		{"bash: hopssh: command not found", "", false},
		// A login script of the far end.
		{"-bash: lab-motd: command not found", "ssh", false},
		{"bash: fortune: command not found", "telnet", false},
		{"bash: ssh-agent: command not found", "ssh", false},
		{"zsh: command not found: lab-motd", "ssh", false},
		// The other words are as they were.
		{"ssh: connect to host 192.0.2.21 port 22: Connection refused", "ssh", true},
		{"Connection closed by foreign host.", "telnet", true},
		{"% Unknown command or computer name, or unable to find computer address", "telnet", true},
	} {
		got := jumpFailLine("lab line\r\n"+c.line+"\r\njump1# ", c.typed)
		if (got != "") != c.fail || (c.fail && got != c.line) {
			t.Errorf("jumpFailLine(%q, %q) = %q, want fail=%v", c.line, c.typed, got, c.fail)
		}
	}
	// A real failure after a login script's line is still read.
	if got := jumpFailLine("-bash: lab-motd: command not found\r\nssh: connect to host 192.0.2.21 port 22: Connection refused\r\n", "ssh"); !strings.HasPrefix(got, "ssh: connect to host") {
		t.Errorf("a failure after a login script's line: %q", got)
	}

	// A far end entered with a key whose login script prints the words: in.
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	type res struct {
		keyed bool
		err   error
	}
	done := make(chan res, 1)
	dev.say("[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	go func() {
		k, err := jumpToKey(context.Background(), exp, "", model.BastionSSH, "192.0.2.21", "ops", 0, model.AuthPublicKey, "", false, 5*time.Second)
		done <- res{k, err}
	}()
	dev.next(t)
	dev.say("ssh ops@192.0.2.21\r\n-bash: lab-motd: command not found\r\n[ops@srv1 ~]$ ")
	select {
	case r := <-done:
		if r.err != nil || !r.keyed {
			t.Errorf("keyed=%v err=%v, want in with the key", r.keyed, r.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("jump did not return")
	}

	// A jump command of another name that the hop does not have: failed.
	dev2, sess2 := newScriptedDevice()
	exp2 := newExpecter(sess2)
	defer exp2.Close()
	done2 := make(chan error, 1)
	dev2.say("[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	go func() {
		_, err := jumpToKey(context.Background(), exp2, "/opt/lab/bin/hopssh {user}@{host}", model.BastionSSH, "192.0.2.21", "ops", 0, model.AuthPassword, "", false, 5*time.Second)
		done2 <- err
	}()
	if got := dev2.next(t); !strings.HasPrefix(got, "/opt/lab/bin/hopssh ops@192.0.2.21") {
		t.Fatalf("typed %q", got)
	}
	if got := exp2.jumpTyped(); got != "hopssh" {
		t.Errorf("jumpTyped = %q", got)
	}
	dev2.say("\r\nbash: hopssh: command not found\r\n[ops@jump1 ~]$ ")
	select {
	case err := <-done2:
		if err == nil || !strings.Contains(err.Error(), "hopssh: command not found") {
			t.Errorf("err = %v, want the jump failed by the hop's line", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("jump did not return")
	}
}

// Diff review 2026-12-10: only the first word of the jump command was
// remembered, so with "TERM=vt100 hopssh …" the hop's "hopssh: command not
// found" passed for a line of the far end and the jump read as through.
func TestReview1210bCommandNotFoundNamesAnyProgramWord(t *testing.T) {
	e := &expecter{}
	e.setJumpTyped("TERM=vt100 /opt/lab/bin/hopssh -p 22 ops@192.0.2.20")
	if got := e.jumpTyped(); got != "hopssh" {
		t.Fatalf("jumpTyped = %q", got)
	}
	if jumpFailLine("bash: hopssh: command not found\r\n$ ", e.jumpTyped()) == "" {
		t.Error("the hop's own command not found is not read as a failed jump")
	}
	if jumpFailLine("-bash: lab-motd: command not found\r\n$ ", e.jumpTyped()) != "" {
		t.Error("a login script's command not found is read as a failed jump")
	}
	e.setJumpTyped("sudo telnet 192.0.2.20 23")
	if got := e.jumpTyped(); got != "sudo telnet" {
		t.Fatalf("jumpTyped = %q", got)
	}
}

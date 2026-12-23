package runner

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/kojio145/palaterm/internal/model"
)

// Prompts commonly seen while logging into / hopping through jump hosts.
// A login or password prompt is the line the hop is on now (the tail of the
// output), not the words anywhere in it: a hop entered with a key greets
// with "Last login: …", which read as a login prompt had the user name
// typed into that hop's shell, and "command not found" then failed the run
// (review 2026-10-24).
const (
	reLogin    = `(?i)(login|username):[ \t]*\z`
	rePassword = `(?i)password:[ \t]*\z`
	// reCredPrompt is either: a hop waiting for a credential.
	reCredPrompt = `(?i)(login|username|password):[ \t]*\z`
	reYesNo      = `(?i)\(yes/no`
	// OpenSSH on a hop asking for the passphrase of a key kept on that hop
	// ("Enter passphrase for key '/home/u/.ssh/id_rsa':"): the next hop or
	// the device takes the key that lives on the jump host, not one on this PC.
	// It is the whole of the line the hop is on now, head to tail: the words
	// inside a far end's banner must not be answered with the passphrase of
	// a key on the hop (review 2026-11-01).
	rePassphrase = `(?i)(?:^|[\r\n])[ \t]*enter passphrase for key '[^'\r\n]*':[ \t]*\z`
	// reShellDone is a generic shell prompt ending the output, after landing
	// on a hop (the tail, like reShellTail: "$" alone ran through line
	// breaks, so a MOTD line ending in "%" passed for the prompt). Blanks
	// and the escape sequences a shell prints after its prompt may follow,
	// as after a device's prompt (tailPad): a hop whose prompt ends in
	// "\x1b[K" or a color reset was never at its shell (review 2026-12-10).
	reShellDone = `[>#$%\]]` + tailPad
	// reShellTail is a shell prompt as the line the hop is on now: with the
	// far end silent on it for a while, the hop is in (see expectHop).
	reShellTail = `[>#$%\]]` + tailPad
)

// traverseBastions walks the jump-host chain and then jumps to the device,
// leaving the stream sitting at the device's pre-login banner so the device's
// OS profile can drive the final login.
//
// hop[0] transport is already open (SSH authed at transport, or raw Telnet).
// For each subsequent hop, and finally the device, it issues an ssh/telnet
// command from the current shell and answers the intermediate login prompts.
func (r *Runner) traverseBastions(ctx context.Context, exp *expecter, bastions []model.Bastion, dev *model.Device, timeout time.Duration) (*landing, error) {
	exp.setHopHead(bastions[0].Method != model.BastionTelnet)
	// Log into the first hop if it was reached by Telnet (SSH already authed).
	if bastions[0].Method == model.BastionTelnet {
		if err := loginHop(ctx, exp, bastions[0], timeout); err != nil {
			return nil, hopFailure(1, err)
		}
	} else {
		// Wait until the first SSH bastion's shell prompt appears: a prompt
		// character ending the output, and silence after it (atShell). The
		// first such character anywhere stopped inside a MOTD ("Memory
		// usage: 23%", "# Authorized use only #"), and that line, saved as
		// the hop's prompt, disarmed the back-at-the-hop checks below
		// (review 2026-11-01).
		waitShell(ctx, exp, timeout)
	}
	exp.setHopMark()

	// Hop from each bastion to the next. The jump command is typed on the
	// PREVIOUS hop's shell, so that hop's JumpCommand template applies.
	for i := 1; i < len(bastions); i++ {
		next := bastions[i]
		from := landing{target: next.Host, prompt: hopPrompt(exp.Transcript()), mark: exp.Mark()}
		keyed, err := jumpToKey(ctx, exp, bastions[i-1].JumpCommand, next.Method, next.Host, next.Username, next.Port, next.AuthMethod, next.KeyPassphrase, next.LegacyAlgos, timeout)
		if err != nil {
			return nil, fmt.Errorf("踏み台%d段目へのジャンプに失敗: %w", i+1, err)
		}
		if keyed {
			err = settleHop(ctx, exp, next, from, timeout)
		} else {
			err = loginHopFrom(ctx, exp, next, from, timeout)
		}
		if err != nil {
			return nil, hopFailure(i+1, err)
		}
		// The shell reached must not be the one the jump was typed on.
		if err := from.check(exp); err != nil {
			return nil, fmt.Errorf("踏み台%d段目へのジャンプに失敗: %w", i+1, err)
		}
	}

	// Final jump from the last bastion to the device. The device's OS profile
	// handles its own login prompts, so we only issue the jump command (and
	// accept an SSH host-key prompt if it appears).
	method := model.BastionTelnet
	if dev.Conn == model.ConnSSH {
		method = model.BastionSSH
	}
	last := bastions[len(bastions)-1]
	to := &landing{target: dev.Host, prompt: hopPrompt(exp.Transcript()), mark: exp.Mark(),
		// An SSH device on a password shows a login or password prompt
		// before any shell: none seen, nothing was logged into (see check).
		needLogin: method == model.BastionSSH && dev.AuthMethod != model.AuthPublicKey}
	exp.setHopsDone()
	keyed, err := jumpToKey(ctx, exp, last.JumpCommand, method, dev.Host, dev.Username, dev.Port, dev.AuthMethod, dev.KeyPassphrase, dev.LegacyAlgos, timeout)
	if err != nil {
		return nil, fmt.Errorf("機器へのジャンプに失敗: %w", err)
	}
	to.keyed = keyed
	return to, nil
}

// waitShell waits, up to timeout, for the hop to sit at a shell prompt
// (atShell). Nothing to report: what follows reads the prompt line itself.
func waitShell(ctx context.Context, exp *expecter, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) && !atShell(exp) && !exp.Closed() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// A jump that fails does not always say so at once. A refused port answers
// within moments, but a device that does not answer at all leaves the hop's
// ssh or telnet waiting 20–75 seconds before it prints "Connection timed
// out" and drops back to the hop's own prompt — long after the jump counted
// as through. The device's login steps then ran against the hop, and a hop
// whose prompt ends in "#" or ">" (a router used as the jump host) passed
// for the device: the command set ran on the jump host (review 2026-10-22).
//
// Three checks close that, each on its own evidence:
//
//   - reJumpFailed: the words ssh, telnet and router CLIs use for a
//     connection that did not happen (OpenSSH, Linux telnet, Cisco IOS);
//   - the hop's prompt line, as it stood before the jump command, coming
//     back at the tail before anything was logged into;
//   - after the login, a prompt identical to that hop's (see landing.check).
//
// The words count at the start of a line only — after the program's own
// prefix ("ssh:", "telnet:", "bash: ssh:", "ssh_exchange_identification:
// read:") and OpenSSH's "connect to host X port N:" — never in the middle
// of a sentence: a login banner's "Unauthorized users will be disconnected
// from the network." ended the jump as failed (review 2026-11-07 F-A-3).
var reJumpFailed = regexp.MustCompile(`(?im)^[ \t]*(?:\[?(?:[A-Za-z0-9_.@\-]+:[ \t]+)*(?:connect to (?:host|address) \S+(?: port \S+)?:[ \t]+)?)?(?:connection refused|connection timed out|operation timed out|no route to host|network is unreachable|host is unreachable|could not resolve|name or service not known|unknown host|connection closed by|closed by foreign host|connection reset by|unable to connect to remote host|host key verification failed|kex_exchange_identification|permission denied \(|command not found|too many authentication failures|received disconnect from|disconnected from|connection to \S+ closed|bad port)|^[ \t]*%[ \t]*(?:connection|destination unreachable|unknown command or computer name|bad ip address|host|invalid input)`)

// jumpFailLine is the hop's line saying the jump failed ("" for none), cut
// to a readable length, escape sequences and control characters out.
//
// "command not found" is the jump failing only on a line that names the
// jump command — ssh, telnet, or a program word of the command typed
// (typed, for a hop whose jump command is another program): "bash: ssh:
// command not found", "zsh: command not found: ssh". A far end entered
// with a key whose login script prints "-bash: lab-motd: command not
// found" is in, and was stopped as a failed jump (review 2026-12-10 B-3).
func jumpFailLine(text string, typed ...string) string {
	text = cleanTerminal(text)
	for _, loc := range reJumpFailed.FindAllStringIndex(text, -1) {
		start := strings.LastIndexAny(text[:loc[0]], "\r\n") + 1
		end := len(text)
		if j := strings.IndexAny(text[loc[0]:], "\r\n"); j >= 0 {
			end = loc[0] + j
		}
		if strings.HasSuffix(strings.ToLower(text[loc[0]:loc[1]]), "command not found") && !namesJumpCommand(text[start:end], typed) {
			continue
		}
		return lastLine(text[start:end])
	}
	return ""
}

// namesJumpCommand reports that line has ssh, telnet or one of typed as a
// word of its own ("ssh-agent" is another program).
func namesJumpCommand(line string, typed []string) bool {
	words := strings.FieldsFunc(strings.ToLower(line), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_.+-", r))
	})
	for _, w := range words {
		if w == "ssh" || w == "telnet" {
			return true
		}
		for _, t := range typed {
			for _, tw := range strings.Fields(strings.ToLower(t)) {
				if w == tw {
					return true
				}
			}
		}
	}
	return false
}

// jumpAdvice is what to check for the failure a hop reported.
func jumpAdvice(line string) string {
	l := strings.ToLower(line)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(l, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("refused"):
		return "宛先のポート番号と、機器側で SSH / Telnet が有効か（アクセス制限がないか）を確認してください"
	case has("could not resolve", "name or service", "unknown host", "computer name", "bad ip"):
		return "アドレス（ホスト名）のつづりと、踏み台での名前解決を確認してください"
	case has("host key verification"):
		return "踏み台に記録されたこの機器のホストキーが、今の機器と違います（機器の交換など）。踏み台の ~/.ssh/known_hosts から該当する行を消してから実行してください"
	case has("permission denied"):
		return "踏み台の ssh が認証で拒否されました。ユーザー名と、その機器の SSH 認証方式（パスワード／公開鍵）を確認してください"
	case has("command not found", "invalid input"):
		return "踏み台がジャンプコマンドを受け付けません。踏み台の「ジャンプコマンド」欄（ssh / telnet の書き方）を確認してください"
	case has("closed", "reset", "kex_exchange"):
		return "機器側が接続を切りました。機器のアクセス制限（許可する接続元）や同時ログイン数の上限を確認してください"
	}
	return "アドレスとポート、踏み台からその機器へ通信できるか（経路・アクセス制限）を確認してください"
}

// jumpError is a jump the hop reported (or showed) as failed: the run stops
// there and says why, instead of logging into the hop as if it were the far
// end.
type jumpError struct{ msg string }

func (e *jumpError) Error() string { return e.msg }

// hopError is any failure on the way through the jump hosts (a hop's login,
// a jump between hops): the line, if still open, is on a jump host.
type hopError struct{ err error }

func (e *hopError) Error() string { return e.err.Error() }
func (e *hopError) Unwrap() error { return e.err }

// hopLoginError is a jump host's own login that failed: the line is at that
// hop's login or password prompt, not at a shell (review 2026-10-23: the
// terminal window said "back on the jump host's shell" there, and an ssh
// command typed on that advice went into a password prompt).
type hopLoginError struct{ err error }

func (e *hopLoginError) Error() string { return e.err.Error() }
func (e *hopLoginError) Unwrap() error { return e.err }

// hopFailure is what a login into hop n that did not reach its shell
// returns. The jump itself failing while the login was awaited — the hop's
// ssh giving up late, the previous hop's prompt back — is a jumpError: the
// line is on the previous hop's shell, and the terminal window must say so
// (wrapped as a login failure it said "at the hop's login prompt", review
// 2026-10-24). Anything else stopped at the hop's own prompts.
func hopFailure(n int, err error) error {
	var je *jumpError
	if errors.As(err, &je) {
		return fmt.Errorf("踏み台%d段目へのジャンプに失敗: %w", n, err)
	}
	return &hopLoginError{fmt.Errorf("踏み台%d段目のログインに失敗: %w", n, err)}
}

// AtJumpHost reports whether a failed login left the line on a jump host's
// shell rather than the device: the terminal window must not offer that
// shell as the device's screen. A hop's failed login is AtJumpLogin instead.
func AtJumpHost(err error) bool {
	var j *jumpError
	var h *hopError
	return (errors.As(err, &j) || errors.As(err, &h)) && !AtJumpLogin(err)
}

// AtJumpLogin reports whether a failed login left the line at a jump host's
// own login or password prompt.
func AtJumpLogin(err error) bool {
	var l *hopLoginError
	return errors.As(err, &l)
}

func failedJump(target, line string) error {
	return &jumpError{fmt.Sprintf("踏み台から %s へ接続できませんでした（踏み台の表示: %q）。%s", target, line, jumpAdvice(line))}
}

// jumpFailure inspects what arrived since the jump command (text) for a
// failed jump: the hop's failure words, or its own prompt (from) back at
// the tail. nil when neither is there. typed is the jump command's program
// words (see jumpFailLine).
func jumpFailure(text, target, from string, typed ...string) error {
	if line := jumpFailLine(text, typed...); line != "" {
		return failedJump(target, line)
	}
	if atPrompt(text, from) {
		return &jumpError{fmt.Sprintf("踏み台から %s へ接続できず、踏み台のプロンプト（%q）に戻りました。アドレスとポート、踏み台からその機器へ通信できるか（経路・アクセス制限）を確認してください", target, from)}
	}
	return nil
}

// currentLine is the line output is on now — after the last line break,
// escape sequences out, trimmed. At a shell that is its prompt.
func currentLine(text string) string {
	text = reEscape.ReplaceAllString(text, "")
	if i := strings.LastIndexAny(text, "\r\n"); i >= 0 {
		text = text[i+1:]
	}
	return strings.TrimSpace(text)
}

// hopPrompt is the prompt of the hop a jump is about to be typed on: the
// line the output is on now (currentLine). A hop that prints a line of its
// own after its prompt ("jump1# ", then a log line and a line break) leaves
// that line empty, and an empty prompt switched off every back-at-the-hop
// check of the jump: a jump that failed in words reJumpFailed does not know
// then passed the hop's shell for the device (review 2026-12-10 A-1). There
// the prompt is the last line of the output that ends in a prompt
// character. Nothing is typed to find it.
func hopPrompt(text string) string {
	if cur := currentLine(text); cur != "" {
		return cur
	}
	text = reEscape.ReplaceAllString(text, "")
	for end := len(text); end > 0; {
		start := strings.LastIndexAny(text[:end], "\r\n") + 1
		if line := strings.TrimSpace(text[start:end]); line != "" && strings.ContainsRune(`>#$%]`, rune(line[len(line)-1])) {
			return line
		}
		end = start - 1
	}
	return ""
}

// atPrompt reports that text ends on prompt, a hop's prompt line. Only a
// prompt that names something counts ("jump1#", "[ops@jump1 ~]$"): a bare
// "$" or "#" is what any host may show.
func atPrompt(text, prompt string) bool {
	if !distinctPrompt(prompt) {
		return false
	}
	return currentLine(text) == prompt
}

func distinctPrompt(p string) bool {
	for _, r := range p {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// landing is a jump about to be made: where to (target), the prompt of the
// hop it is typed on, and where in the transcript it starts. needLogin says
// the far end must show a login or password prompt before any shell (an
// SSH device on a password); keyed that the hop's ssh went straight in with
// a key (jumpToKey), so none is due after all.
type landing struct {
	target    string
	prompt    string
	mark      int
	needLogin bool
	keyed     bool
}

// check refuses a login that ended on the hop the jump was typed on rather
// than on the far end. Run there, the command set would run on the jump
// host (review 2026-10-22). The evidence, each on its own:
//
//   - the hop's words for a jump that failed (reJumpFailed), before any
//     login prompt of the far end — a hop's ssh giving up late, after the
//     login steps had started. Read whatever the hop's prompt looks like:
//     behind a prompt that names nothing ("# ", "$ ") it went unread, and
//     the hop's "# " then passed for the device's "#" (review 2026-11-01);
//   - the prompt line being the hop's own, named or not: a login that
//     worked shows the far end's prompt, and two shells on the same bare
//     "$ " are not told apart either way;
//   - for an SSH device on a password (needLogin), no login or password
//     prompt having shown since the jump: nothing was logged into, whatever
//     prompt is there now (a hop whose ssh entered with a key, keyed, is
//     the exception: no prompt is due then).
func (l *landing) check(exp *expecter) error {
	if l == nil {
		return nil
	}
	since := exp.Since(l.mark)
	before := since
	loggedIn := false
	if loc := reLoginOrPassword.FindStringIndex(since); loc != nil {
		// After the far end's first login prompt the text is the far end's
		// (a banner may well say "connection closed").
		before, loggedIn = since[:loc[0]], true
	}
	if line := jumpFailLine(before, exp.jumpTyped()); line != "" {
		return failedJump(l.target, line)
	}
	if l.prompt != "" && currentLine(exp.Transcript()) == l.prompt {
		if !distinctPrompt(l.prompt) && l.keyed {
			// The hop's ssh went straight in with a key and said nothing of
			// a failure (jumpFailLine above): two shells on the same bare
			// "$ " cannot be told apart, and the owner chose to let this
			// one through (a chain of jump hosts with plain prompts and
			// keys) rather than stop it.
			return nil
		}
		if !distinctPrompt(l.prompt) {
			return &jumpError{fmt.Sprintf("ログイン後のプロンプト（%q）が踏み台のプロンプトと同じため、中止しました。踏み台から %s への接続に失敗して、踏み台に戻っている可能性があります。踏み台のプロンプトにホスト名が無い（「$ 」「# 」だけ）場合は、踏み台のプロンプト（PS1 など）にホスト名を入れると区別できます", l.prompt, l.target)}
		}
		return &jumpError{fmt.Sprintf("ログイン後のプロンプト（%q）が踏み台のプロンプトと同じため、中止しました。踏み台から %s への接続に失敗して、踏み台に戻っている可能性があります。機器と踏み台のホスト名が同じ場合は、どちらかのホスト名を変えてください", l.prompt, l.target)}
	}
	if l.needLogin && !l.keyed && !loggedIn {
		return &jumpError{fmt.Sprintf("踏み台から %s へ入った後、ログインやパスワードの入力待ちが一度も出ないままプロンプトになったため、中止しました。踏み台から機器への接続に失敗して、踏み台に戻っている可能性があります。踏み台の上の鍵で入る機器なら、その機器の SSH 認証方式を「公開鍵」にしてください", l.target)}
	}
	return nil
}

// failed explains a login through the jump that did not complete: the hop
// reported the jump as failed before any login prompt arrived. nil when
// nothing says so (the login failed for its own reasons).
func (l *landing) failed(exp *expecter) error {
	if l == nil {
		return nil
	}
	since := exp.Since(l.mark)
	// Only what came before the far end's first login prompt: after it, the
	// text is the far end's (a banner may well say "connection closed").
	if loc := reLoginOrPassword.FindStringIndex(since); loc != nil && !atPrompt(since, l.prompt) {
		since = since[:loc[0]]
	}
	return jumpFailure(since, l.target, l.prompt, exp.jumpTyped())
}

// reLoginOrPassword is a login or password prompt's words wherever they
// stand in a transcript (not only at its tail, as reLogin and rePassword
// want them): where the far end's first prompt began.
var reLoginOrPassword = regexp.MustCompile(`(?i)login:|username:|password:`)

// OpenSSH on a jump host refuses an old device's algorithms by default and
// says so in one line, naming what the device offered:
//
//	Unable to negotiate with 10.0.0.1 port 22: no matching host key type found. Their offer: ssh-dss
//
// That happened in the field on an ALAXALA reached through a Linux jump
// host (2026-10-11): the switch has a DSA host key only, the hop's OpenSSH
// dropped ssh-dss years ago, the ssh command died at once and the run sat
// waiting for a login prompt that was never coming. The offer is exactly
// the information needed to retry, so jumpTo does: it re-issues the ssh
// command with the offered algorithms allowed for that one category
// (-o HostKeyAlgorithms=+ssh-dss, KexAlgorithms, Ciphers, MACs) and keeps
// going until the negotiation passes or nothing new is learned.
const reNegotiate = `Unable to negotiate`

var reNegotiateDetail = regexp.MustCompile(`no matching (host key type|key exchange method|cipher|MAC) found\. Their offer: ([^\s]+)`)

var negotiateOption = map[string]string{
	"host key type":       "HostKeyAlgorithms",
	"key exchange method": "KexAlgorithms",
	"cipher":              "Ciphers",
	"MAC":                 "MACs",
}

// maxNegotiateRetries bounds the retries: one per category at most.
const maxNegotiateRetries = 4

// jumpTo issues an ssh/telnet command toward host and clears an SSH host-key
// confirmation if the far end asks for one. A non-empty template overrides the
// standard command; {user} {host} {port} are substituted (port 0 => "").
// An OpenSSH "Unable to negotiate" refusal is answered by retrying with the
// device's offered algorithms allowed (see reNegotiate).
func jumpTo(ctx context.Context, exp *expecter, template string, method model.BastionMethod, host, user string, port int, legacy bool, timeout time.Duration) error {
	_, err := jumpToKey(ctx, exp, template, method, host, user, port, model.AuthPassword, "", legacy, timeout)
	return err
}

// jumpToKey is jumpTo that also answers the hop's ssh asking for the
// passphrase of a key kept on the hop (see rePassphrase) with passphrase —
// the 秘密鍵のパスフレーズ of the device or bastion being reached. keyed
// reports that it did: the far end then logs in with the key, and no login
// or password prompt follows.
//
// auth is the far end's SSH authentication method: the passphrase goes only
// when it is 公開鍵 — a password-authenticated far end that asks for one is
// not the hop's ssh talking but the far end's banner, and the passphrase of
// a key kept on the hop is nothing it should learn. legacy is the far end's
// レガシー暗号を許可: only then is a refused negotiation retried with the
// offered (old) algorithms allowed, as a direct connection would only offer
// them with it set.
func jumpToKey(ctx context.Context, exp *expecter, template string, method model.BastionMethod, host, user string, port int, auth model.AuthMethod, passphrase string, legacy bool, timeout time.Duration) (keyed bool, err error) {
	// The user name is typed into the hop's shell. Checked here, on the value
	// actually used — a device on its group's default credentials sends the
	// group's name, which the device's own checks never see.
	if !model.ShellSafeWord(user) {
		return false, fmt.Errorf("踏み台で使うユーザー名に使えない文字（空白・記号 ; | & $ など）が含まれています: %q", user)
	}
	cmd := buildJumpCommand(template, method, host, user, port)
	exp.setJumpTyped(cmd)
	exp.watchHostKey(time.Time{}) // the jump before this one is over
	// The hop's prompt as it stands now: seen again before anything else, the
	// jump fell straight back to the hop (see reJumpFailed).
	from := currentLine(exp.Transcript())
	var extra []string
	answered := false // this jump's host-key question has had its yes
	for attempt := 0; ; attempt++ {
		exp.Drain()
		if err := exp.Send(withSSHOptions(cmd, extra)); err != nil {
			return false, err
		}
		sent := time.Now()
		// A first-connection host-key prompt, or OpenSSH refusing the far
		// end's algorithms, both show up within moments of the command. The
		// far end's own login prompt showing up instead means the jump is
		// through: return at once and leave that prompt unconsumed for the
		// OS profile (or loginHop) to answer.
		seen, err := jumpSeen(ctx, exp, host, from)
		if err != nil {
			return false, err
		}
		if seen == "yesno" {
			_ = exp.Expect(ctx, reYesNo, time.Second)
			exp.Drain()
			_ = exp.Send("yes")
			answered = true
			// The key's passphrase is asked after the host key is accepted.
			if seen, err = jumpSeen(ctx, exp, host, from); err != nil {
				return false, err
			}
		}
		if seen == "passphrase" {
			if auth != model.AuthPublicKey {
				return false, fmt.Errorf("%s で %s へ入るときに鍵のパスフレーズを聞かれましたが、この接続先の SSH 認証方式は「公開鍵」ではないため送りませんでした。踏み台の上にある鍵で入るなら、その機器（踏み台なら踏み台）の認証方式を「公開鍵」にしてパスフレーズを「秘密鍵のパスフレーズ」欄に入れてください", shellName(from), host)
			}
			return true, answerPassphrase(ctx, exp, host, from, passphrase)
		}
		if seen == "shell" {
			return true, nil // in without a prompt: none is coming
		}
		if seen != "negotiate" {
			if seen == "" && method == model.BastionSSH && !answered {
				// Nothing yet: the far end is on its way, and whoever logs
				// into it waits for its prompt from here. A host-key
				// question arriving in that wait is still answered, for as
				// long as the login may take (see watchHostKey). One answered
				// above is not asked again: a second "yes" would go to
				// whatever shows those words next.
				exp.watchHostKey(sent.Add(timeout))
			}
			return false, nil
		}
		// Let the line finish so the offer is readable, then land back on the
		// hop's shell before typing again.
		_ = exp.Expect(ctx, `Their offer: [^\s]+`, 2*time.Second)
		opt := negotiateFix(exp.Transcript())
		_ = exp.Expect(ctx, reShellDone, 3*time.Second)
		if !legacy {
			return false, fmt.Errorf("%s の ssh が %s と暗号方式を合意できません（%s）。機器が古い方式しか持たない場合は、その機器（踏み台なら踏み台）の「レガシー暗号を許可」をオンにするか、踏み台のジャンプコマンド欄で -o オプションを指定してください", shellName(from), host, lastNegotiateLine(exp.Transcript()))
		}
		if opt == "" || attempt >= maxNegotiateRetries || containsStr(extra, opt) {
			return false, fmt.Errorf("%s の ssh が %s と暗号方式を合意できません（%s）。機器が古い方式しか持たない場合は踏み台のジャンプコマンド欄で -o オプションを指定してください", shellName(from), host, lastNegotiateLine(exp.Transcript()))
		}
		extra = append(extra, opt)
	}
}

// jumpSeen watches the moments after a jump command (or the "yes" to a host
// key) for what the hop's ssh says: "negotiate", "yesno", "passphrase",
// "login" (the far end's own login or password prompt), "shell" (the far
// end's shell prompt, with no login asked: a key on the hop, or an agent,
// let it straight in), or "" (nothing yet: the far end is on its way). A
// prompt is left unconsumed for whoever answers it. A jump the hop reports
// as failed — its failure words, or its own prompt (from) back — is an error
// naming target (see reJumpFailed).
func jumpSeen(ctx context.Context, exp *expecter, target, from string) (string, error) {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		switch {
		case exp.Seen(reNegotiate):
			return "negotiate", nil
		case exp.Seen(reYesNo):
			return "yesno", nil
		case exp.Seen(rePassphrase):
			return "passphrase", nil
		case exp.Seen(reCredPrompt):
			return "login", nil
		}
		if err := jumpFailure(exp.Pending(), target, from, exp.jumpTyped()); err != nil {
			return "", err
		}
		if atShell(exp) {
			return "shell", nil
		}
		if exp.Closed() {
			return "", ErrClosed
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return "", nil
}

// answerPassphrase sends the key passphrase the hop's ssh asked for. Asked
// again, the passphrase was wrong: said so, instead of waiting out a login
// that will not come (OpenSSH asks three times, then falls back or gives up).
// from is the hop's prompt line, which names it in the errors (shellName).
func answerPassphrase(ctx context.Context, exp *expecter, host, from, passphrase string) error {
	if passphrase == "" {
		return fmt.Errorf("%s で %s へ入る鍵のパスフレーズを聞かれましたが、「秘密鍵のパスフレーズ」が空です。その機器（踏み台なら踏み台）の SSH 認証方式を「公開鍵」にし、踏み台の上にある鍵のパスフレーズを「秘密鍵のパスフレーズ」欄に入れてください（踏み台経由では秘密鍵ファイル欄は使いません）", shellName(from), host)
	}
	_ = exp.Expect(ctx, rePassphrase, time.Second)
	exp.Drain()
	if err := exp.Send(passphrase); err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if exp.Seen(rePassphrase) {
			return fmt.Errorf("%s で %s へ入る鍵のパスフレーズが違うため、入れませんでした（「秘密鍵のパスフレーズ」欄を確認してください）", shellName(from), host)
		}
		// The key refused ("Permission denied (publickey)."), the hop's shell
		// prompt follows: that prompt is no sign of having arrived.
		if line := jumpFailLine(exp.Pending(), exp.jumpTyped()); line != "" {
			return failedJump(host, line)
		}
		// A shell prompt counts once the far end has left it standing
		// (atShell): a MOTD line ending in "%" or "#" is not one (review
		// 2026-12-04 A-2).
		if atShell(exp) || exp.Seen(reCredPrompt) {
			return nil
		}
		if exp.Closed() {
			return ErrClosed
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// negotiateFix turns the newest "Unable to negotiate" line of a transcript
// into the ssh -o option that allows what the device offered ("" if the
// line is not one OpenSSH wrote).
func negotiateFix(transcript string) string {
	m := reNegotiateDetail.FindAllStringSubmatch(transcript, -1)
	if len(m) == 0 {
		return ""
	}
	last := m[len(m)-1]
	// The offer is the far end's own words, typed back into the hop's shell:
	// only algorithm names get through (a ";", "$(" or "|" in a forged offer
	// would otherwise run on the jump host). Anything else ends the retry.
	if !reAlgoList.MatchString(last[2]) {
		return ""
	}
	return negotiateOption[last[1]] + "=+" + last[2]
}

// reAlgoList is a comma-separated list of SSH algorithm names
// ("ssh-dss", "diffie-hellman-group1-sha1", "aes128-cbc,3des-cbc",
// "hmac-sha1-96@openssh.com").
var reAlgoList = regexp.MustCompile(`^[A-Za-z0-9@._+-]+(,[A-Za-z0-9@._+-]+)*$`)

// withSSHOptions puts "-o k=v" options right after the ssh word of cmd, so
// both the standard "ssh user@host" and a template like "ssh -p 2222 …" keep
// working. A command that is not ssh at all is left alone.
func withSSHOptions(cmd string, opts []string) string {
	if len(opts) == 0 || !strings.HasPrefix(cmd, "ssh ") {
		return cmd
	}
	var b strings.Builder
	b.WriteString("ssh")
	for _, o := range opts {
		b.WriteString(" -o ")
		b.WriteString(o)
	}
	b.WriteString(cmd[len("ssh"):])
	return b.String()
}

func lastNegotiateLine(transcript string) string {
	i := strings.LastIndex(transcript, "Unable to negotiate")
	if i < 0 {
		return ""
	}
	line := transcript[i:]
	if j := strings.IndexAny(line, "\r\n"); j >= 0 {
		line = line[:j]
	}
	return strings.TrimSpace(line)
}

// reUserAtHost is a "user@host" as a shell prompt shows it.
var reUserAtHost = regexp.MustCompile(`\[?([A-Za-z0-9._-]+@[A-Za-z0-9._-]+)`)

// shellName names the hop in an error by the "user@host" of its prompt
// line (prompt, as it stood before the jump command), or just 踏み台 when
// the prompt gives nothing away. The last "user@host" of the whole output
// was the jump command's own echo ("ssh ops@192.0.2.21"): the error named
// the far end as the jump host (review 2026-12-10 B-2).
func shellName(prompt string) string {
	if m := reUserAtHost.FindAllStringSubmatch(prompt, -1); len(m) > 0 {
		return "踏み台 " + m[len(m)-1][1]
	}
	return "踏み台"
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// buildJumpCommand renders the command typed on a hop's shell to reach the
// next hop. A non-empty template wins, with {user} {host} {port} substituted
// (port 0 => ""); otherwise the standard ssh/telnet form for method is used,
// with the port when it is not the method's own (a device may well run its
// SSH on 2222: typed without it, the hop reached port 22 instead).
func buildJumpCommand(template string, method model.BastionMethod, host, user string, port int) string {
	if template != "" {
		p := ""
		if port > 0 {
			p = fmt.Sprintf("%d", port)
		}
		return strings.NewReplacer("{user}", user, "{host}", host, "{port}", p).Replace(template)
	}
	if method == model.BastionSSH {
		opt := ""
		if port > 0 && port != 22 {
			opt = fmt.Sprintf("-p %d ", port)
		}
		if user != "" {
			return fmt.Sprintf("ssh %s%s@%s", opt, user, host)
		}
		return fmt.Sprintf("ssh %s%s", opt, host)
	}
	if port > 0 && port != 23 {
		return fmt.Sprintf("telnet %s %d", host, port)
	}
	return fmt.Sprintf("telnet %s", host)
}

// errAtShell is expectHop finding the hop at a shell prompt while a login
// prompt was awaited: the hop is in, and no prompt is coming.
var errAtShell = errors.New("at the hop's shell")

// atShell reports that the line is on a shell prompt the far end has left
// standing for a while — a prompt character ending the output, silence
// since. The silence tells it from a banner line that happens to end in
// one ("# Authorized use only #") with more to come.
func atShell(exp *expecter) bool {
	return exp.Seen(reShellTail) && exp.Idle() >= promptNudgeAfter
}

// expectHop is Expect for a login prompt of a hop just jumped to. It gives
// up early, with ErrExpectTimeout, once skip is showing (the prompt is not
// coming), with errAtShell once the hop is at a shell prompt instead (in
// with a key, no prompt is coming either), and with a jumpError once what
// arrived since the jump says the jump failed (the hop's failure words, or
// its prompt back).
func expectHop(ctx context.Context, exp *expecter, pattern, skip string, from landing, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ErrExpectTimeout
		}
		err := exp.Expect(ctx, pattern, min(remaining, 100*time.Millisecond))
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrExpectTimeout) {
			return err // canceled, or the session closed
		}
		// (No target: the first hop, reached without a jump.)
		if from.target != "" {
			if ferr := jumpFailure(exp.Pending(), from.target, from.prompt, exp.jumpTyped()); ferr != nil {
				return ferr
			}
		}
		if skip != "" && exp.Seen(skip) {
			return ErrExpectTimeout
		}
		if atShell(exp) {
			return errAtShell
		}
	}
}

// hopQuietAfter is how long a hop must stay silent, a prompt line in its
// output but none at the tail, before expectHopShell types a bare Enter to
// have the prompt shown again. Twice the device login's promptNudgeAfter:
// there the login is known to be over, here the hop may still be on its way
// in (a MOTD, a slow profile script), and the Enter should not land in
// pauses of a second or so. It costs the hop that logs after its prompt
// this long, and no other hop anything.
const hopQuietAfter = 2 * time.Second

// hopNudges is how many such Enters one shell wait types at most (as the
// device login's waitPrompt).
const hopNudges = 2

// rePromptLine is a line of the output that ends in a shell prompt
// character, with more after it: what v1.10.10 took for the hop's prompt
// the moment it ended a read.
var rePromptLine = regexp.MustCompile(`[>#$%\]][ \t]*\r?\n`)

// expectHopShell is expectHop waiting for the hop's shell prompt: a prompt
// character ending the output and the far end silent on it since (atShell),
// as waitShell has the first SSH hop wait. The first prompt character to
// end a read stopped inside a MOTD ("Memory usage: 23%"), and that fragment,
// taken for the hop's prompt, disarmed the back-at-the-hop checks of the
// next jump (review 2026-12-04 A-2). On success the output is consumed up
// to the prompt, as Expect would. While the tail is a prompt character the
// jump-failure checks wait, as the plain Expect matching there let them:
// a prompt line identical to the previous hop's is landing.check's to say.
//
// A jump host that prints a line of its own after its prompt (a network
// device logging to the terminal: "jump1# ", then "… lab: login ok.") never
// has the prompt at the tail again, and v1.10.11 ran out the whole wait
// there and failed the login (review 2026-12-05 D-2). Silence alone does
// not say such a hop is in — a MOTD pauses just the same after a line that
// ends in "%" or "]". So it is asked: with a prompt line in the output
// (rePromptLine), none at the tail and the hop silent for hopQuietAfter, a
// bare Enter is typed, and a hop at its shell shows its prompt again, which
// atShell then takes. The Enter is not typed at a credential prompt (skip),
// after the words of a failed jump, or at a question (reQuestionTail), and
// hopNudges times at most.
//
// A hop that shows no prompt for it — one that never falls silent, one that
// answers no Enter — ends as in v1.10.11, out of time: stopping there is
// safer than taking some line for its prompt.
func expectHopShell(ctx context.Context, exp *expecter, skip string, from landing, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	nudges := 0
	var nudgedAt time.Time
	for {
		if atShell(exp) {
			_ = exp.Expect(ctx, reShellDone, 0)
			return nil
		}
		tail := exp.Seen(reShellTail)
		if exp.Closed() {
			if tail {
				_ = exp.Expect(ctx, reShellDone, 0)
				return nil
			}
			return ErrClosed
		}
		if !tail && from.target != "" {
			if ferr := jumpFailure(exp.Pending(), from.target, from.prompt, exp.jumpTyped()); ferr != nil {
				return ferr
			}
		}
		if skip != "" && exp.Seen(skip) {
			return ErrExpectTimeout
		}
		if time.Until(deadline) <= 0 {
			// Out of time on a prompt character that never fell silent:
			// taken, as before, rather than failing a login that worked.
			if exp.Seen(reShellTail) {
				_ = exp.Expect(ctx, reShellDone, 0)
				return nil
			}
			return ErrExpectTimeout
		}
		if !tail && nudges < hopNudges && exp.Idle() >= hopQuietAfter && time.Since(nudgedAt) >= hopQuietAfter &&
			!exp.Seen(reQuestionTail) && rePromptLine.MatchString(exp.Pending()) {
			nudges++
			nudgedAt = time.Now()
			_ = exp.Send("")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// settleHop waits for the shell prompt of a hop entered with a key (see
// jumpToKey's keyed): no login prompt is due. One showing all the same is
// the key refused and the hop's ssh falling back to a password — the line
// is at that prompt, which the error says (the plain timeout had the
// terminal window call it the previous hop's shell, review 2026-10-24).
func settleHop(ctx context.Context, exp *expecter, b model.Bastion, from landing, timeout time.Duration) error {
	err := expectHopShell(ctx, exp, reCredPrompt, from, timeout)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrExpectTimeout) && exp.Seen(reCredPrompt):
		return fmt.Errorf("%s が鍵でのログインを受け付けず、ユーザー名・パスワードの入力待ちになっています（踏み台の上の鍵と、この踏み台の SSH 認証方式を確認してください）", b.Host)
	}
	return fmt.Errorf("%s のログイン後にプロンプトが出ませんでした: %w", b.Host, err)
}

// loginHop answers the login/password prompts for a bastion we just reached.
//
// Reaching the hop's shell prompt afterwards is required, not optional: a hop
// that rejects the credentials prints its login prompt again, and continuing
// regardless types the jump command in as a username. The run then fails much
// later, on the device's prompt, with a timeout that says nothing about the
// hop whose password was actually wrong.
func loginHop(ctx context.Context, exp *expecter, b model.Bastion, timeout time.Duration) error {
	return loginHopFrom(ctx, exp, b, landing{}, timeout)
}

// loginHopFrom is loginHop for a hop just jumped to from another (from):
// while its login prompts are awaited, the jump failing — late, as a timed
// out connection does — ends the wait with that reason (see reJumpFailed).
func loginHopFrom(ctx context.Context, exp *expecter, b model.Bastion, from landing, timeout time.Duration) error {
	// A jump that failed ends the login with that reason; a hop already at
	// its shell (a key on the previous hop let it in) needs none.
	stop := func(err error) (done bool, result error) {
		var je *jumpError
		if errors.As(err, &je) {
			return true, err
		}
		return errors.Is(err, errAtShell), nil
	}
	if b.Username != "" {
		// An ssh hop asks for the password only: once that is showing, there
		// is no login prompt to wait for.
		err := expectHop(ctx, exp, reLogin, rePassword, from, timeout)
		if done, result := stop(err); done {
			return result
		}
		if err == nil {
			_ = exp.Send(b.Username)
		}
	}
	err := expectHop(ctx, exp, rePassword, "", from, timeout)
	if done, result := stop(err); done {
		return result
	}
	if err == nil {
		_ = exp.Send(b.Password)
	}
	// Settle on the bastion's shell prompt before continuing. A login or
	// password prompt coming back instead is the hop saying no — an ssh hop
	// asks for the password again ("Permission denied, please try again."),
	// a Telnet hop shows its login prompt again — and says so as soon as it
	// shows, not after the timeout with no word about the password.
	err = expectHopShell(ctx, exp, reCredPrompt, from, timeout)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrExpectTimeout) && exp.Seen(reCredPrompt):
		return fmt.Errorf("%s がログインを拒否しました（ユーザー名・パスワードを確認してください）", b.Host)
	}
	return fmt.Errorf("%s のログイン後にプロンプトが出ませんでした: %w", b.Host, err)
}

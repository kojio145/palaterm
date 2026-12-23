package session

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kojio145/palaterm/internal/model"
)

// sshSession wraps an SSH channel's stdin/stdout as one ReadWriteCloser.
type sshSession struct {
	client *ssh.Client
	sess   *ssh.Session
	stdin  io.WriteCloser
	stdout io.Reader
	// hops are the jump hosts a tunneled session runs through (outermost
	// first), closed after the device's own connection.
	hops []*ssh.Client
}

func (s *sshSession) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *sshSession) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize changes the remote PTY size so output reflows to the new width.
func (s *sshSession) Resize(cols, rows int) error {
	if s.sess == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	return s.sess.WindowChange(rows, cols)
}

// LineEnding is a bare CR, as a terminal's Enter key sends. The pty on the
// far side turns it into one newline; CR LF would be two Enters there — an
// empty command and a second prompt after every line, visible as doubled
// prompts on a Unix-style CLI, and through a jump host that is what every
// device behind it receives.
func (s *sshSession) LineEnding() string { return "\r" }

func (s *sshSession) Close() error {
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.sess != nil {
		_ = s.sess.Close()
	}
	var err error
	if s.client != nil {
		err = s.client.Close()
	}
	closeHops(s.hops)
	if err != nil {
		return err
	}
	return nil
}

// HostKeyStore persists first-seen SSH host key fingerprints (TOFU:
// trust-on-first-use, like OpenSSH's accept-new). Implementations must be
// safe for concurrent use — parallel batch runs dial many hosts at once.
type HostKeyStore interface {
	// GetHostKey returns the stored fingerprint for addr ("host:port"), or "".
	GetHostKey(addr string) string
	// SetHostKey remembers addr's fingerprint (first connection).
	SetHostKey(addr, fingerprint string)
}

// VerifyHostKey returns a HostKeyCallback that pins the first-seen key and
// hard-fails when a later connection presents a different one (MITM or a
// replaced device). A nil store accepts any key (tests only).
func VerifyHostKey(store HostKeyStore) ssh.HostKeyCallback {
	if store == nil {
		return ssh.InsecureIgnoreHostKey()
	}
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		fp := key.Type() + " " + ssh.FingerprintSHA256(key)
		prev := store.GetHostKey(hostname)
		if prev == "" {
			store.SetHostKey(hostname, fp)
			return nil
		}
		if prev != fp {
			return &HostKeyMismatchError{Name: hostname, Got: fp, Stored: prev}
		}
		return nil
	}
}

// HostKeyMismatchError is VerifyHostKey's refusal: the endpoint pinned as
// Name (the device's own address, or a jump host's — see model.HostKeyNames)
// presented Got where Stored was recorded.
type HostKeyMismatchError struct {
	Name, Got, Stored string
}

// mismatchPrefix opens the message; MismatchedHostKeyIn reads the name back
// from it, and the UI recognises the message by it.
const mismatchPrefix = "ホストキーが前回接続時と異なります（"

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("%s%s、今回: %s / 記録: %s）。中間者攻撃または機器交換の可能性があります。機器を交換した場合は、接続時の確認で「機器を交換したので許可して再接続」を選んでください", mismatchPrefix, e.Name, e.Got, e.Stored)
}

// MismatchedHostKey names the endpoint whose host key err refused, or "" when
// err is not (or does not wrap) that refusal. An error that was flattened to
// text on the way — a batch result's message — still yields the name.
func MismatchedHostKey(err error) string {
	if err == nil {
		return ""
	}
	var m *HostKeyMismatchError
	if errors.As(err, &m) {
		return m.Name
	}
	return MismatchedHostKeyIn(err.Error())
}

// noCredentialError is a dial that failed without a login being refused:
// the connection ended before the key exchange was through (nothing of the
// user's was sent), or after the login had passed (the shell not opened).
// The error reads as the one it wraps.
type noCredentialError struct{ err error }

func (e *noCredentialError) Error() string { return e.err.Error() }
func (e *noCredentialError) Unwrap() error { return e.err }

// NoCredentialRefused reports a failed dial that did not have a user name,
// password or key turned down: dialing again is no step toward a lockout
// (the runner's second try at a jump host that was full, hopgate.go).
func NoCredentialRefused(err error) bool {
	var n *noCredentialError
	return errors.As(err, &n)
}

// MismatchedHostKeyIn is MismatchedHostKey for the error's text.
func MismatchedHostKeyIn(msg string) string {
	_, rest, ok := strings.Cut(msg, mismatchPrefix)
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, "、今回: ")
	if !ok {
		return ""
	}
	return name
}

// DialOpts carries the security-relevant connection options.
type DialOpts struct {
	// HostKey verifies the server host key; nil accepts any key (tests only).
	HostKey ssh.HostKeyCallback
	// HostKeys is the store HostKey checks against, when there is one: the
	// endpoint is offered the pinned key's type first (see pinnedFirst), so
	// a server with several host keys presents the one on record.
	HostKeys HostKeyStore
	// Legacy additionally offers old KEX/cipher algorithms (SHA-1 DH groups,
	// CBC, 3DES) for network gear that supports nothing newer. Off by
	// default, mirroring modern clients that disabled SHA-1 by default.
	Legacy bool
	// Cols and Rows size the pseudo-terminal (0: 120×40). An interactive
	// window passes its own size, so the device sets its paging from the
	// real screen once and the profile's pager-off command then holds —
	// Cisco IOS resets "terminal length" to the row count of every
	// window-change it receives.
	Cols, Rows int
}

// ptySize is the pseudo-terminal size to request: the window's, or the
// 120×40 a batch run has always used.
func (o DialOpts) ptySize() (cols, rows int) {
	if o.Cols > 0 && o.Rows > 0 {
		return o.Cols, o.Rows
	}
	return 120, 40
}

// dialSSHClient connects and completes the SSH handshake, with the connect
// timeout covering both.
//
// ssh.Dial would apply cfg.Timeout to the TCP connect alone and then let the
// handshake run unbounded. Pointing SSH at a Telnet port is enough to expose
// that: the TCP connect succeeds instantly, the far end never speaks SSH, and
// the dial sat there for two minutes — until the *device* gave up — no matter
// what connect timeout the user had set. In a batch that is one worker stuck
// on a typo.
//
// The deadline stays on through opening the session, the pty and the shell
// (a server that completes the handshake and then never answers a channel
// request held the worker forever); the caller clears it once the shell is
// up — from there the session is long-lived and must not expire mid-command.
func dialSSHClient(addr string, cfg *ssh.ClientConfig, timeout time.Duration) (*ssh.Client, net.Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		conn.Close()
		return nil, nil, err
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return ssh.NewClient(c, chans, reqs), conn, nil
}

// keepaliveEvery is how often an idle SSH session is poked. Firewalls and
// NAT routers drop a TCP flow that is silent for a few minutes; a terminal
// window left open while reading something else came back dead.
var keepaliveEvery = 30 * time.Second

// startKeepalive sends OpenSSH's keepalive request until the client closes,
// and closes it after three unanswered in a row (the line is gone — better
// to say so than to sit there). The returned channel closes when the sender
// has stopped (tests).
//
// The connection's own end (c.Wait) is what stops the sender: a client we
// closed answers SendRequest with net.ErrClosed, not io.EOF, and judging by
// the error alone kept the goroutine and its ticker alive for three more
// misses — 90 s per device after every batch.
func startKeepalive(c *ssh.Client) <-chan struct{} {
	closed := make(chan struct{})
	go func() {
		_ = c.Wait()
		close(closed)
	}()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(keepaliveEvery)
		defer t.Stop()
		misses := 0
		for {
			select {
			case <-closed:
				return
			case <-t.C:
			}
			done := make(chan error, 1)
			go func() {
				_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
				done <- err
			}()
			select {
			case <-closed:
				return
			case err := <-done:
				if err != nil && (errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed)) {
					return // closed
				}
				if err != nil {
					misses++
				} else {
					misses = 0
				}
			case <-time.After(keepaliveEvery):
				misses++
			}
			if misses >= 3 {
				c.Close()
				return
			}
		}
	}()
	return stopped
}

func dialSSH(host string, port int, user, password string, auth model.AuthMethod, keyFile, keyPassphrase string, timeout time.Duration, opts DialOpts) (Session, error) {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	cfg, err := sshConfig(user, password, auth, keyFile, keyPassphrase, timeout, opts, addr)
	if err != nil {
		return nil, err
	}
	// keyed: the key exchange got as far as the host key. A dial that ends
	// before that sent no credential (NoCredentialRefused).
	var keyed atomic.Bool
	if check := cfg.HostKeyCallback; check != nil {
		cfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			keyed.Store(true)
			return check(hostname, remote, key)
		}
	}
	client, conn, err := dialSSHClient(addr, cfg, timeout)
	if err != nil {
		err = sshDialError(addr, err, user, auth, opts)
		if !keyed.Load() {
			err = &noCredentialError{err}
		}
		return nil, err
	}
	s, err := startShell(client, opts)
	if err != nil {
		client.Close()
		return nil, &noCredentialError{err} // logged in: the login was not what failed
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		s.Close()
		return nil, err
	}
	startKeepalive(client)
	return s, nil
}

// sshConfig builds the client config for one SSH endpoint: its credentials,
// the algorithms it is offered and the host-key check. pin is the name the
// endpoint's host key is pinned under (see model.HostKeyNames).
func sshConfig(user, password string, auth model.AuthMethod, keyFile, keyPassphrase string, timeout time.Duration, opts DialOpts, pin string) (*ssh.ClientConfig, error) {
	var authMethods []ssh.AuthMethod

	if auth == model.AuthPublicKey {
		signer, err := loadPrivateKey(keyFile, keyPassphrase)
		if err != nil {
			return nil, err
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	} else {
		authMethods = append(authMethods, ssh.Password(password))
		// Some devices use keyboard-interactive for password auth.
		authMethods = append(authMethods, ssh.KeyboardInteractive(keyboardInteractive(password)))
	}

	// Strong algorithms only by default; the per-device レガシー暗号 toggle
	// additionally offers the old ones some network gear still requires.
	kex := []string{
		"curve25519-sha256", "curve25519-sha256@libssh.org",
		"ecdh-sha2-nistp256", "ecdh-sha2-nistp384", "ecdh-sha2-nistp521",
		"diffie-hellman-group14-sha256", "diffie-hellman-group-exchange-sha256",
	}
	ciphers := []string{
		"aes128-gcm@openssh.com", "aes256-gcm@openssh.com",
		"aes128-ctr", "aes192-ctr", "aes256-ctr",
	}
	// Host-key signature algorithms and MACs are pinned the same way: left to
	// the library, ssh-dss (1024-bit DSA) and SHA-1 (ssh-rsa, hmac-sha1-96)
	// were accepted by default while the KEX and cipher lists said "modern
	// only" (review 2026-11-01). The pin itself is key type + SHA-256
	// fingerprint, so an RSA host key keeps its record whether the server
	// signs with rsa-sha2-256 or (legacy) ssh-rsa.
	hostKeyAlgos := []string{
		ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
		ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
	}
	macs := []string{
		"hmac-sha2-256-etm@openssh.com", "hmac-sha2-512-etm@openssh.com",
		"hmac-sha2-256", "hmac-sha2-512",
	}
	if opts.Legacy {
		kex = append(kex, "diffie-hellman-group14-sha1", "diffie-hellman-group1-sha1")
		ciphers = append(ciphers, "aes128-cbc", "3des-cbc")
		hostKeyAlgos = append(hostKeyAlgos, ssh.KeyAlgoRSA, ssh.InsecureKeyAlgoDSA, ssh.CertAlgoRSAv01, ssh.InsecureCertAlgoDSAv01)
		macs = append(macs, "hmac-sha1", "hmac-sha1-96")
	}
	// A server with several host keys (OpenSSH: RSA, ECDSA and ED25519 at
	// once) presents the first type the client lists that it has. v1.9.26
	// put ED25519 ahead of the ECDSA the library had preferred, and every
	// endpoint pinned by an earlier version then presented a key of another
	// type: 「ホストキーが前回接続時と異なります」 for a server that had not
	// changed at all. Like OpenSSH with known_hosts, the type on record goes
	// first, so the server keeps presenting the key that was pinned.
	if opts.HostKeys != nil && pin != "" {
		hostKeyAlgos = pinnedFirst(hostKeyAlgos, opts.HostKeys.GetHostKey(pin))
	}
	hostKey := opts.HostKey
	if hostKey == nil {
		hostKey = ssh.InsecureIgnoreHostKey() // tests / fakes only
	}
	return &ssh.ClientConfig{
		User:              user,
		Auth:              authMethods,
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: hostKeyAlgos,
		Timeout:           timeout,
		Config: ssh.Config{
			KeyExchanges: kex,
			Ciphers:      ciphers,
			MACs:         macs,
		},
	}, nil
}

// pinnedFirst reorders the host-key algorithms so those of the pinned key's
// type come first, their order among themselves kept. pinned is the stored
// fingerprint ("key type SHA256:…", see VerifyHostKey); "" or an unknown
// type leaves the list as it is.
func pinnedFirst(algos []string, pinned string) []string {
	typ, _, _ := strings.Cut(pinned, " ")
	if typ == "" {
		return algos
	}
	var first, rest []string
	for _, a := range algos {
		if keyTypeOf(a) == typ {
			first = append(first, a)
		} else {
			rest = append(rest, a)
		}
	}
	if len(first) == 0 {
		return algos
	}
	return append(first, rest...)
}

// keyTypeOf is the key type (ssh.PublicKey.Type) a host-key algorithm
// presents: the RSA signature algorithms all carry an ssh-rsa key, the
// others are named after their key.
func keyTypeOf(algo string) string {
	switch algo {
	case ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA:
		return ssh.KeyAlgoRSA
	case ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSAv01:
		return ssh.CertAlgoRSAv01
	}
	return algo
}

// rePasswordQuestion is a keyboard-interactive question that asks for the
// password (any case; the Japanese word too, for a localized PAM).
var rePasswordQuestion = regexp.MustCompile(`(?i)password|passcode|パスワード`)

// keyboardInteractive answers a server's keyboard-interactive questions with
// the password — only the questions that ask for it (the word in the
// question, or an echo-off field), and only once. Every question used to get
// the password: on a server that adds a one-time code, the password went
// into the code field (and from there into that server's log), and a second
// round after a refusal got the same password again (review 2026-11-01).
// A question that is not the password's gets "" — the library carries on
// to the next method, or the server refuses.
func keyboardInteractive(password string) ssh.KeyboardInteractiveChallenge {
	sent := false
	return func(_, _ string, questions []string, echos []bool) ([]string, error) {
		ans := make([]string, len(questions))
		for i, q := range questions {
			noEcho := i < len(echos) && !echos[i]
			if sent || !(noEcho || rePasswordQuestion.MatchString(q)) {
				continue
			}
			ans[i] = password
			sent = true
		}
		return ans, nil
	}
}

// sshDialError puts in front of a failed dial what it means and what the
// user can do about it — allow the old algorithms, fix the credentials, look
// at the device that hung up or at the slow authentication — in the form
// "理由（ssh dial addr: raw）", the raw error kept (and wrapped, for
// errors.As). A failure with no explanation stays "ssh dial addr: raw",
// which the runner's dialHint reads (review 2026-11-07 F-A-4).
func sshDialError(addr string, err error, user string, auth model.AuthMethod, opts DialOpts) error {
	raw := fmt.Errorf("ssh dial %s: %w", addr, err)
	for _, hint := range []string{algorithmHint(err, opts), authFailureHint(err, user, auth), handshakeHint(err)} {
		if hint != "" {
			return fmt.Errorf("%s（%w）", hint, raw)
		}
	}
	return raw
}

// Hints for a handshake that ended without a reason of its own.
const (
	// HintHandshakeDropped: the TCP connection was made and the far end
	// closed it at once — an SSH server that refuses this client before
	// saying why.
	HintHandshakeDropped = "機器側が接続直後に切断しました（VTY の ACL・同時接続数の上限・SSH 鍵未生成のいずれか）"
	// HintHandshakeTimedOut: the connection was made and the handshake or
	// the authentication did not finish in the connect timeout.
	HintHandshakeTimedOut = "接続はできましたが応答・認証が時間内に終わりません（認証サーバーの遅延など）"
)

// HandshakeDropped reports an error text of a connection the far end
// closed during the SSH handshake (EOF, reset, "forcibly closed").
func HandshakeDropped(msg string) bool {
	low := strings.ToLower(msg)
	return strings.HasSuffix(strings.TrimSpace(low), "eof") || strings.Contains(low, ": eof") ||
		strings.Contains(low, "connection reset") || strings.Contains(low, "forcibly closed") ||
		strings.Contains(low, "broken pipe")
}

// HandshakeTimedOut reports an error text of an SSH handshake that ran out
// of time (the connect deadline hit while the far end was still talking).
func HandshakeTimedOut(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "i/o timeout") || strings.Contains(low, "timed out") || strings.Contains(low, "deadline exceeded")
}

// handshakeHint explains "ssh: handshake failed: …" when the library's
// words say only how the connection ended.
func handshakeHint(err error) string {
	msg := err.Error()
	if !strings.Contains(msg, "handshake failed") {
		return ""
	}
	switch {
	case HandshakeDropped(msg):
		return HintHandshakeDropped
	case HandshakeTimedOut(msg):
		return HintHandshakeTimedOut
	}
	return ""
}

// algorithmHint says what to do about x/crypto's "no common algorithm for
// <what>; ...". The レガシー暗号 toggle adds the old key-exchange, cipher,
// host-key and MAC algorithms (see sshConfig), so it is the thing to try for
// any of the four — unless it is on already, in which case the library's
// own words (what we offered, what the peer offered) are the best there is.
func algorithmHint(err error, opts DialOpts) string {
	msg := err.Error()
	if !strings.Contains(msg, "no common algorithm for ") || opts.Legacy {
		return ""
	}
	return "機器が新しい暗号方式に対応していない可能性があります。機器の編集画面で「レガシー暗号を許可」を有効にしてください"
}

// startShell opens the interactive shell on an authenticated client. The
// caller still owns client when it fails.
func startShell(client *ssh.Client, opts DialOpts) (*sshSession, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	cols, rows := opts.ptySize()

	// ECHO stays on. Network gear ignores these modes, but a Unix-style far
	// end honours them, and an OpenSSH client started on such a host — the
	// jump-host case — copies its own tty's modes into the pty it requests
	// from the next hop. With ECHO off here, nothing the user typed showed
	// on an ALAXALA reached through a jump server (its CLI is a real shell).
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := sess.RequestPty("xterm", rows, cols, modes); err != nil {
		sess.Close()
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	sess.Stderr = io.Discard
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}
	return &sshSession{client: client, sess: sess, stdin: stdin, stdout: stdout}, nil
}

// authFailureHint turns x/crypto's "unable to authenticate, attempted methods
// [...]" into something the user can act on. The attempted list is the tell:
//
//   - only "none" tried: the server never offered password at all (a
//     public-key-only jump server, say) — pick 公開鍵 and point at the key;
//   - password / keyboard-interactive tried and refused: wrong credentials;
//   - publickey tried and refused: the key is not registered for that user.
//
// Without this, a password-only setup against a key-only host reads as a
// generic handshake failure and nothing says which field to change.
func authFailureHint(err error, user string, auth model.AuthMethod) string {
	msg := err.Error()
	// Some servers answer a refused keyboard-interactive (or public-key)
	// attempt with a bare failure where x/crypto expects the next step, and
	// the handshake ends as "ssh: unexpected message type 51 (expected 60)"
	// — 51 being SSH_MSG_USERAUTH_FAILURE: the login was refused.
	if strings.Contains(msg, "unexpected message type 51") {
		return "ユーザー名またはパスワードが違います（またはサーバが受け付ける認証方式と合いません）"
	}
	if !strings.Contains(msg, "unable to authenticate") {
		return ""
	}
	const marker = "attempted methods ["
	i := strings.Index(msg, marker)
	if i < 0 {
		return ""
	}
	rest := msg[i+len(marker):]
	j := strings.Index(rest, "]")
	if j < 0 {
		return ""
	}
	var triedPassword, triedKey bool
	for _, m := range strings.Fields(rest[:j]) {
		switch m {
		case "password", "keyboard-interactive":
			triedPassword = true
		case "publickey":
			triedKey = true
		}
	}
	switch {
	case triedKey:
		return fmt.Sprintf("公開鍵が受け付けられませんでした。この秘密鍵に対応する公開鍵がサーバのユーザー「%s」に登録されているか、ユーザー名が合っているかを確認してください", user)
	case triedPassword:
		return "ユーザー名またはパスワードが違います"
	case auth != model.AuthPublicKey:
		return "サーバがパスワード認証を受け付けていません（公開鍵認証のみ）。編集画面の SSH認証を「公開鍵」にして、秘密鍵ファイル（Tera Term などで使っていた鍵）を指定してください"
	}
	return ""
}

func loadPrivateKey(keyFile, passphrase string) (ssh.Signer, error) {
	if keyFile == "" {
		return nil, fmt.Errorf("public-key auth selected but no key file given")
	}
	data, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	// A PuTTY .ppk is not an OpenSSH key, and on Windows plenty of people have
	// one because PuTTY and Tera Term are what they already use. Left to the
	// parser it comes back as "ssh: no key found", which says nothing about
	// the format or what to do next.
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("PuTTY-User-Key-File")) {
		return nil, fmt.Errorf("この鍵はPuTTY形式（.ppk）です。PuTTYgenで開き「Conversions → Export OpenSSH key」で変換したファイルを指定してください: %s", keyFile)
	}
	// Supports Ed25519, RSA, ECDSA (PEM/OpenSSH keys, passphrase-protected or
	// not) and the classic PEM "DSA PRIVATE KEY" that older tooling (Tera
	// Term, PuTTYgen exports, ssh-keygen before 9.x) wrote as id_dsa. DSA is
	// weak and modern servers refuse ssh-dss, but the jump servers people
	// still carry such keys for are exactly the ones that only accept it;
	// the library signs ssh-dss when the server offers nothing else.
	if passphrase != "" {
		signer, err := parseKey(data, passphrase)
		if err != nil && isUnencryptedKeyError(err) {
			// The passphrase is left over from the protected key this file
			// replaced (the device's field kept it): the file needs none.
			signer, err = parseKey(data, "")
		}
		if err != nil {
			if errors.Is(err, x509.IncorrectPasswordError) || strings.Contains(err.Error(), "incorrect passphrase") || strings.Contains(err.Error(), "decryption password incorrect") {
				return nil, fmt.Errorf("秘密鍵のパスフレーズが違います: %s", keyFile)
			}
			return nil, fmt.Errorf("parse private key (Ed25519/RSA/ECDSA/DSA expected): %w", err)
		}
		return signer, nil
	}
	signer, err := parseKey(data, "")
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, fmt.Errorf("この秘密鍵はパスフレーズで保護されています。編集画面の「秘密鍵のパスフレーズ」を入力してください: %s", keyFile)
		}
		return nil, fmt.Errorf("parse private key (Ed25519/RSA/ECDSA/DSA expected): %w", err)
	}
	return signer, nil
}

// isUnencryptedKeyError recognises x/crypto's two refusals of a passphrase
// for a key that has none: PEM ("not an encrypted key") and OpenSSH
// container ("key is not password protected").
func isUnencryptedKeyError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "not an encrypted key") || strings.Contains(msg, "not password protected")
}

// parseKey hands the file to x/crypto and, for the one shape it declines —
// a DSA key in OpenSSH's own container format — to parseOpenSSHDSA.
func parseKey(data []byte, passphrase string) (ssh.Signer, error) {
	var signer ssh.Signer
	var err error
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(data)
	}
	if isOpenSSHDSAUnhandled(err) {
		return parseOpenSSHDSA(data, passphrase)
	}
	return signer, err
}

# Security Policy

## Reporting a Vulnerability

Please report vulnerabilities privately via
**[GitHub Security Advisories](../../security/advisories/new)**
("Report a vulnerability" on this repository's Security tab).
Do **not** open a public Issue for security problems.

This is a spare-time project, so acknowledgement and fixes happen on an irregular
schedule, but security reports are treated with the highest priority among all issues.

## Supported Versions

Only the latest release is supported. Older releases do not receive fixes.

## Design Notes

PalaTerm is designed for use inside closed networks:

- No telemetry, no auto-update. PalaTerm connects only to the devices and jump hosts you configure
  (and a device's web page when you open its GUI login). The one exception is GitHub (the latest release),
  only when you press "Check for updates" or "Download the latest" on the About page
- Credentials are stored only in an AES-256-GCM encrypted vault protected by a
  master password (scrypt key derivation)
- SSH host keys are pinned on a trust-on-first-use (TOFU) basis. This covers the first hop
  (the device, or the first jump host) and, in the "SSH tunnel" jump-host mode, every hop.
  In the default "type commands on the jump host" mode the inner hops are verified by the
  jump host's own ssh client and its known_hosts; an unknown-host prompt there is answered "yes".
  From v1.10.14, a key first accepted in an interactive terminal window is recorded too, but only
  when the vault has no key for that device yet (a recorded key is never replaced)

The full security review record (currently in Japanese) is in
[docs/SECURITY.md](docs/SECURITY.md).

---

## 脆弱性の報告（日本語）

脆弱性は公開Issueではなく、本リポジトリの Security タブ →
**[GitHub Security Advisories](../../security/advisories/new)**（Report a vulnerability）
から非公開で報告してください。個人開発のため対応は不定期ですが、
セキュリティ報告は全Issueの中で最優先で扱います。

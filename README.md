# PalaTerm

**Parallel SSH / Telnet / Serial access — batch login tool for network engineers.**

日本語版は [README.ja.md](README.ja.md) を参照してください。

PalaTerm logs in to many network devices at once to collect logs, run command sets,
and apply configuration changes in parallel. It ships as a single portable
Windows exe — no installation required.

> **Status: v1.10.14 (beta).** It works, but expect rough edges. Feedback via Issues is welcome.

> 日本語の概要: 複数のネットワーク機器（Cisco IOS/ASA・JUNOS・FortiGate・HPE・NEC IX・Yamaha RTX など）に SSH / Telnet / シリアルで一括ログインし、
> コマンドセットを並列実行してログを自動保存する Windows 用ツールです。Tera Term マクロや手作業のログ取得の置き換えを想定しています。
> 紹介ページ: https://kojio145.github.io/palaterm/

![Run tab: four devices executing a command set in parallel](docs/img/run-en.png)

![Devices tab: hosts grouped by customer, with jump hosts and a serial console](docs/img/devices-en.png)

## Features

- 🖥 **Parallel login** — connect to every device in your list at once (concurrency is adjustable)
- 📡 **Three transports** — SSH / Telnet / serial console (COM ports auto-discovered)
- 🏢 **Jump host support** — multi-hop connections through bastion servers
  (SSH public-key auth: Ed25519/RSA/ECDSA plus legacy PEM DSA for old jump servers, passphrase-protected keys supported;
  an SSH tunnel mode, like OpenSSH's ProxyJump, logs into every hop from your PC with its own key;
  your own jump hosts (up to 5 hops, with your key) are kept apart from the device list — a device only says "go through my jump host",
  so a group's devices can be handed to a colleague without your key;
  a run or a window can skip the jump hosts when you are on site)
- 🌐 **Web GUI login** — open a device's management page (FortiGate & co.) in a PalaTerm window, logged in with its credentials
  (http or https, any port); self-signed certificates are pinned on first use instead of clicked through. GUI-only devices are supported too
- 📊 **Edit as table** — edit many devices at once like a spreadsheet: copy and paste with Excel, Ctrl+D, fill series, undo, find and replace;
  changes stay an encrypted draft until saved, and rows with errors can be kept back while the rest are saved
- 🤖 **Login automation** — 18 built-in OS profiles (Cisco IOS/ASA/Firepower, JUNOS, FortiGate,
  HPE, NEC IX, ALAXALA AX, Yamaha RTX, Linux servers, …) handling enable escalation and pager disabling; all
  profiles are editable and you can add your own
- 📋 **Batch command execution** — assign named command sets per device and run them in one go (View opens a set read-only in its own window, to keep beside a terminal)
- 📁 **Automatic log saving** — `{host}_{site}_{role}_{stage}_{date}_{time}.txt` style, customizable with placeholders
- 🔍 **Grep logs** — search every log file of a run (or the whole log folder) at once, and open a log at the matching line
- 🕘 **Run history & before/after diff** — tag a run as before / during / after the work, then compare
  the before and after logs per device (clock and counter noise ignored)
- 🔁 **Revert / align commands** — from a config diff, generate the commands that put a device back to its before state or bring another device in line (Cisco IOS, FortiGate, Junos, Yamaha RTX, Comware/VRP; lines that need a human are marked)
- ✅ **Checklists** — a list of expected configuration lines, checked against every after log (PASS / FAIL / MISSING)
- 🧭 **Impact** — changed lines ranked by what they touch (addresses, routes, ACLs, policies first), with what refers to them
- 📄 **HTML report** — per-device results and side-by-side config diffs in one self-contained HTML file (no scripts, no external requests)
- ⏰ **Schedules** — run a batch at set times (once / daily / weekly / every n seconds–hours, optionally n times) for collecting show output;
  keeps running from the tray and while locked, wakes the PC from sleep where Windows allows it
- ⚠️ **Warning before configuration changes** — a command set that contains `conf t` / `write` / `reload` … is called out
  before the batch starts; "Test login only" logs in to every device without sending a command, to check credentials and reachability
- 📥 **Import settings for other systems' lists** — turn a device list another system exports (xls / xlsx / CSV / TSV) into a group with an import rule (column mapping, split cells, replacement tables, defaults, exclusions, two devices per row);
  a preview shows every row first, and re-importing updates only what changed at the source, keeping values edited in PalaTerm
- 🏢 **Group default credentials** — one shared account per group, with per-device overrides
- 🔒 **Encrypted credential vault** — AES-256-GCM protected by a master password (nothing stored in plain text)
- 💻 **Interactive terminal** — automate the login to a single device, then take over
  manually in a built-in terminal (xterm.js); or skip the automatic login (Shift+click, or
  "Switch to manual" while connecting) for initial setup over a serial console
- 🪟 **Tile & broadcast** — open up to 16 terminals side by side in one click, and type into all of them at once
- 🌐 **English / Japanese UI**
- 🚫 **No telemetry, no auto-update** — PalaTerm talks only to your devices (and their web pages for GUI login). The one exception is GitHub, and only when you press "Check for updates" or "Download the latest" on the About page; designed for use inside closed networks

## Requirements

- Windows 10 / 11 (x64). Uses the WebView2 runtime, which is included in current Windows 10/11 but missing on
  Windows 10 LTSC, Windows Server and offline images; on such PCs install Microsoft's "WebView2 Evergreen Standalone Installer" (offline) first.
- USB-serial adapters need the vendor's driver installed first (the COM port must show up in Device Manager); PalaTerm lists only ports Windows already knows.

If you forget the master password the vault cannot be recovered.

## Installation

None needed. Download `PalaTerm-v<version>-win64.zip` from [Releases](../../releases), extract it, and put the `PalaTerm` folder wherever you like (e.g. `C:\Tools\PalaTerm`). Run `PalaTerm.exe` inside it — the vault, logs and exports are created in that folder, so nothing is scattered around the exe. The bare `PalaTerm.exe` is also attached for updating in place: replace the exe, keep the folder.

To update from inside PalaTerm: About → "Check for updates" → "Download the latest" → "Replace and restart" (the current exe is moved to `old\`, your data stays as it is).

All PalaTerm data (encrypted vault, logs, exports) is written next to the exe. Its `data\` folder holds the vault and its previous copy (`.bak`),
the schedule records (`schedule-log.json`, `schedule-dirs.json`, `schedule-checked.json` — names, IDs and times, no credentials),
`work-cycle.json` (when "Start a new work folder" was last pressed per group; group names and times only), `hostkeys-pending.enc` (SSH host keys first seen while the vault was locked, encrypted, until the next unlock),
`palaterm.lock` (which PC and user have the folder open; released when PalaTerm exits) and `error.log` (written only when an internal error occurs).
"Replace and restart" moves the replaced exe to `old\` (as `old\PalaTerm-v<version>.exe`).
Outside the exe folder PalaTerm writes to two places, neither of which holds devices or credentials:
- `%APPDATA%\PalaTerm.exe\` — the screen's WebView2 profile: the WebView2 runtime's own browser cache (`EBWebView\`) and the screen settings kept per PC (language, column widths, font sizes, colors).
- `%LOCALAPPDATA%\PalaTerm\` — window positions and sizes (`main-window.json`, `term-window.json`, `gui-window.json`; numbers only) and the GUI window's temporary WebView2 profile,
  one per window under `GUI\w-<pid>-<ns>`, which is deleted when the window closes (left behind after a forced kill, cleaned up the next time PalaTerm starts or a GUI window closes).

To uninstall, delete the exe folder and, optionally, those two folders.
One folder runs one PalaTerm: opening the same folder through another path (a drive letter and a UNC path, another PC or user) is refused while the first is open.

PalaTerm is currently unsigned (it aims to be signed through the free code signing of the [SignPath Foundation](https://signpath.org/), provided by [SignPath.io](https://about.signpath.io/) — see the [code signing policy](https://kojio145.github.io/palaterm/code-signing-policy.html)).
Unsigned executables may trigger a Microsoft Defender SmartScreen warning on first
launch ("More info" → "Run anyway").

Because the exe is new and unsigned, antivirus software (Microsoft Defender included) may flag or quarantine it by a machine-learning verdict.
The SHA-256 of every release is in its release notes and in the GitHub Actions run, and you can rebuild the same bytes yourself with [docs/BUILD.md](docs/BUILD.md) to compare.

## Quick start

1. Download `PalaTerm-v<version>-win64.zip` from [Releases](../../releases) and extract it.
2. Run `PalaTerm.exe` inside the extracted `PalaTerm` folder.
3. On first launch, set a master password and press "Create & start". It cannot be recovered if forgotten; everything is stored encrypted in `data\palaterm_vault.enc` next to the exe. A new vault comes with a "Sample group" and sample command sets ("[Sample] Cisco router" etc.) to look at or delete. If you moved the exe, copy your old `data\palaterm_vault.enc` next to it instead of creating a new vault.
4. In the Devices tab, press "+ New group" and name it (e.g. `lab`).
5. Press "+ Add device" and fill in the device name, address (IP or DNS name), connection (SSH / Telnet / serial), OS type and credentials. A jump host is optional ("+ Add jump host"). Ctrl+Enter saves. To check the login right away, open the Run tab, select the group, tick the device and press "⚡ Test login only".
6. In the Command sets tab, press "+ Add set" and enter one command per line (e.g. `show version`); then assign the set to the device (device edit screen, the table cell, or "Edit as table" for many devices).
7. In the Run tab, select the group, tick the devices and press "▶ Run batch" ("⚡ Test login only" logs in without sending anything and starts without a confirmation).
8. Read the result per device in the Status / Message columns; "View log" opens the log as it is written, and a failed row's "Edit" opens the device for a fix before "↻ Re-run failed (n)".
9. Logs are saved under `logs\` next to the exe (one folder per run; "Open log folder" opens it); the History & compare tab lists past runs and compares before / after logs.

Many devices at once: import a CSV in the Devices tab ("Import"; the file is chosen first, then the target group), or export everything with "Export bundle". [examples/devices.sample.csv](examples/devices.sample.csv) has the current column set with lab values.

A device list another system exports (xls, xlsx, CSV — including the HTML ".xls" files that open in Excel's Protected View) goes in with **Import settings for other systems' lists** on the Devices screen: an import rule maps its columns to PalaTerm's fields (split `user/password` cells, replacement tables, defaults, exclusions), a preview shows every row before anything changes, and importing a newer export updates only what changed at the source, keeping values edited in PalaTerm. Choosing a file opens the preview at once, with the rule and the target group already picked (a group named after the file, or a new one). Rules can be exported and handed over.

## Documentation

- [User manual](https://kojio145.github.io/palaterm/manual.html) (Japanese)
- [Usage guide](docs/USAGE.md) (Japanese) / [Build instructions](docs/BUILD.md)
- [Code signing policy](https://kojio145.github.io/palaterm/code-signing-policy.html) — who builds and approves releases, reproducible build, privacy
- [Security review record](docs/SECURITY.md) — see [SECURITY.md](SECURITY.md) for how to report vulnerabilities
- [Development story on Zenn](https://zenn.dev/kjo145/articles/palaterm-batch-login-go-wails) (Japanese) — design, before/after verification, bugs found on real devices, distribution hurdles

## Support

This is a spare-time project. Issues and feature requests are read, but responses
and fixes happen on an irregular schedule — please don't expect same-day answers.

## License

MIT License — commercial use permitted. See [LICENSE](LICENSE).
Bundled third-party licenses: [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md).

**Disclaimer**: This tool automates connections to and configuration changes on
network equipment. The author accepts no liability for any damage arising from its
use. Before using it against production devices, test in a lab environment and
confirm your organization's rules.

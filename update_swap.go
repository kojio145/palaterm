package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

// 入れ替えて起動し直す (v1.10.13): the running
// exe goes to old\PalaTerm-v<今の版>.exe and the exe downloaded in this run
// into its folder takes the name the running one had (PalaTerm.exe: the
// taskbar pin, the shortcuts and the WebView2 settings, kept per exe name
// under %APPDATA%, go on as they were) — or keeps its own versioned name
// when the running one was named by its version too (PalaTerm-v1.10.12.exe,
// the download used as it was), so that the name and the content agree.
// Windows lets a running exe be renamed and moved within its drive, not
// deleted; the moved one still reads its data from the folder it was
// started in (os.Executable keeps the path it was loaded from).
//
// One main PalaTerm runs per folder (claimSingleInstance, the data lock), so
// the new one cannot start while this one is still closing: the old exe,
// from old\, is started as a waiter (--relaunch) that starts the new exe
// once this process has ended. The waiter is the old version itself, so
// the new version needs nothing of its own for it. Nothing here talks to
// the network.

// errSwapping refuses a batch started by hand while 入れ替えて起動し直す is
// under way (App.swapping).
var errSwapping = errors.New("新しい版への入れ替え中のため、一括実行を始められません")

// updateOldDir is the folder, beside the running exe, the replaced exe goes to.
const updateOldDir = "old"

// relaunchWait is how long the waiter waits for the old main window to end.
const relaunchWait = 2 * time.Minute

// SwapState is what the バージョン情報 page needs before 入れ替えて起動し直す.
type SwapState struct {
	Ready     bool   `json:"ready"`     // the downloaded exe is beside this one: the button is shown
	Running   bool   `json:"running"`   // a batch is running: not now
	Terminals int    `json:"terminals"` // terminal windows the restart closes
	Schedules bool   `json:"schedules"` // 予約 wait for the master password after the restart
	OldName   string `json:"oldName"`   // the name this exe gets in old\
	NewName   string `json:"newName"`   // the name the new exe starts by
}

// UpdateSwapState tells whether the exe downloaded in this run can take the
// place of the running one now.
func (a *App) UpdateSwapState() (st SwapState) {
	defer recoverBound(a.ctx, "UpdateSwapState")
	lastUpdate.Lock()
	p := lastUpdate.path
	lastUpdate.Unlock()
	run, err := os.Executable()
	if p == "" || err != nil {
		return st
	}
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return st
	}
	if !sameDir(filepath.Dir(p), filepath.Dir(run)) || sameFile(p, run) {
		return st
	}
	a.mu.Lock()
	st.Running = a.runActive
	a.mu.Unlock()
	st.Ready = true
	st.Terminals = a.openTerminals()
	st.Schedules = a.hasPendingSchedules()
	st.OldName = updateOldDir + `\` + oldExeName(appVersion)
	st.NewName = filepath.Base(swapTarget(run, p))
	return st
}

// versionedExe is the name a downloaded release is saved under
// (PalaTerm-v1.10.13.exe; DownloadLatestVersion).
var versionedExe = regexp.MustCompile(`(?i)^PalaTerm-v[0-9][0-9A-Za-z._-]*\.exe$`)

// swapTarget is the path the downloaded exe starts from: the running exe's,
// or its own when the running one was named by its version.
func swapTarget(running, downloaded string) string {
	if versionedExe.MatchString(filepath.Base(running)) {
		return downloaded
	}
	return running
}

// oldExeName is the name the running exe of version v gets in old\.
func oldExeName(v string) string {
	return "PalaTerm-v" + strings.TrimPrefix(v, "v") + ".exe"
}

// sameFile reports whether a and b are the same file (by name, or the same
// file reached two ways): sameDir's test, which holds for files too.
func sameFile(a, b string) bool { return sameDir(a, b) }

// swapped is what swapExe did; undo puts both files back.
type swapped struct {
	start string // the path the new exe starts from
	kept  string // the path the running exe has now (in old\)
	was   string // the path the running exe had
	from  string // the path the downloaded exe had
	aside string // the copy of the same version that was in old\ ("" when none)
	made  string // the folder old when swapExe made it ("" when it was there)
}

// swapExe moves the running exe to <its folder>\old\PalaTerm-v<current>.exe
// and puts the downloaded one in its place (swapTarget), once the download
// is checked: in the same folder, not the running exe itself, and with the
// SHA-256 it had when it was downloaded. The folder old is made when it is
// not there; a file of that name in it is of the same version and is
// replaced (no _2) — set aside first, and put back if the move fails.
func swapExe(running, downloaded, wantSHA, current string) (*swapped, error) {
	if downloaded == "" {
		return nil, errors.New("この起動の間にダウンロードした最新版がありません。先に「最新版をダウンロード」を押してください")
	}
	if !sameDir(filepath.Dir(running), filepath.Dir(downloaded)) {
		return nil, fmt.Errorf("ダウンロードした exe（%s）が、今の PalaTerm.exe と同じフォルダにありません。PalaTerm を閉じて、手で入れ替えてください", downloaded)
	}
	if sameFile(running, downloaded) {
		return nil, errors.New("ダウンロードした exe が、今動いている exe そのものです")
	}
	got, err := fileSHA256(downloaded)
	if err != nil {
		return nil, fmt.Errorf("ダウンロードした exe を読めません（%v）。もう一度「最新版をダウンロード」を押してください", err)
	}
	if wantSHA == "" || !strings.EqualFold(got, wantSHA) {
		return nil, errors.New("ダウンロードした exe が、ダウンロードしたときと変わっています。もう一度「最新版をダウンロード」を押してください")
	}
	oldDir := filepath.Join(filepath.Dir(running), updateOldDir)
	// Made here: not left behind empty when the swap fails or is undone.
	made := ""
	if _, err := os.Stat(oldDir); os.IsNotExist(err) {
		made = oldDir
	}
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		return nil, fmt.Errorf("今の exe を移す %s フォルダを作れません（%v）", oldDir, err)
	}
	kept := filepath.Join(oldDir, oldExeName(current))
	aside := ""
	if fi, err := os.Lstat(kept); err == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("%s がフォルダなので、今の exe を移せません", kept)
		}
		aside = kept + ".prev"
		_ = os.Remove(aside)
		if err := os.Rename(kept, aside); err != nil {
			return nil, fmt.Errorf("old フォルダの %s を置き換えられません（%v）", filepath.Base(kept), err)
		}
	}
	putAside := func() {
		if aside != "" {
			_ = os.Rename(aside, kept)
		}
	}
	if err := os.Rename(running, kept); err != nil {
		putAside()
		removeIfMade(made)
		return nil, fmt.Errorf("今の exe を old フォルダへ移せません（%v）", err)
	}
	target := swapTarget(running, downloaded)
	if target != downloaded {
		if err := os.Rename(downloaded, target); err != nil {
			if back := os.Rename(kept, running); back != nil {
				return nil, fmt.Errorf("新しい exe を置けず（%v）、今の exe も戻せませんでした（%v）。%s を %s に戻してください", err, back, kept, running)
			}
			putAside()
			removeIfMade(made)
			return nil, fmt.Errorf("新しい exe を今の exe の名前にできません（%v）", err)
		}
	}
	return &swapped{start: target, kept: kept, was: running, from: downloaded, aside: aside, made: made}, nil
}

// removeIfMade removes the folder old swapExe made, when it is empty again.
func removeIfMade(dir string) {
	if dir != "" {
		_ = os.Remove(dir) // removes only an empty folder
	}
}

// commit drops the copy of the same version set aside in old\ (the swap
// stands).
func (w *swapped) commit() {
	if w.aside != "" {
		_ = os.Remove(w.aside)
	}
}

// dropAside removes the copy set aside in old\ when undo stops with the
// running exe still at kept: that copy is of the same version (the name
// says so) and kept holds one, so ".prev" was only left over (review
// 2026-12-10).
func (w *swapped) dropAside() {
	if w.aside == "" {
		return
	}
	if fi, err := os.Stat(w.kept); err == nil && !fi.IsDir() {
		_ = os.Remove(w.aside)
	}
}

// undo puts the files back as they were before swapExe: each step is tried
// even when one before it failed, and the error says what is left to do.
func (w *swapped) undo() error {
	var left []string
	if w.start != w.from {
		if err := os.Rename(w.start, w.from); err != nil {
			left = append(left, fmt.Sprintf("新しい exe を元の名前に戻せません（%v）", err))
		}
	}
	if w.start == w.was {
		if _, err := os.Stat(w.was); err == nil {
			// The new exe still holds the running one's name: it stays.
			left = append(left, fmt.Sprintf("新しい版は %s に置いたままです（今の版は %s にあります）", w.was, w.kept))
			w.dropAside()
			return errors.New(strings.Join(left, "。"))
		}
	}
	if err := os.Rename(w.kept, w.was); err != nil {
		left = append(left, fmt.Sprintf("今の exe を戻せません（%v）。%s を %s に戻してください", err, w.kept, w.was))
		w.dropAside()
	} else if w.aside != "" {
		_ = os.Rename(w.aside, w.kept)
	} else {
		removeIfMade(w.made)
	}
	if left != nil {
		return errors.New(strings.Join(left, "。"))
	}
	return nil
}

// fileSHA256 is the SHA-256 of a file, in hexadecimal.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SwapUpdateAndRestart moves this exe to old\, has the old exe wait for this
// window to close and start the downloaded one, and closes PalaTerm (the
// terminal windows with it, as 終了 does). When the waiter cannot be started
// the exe is put back and PalaTerm goes on as it was.
func (a *App) SwapUpdateAndRestart() (err error) {
	// A panic is an error for the page too (not a quiet success).
	defer func() {
		if r := recover(); r != nil {
			msg := logPanic("SwapUpdateAndRestart", r)
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "app:internal-error", msg)
			}
			err = errors.New(msg)
		}
	}()
	// The batch slot is checked and the swap marked under one a.mu: a 予約
	// that came due between the press and the quit used to start and be
	// cut short by it (review 2026-12-10). Cleared again when the swap does
	// not go through.
	a.mu.Lock()
	busy := a.runActive
	if !busy {
		a.swapping = true
	}
	a.mu.Unlock()
	if busy {
		return errors.New("一括実行中は入れ替えられません。実行が終わってから押してください")
	}
	swapped := false
	defer func() {
		if !swapped {
			a.mu.Lock()
			a.swapping = false
			a.mu.Unlock()
		}
	}()
	lastUpdate.Lock()
	p, sum := lastUpdate.path, lastUpdate.sha
	lastUpdate.Unlock()
	run, err := os.Executable()
	if err != nil {
		return errors.New("動いている PalaTerm.exe の場所が分かりません")
	}
	sw, err := swapExe(run, p, sum, appVersion)
	if err != nil {
		return err
	}
	if err := startRelaunch(sw.kept, os.Getpid(), sw.start); err != nil {
		if back := sw.undo(); back != nil {
			return fmt.Errorf("新しい版を起動する準備ができず（%v）、元に戻すこともできませんでした（%v）", err, back)
		}
		return fmt.Errorf("新しい版を起動する準備ができませんでした（%v）。今の版のまま続けます", err)
	}
	sw.commit()
	swapped = true
	// The waiter starts the new window from the background: let it come to
	// the front (this window has the foreground now).
	const asfwAny = ^uintptr(0)
	pAllowSetForeground.Call(asfwAny)
	a.mu.Lock()
	a.quitting = true // no 終了 question: the page asked already
	ctx := a.ctx
	a.mu.Unlock()
	go func() {
		defer recoverGo("SwapUpdateAndRestart")
		time.Sleep(300 * time.Millisecond) // the page gets the answer first
		if ctx != nil {
			runtime.Quit(ctx)
		}
	}()
	return nil
}

// startRelaunch starts the old exe (now in old\) as the waiter, breaking away
// from any job this process runs in (one that would end it with this
// process); the child windows' job holds only the children.
func startRelaunch(waiter string, pid int, newExe string) error {
	const createBreakawayFromJob = 0x01000000
	mk := func() *exec.Cmd {
		lang, _ := uiLang.Load().(string) // for the waiter's message, if it has one
		cmd := exec.Command(waiter, "--relaunch", strconv.Itoa(pid), newExe, lang)
		cmd.Dir = filepath.Dir(newExe)
		return cmd
	}
	cmd := mk()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createBreakawayFromJob}
	if err := cmd.Start(); err != nil {
		cmd = mk()
		if err := cmd.Start(); err != nil {
			return err
		}
	}
	_ = cmd.Process.Release()
	return nil
}

// runRelaunch is the waiter ("PalaTerm.exe --relaunch <pid> <new exe>
// [lang]"): it waits for the main window that started it to end, then starts
// the new exe from its folder. It touches no data.
func runRelaunch(pidArg, newExe, lang string) {
	if pid, err := strconv.Atoi(pidArg); err == nil && pid > 0 {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)); err == nil {
			ev, _ := windows.WaitForSingleObject(h, uint32(relaunchWait/time.Millisecond))
			windows.CloseHandle(h)
			if ev == uint32(windows.WAIT_TIMEOUT) {
				// Started now, it would find the old window still there
				// and end at once (one main window per folder).
				relaunchSay(lang, fmt.Sprintf("前の PalaTerm が終わらないため、新しい版を起動しませんでした。PalaTerm を閉じてから %s を起動してください。", newExe),
					fmt.Sprintf("The previous PalaTerm did not end, so the new version was not started. Close PalaTerm, then start %s.", newExe))
				return
			}
		}
		// The old window's WebView2 processes end just after it (also when
		// it had ended before the wait began): the new one uses the same
		// profile (%APPDATA%\<exe name>).
		time.Sleep(time.Second)
	}
	cmd := exec.Command(newExe)
	cmd.Dir = filepath.Dir(newExe)
	if err := cmd.Start(); err != nil {
		relaunchSay(lang, fmt.Sprintf("新しい版（%s）を起動できませんでした（%v）。エクスプローラーから起動してください。", newExe, err),
			fmt.Sprintf("Could not start the new version (%s): %v. Start it from Explorer.", newExe, err))
		return
	}
	_ = cmd.Process.Release()
}

// replacedExeHome is, for an exe run from the folder old a swap moved it to
// (old\PalaTerm-v<版>.exe opened by hand, when the new version would not
// start), the folder its data is in: the parent, when old\ holds no vault
// and the parent's data\ does. "" otherwise — any other folder, or an old\
// that has a vault of its own (a PalaTerm the user keeps in a folder of
// that name). Started there, PalaTerm took old\ for its own folder and
// showed the new-vault screen, as if the data were gone (review
// 2026-12-10).
func replacedExeHome(exeFolder string) string {
	if !strings.EqualFold(filepath.Base(exeFolder), updateOldDir) {
		return ""
	}
	vaultIn := func(dir string) bool {
		fi, err := os.Stat(filepath.Join(dir, "data", "palaterm_vault.enc"))
		return err == nil && !fi.IsDir()
	}
	parent := filepath.Dir(exeFolder)
	if vaultIn(exeFolder) || !vaultIn(parent) {
		return ""
	}
	return parent
}

// startedFromOldDir stops the main window of an exe run from old\ (see
// replacedExeHome) with a message, before anything is created there. The
// waiter (--relaunch) never comes here: main runs it first, and it opens
// no vault.
func startedFromOldDir() bool {
	home := replacedExeHome(exeDir())
	if home == "" {
		return false
	}
	msg := winWord(
		"この PalaTerm は、新しい版に入れ替えたときに移した古い版です（"+exeDir()+"）。データ（保管庫）は元のフォルダにあります。\n\n"+
			"この exe を元のフォルダ（"+home+"）に戻してから起動してください。",
		"This PalaTerm is the old version moved aside when it was replaced by the new one ("+exeDir()+"). The data (vault) is in the original folder.\n\n"+
			"Move this exe back to the original folder ("+home+"), then start it.")
	title, _ := syscall.UTF16PtrFromString("PalaTerm")
	text, _ := syscall.UTF16PtrFromString(msg)
	const mbIconWarning = 0x30
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbIconWarning)
	return true
}

// relaunchSay shows the waiter's message (it has no window of its own).
func relaunchSay(lang, ja, en string) {
	msg := ja
	if lang == "en" {
		msg = en
	}
	if text, e := syscall.UTF16PtrFromString(msg); e == nil {
		title, _ := syscall.UTF16PtrFromString("PalaTerm")
		// In front: the waiter has no window of its own to show it over.
		const mbIconError, mbSetForeground, mbTopmost = 0x10, 0x10000, 0x40000
		procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbIconError|mbSetForeground|mbTopmost)
	}
}

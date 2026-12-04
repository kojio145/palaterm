package main

import (
	"context"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	pSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	pGetForegroundWindow    = user32.NewProc("GetForegroundWindow")
	pSetFocus               = user32.NewProc("SetFocus")
	pShowWindow             = user32.NewProc("ShowWindow")
	pEnumWindows            = user32.NewProc("EnumWindows")
	pEnumChildWindows       = user32.NewProc("EnumChildWindows")
	pGetClassName           = user32.NewProc("GetClassNameW")
	pGetWindowThreadProcess = user32.NewProc("GetWindowThreadProcessId")
	pIsWindowVisible        = user32.NewProc("IsWindowVisible")
	pGetWindow              = user32.NewProc("GetWindow")
	pAttachThreadInput      = user32.NewProc("AttachThreadInput")
	pGetCurrentThreadId     = kernel32.NewProc("GetCurrentThreadId")
	pGetCurrentProcessId    = kernel32.NewProc("GetCurrentProcessId")
	pSetActiveWindow        = user32.NewProc("SetActiveWindow")
	pBringWindowToTop       = user32.NewProc("BringWindowToTop")
	pIsIconic               = user32.NewProc("IsIconic")
	pAllowSetForeground     = user32.NewProc("AllowSetForegroundWindow")
	pGetGUIThreadInfo       = user32.NewProc("GetGUIThreadInfo")
	pIsChild                = user32.NewProc("IsChild")
)

// guiThreadInfo is GUITHREADINFO (user32), hwndFocus being the window the
// thread's keyboard goes to.
type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       [4]int32
}

// keepKeyboardOnWebview watches, for the life of ctx, that keystrokes meant
// for this window reach its page: when this window is the foreground one
// but its thread's keyboard focus is outside the WebView2 widget, the focus
// is put back on the widget. Clicking the title bar (Wails gives the frame
// the focus on WM_NCLBUTTONDOWN and the hand-back to the widget does not
// always follow), the taskbar or Alt+Tab left the window active with keys
// going nowhere until a click inside it — Enter in the paste window did not
// paste, the terminal did not type (probe 2026-10-27). Left alone while a
// mouse drag, move/size loop or menu is under way (a title-bar drag keeps
// the frame's focus on purpose) and while another window — a native
// dialog, a dropdown — is the foreground. Those states are read from the
// window thread's GUITHREADINFO only: v1.9.19 polled the mouse buttons with
// GetAsyncKeyState, and one corporate Defender blocked that release as
// Trojan:Script/Wacatac.C!ml while v1.9.18 passed (2026-10-28).
func keepKeyboardOnWebview(ctx context.Context) {
	const guiBusy = 0x0002 | 0x0004 | 0x0008 | 0x0010 // GUI_INMOVESIZE | GUI_INMENUMODE | GUI_SYSTEMMENUMODE | GUI_POPUPMENUMODE
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		hwnd := ownTopLevelWindow()
		if hwnd == 0 || foregroundWindow() != hwnd {
			continue
		}
		target := webviewInputChild(hwnd)
		if target == 0 {
			continue
		}
		tid, _, _ := pGetWindowThreadProcess.Call(hwnd, 0)
		info := guiThreadInfo{cbSize: uint32(unsafe.Sizeof(guiThreadInfo{}))}
		if ok, _, _ := pGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&info))); ok == 0 {
			continue
		}
		if info.hwndCapture != 0 || info.flags&guiBusy != 0 {
			continue
		}
		if info.hwndFocus == target {
			continue
		}
		if c, _, _ := pIsChild.Call(target, info.hwndFocus); info.hwndFocus != 0 && c != 0 {
			continue
		}
		giveKeyboardTo(hwnd, target)
	}
}

// giveKeyboardTo puts the keyboard focus on child, a window of hwnd's
// thread, from this one (SetFocus only works from the owning thread, so the
// input queues are attached for the call — as focusOwnWindow does).
func giveKeyboardTo(hwnd, child uintptr) {
	focusMu.Lock()
	defer focusMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid, _, _ := pGetWindowThreadProcess.Call(hwnd, 0)
	cur, _, _ := pGetCurrentThreadId.Call()
	attached := false
	if tid != 0 && tid != cur {
		r, _, _ := pAttachThreadInput.Call(cur, tid, 1)
		attached = r != 0
	}
	pSetFocus.Call(child)
	if attached {
		pAttachThreadInput.Call(cur, tid, 0)
	}
}

// focusMu serialises the focus attempts of one process: the page asks at
// DomReady and again once connected, and two AttachThreadInput dances at
// once would fight each other.
var focusMu sync.Mutex

// focusOwnWindow brings this process's main window to the foreground and
// puts the keyboard focus on the WebView2 inside it, so typing goes to the
// page at once. Every PalaTerm child window (terminal, paste, diff, log
// viewer) is its own process, so "the window of this process" is exact —
// looking the window up by title found the wrong one when two sessions to
// the same device were open (same title). Used when one window hands over
// to another (terminal → paste confirmation → terminal) and when a window
// first appears: the window manager did not reliably activate it, and even
// when it did, the WebView2 child did not get the keyboard. Retries for a
// moment because the window may still be appearing. Returns whether it
// succeeded.
//
// SetForegroundWindow is granted because the calling process is, or was
// started by, the foreground process — the relationship these windows have.
// SetFocus only works from the thread that owns the window, so this thread
// attaches its input queue to that thread for the duration of the call.
func focusOwnWindow() bool {
	focusMu.Lock()
	defer focusMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for i := 0; i < 20; i++ {
		hwnd := ownTopLevelWindow()
		if hwnd == 0 {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		const swShow = 5
		pShowWindow.Call(hwnd, swShow)
		tid, _, _ := pGetWindowThreadProcess.Call(hwnd, 0)
		cur, _, _ := pGetCurrentThreadId.Call()
		attached := false
		if tid != 0 && tid != cur {
			r, _, _ := pAttachThreadInput.Call(cur, tid, 1)
			attached = r != 0
		}
		pBringWindowToTop.Call(hwnd)
		ok, _, _ := pSetForegroundWindow.Call(hwnd)
		pSetActiveWindow.Call(hwnd)
		// The keyboard must be given to the WebView2's own widget window
		// (class Chrome_WidgetWin_1, or _0); focusing the frame or the
		// Chrome_RenderWidgetHostHWND child leaves keys undelivered — measured
		// with keybd_event against each child HWND.
		target := webviewInputChild(hwnd)
		if target == 0 {
			target = hwnd
		}
		pSetFocus.Call(target)
		if attached {
			pAttachThreadInput.Call(cur, tid, 0)
		}
		return ok != 0
	}
	return false
}

// Windows callbacks are made once: Go never frees one, and a process may
// make at most about 2000 (syscall.NewCallback). ownTopLevelWindow runs
// after every scheduled run, so a fresh closure per call ran out after a few
// hours of a 10-second repeat and the process died. The callbacks take their
// state from these variables, held by enumMu for the length of one walk.
var (
	enumMu      sync.Mutex
	enumPID     uintptr
	enumFound   uintptr
	enumWin1    uintptr
	enumWin0    uintptr
	enumTopCB   = syscall.NewCallback(enumTopProc)
	enumChildCB = syscall.NewCallback(enumChildProc)
	enumFrameCB = syscall.NewCallback(enumFrameProc)
)

// enumFrameProc finds this process's Wails frame by its class, shown or not.
func enumFrameProc(h uintptr, _ uintptr) uintptr {
	var wpid uint32
	pGetWindowThreadProcess.Call(h, uintptr(unsafe.Pointer(&wpid)))
	if uintptr(wpid) != enumPID {
		return 1
	}
	buf := make([]uint16, 64)
	n, _, _ := pGetClassName.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if syscall.UTF16ToString(buf[:n]) != "wailsWindow" {
		return 1
	}
	enumFound = h
	return 0
}

// foregroundWindow is the window the user is in (any process), or 0.
func foregroundWindow() uintptr {
	h, _, _ := pGetForegroundWindow.Call()
	return h
}

// keepForegroundWhileHidden hands the foreground back to prev for as long as
// hidden() says this window has not been shown (up to 10 s): Windows lets a
// process started by the foreground one take the foreground, and a frame
// created hidden did — the keyboard went to an invisible window. Being the
// foreground process then, it may give it back.
func keepForegroundWhileHidden(prev uintptr, hidden func() bool) {
	if prev == 0 {
		return
	}
	// The frame is looked up (a walk over every top-level window) until it
	// exists, then kept: it does not change.
	var own uintptr
	for i := 0; i < 200 && hidden(); i++ {
		if own == 0 {
			own = ownFrame()
		}
		if own != 0 && foregroundWindow() == own {
			pSetForegroundWindow.Call(prev)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ownFrame is this process's Wails frame even while it is hidden (a window
// started hidden is placed before it appears), or 0.
func ownFrame() uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID, _, _ = pGetCurrentProcessId.Call()
	enumFound = 0
	pEnumWindows.Call(enumFrameCB, 0)
	return enumFound
}

func enumTopProc(h uintptr, _ uintptr) uintptr {
	const gwOwner = 4
	var wpid uint32
	pGetWindowThreadProcess.Call(h, uintptr(unsafe.Pointer(&wpid)))
	if uintptr(wpid) != enumPID {
		return 1
	}
	if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
		return 1
	}
	if owner, _, _ := pGetWindow.Call(h, gwOwner); owner != 0 {
		return 1 // a tooltip or dialog owned by the frame
	}
	enumFound = h
	return 0
}

func enumChildProc(h uintptr, _ uintptr) uintptr {
	buf := make([]uint16, 128)
	n, _, _ := pGetClassName.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	switch syscall.UTF16ToString(buf[:n]) {
	case "Chrome_WidgetWin_1":
		enumWin1 = h
	case "Chrome_WidgetWin_0":
		enumWin0 = h
	}
	return 1
}

// ownTopLevelWindow finds the visible, unowned top-level window that belongs
// to this process (the Wails frame), or 0 while it has not appeared yet.
func ownTopLevelWindow() uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID, _, _ = pGetCurrentProcessId.Call()
	enumFound = 0
	pEnumWindows.Call(enumTopCB, 0)
	return enumFound
}

// topLevelWindowOf is ownTopLevelWindow for another process (a child
// window), or 0.
func topLevelWindowOf(pid int) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID = uintptr(pid)
	enumFound = 0
	pEnumWindows.Call(enumTopCB, 0)
	return enumFound
}

// handForegroundToParent gives the foreground to the window of the process
// that started this one — the terminal under a paste confirmation — before
// this window closes. Done from here because only the foreground process
// may hand the foreground on: once the paste window is gone, Windows
// activates whichever window comes next in the stack (another program's,
// in the field), and the terminal's own focusOwnWindow is then refused
// (it started this process, not the other way round) — the taskbar button
// flashed and the first keystrokes went nowhere until a click (2026-10-27).
// AllowSetForegroundWindow also lets the terminal's own attempt, made once
// this process has exited, succeed.
func handForegroundToParent() {
	ppid := os.Getppid()
	if ppid <= 0 {
		return
	}
	pAllowSetForeground.Call(uintptr(ppid))
	hwnd := topLevelWindowOf(ppid)
	if hwnd == 0 {
		return
	}
	pBringWindowToTop.Call(hwnd)
	pSetForegroundWindow.Call(hwnd)
}

// bringProcessToFront raises a child window process's window (restored if
// minimised) from this, the foreground process — the one the user just
// clicked in — and lets it take the foreground itself (it then puts the
// keyboard on its page: focusOwnWindow).
func bringProcessToFront(pid int) {
	if pid <= 0 {
		return
	}
	pAllowSetForeground.Call(uintptr(pid))
	hwnd := topLevelWindowOf(pid)
	if hwnd == 0 {
		return
	}
	const swRestore = 9
	if ic, _, _ := pIsIconic.Call(hwnd); ic != 0 {
		pShowWindow.Call(hwnd, swRestore)
	}
	pBringWindowToTop.Call(hwnd)
	pSetForegroundWindow.Call(hwnd)
}

// webviewInputChild finds the WebView2 child HWND that receives keyboard
// input, or 0.
func webviewInputChild(parent uintptr) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumWin1, enumWin0 = 0, 0
	pEnumChildWindows.Call(parent, enumChildCB, 0)
	if enumWin1 != 0 {
		return enumWin1
	}
	return enumWin0
}

var (
	pGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	pGetTickCount     = kernel32.NewProc("GetTickCount")
	pFlashWindowEx    = user32.NewProc("FlashWindowEx")
)

// busyElsewhere reports that the user is at work in another window right
// now: the foreground window is not this process's and there was keyboard
// or mouse input in the last 1.5 s. A terminal whose slow login finishes
// then must not take the keyboard (the rest of what was being typed in the
// main window went to the device, review 2026-11-23).
func busyElsewhere() bool {
	pid, idle, ok := foregroundInput()
	return ok && int(pid) != os.Getpid() && idle < busyInputMs
}

// busyInputMs is how recent the last input must be for busyElsewhere.
const busyInputMs = 1500

// foregroundInput is the foreground window's process and how long ago
// (ms) the last keyboard or mouse input was; ok false when either cannot
// be read.
func foregroundInput() (pid uint32, idleMs uint32, ok bool) {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 {
		return 0, 0, false
	}
	pGetWindowThreadProcess.Call(fg, uintptr(unsafe.Pointer(&pid)))
	li := struct{ cbSize, dwTime uint32 }{cbSize: 8}
	if r, _, _ := pGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0, 0, false
	}
	now, _, _ := pGetTickCount.Call()
	return pid, uint32(now) - li.dwTime, true
}

// busyAtLoginDone is FocusReady's test: a login that finished sinceOpenMs
// after the window opened must not take the keyboard while the user is at
// work in another window (busyElsewhere). Within 2 s of opening, the main
// window (parent) does not count — its 接続 click opened this one — but
// another window does when it had input after this one opened: typing in
// another terminal window when a quick login finished sent the rest of it
// here (review 2026-12-04 A-15). Pure, for the tests.
//
// keyIdleMs is how long ago the last input that was not just the mouse
// moving was (a key, a click, the wheel; see inputKinds), for the quick
// case only: with 並べて接続 the foreground is a sibling terminal, and
// moving the mouse across the grid made every quick window flash instead
// of taking the keyboard (review 2026-12-04 2nd B). Past 2 s any input
// counts, as before.
func busyAtLoginDone(sinceOpenMs int, fgPid, ownPid, parentPid, idleMs, keyIdleMs uint32) bool {
	if fgPid == ownPid || idleMs >= busyInputMs {
		return false
	}
	if sinceOpenMs > 2000 {
		return true
	}
	return fgPid != parentPid && sinceOpenMs >= 0 && keyIdleMs < busyInputMs && keyIdleMs < uint32(sinceOpenMs)
}

// inputKinds tells input that only moved the mouse from any other
// (busyAtLoginDone's keyIdleMs). GetLastInputInfo counts a mouse move as
// input and says nothing of its kind, so it is sampled with the cursor's
// position: input since the last sample with the cursor where it was is a
// key, a click or the wheel. A key typed in the same 40 ms as a move reads
// as a move; typing goes on for longer than that.
type inputKinds struct {
	mu      sync.Mutex
	have    bool   // a first sample taken
	tick    uint32 // GetLastInputInfo's dwTime at the last sample
	x, y    int32  // the cursor at the last sample
	keyTick uint32 // dwTime of the last input that was not only a move
	keySeen bool
}

// step takes one sample: the last input's tick and the cursor's position.
func (k *inputKinds) step(tick uint32, x, y int32) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.have {
		k.have, k.tick, k.x, k.y = true, tick, x, y
		return
	}
	if tick != k.tick && x == k.x && y == k.y {
		k.keyTick, k.keySeen = tick, true
	}
	k.tick, k.x, k.y = tick, x, y
}

// keyIdle is keyIdleMs at now (GetTickCount): idleMs when nothing was
// sampled (as before this was told apart), and "long ago" when sampling
// saw only moves.
func (k *inputKinds) keyIdle(now, idleMs uint32) uint32 {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.have {
		return idleMs
	}
	if !k.keySeen {
		return ^uint32(0)
	}
	if d := now - k.keyTick; d > idleMs {
		return d
	}
	return idleMs
}

// termInput is the terminal window's sampler: from its start until its
// first login is done (FocusReady), at most inputWatchMax.
var termInput inputKinds

const (
	inputWatchEvery = 40 * time.Millisecond
	inputWatchMax   = 30 * time.Second
)

// watchInputKinds samples into termInput until stop is closed or
// inputWatchMax has passed.
func watchInputKinds(stop <-chan struct{}) {
	defer recoverGo("input kinds")
	end := time.After(inputWatchMax)
	tk := time.NewTicker(inputWatchEvery)
	defer tk.Stop()
	for {
		li := struct{ cbSize, dwTime uint32 }{cbSize: 8}
		var pt struct{ X, Y int32 }
		r1, _, _ := pGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li)))
		r2, _, _ := pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		if r1 != 0 && r2 != 0 {
			termInput.step(li.dwTime, pt.X, pt.Y)
		}
		select {
		case <-stop:
			return
		case <-end:
			return
		case <-tk.C:
		}
	}
}

// foregroundKeyIdle is keyIdleMs for idleMs read just now.
func foregroundKeyIdle(idleMs uint32) uint32 {
	now, _, _ := pGetTickCount.Call()
	return termInput.keyIdle(uint32(now), idleMs)
}

// flashOwnWindow flashes this window's taskbar button until it is brought
// to the front (FLASHW_TRAY | FLASHW_TIMERNOFG): ready, without taking the
// keyboard.
func flashOwnWindow() {
	hwnd := ownTopLevelWindow()
	if hwnd == 0 {
		return
	}
	fi := struct {
		cbSize    uint32
		hwnd      uintptr
		dwFlags   uint32
		uCount    uint32
		dwTimeout uint32
	}{hwnd: hwnd, dwFlags: 0x2 | 0xC}
	fi.cbSize = uint32(unsafe.Sizeof(fi))
	pFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

package main

import (
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32                    = syscall.NewLazyDLL("user32.dll")
	procEnumWindows           = user32.NewProc("EnumWindows")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procGetWindowTextW        = user32.NewProc("GetWindowTextW")
	procGetWindowLongPtrW     = user32.NewProc("GetWindowLongPtrW")
	procGetDpiForWindow       = user32.NewProc("GetDpiForWindow")
	procGetWindow             = user32.NewProc("GetWindow")
	procGetWindowThreadPID    = user32.NewProc("GetWindowThreadProcessId")
	procIsWindow              = user32.NewProc("IsWindow")
	procIsIconic              = user32.NewProc("IsIconic")
	procGetAsyncKeyState      = user32.NewProc("GetAsyncKeyState")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetClassNameW         = user32.NewProc("GetClassNameW")
	procGetWindowTextLengthW  = user32.NewProc("GetWindowTextLengthW")
	procSetParent             = user32.NewProc("SetParent")
	procSetWindowLongPtrW     = user32.NewProc("SetWindowLongPtrW")
	procEnableWindow          = user32.NewProc("EnableWindow")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procDwmGetWindowAttribute = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullImageName    = kernel32.NewProc("QueryFullProcessImageNameW")
	procCreateJobObjectW      = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJob     = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob    = kernel32.NewProc("AssignProcessToJobObject")
)

// Socket errors explainDial tells apart: WSAECONNREFUSED, WSAENETUNREACH, WSAEHOSTUNREACH.
var errRefused, errNetUnreach, errHostUnreach error = syscall.Errno(10061), syscall.Errno(10051), syscall.Errno(10065)

func windowExists(hwnd int64) bool {
	r, _, _ := procIsWindow.Call(uintptr(hwnd))
	return r != 0
}

// viewerWindow finds the stream window of Moonlight process pid (SDL's window class), or 0
// while there is none. It may still be hidden: with COVIEW_EMBED, Moonlight leaves showing it to us. Once placeViewer has put it inside CoView it is no longer
// top-level, so look for it only once.
func viewerWindow(pid int) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	findPID, findOut = uint32(pid), 0
	procEnumWindows.Call(findCB, 0)
	return findOut
}

func findSDLWindow(hwnd, _ uintptr) uintptr {
	var pid uint32
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid != findPID {
		return 1
	}
	if n, _, _ := procGetWindowTextLengthW.Call(hwnd); n == 0 {
		return 1 // Moonlight's untitled test windows, made and dropped while it probes the decoder
	}
	var buf [16]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if syscall.UTF16ToString(buf[:n]) != "SDL_app" {
		return 1 // Moonlight's Qt windows
	}
	findOut = hwnd
	return 0
}

// placeViewer puts the viewer's stream window inside parent at r (x, y, width, height in
// physical pixels of parent's client area). With parent 0 it makes it a window of its own again,
// titled and kept above other windows or not. Moonlight only rescales the picture when its window
// changes size, so this never interrupts the stream.
func placeViewer(hwnd, parent uintptr, stage [4]float32, title string, onTop bool) {
	const (
		gwlStyle           = ^uintptr(15) // GWL_STYLE = -16
		wsChild            = 0x40000000
		wsPopup            = 0x80000000
		wsClipSiblings     = 0x04000000
		wsOverlappedWindow = 0x00CF0000
		swpNoSize          = 0x1
		swpNoMove          = 0x2
		swpNoActivate      = 0x10
		swpFrameChanged    = 0x20
		swpShowWindow      = 0x40
		swpHideWindow      = 0x80
	)
	var r [4]int32 // the stage in physical pixels of parent's client area
	if parent != 0 {
		dpi, _, _ := procGetDpiForWindow.Call(parent)
		for i, v := range stage {
			r[i] = int32(math.Round(float64(v) * float64(dpi) / 96))
		}
	}
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlStyle)
	if parent != 0 && r[2] <= 0 {
		// The page has no stage now (not laid out yet, or something covers it): keep the picture out of sight
		if style&wsChild != 0 {
			procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate|swpHideWindow)
		}
		return
	}
	if parent != 0 {
		if style&wsChild == 0 {
			// The style first, then the parent, as SetParent's documentation asks
			procSetWindowLongPtrW.Call(hwnd, gwlStyle, style&^(wsPopup|wsOverlappedWindow)|wsChild|wsClipSiblings)
			procSetParent.Call(hwnd, parent)
			// Clicks and keys stay with CoView's page (Esc leaves full screen); a viewer ignores input anyway
			procEnableWindow.Call(hwnd, 0)
		}
		procSetWindowPos.Call(hwnd, 0, uintptr(r[0]), uintptr(r[1]), uintptr(r[2]), uintptr(r[3]), // HWND_TOP: above the page
			swpNoActivate|swpFrameChanged|swpShowWindow)
		return
	}
	if style&wsChild != 0 {
		var wr [4]int32 // where it is on screen now, so it pops out in place
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
		procSetParent.Call(hwnd, 0)
		procSetWindowLongPtrW.Call(hwnd, gwlStyle, style&^wsChild|wsOverlappedWindow)
		procEnableWindow.Call(hwnd, 1)
		procSetWindowPos.Call(hwnd, 0, uintptr(wr[0]), uintptr(wr[1]), uintptr(wr[2]-wr[0]), uintptr(wr[3]-wr[1]),
			swpNoActivate|swpFrameChanged|swpShowWindow)
	}
	text, _ := syscall.UTF16PtrFromString(title)
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(text)))
	after := ^uintptr(1) // HWND_NOTOPMOST (-2)
	if onTop {
		after = ^uintptr(0) // HWND_TOPMOST (-1)
	}
	procSetWindowPos.Call(hwnd, after, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate|swpShowWindow)
}

// closeWindow asks a window to close, as its close button does.
func closeWindow(hwnd uintptr) {
	procPostMessageW.Call(hwnd, 0x0010, 0, 0) // WM_CLOSE
}

func windowMinimized(hwnd int64) bool {
	r, _, _ := procIsIconic.Call(uintptr(hwnd))
	return r != 0
}

// childJob ends every process put in it (Sunshine, Moonlight) when CoView exits, even by
// crashing; a leftover Sunshine would block the next share. Only children go in, not CoView
// itself, so WebView2's own sandbox jobs are left alone.
var childJob = sync.OnceValue(func() uintptr {
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job != 0 {
		var info [144]byte                               // JOBOBJECT_EXTENDED_LIMIT_INFORMATION (amd64)
		binary.LittleEndian.PutUint32(info[16:], 0x2000) // BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		procSetInformationJob.Call(job, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)))
	}
	return job // never closed on purpose: Windows closes it when we exit, which ends the children
})

// killWithUs makes the process end when CoView does.
func killWithUs(pid int) {
	h, err := syscall.OpenProcess(0x0100|0x0001, false, uint32(pid)) // PROCESS_SET_QUOTA | PROCESS_TERMINATE
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	if job := childJob(); job != 0 {
		procAssignProcessToJob.Call(job, uintptr(h))
	}
}

// hideConsole keeps console children (sunshine.exe) from popping up a console window.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// The callback is made once: Go never frees callbacks, and there is a limit on how many exist.
var (
	enumMu  sync.Mutex
	enumOut []Window
	enumCB  = syscall.NewCallback(enumWindow)
	findPID uint32
	findOut uintptr
	findCB  = syscall.NewCallback(findSDLWindow)
	selfPID = uint32(os.Getpid())
)

// listWindows returns the top-level windows a user would recognize in Alt+Tab.
func listWindows() []Window {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumOut = nil
	procEnumWindows.Call(enumCB, 0)
	return enumOut
}

func enumWindow(hwnd, _ uintptr) uintptr {
	if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 {
		return 1
	}
	const gwlExStyle, wsExToolWindow, gwOwner, dwmwaCloaked = ^uintptr(19), 0x80, 4, 14 // GWL_EXSTYLE = -20
	if ex, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle); ex&wsExToolWindow != 0 {
		return 1
	}
	if owner, _, _ := procGetWindow.Call(hwnd, gwOwner); owner != 0 {
		return 1
	}
	var cloaked uint32
	if procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4); cloaked != 0 {
		return 1
	}
	buf := make([]uint16, 256)
	if n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n == 0 {
		return 1
	}
	var pid uint32
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == selfPID {
		return 1
	}
	w := Window{HWND: int64(hwnd), Title: syscall.UTF16ToString(buf), pid: pid, path: processPath(pid)}
	if w.path != "" {
		w.App = filepath.Base(w.path)
	}
	enumOut = append(enumOut, w)
	return 1
}

// processPath is the program file of process pid, or "" if Windows won't tell.
func processPath(pid uint32) string {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if r, _, _ := procQueryFullImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

// keyDown reports whether the key with Windows virtual-key code vk is held now, whichever
// program has the focus (push-to-talk while a game plays).
func keyDown(vk int) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

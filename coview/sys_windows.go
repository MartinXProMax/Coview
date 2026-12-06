package main

import (
	"encoding/binary"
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
	procGetWindow             = user32.NewProc("GetWindow")
	procGetWindowThreadPID    = user32.NewProc("GetWindowThreadProcessId")
	procIsWindow              = user32.NewProc("IsWindow")
	procIsIconic              = user32.NewProc("IsIconic")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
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

// styleViewer titles the viewer's window and keeps it above other windows, or not.
// It reports whether the window was there.
func styleViewer(pid int, title string, onTop bool) (found bool) {
	after := ^uintptr(1) // HWND_NOTOPMOST (-2)
	if onTop {
		after = ^uintptr(0) // HWND_TOPMOST (-1)
	}
	text, _ := syscall.UTF16PtrFromString(title)
	for _, w := range listWindows() {
		if int(w.pid) == pid {
			procSetWindowTextW.Call(uintptr(w.HWND), uintptr(unsafe.Pointer(text)))
			procSetWindowPos.Call(uintptr(w.HWND), after, 0, 0, 0, 0, 0x1|0x2|0x10) // SWP_NOSIZE | SWP_NOMOVE | SWP_NOACTIVATE
			found = true
		}
	}
	return found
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
	enumOut = append(enumOut, Window{HWND: int64(hwnd), Title: syscall.UTF16ToString(buf), App: processName(pid), pid: pid})
	return 1
}

func processName(pid uint32) string {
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
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

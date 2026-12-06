package main

import (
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
	procDwmGetWindowAttribute = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	procQueryFullImageName    = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
)

// hideConsole keeps console children (sunshine.exe) from popping up a console window.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// The callback is made once: Go never frees callbacks, and there is a limit on how many exist.
var (
	enumMu   sync.Mutex
	enumOut  []Window
	enumCB   = syscall.NewCallback(enumWindow)
	selfPID  = uint32(os.Getpid())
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
	enumOut = append(enumOut, Window{HWND: int64(hwnd), Title: syscall.UTF16ToString(buf), App: processName(pid)})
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

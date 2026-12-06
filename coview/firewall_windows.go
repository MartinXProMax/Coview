package main

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procShellExecuteExW     = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteExW")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
)

// shellExecuteInfo is SHELLEXECUTEINFOW; Go pads it the same way C does.
type shellExecuteInfo struct {
	size          uint32
	mask          uint32
	hwnd          uintptr
	verb          *uint16
	file          *uint16
	parameters    *uint16
	directory     *uint16
	show          int32
	instApp       uintptr
	idList        uintptr
	class         *uint16
	keyClass      uintptr
	hotKey        uint32
	iconOrMonitor uintptr
	process       syscall.Handle
}

// allowThroughFirewall makes sure Windows lets other PCs reach CoView (the room) and Sunshine
// (the stream): inbound allow rules on private networks, which covers home LANs and Tailscale
// (it marks its adapter private). Adding them takes one UAC prompt. It also drops the rules
// Windows made for these programs before, such as a block left by a dismissed firewall prompt.
// It reports whether the rules are in place.
func allowThroughFirewall() bool {
	self, _ := os.Executable()
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(self + "|" + sunshineExe)))
	name := fmt.Sprintf("CoView-%08x", h.Sum32()) // per install folder, so a moved copy asks again

	present := func() bool {
		cmd := exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name="+name)
		hideConsole(cmd)
		out, _ := cmd.Output() // localized text, but a matching rule always echoes its ASCII name
		return bytes.Contains(out, []byte(name))
	}
	if present() {
		return true
	}

	var cmds []string
	for _, exe := range []string{self, sunshineExe} {
		cmds = append(cmds,
			fmt.Sprintf(`netsh advfirewall firewall delete rule name=all program="%s"`, exe),
			fmt.Sprintf(`netsh advfirewall firewall add rule name=%s dir=in action=allow program="%s" profile=private,domain`, name, exe))
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString("cmd.exe")
	params, _ := syscall.UTF16PtrFromString(`/c "` + strings.Join(cmds, " & ") + `"`)
	info := shellExecuteInfo{mask: 0x40, verb: verb, file: file, parameters: params} // SEE_MASK_NOCLOSEPROCESS; show = SW_HIDE
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); ok == 0 || info.process == 0 {
		return false // the user said no to the UAC prompt
	}
	procWaitForSingleObject.Call(uintptr(info.process), 30000)
	syscall.CloseHandle(info.process)
	return present()
}

package main

import (
	"math"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processVolume is a process's own volume in Windows' mixer (音量合成器): the ISimpleAudioVolume
// of each of its audio sessions, on every speaker. The viewer's sound comes down through it while
// others talk, on top of the volume Moonlight plays at itself (viewer\volume), which stays as the
// user set it. Its methods must run on one goroutine, which lockCOM locked to its thread.
type processVolume struct {
	pid    int
	vols   []unsafe.Pointer // ISimpleAudioVolume of each of its sessions
	looked time.Time        // when its sessions were last looked for
	last   float32          // the share of base last set; 0 while left as the user has it
	base   float32          // the volume the user has it at
}

// lookAgain is how often the viewer's sessions are looked for again: Moonlight opens its sound
// once the stream is up, and again on another speaker.
const lookAgain = 3 * time.Second

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidMMDeviceEnumerator  = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator   = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioSessionManager2 = windows.GUID{Data1: 0x77AA99A0, Data2: 0x1BD6, Data3: 0x484F, Data4: [8]byte{0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F}}
	iidIAudioSessionControl2 = windows.GUID{Data1: 0xBFB7FF88, Data2: 0x7239, Data3: 0x4FC9, Data4: [8]byte{0x8F, 0xA2, 0x07, 0xC9, 0x50, 0xBE, 0x9C, 0x6D}}
	iidISimpleAudioVolume    = windows.GUID{Data1: 0x87CE5498, Data2: 0x68D6, Data3: 0x44E5, Data4: [8]byte{0x92, 0x15, 0x6D, 0xA4, 0x7E, 0xF8, 0x83, 0xD8}}
	clsctxAll                = uintptr(0x17)
	eRender                  = uintptr(0)
	deviceStateActive        = uintptr(1)
)

// The methods called, by their place in their interface's vtable.
const (
	mQueryInterface       = 0
	mRelease              = 2
	mEnumAudioEndpoints   = 3 // IMMDeviceEnumerator
	mCollectionCount      = 3 // IMMDeviceCollection
	mCollectionItem       = 4
	mActivate             = 3 // IMMDevice
	mGetSessionEnumerator = 5 // IAudioSessionManager2
	mSessionCount         = 3 // IAudioSessionEnumerator
	mSession              = 4
	mGetProcessId         = 14 // IAudioSessionControl2
	mSetMasterVolume      = 3  // ISimpleAudioVolume
	mGetMasterVolume      = 4
)

// comCall calls method m of COM object obj; the result is the HRESULT. Pointers passed as args
// stay on the heap for the call, where a stack that grows can't move them.
//
//go:uintptrescapes
func comCall(obj unsafe.Pointer, m int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, m*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

func comRelease(obj unsafe.Pointer) {
	if obj != nil {
		comCall(obj, mRelease)
	}
}

func failed(hr uintptr) bool { return int32(hr) < 0 }

// lockCOM keeps the calling goroutine on its thread, in COM's multithreaded apartment, until unlock.
func lockCOM() (unlock func()) {
	runtime.LockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED)
	return func() {
		if err == nil {
			windows.CoUninitialize()
		}
		runtime.UnlockOSThread()
	}
}

// set brings the process's volume to g (0-1) of what the user has it at, when it changed enough
// to hear. Until it first comes down it is left alone, as the user set it in the mixer.
func (p *processVolume) set(g float32) {
	if p.pid == 0 || g >= 0.995 && p.last == 0 {
		return
	}
	refound := false
	if time.Since(p.looked) > lookAgain {
		p.find()
		refound = true
	}
	if len(p.vols) == 0 {
		return
	}
	if p.last == 0 { // first down: what it is at now is what it comes back to
		p.base = 1
		var v float32
		if !failed(comCall(p.vols[0], mGetMasterVolume, uintptr(unsafe.Pointer(&v)))) {
			p.base = v
		}
	}
	if !refound && math.Abs(float64(g-p.last)) < 0.005 {
		return
	}
	for _, v := range p.vols {
		comCall(v, mSetMasterVolume, uintptr(math.Float32bits(p.base*g)), 0)
	}
	p.last = g
	if g >= 0.995 {
		p.last = 0 // back where the user had it
	}
}

// find looks for the process's sessions, on every speaker that is on.
func (p *processVolume) find() {
	p.release()
	p.looked = time.Now()
	var enum unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum)))
	if failed(hr) || enum == nil {
		return
	}
	defer comRelease(enum)
	var devices unsafe.Pointer
	if failed(comCall(enum, mEnumAudioEndpoints, eRender, deviceStateActive, uintptr(unsafe.Pointer(&devices)))) || devices == nil {
		return
	}
	defer comRelease(devices)
	var n uint32
	if failed(comCall(devices, mCollectionCount, uintptr(unsafe.Pointer(&n)))) {
		return
	}
	for i := range n {
		var dev unsafe.Pointer
		if failed(comCall(devices, mCollectionItem, uintptr(i), uintptr(unsafe.Pointer(&dev)))) || dev == nil {
			continue
		}
		var mgr unsafe.Pointer
		hr := comCall(dev, mActivate, uintptr(unsafe.Pointer(&iidIAudioSessionManager2)), clsctxAll, 0, uintptr(unsafe.Pointer(&mgr)))
		comRelease(dev)
		if failed(hr) || mgr == nil {
			continue
		}
		p.findOn(mgr)
		comRelease(mgr)
	}
}

// findOn adds the process's sessions on one speaker, from its IAudioSessionManager2.
func (p *processVolume) findOn(mgr unsafe.Pointer) {
	var sessions unsafe.Pointer
	if failed(comCall(mgr, mGetSessionEnumerator, uintptr(unsafe.Pointer(&sessions)))) || sessions == nil {
		return
	}
	defer comRelease(sessions)
	var n int32
	if failed(comCall(sessions, mSessionCount, uintptr(unsafe.Pointer(&n)))) {
		return
	}
	for i := range n {
		var ctl unsafe.Pointer
		if failed(comCall(sessions, mSession, uintptr(i), uintptr(unsafe.Pointer(&ctl)))) || ctl == nil {
			continue
		}
		var ctl2 unsafe.Pointer
		hr := comCall(ctl, mQueryInterface, uintptr(unsafe.Pointer(&iidIAudioSessionControl2)), uintptr(unsafe.Pointer(&ctl2)))
		comRelease(ctl)
		if failed(hr) || ctl2 == nil {
			continue
		}
		var pid uint32
		comCall(ctl2, mGetProcessId, uintptr(unsafe.Pointer(&pid)))
		if int(pid) == p.pid {
			var vol unsafe.Pointer
			if !failed(comCall(ctl2, mQueryInterface, uintptr(unsafe.Pointer(&iidISimpleAudioVolume)), uintptr(unsafe.Pointer(&vol)))) && vol != nil {
				p.vols = append(p.vols, vol)
			}
		}
		comRelease(ctl2)
	}
}

func (p *processVolume) release() {
	for _, v := range p.vols {
		comRelease(v)
	}
	p.vols = nil
}

// close lets go of the sessions; the process's volume stays as last set.
func (p *processVolume) close() { p.release() }

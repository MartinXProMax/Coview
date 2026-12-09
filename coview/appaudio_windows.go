package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"coview/voice"
)

// Recording one program's sound: Windows' process loopback (VAD\Process_Loopback), as Sunshine's
// make_process_audio_client does for the shared window, and the programs with sound open from
// Windows' audio sessions (音量合成器).

var (
	procActivateAudioInterfaceAsync = windows.NewLazySystemDLL("mmdevapi.dll").NewProc("ActivateAudioInterfaceAsync")

	iidIUnknown               = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIAgileObject           = windows.GUID{Data1: 0x94EA2B94, Data2: 0xE9CC, Data3: 0x49E0, Data4: [8]byte{0xC0, 0xFF, 0xEE, 0x64, 0xCA, 0x8F, 0x5B, 0x90}}
	iidActivateCompletion     = windows.GUID{Data1: 0x41D949AB, Data2: 0x9862, Data3: 0x444A, Data4: [8]byte{0x80, 0xF6, 0xC2, 0x61, 0x33, 0x4D, 0xA5, 0xEB}}
	iidIAudioClient           = windows.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient    = windows.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	iidIAudioMeterInformation = windows.GUID{Data1: 0xC02216F6, Data2: 0x8C67, Data3: 0x4B5B, Data4: [8]byte{0x9D, 0x00, 0xD0, 0x08, 0xE7, 0x3E, 0x00, 0x64}}
	ksDataFormatFloat         = windows.GUID{Data1: 0x00000003, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
)

// The methods called, by their place in their interface's vtable (IUnknown's are 0-2).
const (
	mSessionState          = 3  // IAudioSessionControl GetState
	mIsSystemSounds        = 15 // IAudioSessionControl2
	mPeakValue             = 3  // IAudioMeterInformation GetPeakValue
	mClientInitialize      = 3  // IAudioClient
	mClientStart           = 10
	mClientStop            = 11
	mClientSetEventHandle  = 13
	mClientGetService      = 14
	mCaptureGetBuffer      = 3 // IAudioCaptureClient
	mCaptureReleaseBuffer  = 4
	mCaptureNextPacketSize = 5
	mGetActivateResult     = 3 // IActivateAudioInterfaceAsyncOperation
)

const (
	sessionExpired = 2      // AudioSessionStateExpired
	playingPeak    = 0.0005 // a session's peak over which it makes sound, about -66 dBFS
	vtBlob         = 65     // VT_BLOB
	bufferSilent   = 0x2    // AUDCLNT_BUFFERFLAGS_SILENT
	// AUDCLNT_STREAMFLAGS_LOOPBACK | EVENTCALLBACK | AUTOCONVERTPCM: Windows converts the
	// program's sound to the format asked for, as process loopback has none of its own
	recordFlags = 0x00020000 | 0x00040000 | 0x80000000
)

var errNoAppAudio = errors.New("这台电脑的 Windows 不能只录一个程序的声音，需要 Windows build 20348 或更新的版本（Windows 11 / Windows Server 2022 起）")

// canRecordApps: process loopback requires Windows build 20348 or later.
var canRecordApps = sync.OnceValue(func() bool {
	v := windows.RtlGetVersion()
	return (v.MajorVersion > 10 || v.MajorVersion == 10 && v.BuildNumber >= 20348) && procActivateAudioInterfaceAsync.Find() == nil
})

func hrError(what string, hr uintptr) error { return fmt.Errorf("%s（0x%08X）", what, uint32(hr)) }

// ownPrograms are CoView's own, whose sound is never the music: the shared picture's included.
var ownPrograms = []string{"coview.exe", "sunshine.exe", "moonlight.exe", "coview-voice.exe"}

// audioApps lists the programs with sound open on any speaker, by the topmost process of each
// (music apps often play from a helper process they started), playing ones first.
func audioApps() []AudioApp {
	unlock := lockCOM()
	type session struct {
		pid  uint32
		peak float32
	}
	var sessions []session
	eachAudioSession(func(ctl2 unsafe.Pointer) {
		var pid, state uint32
		comCall(ctl2, mGetProcessId, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 || comCall(ctl2, mIsSystemSounds) == 0 { // S_OK: the system's sounds
			return
		}
		if failed(comCall(ctl2, mSessionState, uintptr(unsafe.Pointer(&state)))) || state == sessionExpired {
			return
		}
		var peak float32
		var meter unsafe.Pointer
		if !failed(comCall(ctl2, mQueryInterface, uintptr(unsafe.Pointer(&iidIAudioMeterInformation)), uintptr(unsafe.Pointer(&meter)))) && meter != nil {
			comCall(meter, mPeakValue, uintptr(unsafe.Pointer(&peak)))
			comRelease(meter)
		}
		sessions = append(sessions, session{pid, peak})
	})
	unlock()

	procs := processTable()
	self := uint32(os.Getpid())
	byRoot := map[uint32]*AudioApp{}
	var roots []uint32
	for _, s := range sessions {
		p, ok := procs[s.pid]
		if !ok || procs.under(s.pid, self) || slices.ContainsFunc(ownPrograms, func(n string) bool { return strings.EqualFold(n, p.exe) }) {
			continue
		}
		root := procs.root(s.pid)
		a := byRoot[root]
		if a == nil {
			a = &AudioApp{PID: int(root)}
			byRoot[root] = a
			roots = append(roots, root)
		}
		a.Playing = a.Playing || s.peak > playingPeak
	}
	if len(roots) == 0 {
		return nil
	}
	wins := listWindows()
	apps := make([]AudioApp, 0, len(roots))
	for _, root := range roots {
		a := byRoot[root]
		exe := procs[root].exe
		a.Name = programName(processPath(root), exe)
		a.Title = songFromTitles(titlesUnder(wins, procs, root), a.Name, exe)
		apps = append(apps, *a)
	}
	sortAudioApps(apps)
	return apps
}

// eachAudioSession calls fn with the IAudioSessionControl2 of each audio session on each speaker
// that is on. Call on a goroutine lockCOM locked.
func eachAudioSession(fn func(ctl2 unsafe.Pointer)) {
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
		var sessions unsafe.Pointer
		if failed(comCall(mgr, mGetSessionEnumerator, uintptr(unsafe.Pointer(&sessions)))) || sessions == nil {
			comRelease(mgr)
			continue
		}
		var count int32
		comCall(sessions, mSessionCount, uintptr(unsafe.Pointer(&count)))
		for j := range count {
			var ctl unsafe.Pointer
			if failed(comCall(sessions, mSession, uintptr(j), uintptr(unsafe.Pointer(&ctl)))) || ctl == nil {
				continue
			}
			var ctl2 unsafe.Pointer
			hr := comCall(ctl, mQueryInterface, uintptr(unsafe.Pointer(&iidIAudioSessionControl2)), uintptr(unsafe.Pointer(&ctl2)))
			comRelease(ctl)
			if failed(hr) || ctl2 == nil {
				continue
			}
			fn(ctl2)
			comRelease(ctl2)
		}
		comRelease(sessions)
		comRelease(mgr)
	}
}

// procTable is the processes running: each one's parent and program file's name.
type procTable map[uint32]struct {
	parent uint32
	exe    string
}

func processTable() procTable {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	t := procTable{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		t[e.ProcessID] = struct {
			parent uint32
			exe    string
		}{e.ParentProcessID, windows.UTF16ToString(e.ExeFile[:])}
	}
	return t
}

// root is the topmost process above pid that runs the same program: recording it records the
// helper processes it starts again, too.
func (t procTable) root(pid uint32) uint32 {
	for range 16 {
		p, ok := t[pid]
		if !ok || p.parent == 0 || p.parent == pid {
			break
		}
		up, ok := t[p.parent]
		if !ok || !strings.EqualFold(up.exe, p.exe) {
			break
		}
		pid = p.parent
	}
	return pid
}

// under: pid is root, or was started by it, or by one it started.
func (t procTable) under(pid, root uint32) bool {
	for range 32 {
		if pid == root {
			return true
		}
		p, ok := t[pid]
		if !ok || p.parent == 0 || p.parent == pid {
			return false
		}
		pid = p.parent
	}
	return false
}

// titlesUnder are the titles of the windows of root and the processes under it.
func titlesUnder(ws []Window, procs procTable, root uint32) []string {
	var out []string
	for _, w := range ws {
		if procs.under(w.pid, root) {
			out = append(out, w.Title)
		}
	}
	return out
}

// windowTitleOf is what the windows of process pid, named name, say plays.
func windowTitleOf(pid int, name string) string {
	procs := processTable()
	return songFromTitles(titlesUnder(listWindows(), procs, uint32(pid)), name, procs[uint32(pid)].exe)
}

// programName is what a program calls itself (its file's description, 网易云音乐 say), or its
// file's name.
func programName(path, exe string) string {
	if d := fileDescription(path); d != "" {
		return cut(d, 40)
	}
	if exe == "" {
		exe = filepath.Base(path)
	}
	return strings.TrimSuffix(strings.TrimSuffix(exe, ".exe"), ".EXE")
}

// descriptions are the files' descriptions read before, by path: the list is read every second or two.
var descriptions sync.Map

func fileDescription(path string) string {
	if path == "" {
		return ""
	}
	if d, ok := descriptions.Load(path); ok {
		return d.(string)
	}
	d := readFileDescription(path)
	descriptions.Store(path, d)
	return d
}

func readFileDescription(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	info := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&info[0])) != nil {
		return ""
	}
	var lang *[2]uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&lang), &n) != nil || n < 4 || lang == nil {
		return ""
	}
	var desc *uint16
	key := fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, lang[0], lang[1])
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), key, unsafe.Pointer(&desc), &n) != nil || n == 0 || desc == nil {
		return ""
	}
	return strings.TrimSpace(windows.UTF16PtrToString(desc))
}

// processRunning: process pid has not exited (or Windows won't say, which it does for a process
// that runs).
func processRunning(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER) // no such process
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}

// startAppRecording records process pid and its children, as 48 kHz stereo float, on a goroutine
// of its own, locked to a thread in COM's multithreaded apartment.
func startAppRecording(pid int, push func([]float32)) (stop func(), ended <-chan struct{}, err error) {
	ready := make(chan error, 1)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer lockCOM()()
		r, err := openAppRecording(uint32(pid))
		ready <- err
		if err != nil {
			return
		}
		defer r.close()
		r.run(quit, push)
	}()
	if err := <-ready; err != nil {
		<-done
		return nil, nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { close(quit) }); <-done }, done, nil
}

// appRecording is a program's sound being recorded.
type appRecording struct {
	client, capture unsafe.Pointer // IAudioClient, IAudioCaptureClient
	event           windows.Handle // set when there is sound to take
}

// waveFormatExtensible is WAVEFORMATEXTENSIBLE.
type waveFormatExtensible struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	Size           uint16
	ValidBits      uint16
	ChannelMask    uint32
	SubFormat      windows.GUID
}

func openAppRecording(pid uint32) (r *appRecording, err error) {
	client, err := activateProcessLoopback(pid)
	if err != nil {
		return nil, err
	}
	r = &appRecording{client: client}
	defer func() {
		if err != nil {
			r.close()
			r = nil
		}
	}()
	wf := &waveFormatExtensible{FormatTag: 0xFFFE, Channels: 2, SamplesPerSec: voice.Rate, AvgBytesPerSec: voice.Rate * 8,
		BlockAlign: 8, BitsPerSample: 32, Size: 22, ValidBits: 32, ChannelMask: 3, SubFormat: ksDataFormatFloat}
	if hr := comCall(client, mClientInitialize, 0, recordFlags, 0, 0, uintptr(unsafe.Pointer(wf)), 0); failed(hr) {
		return nil, hrError("这个程序的声音录不了", hr)
	}
	if r.event, err = windows.CreateEvent(nil, 0, 0, nil); err != nil {
		return nil, err
	}
	if hr := comCall(client, mClientSetEventHandle, uintptr(r.event)); failed(hr) {
		return nil, hrError("这个程序的声音录不了", hr)
	}
	if hr := comCall(client, mClientGetService, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&r.capture))); failed(hr) || r.capture == nil {
		return nil, hrError("这个程序的声音录不了", hr)
	}
	if hr := comCall(client, mClientStart); failed(hr) {
		return nil, hrError("这个程序的声音录不了", hr)
	}
	return r, nil
}

// run hands push what is recorded until quit closes, or recording fails (the speaker gone, say).
func (r *appRecording) run(quit <-chan struct{}, push func([]float32)) {
	var buf []float32
	for {
		select {
		case <-quit:
			return
		default:
		}
		windows.WaitForSingleObject(r.event, 100)
		for {
			var frames, flags uint32
			if failed(comCall(r.capture, mCaptureNextPacketSize, uintptr(unsafe.Pointer(&frames)))) {
				return
			}
			if frames == 0 {
				break
			}
			var data *float32
			if failed(comCall(r.capture, mCaptureGetBuffer, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)),
				uintptr(unsafe.Pointer(&flags)), 0, 0)) {
				return
			}
			n := 2 * int(frames)
			buf = slices.Grow(buf[:0], n)[:n]
			if flags&bufferSilent != 0 || data == nil {
				clear(buf)
			} else {
				copy(buf, unsafe.Slice(data, n))
			}
			comCall(r.capture, mCaptureReleaseBuffer, uintptr(frames))
			push(buf)
		}
	}
}

func (r *appRecording) close() {
	if r.client != nil {
		comCall(r.client, mClientStop)
	}
	comRelease(r.capture)
	comRelease(r.client)
	if r.event != 0 {
		windows.CloseHandle(r.event)
	}
}

// activateHandler is the IActivateAudioInterfaceCompletionHandler ActivateAudioInterfaceAsync
// calls back when done: agile (IAgileObject), or activation fails. Windows may hold on to one
// after the call, so they are never freed (activateKeep).
type activateHandler struct{ vtbl *activateVtbl }

type activateVtbl struct{ queryInterface, addRef, release, activateCompleted uintptr }

var (
	activateCallbacks = sync.OnceValue(func() *activateVtbl { // made once: Go never frees callbacks
		return &activateVtbl{syscall.NewCallback(activateQI), syscall.NewCallback(activateRef),
			syscall.NewCallback(activateRef), syscall.NewCallback(activateDone)}
	})
	activateMu   sync.Mutex
	activateWait = map[uintptr]windows.Handle{} // the event each handler sets, by the handler's address
	activateKeep []*activateHandler
)

func activateQI(this uintptr, riid *windows.GUID, out *uintptr) uintptr {
	switch *riid {
	case iidIUnknown, iidActivateCompletion, iidIAgileObject:
		*out = this
		return 0
	}
	*out = 0
	return 0x80004002 // E_NOINTERFACE
}

func activateRef(uintptr) uintptr { return 1 }

func activateDone(this, _ uintptr) uintptr {
	activateMu.Lock()
	defer activateMu.Unlock()
	if ev := activateWait[this]; ev != 0 {
		windows.SetEvent(ev)
	}
	return 0
}

// activationParams is AUDIOCLIENT_ACTIVATION_PARAMS for process loopback.
type activationParams struct {
	activationType uint32 // AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK: 1
	pid            uint32
	mode           uint32 // PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE: 0
}

// propVariantBlob is a PROPVARIANT holding a BLOB.
type propVariantBlob struct {
	vt       uint16
	_        [3]uint16
	size     uint32
	_        uint32
	blobData *activationParams
}

// activateProcessLoopback opens an IAudioClient that records process pid and its children.
func activateProcessLoopback(pid uint32) (unsafe.Pointer, error) {
	if !canRecordApps() {
		return nil, errNoAppAudio
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	h := &activateHandler{vtbl: activateCallbacks()}
	key := uintptr(unsafe.Pointer(h))
	activateMu.Lock()
	activateWait[key] = ev
	activateKeep = append(activateKeep, h)
	activateMu.Unlock()
	defer func() {
		activateMu.Lock()
		delete(activateWait, key)
		activateMu.Unlock()
		windows.CloseHandle(ev)
	}()

	params := &activationParams{activationType: 1, pid: pid}
	pv := &propVariantBlob{vt: vtBlob, size: uint32(unsafe.Sizeof(*params)), blobData: params}
	path, _ := windows.UTF16PtrFromString(`VAD\Process_Loopback`)
	var op unsafe.Pointer
	hr, _, _ := procActivateAudioInterfaceAsync.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(unsafe.Pointer(pv)), uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&op)))
	if failed(hr) || op == nil {
		return nil, hrError("录不到这个程序的声音", hr)
	}
	if got, _ := windows.WaitForSingleObject(ev, 5000); got != windows.WAIT_OBJECT_0 {
		return nil, errors.New("录不到这个程序的声音：Windows 没有回应") // op stays: activation may still hold it
	}
	runtime.KeepAlive(pv)
	runtime.KeepAlive(path)

	var result uint32
	var unk unsafe.Pointer
	comCall(op, mGetActivateResult, uintptr(unsafe.Pointer(&result)), uintptr(unsafe.Pointer(&unk)))
	comRelease(op)
	if failed(uintptr(result)) || unk == nil {
		if unk != nil {
			comRelease(unk)
		}
		return nil, hrError("录不到这个程序的声音", uintptr(result))
	}
	var client unsafe.Pointer
	hr = comCall(unk, mQueryInterface, uintptr(unsafe.Pointer(&iidIAudioClient)), uintptr(unsafe.Pointer(&client)))
	comRelease(unk)
	if failed(hr) || client == nil {
		return nil, hrError("录不到这个程序的声音", hr)
	}
	return client, nil
}

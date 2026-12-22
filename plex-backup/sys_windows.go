//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	mpr                      = syscall.NewLazyDLL("mpr.dll")
	pGetLogicalDrives        = kernel32.NewProc("GetLogicalDrives")
	pGetDriveType            = kernel32.NewProc("GetDriveTypeW")
	pGetVolumeInformation    = kernel32.NewProc("GetVolumeInformationW")
	pGetDiskFreeSpaceEx      = kernel32.NewProc("GetDiskFreeSpaceExW")
	pQueryFullProcessImage   = kernel32.NewProc("QueryFullProcessImageNameW")
	pGetVolumeNameForMount   = kernel32.NewProc("GetVolumeNameForVolumeMountPointW")
	pSetVolumeMountPoint     = kernel32.NewProc("SetVolumeMountPointW")
	pDeleteVolumeMountPoint  = kernel32.NewProc("DeleteVolumeMountPointW")
	versionDLL               = syscall.NewLazyDLL("version.dll")
	pGetFileVersionInfoSize  = versionDLL.NewProc("GetFileVersionInfoSizeW")
	pGetFileVersionInfo      = versionDLL.NewProc("GetFileVersionInfoW")
	pVerQueryValue           = versionDLL.NewProc("VerQueryValueW")
	pGetTickCount64          = kernel32.NewProc("GetTickCount64")
	pSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
	pWNetGetConnection       = mpr.NewProc("WNetGetConnectionW")
)

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func regString(name string) string {
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, u16(regSubKey), 0, syscall.KEY_READ, &h) != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	var typ uint32
	buf := make([]uint16, 2048)
	l := uint32(len(buf) * 2)
	if syscall.RegQueryValueEx(h, u16(name), nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &l) != nil {
		return ""
	}
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func regKeyExists() bool {
	var h syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, u16(regSubKey), 0, syscall.KEY_READ, &h) != nil {
		return false
	}
	syscall.RegCloseKey(h)
	return true
}

func procPath(pid uint32) string {
	h, err := syscall.OpenProcess(0x1000 /*PROCESS_QUERY_LIMITED_INFORMATION*/, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := pQueryFullProcessImage.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// runningPlex reports whether Plex Media Server is running and, if so, its exe path.
func runningPlex() (bool, string) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, ""
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		if strings.EqualFold(syscall.UTF16ToString(pe.ExeFile[:]), "Plex Media Server.exe") {
			return true, procPath(pe.ProcessID)
		}
	}
	return false, ""
}

func listDrives() []Drive {
	var out []Drive
	mask, _, _ := pGetLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := string(rune('A'+i)) + ":"
		root := letter + `\`
		t, _, _ := pGetDriveType.Call(uintptr(unsafe.Pointer(u16(root))))
		if t != 2 && t != 3 && t != 4 { // removable, fixed, remote
			continue
		}
		d := Drive{Letter: letter, Type: "Local"}
		if t == 4 {
			d.Type = "Network"
			buf := make([]uint16, 1024)
			n := uint32(len(buf))
			r, _, _ := pWNetGetConnection.Call(uintptr(unsafe.Pointer(u16(letter))), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
			if r == 0 {
				d.UNC = syscall.UTF16ToString(buf)
			}
		}
		label := make([]uint16, 261)
		var serial uint32
		r, _, _ := pGetVolumeInformation.Call(uintptr(unsafe.Pointer(u16(root))),
			uintptr(unsafe.Pointer(&label[0])), uintptr(len(label)),
			uintptr(unsafe.Pointer(&serial)), 0, 0, 0, 0)
		if r != 0 {
			d.Label = syscall.UTF16ToString(label)
			d.Serial = fmt.Sprintf("%08X", serial)
		}
		var total uint64
		r, _, _ = pGetDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(u16(root))), 0, uintptr(unsafe.Pointer(&total)), 0)
		if r != 0 {
			d.SizeGB = float64(int64(float64(total)/(1<<30)*10+0.5)) / 10
		}
		out = append(out, d)
	}
	return out
}

// volumeName returns the volume GUID path for a drive letter ("E:"), or "".
func volumeName(letter string) string {
	vol := make([]uint16, 64)
	r, _, _ := pGetVolumeNameForMount.Call(uintptr(unsafe.Pointer(u16(letter+`\`))), uintptr(unsafe.Pointer(&vol[0])), uintptr(len(vol)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(vol)
}

// changeLetter changes the drive letter of a local volume (needs administrator).
// The data on the volume is never touched.
func changeLetter(cur, want string) error {
	curRoot, wantRoot := cur+`\`, want+`\`
	vol := make([]uint16, 64)
	r, _, e := pGetVolumeNameForMount.Call(uintptr(unsafe.Pointer(u16(curRoot))), uintptr(unsafe.Pointer(&vol[0])), uintptr(len(vol)))
	if r == 0 {
		return fmt.Errorf("could not read the volume ID: %v", e)
	}
	r, _, e = pDeleteVolumeMountPoint.Call(uintptr(unsafe.Pointer(u16(curRoot))))
	if r == 0 {
		return fmt.Errorf("could not release letter %s: %v (run as administrator)", cur, e)
	}
	r, _, e = pSetVolumeMountPoint.Call(uintptr(unsafe.Pointer(u16(wantRoot))), uintptr(unsafe.Pointer(&vol[0])))
	if r == 0 {
		// roll back
		pSetVolumeMountPoint.Call(uintptr(unsafe.Pointer(u16(curRoot))), uintptr(unsafe.Pointer(&vol[0])))
		return fmt.Errorf("could not assign letter %s: %v (the drive was put back at %s)", want, e, cur)
	}
	return nil
}

// plexVersion returns the file version of the exe ("1.41.3.9314"), or "" if unreadable.
func plexVersion(exe string) string {
	if exe == "" {
		return ""
	}
	path := u16(exe)
	size, _, _ := pGetFileVersionInfoSize.Call(uintptr(unsafe.Pointer(path)), 0)
	if size == 0 {
		return ""
	}
	buf := make([]byte, size)
	r, _, _ := pGetFileVersionInfo.Call(uintptr(unsafe.Pointer(path)), 0, size, uintptr(unsafe.Pointer(&buf[0])))
	if r == 0 {
		return ""
	}
	var info *[4]uint32 // VS_FIXEDFILEINFO: Signature, StrucVersion, FileVersionMS, FileVersionLS
	var n uint32
	r, _, _ = pVerQueryValue.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(u16(`\`))),
		uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || info == nil || n < 16 {
		return ""
	}
	ms, ls := info[2], info[3]
	return fmt.Sprintf("%d.%d.%d.%d", ms>>16, ms&0xFFFF, ls>>16, ls&0xFFFF)
}

// freeSpace returns the bytes available to this user on the volume holding dir.
func freeSpace(dir string) (uint64, bool) {
	var free uint64
	if !strings.HasSuffix(dir, `\`) {
		dir += `\` // required for network (UNC) paths
	}
	r, _, _ := pGetDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(u16(dir))), uintptr(unsafe.Pointer(&free)), 0, 0)
	return free, r != 0
}

// alertBox shows an error window on the desktop that stays until dismissed.
func alertBox(title, text string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	// MB_OK | MB_ICONERROR | MB_SETFOREGROUND | MB_TOPMOST
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), 0x10|0x10000|0x40000)
}

// hideChild starts a helper program without a console window (CREATE_NO_WINDOW).
func hideChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// detachConsole closes the console window that Windows opens for the exe.
func detachConsole() {
	kernel32.NewProc("FreeConsole").Call()
}

// openWindow shows the page as an app window (Microsoft Edge, present on
// Windows 10 and 11); otherwise it opens the default browser.
func openWindow(url string) error {
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		edge := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if exists(edge) {
			profile := filepath.Join(os.TempDir(), "PlexBackupUI")
			if self, err := os.Executable(); err == nil {
				profile = filepath.Join(filepath.Dir(self), "PlexBackupUI") // portable: beside the exe
			}
			return exec.Command(edge, "--app="+url, "--window-size=940,780",
				"--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check",
				// a clean window: no extensions (they open their own sign-in or welcome tabs
				// in a new profile), no sync prompts, no bundled apps
				"--disable-extensions", "--disable-sync", "--disable-default-apps").Start()
		}
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// plexForeign reports whether a Plex Media Server process runs that does not
// belong to this Windows user (another account, a service, or elevated). Its
// settings and data would then not be the ones this program backs up.
func plexForeign() bool {
	me, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer me.Close()
	mine, err := me.GetTokenUser()
	if err != nil {
		return false
	}
	mySid, _ := mine.User.Sid.String()
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		if !strings.EqualFold(syscall.UTF16ToString(pe.ExeFile[:]), "Plex Media Server.exe") {
			continue
		}
		h, err := syscall.OpenProcess(0x1000 /*PROCESS_QUERY_LIMITED_INFORMATION*/, false, pe.ProcessID)
		if err != nil {
			return true
		}
		var tok syscall.Token
		err = syscall.OpenProcessToken(h, syscall.TOKEN_QUERY, &tok)
		syscall.CloseHandle(h)
		if err != nil {
			return true
		}
		u, err := tok.GetTokenUser()
		tok.Close()
		if err != nil {
			return true
		}
		if sid, _ := u.User.Sid.String(); sid != mySid {
			return true
		}
	}
	return false
}

// processStart reports whether a process with this id runs, and since when.
func processStart(pid int) (time.Time, bool) {
	h, err := syscall.OpenProcess(0x1000 /*PROCESS_QUERY_LIMITED_INFORMATION*/, false, uint32(pid))
	if err != nil {
		if err != syscall.ERROR_ACCESS_DENIED {
			return time.Time{}, false
		}
		// it runs under another account: all that is known is that it began after Windows did
		up, _, _ := pGetTickCount64.Call()
		return time.Now().Add(-time.Duration(up) * time.Millisecond), true
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) == nil && code != 259 { // STILL_ACTIVE
		return time.Time{}, false
	}
	var made, exit, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(h, &made, &exit, &kernel, &user) != nil {
		return time.Time{}, true
	}
	return time.Unix(0, made.Nanoseconds()), true
}

// keepAwake stops Windows from going to sleep until the returned function is
// called: asleep half way, Plex would stay stopped. The screen may still go off.
func keepAwake() func() {
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread() // the request belongs to the thread and ends with it
		defer runtime.UnlockOSThread()
		pSetThreadExecutionState.Call(0x80000001) // ES_CONTINUOUS | ES_SYSTEM_REQUIRED
		<-done
		pSetThreadExecutionState.Call(0x80000000)
	}()
	return func() { close(done) }
}

// startAsUser starts exe with normal rights through the desktop's Explorer when this
// process runs as administrator next to a normal desktop (UAC). It returns false
// when that does not apply, so the caller starts exe itself.
func startAsUser(exe string) bool {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer t.Close()
	var kind, n uint32 // TokenElevationType: 2 = elevated half of a split token
	if syscall.GetTokenInformation(t, 18, (*byte)(unsafe.Pointer(&kind)), 4, &n) != nil || kind != 2 {
		return false
	}
	return exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), exe).Start() == nil
}

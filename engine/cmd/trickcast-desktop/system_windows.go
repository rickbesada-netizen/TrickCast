package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	messageBox  = user32.NewProc("MessageBoxW")
	foreground  = user32.NewProc("GetForegroundWindow")
	openFile    = syscall.NewLazyDLL("comdlg32.dll").NewProc("GetOpenFileNameW")
	shellOpener = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
)

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func tellUser(text string) {
	const iconError = 0x10
	_, _, _ = messageBox.Call(0, uintptr(unsafe.Pointer(utf16(text))), uintptr(unsafe.Pointer(utf16("TrickCast"))), iconError)
}

// openWindow shows address in a window of its own, through Edge (part of Windows)
// or Chrome, or else in the usual browser.
func openWindow(address, profile string) error {
	for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
		for _, name := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
			program := filepath.Join(root, name)
			if _, err := os.Stat(program); root == "" || err != nil {
				continue
			}
			if exec.Command(program, "--app="+address, "--user-data-dir="+profile, "--window-size=520,820",
				"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync").Start() == nil {
				return nil
			}
		}
	}
	result, _, err := shellOpener.Call(0, uintptr(unsafe.Pointer(utf16("open"))), uintptr(unsafe.Pointer(utf16(address))), 0, 0, 1)
	if result > 32 {
		return nil
	}
	return err
}

type openFileName struct {
	size                          uint32
	owner, instance               uintptr
	filter, customFilter          *uint16
	maxCustomFilter, filterIndex  uint32
	file                          *uint16
	maxFile                       uint32
	fileTitle                     *uint16
	maxFileTitle                  uint32
	initialDir, title             *uint16
	flags                         uint32
	fileOffset, fileExtension     uint16
	defaultExtension              *uint16
	customData, hook              uintptr
	templateName                  *uint16
	reserved                      uintptr
	reservedNumber, extendedFlags uint32
}

func pickFile() (string, bool) {
	const explorer, mustExist, pathMustExist, keepFolder = 0x80000, 0x1000, 0x800, 0x8
	filter := syscall.StringToUTF16("Videos, music and photos\x01*.mp4;*.m4v;*.mov;*.webm;*.mkv;*.mp3;*.m4a;*.aac;*.flac;*.wav;*.ogg;*.jpg;*.jpeg;*.png;*.gif;*.webp\x01All files\x01*.*\x01")
	for i, c := range filter {
		if c == 1 {
			filter[i] = 0 // the filter is separated by zeros, which Go strings refuse
		}
	}
	path := make([]uint16, 4096)
	owner, _, _ := foreground.Call()
	ask := openFileName{owner: owner, filter: &filter[0], file: &path[0], maxFile: uint32(len(path)), title: utf16("Play on the TV"),
		flags: explorer | mustExist | pathMustExist | keepFolder}
	ask.size = uint32(unsafe.Sizeof(ask))
	chosen, _, _ := openFile.Call(uintptr(unsafe.Pointer(&ask)))
	return syscall.UTF16ToString(path), chosen != 0
}

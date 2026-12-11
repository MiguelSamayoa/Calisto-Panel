package winutil

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// AppWindow is a top-level window a user would see on the taskbar.
type AppWindow struct {
	Handle uintptr
	PID    uint32
	Hung   bool // Windows considers it "not responding"
}

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetWindowLongPtr         = user32.NewProc("GetWindowLongPtrW")
	procGetWindowTextLength      = user32.NewProc("GetWindowTextLengthW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procIsHungAppWindow          = user32.NewProc("IsHungAppWindow")
	procPostMessage              = user32.NewProc("PostMessageW")
	procDwmGetWindowAttribute    = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
)

const (
	gwOwner         = 4
	wsExToolWindow  = 0x80
	dwmwaCloaked    = 14
	dwmCloakedShell = 2
	wmClose         = 0x10
)

var gwlExStyle = -20

var (
	enumMu  sync.Mutex
	enumOut []AppWindow
	// One callback for the life of the process: NewCallback slots are never freed.
	enumProc = sync.OnceValue(func() uintptr { return syscall.NewCallback(collectWindow) })
)

func collectWindow(h, _ uintptr) uintptr {
	if v, _, _ := procIsWindowVisible.Call(h); v == 0 {
		return 1
	}
	if owner, _, _ := procGetWindow.Call(h, gwOwner); owner != 0 {
		return 1
	}
	if ex, _, _ := procGetWindowLongPtr.Call(h, uintptr(gwlExStyle)); ex&wsExToolWindow != 0 {
		return 1
	}
	if n, _, _ := procGetWindowTextLength.Call(h); n == 0 {
		return 1
	}
	// DWM_CLOAKED_SHELL is how a window on another virtual desktop looks: it counts. Any
	// other cloaking means the app itself keeps the window hidden.
	var cloaked uint32
	procDwmGetWindowAttribute.Call(h, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	hung, _, _ := procIsHungAppWindow.Call(h)
	if cloaked != 0 && cloaked != dwmCloakedShell && hung == 0 {
		return 1
	}
	var pid uint32
	procGetWindowThreadProcessID.Call(h, uintptr(unsafe.Pointer(&pid)))
	enumOut = append(enumOut, AppWindow{Handle: h, PID: pid, Hung: hung != 0})
	return 1
}

// AppWindows lists the taskbar-like windows of the interactive session.
func AppWindows() ([]AppWindow, error) {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumOut = nil
	if r, _, err := procEnumWindows.Call(enumProc(), 0); r == 0 {
		return nil, fmt.Errorf("listing windows: %w", err)
	}
	return enumOut, nil
}

// CloseWindow asks a window to close, as its close button would. It does not wait: the
// app may still ask the user to save.
func CloseWindow(h uintptr) error {
	if r, _, err := procPostMessage.Call(h, wmClose, 0, 0); r == 0 {
		return fmt.Errorf("closing window: %w", err)
	}
	return nil
}

// Kill terminates pid only if it still runs the image at path, so a recycled pid is
// never hit. A process that already exited is not an error.
func Kill(pid uint32, path string) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening process: %w", err)
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, windows.MAX_PATH*2)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return fmt.Errorf("reading process path: %w", err)
	}
	if !strings.EqualFold(windows.UTF16ToString(buf[:n]), path) {
		return nil
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return fmt.Errorf("terminating process: %w", err)
	}
	return nil
}

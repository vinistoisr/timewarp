package windowinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wsPopup       = 0x80000000
	wsCaption     = 0x00C00000
	wsVisible     = 0x10000000
	wsMaximizeBox = 0x00010000
	wsExNoActive  = 0x08000000
)

// window makes a real window far off screen that never takes focus.
func window(t *testing.T, title string, style uintptr, owner windows.HWND) windows.HWND {
	t.Helper()
	class, _ := windows.UTF16PtrFromString("STATIC")
	text, _ := windows.UTF16PtrFromString(title)
	x := int32(-30000)
	h, _, err := user32.NewProc("CreateWindowExW").Call(wsExNoActive,
		uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)), wsPopup|wsCaption|style,
		uintptr(x), uintptr(x), 50, 50, uintptr(owner), 0, 0, 0)
	if h == 0 {
		t.Skipf("no desktop to create windows on: %v", err)
	}
	t.Cleanup(func() { user32.NewProc("DestroyWindow").Call(h) })
	return windows.HWND(h)
}

func TestDocumentTitle(t *testing.T) {
	runtime.LockOSThread() // windows belong to the thread that made them
	defer runtime.UnlockOSThread()

	main := window(t, "25-125_E101.dwg - AutoCAD", wsVisible, 0)
	dialog := window(t, "Plot", wsVisible, main)
	nested := window(t, "Printer Properties", wsVisible, dialog)
	floating := window(t, "26-104_E201.dwg", wsVisible|wsMaximizeBox, main)
	hidden := window(t, "TApplication", 0, 0)
	form := window(t, "26-104 Estimate", wsVisible, hidden)
	untitled := window(t, "", wsVisible, 0)
	orphan := window(t, "Find", wsVisible, untitled)

	for _, c := range []struct {
		name string
		h    windows.HWND
		want string
	}{
		{"main window", main, "25-125_E101.dwg - AutoCAD"},
		{"dialog", dialog, "25-125_E101.dwg - AutoCAD"},
		{"dialog of a dialog", nested, "25-125_E101.dwg - AutoCAD"},
		{"floating document", floating, "26-104_E201.dwg"},
		{"owner is hidden", form, "26-104 Estimate"},
		{"owner has no title", orphan, "Find"},
	} {
		if got := documentTitle(c.h); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProcessNames(t *testing.T) {
	exe, _ := os.Executable()
	want := filepath.Base(exe)
	pid := uint32(os.Getpid())
	if got := getProcessName(pid); !strings.EqualFold(got, want) {
		t.Errorf("getProcessName = %q, want %q", got, want)
	}
	if got := elevatedProcessName(pid); !strings.EqualFold(got, want) {
		t.Errorf("elevatedProcessName = %q, want %q", got, want)
	}
}

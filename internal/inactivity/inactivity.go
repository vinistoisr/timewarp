package inactivity

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	getLastInputInfo = user32.NewProc("GetLastInputInfo")
	getTickCount64   = kernel32.NewProc("GetTickCount64")
)

type LASTINPUTINFO struct {
	cbSize uint32
	dwTime uint32
}

// GetInactivityTime returns the time since the last keyboard or mouse input and
// whether it has reached the threshold (in milliseconds). If Windows cannot
// report the last input, the user counts as active.
func GetInactivityTime(inactivityThreshold uint64) (time.Duration, bool) {
	var info LASTINPUTINFO
	info.cbSize = uint32(unsafe.Sizeof(info))
	if ret, _, _ := getLastInputInfo.Call(uintptr(unsafe.Pointer(&info))); ret == 0 {
		return 0, false
	}
	idle := sinceTick(GetTickCount(), info.dwTime)
	return idle, idle >= time.Duration(inactivityThreshold)*time.Millisecond
}

// sinceTick returns the time from a 32-bit tick to the 64-bit tick count now.
// The 32-bit value restarts from 0 every 49.7 days of uptime, so only the low
// 32 bits can be compared.
func sinceTick(now uint64, tick uint32) time.Duration {
	return time.Duration(uint32(now)-tick) * time.Millisecond
}

func GetTickCount() uint64 {
	ret, _, _ := getTickCount64.Call()
	return uint64(ret)
}

package windowinfo

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vinistoisr/timewarp/internal/inactivity"
	"golang.org/x/sys/windows"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	psapi                   = syscall.NewLazyDLL("psapi.dll")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procGetWindowTextW      = user32.NewProc("GetWindowTextW")
	procGetAncestor         = user32.NewProc("GetAncestor")
	procGetWindowLongW      = user32.NewProc("GetWindowLongW")
	procGetModuleBaseNameW  = psapi.NewProc("GetModuleBaseNameW")
	openProcess             = kernel32.NewProc("OpenProcess")
	closeHandle             = kernel32.NewProc("CloseHandle")
	currentForegroundWindow windows.HWND
	LastWindowInfo          ActiveWindowInfo
	LastWindowFocusTime     time.Time
	mutex                   sync.Mutex
)

// FocusTracker is the interface for recording focus and inactivity events to the DB.
type FocusTracker interface {
	RecordFocus(hostname, username, processName, windowTitle string, now time.Time)
	RecordInactivityStart(now time.Time)
	RecordInactivityEnd(hostname, username string, now time.Time)
}

// ActiveWindowInfo struct to hold information about the active window
type ActiveWindowInfo struct {
	Title       string
	ProcessID   uint32
	ProcessName string
	Hostname    string
	Username    string
}

// GetActiveWindowInfo retrieves information about the active window
func GetActiveWindowInfo(focusChangeCounter prometheus.CounterVec) (ActiveWindowInfo, error) {
	hwnd := getForegroundWindow()
	if hwnd == 0 {
		return ActiveWindowInfo{}, fmt.Errorf("could not get foreground window")
	}

	title := documentTitle(hwnd)

	var processID uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &processID); err != nil {
		return ActiveWindowInfo{}, fmt.Errorf("could not get process ID: %w", err)
	}

	processName := getProcessName(processID)

	hostname, err := os.Hostname()
	if err != nil {
		return ActiveWindowInfo{}, fmt.Errorf("could not get hostname: %w", err)
	}

	username := os.Getenv("USERNAME")

	// If the foreground window has changed, increment the focus change counter
	if hwnd != currentForegroundWindow {
		currentForegroundWindow = hwnd
		focusChangeCounter.WithLabelValues(hostname, username).Inc()
	}

	return ActiveWindowInfo{
		Title:       title,
		ProcessID:   processID,
		ProcessName: processName,
		Hostname:    hostname,
		Username:    username,
	}, nil
}

func getForegroundWindow() windows.HWND {
	ret, _, _ := procGetForegroundWindow.Call()
	return windows.HWND(ret)
}

// documentTitle returns the title to record for a window. A dialog such as
// Plot or Save As does not name the drawing it belongs to, so its time is
// recorded under the title of the main window that owns it.
func documentTitle(hwnd windows.HWND) string {
	title := getWindowText(hwnd)
	const gaRootOwner = 3
	r, _, _ := procGetAncestor.Call(uintptr(hwnd), gaRootOwner)
	owner := windows.HWND(r)
	if owner == 0 || owner == hwnd || !windows.IsWindowVisible(owner) {
		return title
	}
	// Owned windows that can be maximised are document windows of their own,
	// for example a drawing dragged out of the main AutoCAD window.
	const wsMaximizeBox = 0x00010000
	gwlStyle := int32(-16)
	style, _, _ := procGetWindowLongW.Call(uintptr(hwnd), uintptr(gwlStyle))
	if style&wsMaximizeBox != 0 {
		return title
	}
	var pid, ownerPID uint32
	windows.GetWindowThreadProcessId(hwnd, &pid)
	windows.GetWindowThreadProcessId(owner, &ownerPID)
	if pid != ownerPID {
		return title
	}
	if t := getWindowText(owner); t != "" {
		return t
	}
	return title
}

func getWindowText(hwnd windows.HWND) string {
	const maxChars = 256
	text := make([]uint16, maxChars)
	ret, _, _ := procGetWindowTextW.Call(
		uintptr(hwnd),
		uintptr(unsafe.Pointer(&text[0])),
		uintptr(maxChars),
	)
	if ret == 0 {
		return "" // Empty string if no title
	}
	return windows.UTF16ToString(text)
}

func getProcessName(processID uint32) string {
	// PROCESS_QUERY_INFORMATION | PROCESS_VM_READ
	desiredAccess := uint32(0x0400 | 0x0010)
	handle, _, _ := openProcess.Call(uintptr(desiredAccess), 0, uintptr(processID))
	if handle == 0 {
		return elevatedProcessName(processID)
	}
	defer closeHandle.Call(handle)

	const maxPath = 260
	var processName [maxPath]uint16
	ret, _, _ := procGetModuleBaseNameW.Call(
		handle,
		0,
		uintptr(unsafe.Pointer(&processName[0])),
		uintptr(maxPath),
	)
	if ret == 0 {
		return ""
	}
	return windows.UTF16ToString(processName[:])
}

// elevatedProcessName names a process running as administrator, which denies
// the access getProcessName asks for first.
func elevatedProcessName(processID uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}

func ExtractMeetingSubject(title string) string {
	re := regexp.MustCompile(`Meeting\s*(.*)`)
	matches := re.FindStringSubmatch(title)
	if len(matches) > 1 {
		return strings.TrimSpace(matches[1])
	}
	return ""
}

func ProcessWindowInfo(inactivityThreshold uint64, privateMode bool, debugMode bool,
	focusChangeCounter, focusedWindowDuration, meetingDuration, inactivityMetric *prometheus.CounterVec, windowPidGauge *prometheus.GaugeVec,
	tracker FocusTracker,
) {
	windowInfo, err := GetActiveWindowInfo(*focusChangeCounter)
	if err != nil {
		if debugMode {
			fmt.Println("Error getting window information:", err)
		}
		return
	}

	if debugMode {
		fmt.Println("Window Title:", windowInfo.Title)
		fmt.Println("Process ID:", windowInfo.ProcessID)
		fmt.Println("Process Name:", windowInfo.ProcessName)
		fmt.Println("Hostname:", windowInfo.Hostname)
		fmt.Println("Username:", windowInfo.Username)
	}

	mutex.Lock()
	defer mutex.Unlock()

	windowTitle := windowInfo.Title
	if privateMode {
		windowTitle = windowInfo.ProcessName
	}

	windowPidGauge.Reset()
	windowPidGauge.WithLabelValues(windowInfo.Hostname, windowInfo.Username, windowTitle, windowInfo.ProcessName).Set(float64(windowInfo.ProcessID))

	now := time.Now()

	if tracker != nil {
		tracker.RecordFocus(windowInfo.Hostname, windowInfo.Username, windowInfo.ProcessName, windowInfo.Title, now)
	}

	if windowInfo != LastWindowInfo {
		duration := time.Since(LastWindowFocusTime).Seconds()
		focusedWindowDuration.WithLabelValues(LastWindowInfo.Hostname, LastWindowInfo.Username, LastWindowInfo.ProcessName).Add(duration)

		if (windowInfo.ProcessName == "ms-teams.exe" || windowInfo.ProcessName == "zoom.exe") && strings.Contains(windowInfo.Title, "Meeting") {
			meetingSubject := ExtractMeetingSubject(windowInfo.Title)
			meetingDuration.WithLabelValues(windowInfo.Hostname, windowInfo.Username, meetingSubject).Add(duration)
		}

		LastWindowInfo = windowInfo
		LastWindowFocusTime = now
	}

	inactivityTime, shouldIncrementCounter := inactivity.GetInactivityTime(inactivityThreshold)
	if debugMode {
		fmt.Println("Inactivity:", inactivityTime)
	}

	if shouldIncrementCounter {
		inactivityMetric.WithLabelValues(windowInfo.Hostname, windowInfo.Username).Inc()
		if tracker != nil {
			// Idle time starts at the last input, not when the threshold is reached.
			tracker.RecordInactivityStart(now.Add(-inactivityTime))
		}
	} else if tracker != nil {
		tracker.RecordInactivityEnd(windowInfo.Hostname, windowInfo.Username, now)
	}
}

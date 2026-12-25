package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sys/windows"

	"github.com/vinistoisr/timewarp/internal/claude"
	"github.com/vinistoisr/timewarp/internal/db"
	"github.com/vinistoisr/timewarp/internal/install"
	"github.com/vinistoisr/timewarp/internal/mcp"
	"github.com/vinistoisr/timewarp/internal/settings"
	"github.com/vinistoisr/timewarp/internal/timesheet"
	"github.com/vinistoisr/timewarp/internal/tray"
	"github.com/vinistoisr/timewarp/internal/windowinfo"
)

// Command-line flags
var (
	inactivityThresholdSec uint64
	listenInterface        string
	listenPort             int
	privateMode            bool
	debugMode              bool
	mcpMode                bool
	silentMode             bool
	installMode            bool
	uninstallMode          bool
	dbpath                 string
	claudeHookMode         bool
	claudeBackfillMode     bool
	timesheetMode          bool
	tsFrom, tsTo, tsCSV    string
	tsIdleMin              int
	projectRoot            string
	proposalRoot           string
)

// Prometheus metrics
var (
	windowPidGauge = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "focused_window_pid",
			Help: "Process ID of the currently focused window.",
		},
		[]string{"hostname", "username", "window_title", "process_name"},
	)

	inactivityMetric = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "focus_inactivity_seconds_total",
			Help: "Total seconds of user inactivity.",
		},
		[]string{"hostname", "username"},
	)

	focusChangeCounter = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "focused_window_changes_total",
			Help: "Total number of times the focused window has changed.",
		},
		[]string{"hostname", "username"},
	)

	focusedWindowDuration = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "focused_window_duration_seconds",
			Help: "Duration in seconds the window has been focused.",
		},
		[]string{"hostname", "username", "process_name"},
	)

	meetingDuration = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "meeting_duration_seconds",
			Help: "Duration in seconds spent in a meeting.",
		},
		[]string{"hostname", "username", "meeting_subject"},
	)
)

var (
	trackerMu        sync.Mutex
	tracker          *db.Tracker
	paused           atomic.Bool
	inactThresholdMs atomic.Uint64

	promMu     sync.Mutex
	promServer *http.Server
	promReg    *prometheus.Registry
)

func getTracker() *db.Tracker {
	trackerMu.Lock()
	defer trackerMu.Unlock()
	return tracker
}

func setTracker(t *db.Tracker) {
	trackerMu.Lock()
	defer trackerMu.Unlock()
	tracker = t
}

func init() {
	// Load Environment Variables or use defaults
	inactivityThresholdSec, _ = strconv.ParseUint(os.Getenv("INACTIVITY_THRESHOLD_SEC"), 10, 64)
	if inactivityThresholdSec == 0 {
		inactivityThresholdSec = 60 // default threshold of 60 seconds
	}
	listenInterface = os.Getenv("LISTEN_INTERFACE")
	if listenInterface == "" {
		listenInterface = "127.0.0.1" // the metrics include window titles
	}
	privateMode = os.Getenv("PRIVATE_MODE") == "true"
	debugMode = os.Getenv("DEBUG_MODE") == "true"
	listenPort = 9183 // default port

	// Register command-line flags (parsed in main)
	flag.Uint64Var(&inactivityThresholdSec, "inactivityThreshold", inactivityThresholdSec, "The inactivity threshold in seconds")
	flag.StringVar(&listenInterface, "interface", listenInterface, "The address the metrics endpoint listens on (0.0.0.0 for all interfaces)")
	flag.IntVar(&listenPort, "port", listenPort, "The port to listen on (default is 9183)")
	flag.BoolVar(&privateMode, "private", privateMode, "When true, the window title will be replaced with the process name for increased privacy")
	flag.BoolVar(&debugMode, "debug", debugMode, "When true, output all values to the console")
	flag.BoolVar(&mcpMode, "mcp", false, "Run as MCP stdio server instead of Prometheus exporter")
	flag.BoolVar(&silentMode, "silent", false, "Run without system tray icon")
	flag.BoolVar(&installMode, "install", false, "Install as a startup task (runs at logon)")
	flag.BoolVar(&uninstallMode, "uninstall", false, "Remove the startup task")
	flag.StringVar(&dbpath, "dbpath", "", "Directory for DB file(s) (default: the folder chosen at first run, else the executable's)")
	flag.BoolVar(&claudeHookMode, "claudehook", false, "Record a Claude Code hook event from stdin (used by Claude Code hooks)")
	flag.BoolVar(&claudeBackfillMode, "claudebackfill", false, "Import existing Claude Code transcripts into the DB")
	flag.BoolVar(&timesheetMode, "timesheet", false, "Print hours per project per day")
	flag.StringVar(&tsFrom, "from", "", "Timesheet start date YYYY-MM-DD (default: Monday this week)")
	flag.StringVar(&tsTo, "to", "", "Timesheet end date YYYY-MM-DD, inclusive (default: today)")
	flag.StringVar(&tsCSV, "csv", "", "Also write the timesheet to this CSV file")
	flag.IntVar(&tsIdleMin, "idle", 10, "Timesheet: inactivity of this many minutes or more is away time")
	flag.StringVar(&projectRoot, "projectroot", "", "Timesheet, Flow rules: folder holding <year>\\<number> project folders (default: from the settings, else "+timesheet.DefaultProjectRoot+")")
	flag.StringVar(&proposalRoot, "proposalroot", "", "Timesheet, Flow rules: folder holding proposal folders (default: from the settings, else "+timesheet.DefaultProposalRoot+")")
}

// dataDir returns the data folder: -dbpath, else the folder chosen on this PC,
// else the folder of the executable.
func dataDir() string {
	if dbpath != "" {
		return dbpath
	}
	if dir := settings.RememberedFolder(); dir != "" {
		return dir
	}
	return db.ExeDir()
}

// createSettings puts a starter settings file in a new data folder. A folder
// that already has data keeps working by the rules it was recorded with. It
// reports whether the user should list projects.
func createSettings(dir string) (listProjects bool) {
	if tray.HasExistingDB(dir) {
		return false
	}
	_, err := os.Stat(timesheet.DefaultProjectRoot)
	flow := err == nil
	made, err := settings.Create(dir, flow)
	if err != nil {
		log.Printf("Could not create the settings file: %v", err)
	}
	return made && err == nil && !flow
}

// Replaced in tests, which must not touch the real startup task or Claude Code.
var (
	// installedExe is the copy of Timewarp that starts automatically, or "".
	installedExe = func() string {
		user, err := install.CurrentUser()
		if err != nil {
			return ""
		}
		return install.TaskExe(user)
	}
	reinstall = doInstall
)

// changeDataDir moves tracking to another folder. Existing data stays where it
// is. It returns a message for the user.
func changeDataDir(newPath string) string {
	old := dataDir()
	if strings.EqualFold(filepath.Clean(old), filepath.Clean(newPath)) {
		return "Timewarp already saves to this folder."
	}
	t, err := db.Open(newPath) // open first, so a bad folder does not stop tracking
	if err != nil {
		return fmt.Sprintf("Could not use this folder, so nothing changed:\n%v", err)
	}
	if err := settings.Copy(old, newPath); err != nil {
		log.Printf("Could not copy the settings file: %v", err)
	}
	prev := getTracker()
	setTracker(t)
	if prev != nil {
		prev.Close()
	}
	dbpath = newPath
	log.Printf("DB path changed to: %s", newPath)

	msg := "Timewarp now saves to:\n" + newPath + "\n\nEarlier data is still in:\n" + old +
		"\nTo keep it in your reports, quit Timewarp and move the timewarp-*.db files to the new folder."
	if err := settings.RememberFolder(newPath); err != nil {
		msg += fmt.Sprintf("\n\nThe choice could not be saved for next time: %v", err)
	}
	// The startup task, hooks and MCP server each name the folder.
	exe, err := os.Executable()
	if err != nil {
		return msg
	}
	switch auto := installedExe(); {
	case auto == "":
	case !strings.EqualFold(filepath.Clean(auto), filepath.Clean(exe)):
		// Registering this copy would replace the one the user installed.
		return msg + "\n\nAutomatic start and Claude Code still use the old folder, because they run another copy of Timewarp:\n" +
			auto + "\nTo update them, change the folder from that copy."
	default:
		if mcpErr, err := reinstall(); err != nil {
			msg += fmt.Sprintf("\n\nAutomatic start may still use the old folder: %v", err)
		} else if mcpErr != nil {
			msg += fmt.Sprintf("\n\nAutomatic start was updated, but Claude Code still reads the old folder: %v", mcpErr)
		} else {
			msg += "\n\nAutomatic start and Claude Code were updated. Restart open Claude Code sessions."
		}
	}
	if tray.IsClaudeConnected() {
		msg += "\n\nClaude Desktop: " + tray.ConnectClaude(exe, newPath)
	}
	return msg
}

func runTimesheet() error {
	path := dataDir()
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	from = from.AddDate(0, 0, -((int(from.Weekday()) + 6) % 7))
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	var err error
	if tsFrom != "" {
		if from, err = time.ParseInLocation("2006-01-02", tsFrom, time.Local); err != nil {
			return fmt.Errorf("invalid -from: %w", err)
		}
	}
	if tsTo != "" {
		if to, err = time.ParseInLocation("2006-01-02", tsTo, time.Local); err != nil {
			return fmt.Errorf("invalid -to: %w", err)
		}
	}
	g := timesheet.DefaultGenerateOptions()
	g.Idle = time.Duration(tsIdleMin) * time.Minute
	r, err := timesheet.Generate(path, from, to.AddDate(0, 0, 1), g)
	if err != nil {
		return err
	}
	fmt.Print(timesheet.FormatTable(r))
	if tsCSV != "" {
		f, err := os.Create(tsCSV)
		if err != nil {
			return err
		}
		defer f.Close()
		return timesheet.WriteCSV(f, r)
	}
	return nil
}

// logHookError appends a hook failure to timewarp-hook.log in the DB folder.
func logHookError(dir string, err error) {
	f, ferr := os.OpenFile(filepath.Join(dir, "timewarp-hook.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %v\n", time.Now().Format(time.RFC3339), err)
}

// setupMetrics initializes the Prometheus metrics and returns the registry
func setupMetrics() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector())
	reg.MustRegister(windowPidGauge)
	reg.MustRegister(inactivityMetric)
	reg.MustRegister(focusChangeCounter)
	reg.MustRegister(focusedWindowDuration)
	reg.MustRegister(meetingDuration)
	return reg
}

func startPrometheus() error {
	promMu.Lock()
	defer promMu.Unlock()

	if promServer != nil {
		return nil // already running
	}

	if promReg == nil {
		promReg = setupMetrics()
	}

	addr := fmt.Sprintf("%s:%d", listenInterface, listenPort)
	promServer = &http.Server{
		Addr:    addr,
		Handler: promhttp.HandlerFor(promReg, promhttp.HandlerOpts{}),
	}

	go func() {
		log.Printf("Prometheus endpoint started on %s", addr)
		if err := promServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("Prometheus server error: %v", err)
		}
	}()
	return nil
}

func stopPrometheus() {
	promMu.Lock()
	defer promMu.Unlock()

	if promServer == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	promServer.Shutdown(ctx)
	promServer = nil
	log.Printf("Prometheus endpoint stopped")
}

func runExporter(ctx context.Context) {
	path := dataDir()

	t, err := db.Open(path)
	if err != nil {
		log.Printf("Warning: DB tracking disabled: %v", err)
	} else {
		setTracker(t)
		log.Printf("DB path: %s", path)
	}

	// Store initial threshold in atomic for tray menu to update
	inactThresholdMs.Store(inactivityThresholdSec * 1000)

	log.Printf("Inactivity Threshold: %d seconds", inactivityThresholdSec)
	log.Printf("Private Mode: %v", privateMode)
	log.Printf("Debug Mode: %v", debugMode)

	// Initialize metrics registry (but don't start the server; the user toggles it via tray)
	promMu.Lock()
	if promReg == nil {
		promReg = setupMetrics()
	}
	promMu.Unlock()

	windowinfo.LastWindowInfo, _ = windowinfo.GetActiveWindowInfo(*focusChangeCounter)
	windowinfo.LastWindowFocusTime = time.Now()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if paused.Load() {
				continue
			}
			// Avoid nil-interface trap: only pass tracker as interface when non-nil
			cur := getTracker()
			var ti windowinfo.FocusTracker
			if cur != nil {
				ti = cur
			}
			windowinfo.ProcessWindowInfo(inactThresholdMs.Load(), privateMode, debugMode, focusChangeCounter, focusedWindowDuration, meetingDuration, inactivityMetric, windowPidGauge, ti)
		}
	}
}

// attachParentConsole routes stdout/stderr to the terminal that launched a
// GUI-subsystem exe. Output that is already redirected (pipe or file) is left alone.
func attachParentConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	const attachParentProcess = ^uintptr(0) // ATTACH_PARENT_PROCESS (DWORD -1)
	if r, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole").Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
}

// acquireSingleInstanceLock creates a named session-local mutex so only one
// tracker instance runs per login session. Returns false if another instance
// already holds it. The handle is never closed: it must live for the life of
// the process.
func acquireSingleInstanceLock() bool {
	name, _ := windows.UTF16PtrFromString("TimewarpTrackerSingleInstance")
	handle, err := windows.CreateMutex(nil, false, name)
	if handle == 0 {
		return true // couldn't create the mutex at all; don't block startup
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(handle)
		return false
	}
	return true
}

// doInstall registers this copy of Timewarp for the current user. mcpErr means
// everything worked except registering the MCP server with Claude Code.
func doInstall() (mcpErr, err error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("could not determine executable path: %w", err)
	}
	user, err := install.CurrentUser()
	if err != nil {
		return nil, fmt.Errorf("could not determine current user: %w", err)
	}
	path := dataDir()
	createSettings(path)
	if err := install.InstallTask(user, exePath, path); err != nil {
		return nil, err
	}
	if err := settings.RememberFolder(path); err != nil {
		fmt.Println("Data folder not remembered:", err)
	}
	fmt.Printf("Startup task %s installed for %s.\n", install.TaskName(user), user)
	if err := install.InstallHooks(exePath, path); err != nil {
		return nil, fmt.Errorf("Claude Code hooks: %w", err)
	}
	fmt.Println("Claude Code hooks added to", install.SettingsPath())
	if mcpErr = install.InstallMCP(exePath, path); mcpErr != nil {
		fmt.Println("MCP server not registered:", mcpErr)
	} else {
		fmt.Println("Timewarp MCP server registered with Claude Code (user scope).")
	}
	if install.LegacyTaskPresent() {
		fmt.Println(`An old "Timewarp" task from a previous install still exists. To remove it, run in an administrator prompt: schtasks /delete /tn Timewarp /f`)
	}
	return mcpErr, nil
}

func doUninstall() error {
	user, err := install.CurrentUser()
	if err != nil {
		return err
	}
	if err := install.UninstallTask(user); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if err := install.UninstallHooks(); err != nil {
		return fmt.Errorf("Claude Code hooks: %w", err)
	}
	install.UninstallMCP()
	fmt.Println("Timewarp startup task, Claude Code hooks and MCP server removed.")
	return nil
}

func main() {
	flag.Parse()
	timesheet.ProjectRoot, timesheet.ProposalRoot = projectRoot, proposalRoot

	if claudeHookMode {
		path := dataDir()
		if err := claude.RunHook(os.Stdin, path); err != nil {
			logHookError(path, err)
		}
		return // always exit 0: never block Claude
	}

	// The exe is built as a GUI program so hooks and the tracker never open a
	// console window; command-line modes attach to the caller's console instead.
	if claudeBackfillMode || timesheetMode || installMode || uninstallMode {
		attachParentConsole()
	}

	if claudeBackfillMode {
		path := dataDir()
		root := filepath.Join(os.Getenv("USERPROFILE"), ".claude", "projects")
		files, n, err := claude.Backfill(root, path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Backfill error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Backfill: %d transcripts read, %d events added.\n", files, n)
		return
	}

	if timesheetMode {
		if err := runTimesheet(); err != nil {
			fmt.Fprintf(os.Stderr, "Timesheet error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if installMode {
		if _, err := doInstall(); err != nil {
			fmt.Fprintf(os.Stderr, "Install error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if uninstallMode {
		if err := doUninstall(); err != nil {
			fmt.Fprintf(os.Stderr, "Uninstall error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if mcpMode {
		path := dataDir()
		if err := mcp.Run(path); err != nil {
			fmt.Fprintf(os.Stderr, "MCP server error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Tracker modes only (MCP/install/uninstall returned above): refuse to
	// start if another tracker instance is already running in this session.
	if !acquireSingleInstanceLock() {
		fmt.Fprintln(os.Stderr, "Timewarp is already running. Exiting.")
		return
	}

	// Onboarding: first-run DB folder selection
	if dbpath == "" && !silentMode {
		if !tray.HasExistingDB(dataDir()) {
			picked := tray.RunOnboarding()
			if picked == "" {
				fmt.Fprintln(os.Stderr, "No folder selected. Exiting.")
				os.Exit(0)
			}
			dbpath = picked
			if err := settings.RememberFolder(picked); err != nil {
				log.Printf("Could not remember the data folder: %v", err)
			}
			if createSettings(picked) && tray.OfferProjectList() {
				tray.OpenInNotepad(settings.Path(picked))
			}
		}
	}

	// Onboarding: offer to create scheduled task
	if user, err := install.CurrentUser(); err == nil && !silentMode && !install.HasTask(user) {
		exePath, _ := os.Executable()
		p := dataDir()
		tray.OfferScheduledTask(exePath, p)
	}

	ctx, cancel := context.WithCancel(context.Background())

	if silentMode {
		runExporter(ctx)
		cancel()
		return
	}

	// Default: run with system tray icon
	tray.Run(tray.Callbacks{
		OnReady: func() {
			go runExporter(ctx)
		},
		OnQuit: func() {
			cancel()
			stopPrometheus()
			time.Sleep(100 * time.Millisecond)
			if t := getTracker(); t != nil {
				t.Close()
			}
		},
		OnPause: func() {
			paused.Store(true)
		},
		OnResume: func() {
			paused.Store(false)
		},
		SetInactivityThreshold: func(seconds uint64) {
			inactThresholdMs.Store(seconds * 1000)
			log.Printf("Inactivity threshold changed to %d seconds", seconds)
		},
		OnPrometheusToggle: func(enable bool) {
			if enable {
				startPrometheus()
			} else {
				stopPrometheus()
			}
		},
		GetMCPPaths: func() (string, string) {
			exePath, err := os.Executable()
			if err != nil {
				return "", ""
			}
			p := dataDir()
			return exePath, p
		},
		GetMCPConfig: func() string {
			exePath, err := os.Executable()
			if err != nil {
				return `{"error": "could not determine executable path"}`
			}
			p := dataDir()
			// Escape backslashes for JSON
			exeEsc := strings.ReplaceAll(exePath, `\`, `\\`)
			pathEsc := strings.ReplaceAll(p, `\`, `\\`)
			return fmt.Sprintf(`{
  "mcpServers": {
    "timewarp": {
      "command": "%s",
      "args": ["-mcp", "-dbpath", "%s"]
    }
  }
}`, exeEsc, pathEsc)
		},
		OnSetDBPath: changeDataDir,
		OnEditSettings: func() {
			dir := dataDir()
			if _, err := settings.Create(dir, true); err != nil {
				log.Printf("Could not create the settings file: %v", err)
			}
			tray.OpenInNotepad(settings.Path(dir))
		},
	})
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vinistoisr/timewarp/internal/db"
	"github.com/vinistoisr/timewarp/internal/settings"
)

// sandbox keeps a test away from the real settings, startup task and Claude config.
func sandbox(t *testing.T, hasTask bool, installErr error) (installs *[]string) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	installs = &[]string{}
	oldInstalled, oldReinstall, oldPath := installed, reinstall, dbpath
	installed = func() bool { return hasTask }
	reinstall = func() error { *installs = append(*installs, dataDir()); return installErr }
	t.Cleanup(func() {
		if tr := getTracker(); tr != nil {
			tr.Close()
		}
		setTracker(nil)
		installed, reinstall, dbpath = oldInstalled, oldReinstall, oldPath
	})
	return installs
}

func start(t *testing.T, dir string) {
	t.Helper()
	tr, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	setTracker(tr)
	dbpath = dir
}

func TestChangeDataDir(t *testing.T) {
	installs := sandbox(t, true, nil)
	from, to := t.TempDir(), t.TempDir()
	start(t, from)
	os.WriteFile(settings.Path(from), []byte("[projects]\nAcme\n"), 0o644)
	at := time.Now().Add(-time.Minute)
	for i := 0; i < 30; i++ {
		getTracker().RecordFocus("PC", "u", "acad.exe", "Acme", at.Add(time.Duration(i)*time.Second))
	}

	msg := changeDataDir(to)

	if dataDir() != to || !strings.Contains(msg, to) || !strings.Contains(msg, from) {
		t.Errorf("folder %s, message:\n%s", dataDir(), msg)
	}
	if len(*installs) != 1 || (*installs)[0] != to {
		t.Errorf("installs = %v, want one for the new folder", *installs)
	}
	if r, _ := settings.Load(to); r.Listed("acme") != "Acme" {
		t.Error("settings were not copied")
	}
	dbpath = "" // next start without -dbpath
	if dataDir() != to {
		t.Errorf("after a restart the folder is %s", dataDir())
	}
	raw, err := db.GetFocusTime(from, "acad.exe", at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil || !strings.Contains(string(raw), `"total_minutes":0.5`) {
		t.Errorf("the open session was not saved in the old folder: %s %v", raw, err)
	}
}

func TestChangeDataDir_BadFolderChangesNothing(t *testing.T) {
	installs := sandbox(t, true, nil)
	from := t.TempDir()
	start(t, from)
	before := getTracker()
	msg := changeDataDir(filepath.Join(from, "missing", "folder"))
	if !strings.Contains(msg, "nothing changed") || dataDir() != from || getTracker() != before || len(*installs) != 0 {
		t.Errorf("folder %s, installs %v, message:\n%s", dataDir(), *installs, msg)
	}
}

func TestChangeDataDir_Messages(t *testing.T) {
	installs := sandbox(t, false, nil)
	from := t.TempDir()
	start(t, from)
	if msg := changeDataDir(from + `\`); !strings.Contains(msg, "already") {
		t.Errorf("same folder: %s", msg)
	}
	if msg := changeDataDir(t.TempDir()); strings.Contains(msg, "Automatic start") || len(*installs) != 0 {
		t.Errorf("not installed, but: %s", msg)
	}
	installed = func() bool { return true }
	reinstall = func() error { return errors.New("no access") }
	if msg := changeDataDir(t.TempDir()); !strings.Contains(msg, "still uses the old folder: no access") {
		t.Errorf("failed install: %s", msg)
	}
}

func TestCreateSettings_LeavesExistingDataAlone(t *testing.T) {
	sandbox(t, false, nil)
	used, fresh := t.TempDir(), t.TempDir()
	start(t, used)
	createSettings(used)
	if _, err := os.Stat(settings.Path(used)); err == nil {
		t.Error("a folder with data must keep the rules it had")
	}
	createSettings(fresh)
	if _, err := settings.Load(fresh); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(settings.Path(fresh)); err != nil {
		t.Error("a new folder should get a starter file")
	}
}

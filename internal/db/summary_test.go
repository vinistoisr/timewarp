package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var pacific = time.FixedZone("PST", -8*3600)

// seed writes focus and idle rows for one PC through the same code the tracker uses.
type seed struct {
	t    *testing.T
	tr   *Tracker
	host string
}

func newSeed(t *testing.T, dir, host string) *seed {
	t.Helper()
	tr, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return &seed{t, tr, host}
}

func (s *seed) focus(proc, title string, start time.Time, d time.Duration) {
	s.tr.saveSession(&pendingSession{hostname: s.host, username: "u", processName: proc, windowTitle: title,
		startedAt: start, lastSeen: start.Add(d)})
}

func (s *seed) idle(start time.Time, d time.Duration) {
	s.tr.RecordInactivityStart(start)
	s.tr.RecordInactivityEnd(s.host, "u", start.Add(d))
}

func daily(t *testing.T, dir string, from, to time.Time) DailyBreakdown {
	t.Helper()
	raw, err := GetDailyBreakdown(dir, from, to)
	if err != nil {
		t.Fatal(err)
	}
	var b DailyBreakdown
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDaily_UsesLocalDays(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	// Monday 16:30 to 17:30 in Vancouver is already Tuesday in UTC.
	s.focus("acad.exe", "25-125", time.Date(2026, 3, 2, 16, 30, 0, 0, pacific), time.Hour)
	b := daily(t, dir, time.Date(2026, 3, 2, 0, 0, 0, 0, pacific), time.Date(2026, 3, 4, 0, 0, 0, 0, pacific))
	if b.Days[0].TotalMinutes != 60 || b.Days[1].TotalMinutes != 0 {
		t.Errorf("Monday %v min, Tuesday %v min; want 60 and 0", b.Days[0].TotalMinutes, b.Days[1].TotalMinutes)
	}
}

func TestDaily_SplitsAtMidnight(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	s.focus("acad.exe", "25-125", time.Date(2026, 3, 2, 23, 0, 0, 0, pacific), 90*time.Minute)
	b := daily(t, dir, time.Date(2026, 3, 2, 0, 0, 0, 0, pacific), time.Date(2026, 3, 4, 0, 0, 0, 0, pacific))
	if b.Days[0].TotalMinutes != 60 || b.Days[1].TotalMinutes != 30 {
		t.Errorf("got %v and %v min, want 60 and 30", b.Days[0].TotalMinutes, b.Days[1].TotalMinutes)
	}
}

func TestDaily_CountsMeetingOnce(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, pacific)
	s.focus("ms-teams.exe", "Meeting 25-019 Design Review", at, time.Hour)
	s.idle(at.Add(10*time.Minute), 30*time.Minute) // listening, not away
	day := daily(t, dir, at.Add(-9*time.Hour), at.Add(15*time.Hour)).Days[0]
	if day.TotalMinutes != 60 {
		t.Errorf("total %v min, want 60", day.TotalMinutes)
	}
	if len(day.Meetings) != 1 || day.Meetings[0].TotalMinutes != 60 {
		t.Errorf("meetings %v, want one of 60 min", day.Meetings)
	}
}

func TestDaily_LeavesOutTimeAway(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	at := time.Date(2026, 3, 2, 11, 0, 0, 0, pacific)
	s.focus("acad.exe", "25-125", at, 3*time.Hour)
	s.idle(at.Add(time.Hour), time.Hour)           // lunch with the drawing open
	s.idle(at.Add(150*time.Minute), 5*time.Minute) // reading the drawing
	day := daily(t, dir, at.Add(-11*time.Hour), at.Add(13*time.Hour)).Days[0]
	if day.TotalMinutes != 120 {
		t.Errorf("total %v min, want 120", day.TotalMinutes)
	}
	if day.InactivityMinutes != 65 {
		t.Errorf("inactivity %v min, want 65", day.InactivityMinutes)
	}
}

func TestDaily_IdleOnOnePCDoesNotAffectAnother(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "DESK")
	at := time.Date(2026, 3, 2, 11, 0, 0, 0, pacific)
	s.focus("acad.exe", "25-125", at, time.Hour)
	s.host = "LAPTOP"
	s.idle(at, time.Hour)
	if got := daily(t, dir, at.Add(-11*time.Hour), at.Add(13*time.Hour)).Days[0].TotalMinutes; got != 60 {
		t.Errorf("total %v min, want 60", got)
	}
}

func TestSummaries_SkipBackupsAndReportBadFiles(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, pacific)
	s.focus("acad.exe", "25-125", at, time.Hour)
	s.tr.Close()
	live, err := filepath.Glob(filepath.Join(dir, "timewarp-*.db"))
	if err != nil || len(live) != 1 {
		t.Fatalf("live DBs: %v %v", live, err)
	}
	data, _ := os.ReadFile(live[0])
	os.WriteFile(filepath.Join(dir, "timewarp-PC.bak-20260302.db"), data, 0o644)

	from, to := at.Add(-9*time.Hour), at.Add(15*time.Hour)
	if got := daily(t, dir, from, to).Days[0].TotalMinutes; got != 60 {
		t.Errorf("total %v min with a backup present, want 60", got)
	}

	// A file that cannot be read must not look like a day with no work.
	os.WriteFile(filepath.Join(dir, "timewarp-BROKEN.db"), []byte("this is not a database, not even close"), 0o644)
	if _, err := GetDailyBreakdown(dir, from, to); err == nil {
		t.Error("unreadable DB was ignored")
	}
}

func TestSummaries_EmptyListsAreNotNull(t *testing.T) {
	dir := t.TempDir()
	newSeed(t, dir, "PC")
	from := time.Date(2026, 3, 2, 0, 0, 0, 0, pacific)
	d, _ := GetDailyBreakdown(dir, from, from.AddDate(0, 0, 1))
	w, _ := GetWeeklySummary(dir, from)
	a, _ := ListTopApps(dir, from)
	for _, raw := range []json.RawMessage{d, w, a} {
		var v any
		json.Unmarshal(raw, &v)
		if hasNull(v) {
			t.Errorf("null in %s", raw)
		}
	}
}

func hasNull(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case []any:
		for _, e := range x {
			if hasNull(e) {
				return true
			}
		}
	case map[string]any:
		for _, e := range x {
			if hasNull(e) {
				return true
			}
		}
	}
	return false
}

func TestRealClockTimesReadBack(t *testing.T) {
	// time.Now carries a monotonic reading that the driver writes as text.
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	now := time.Now()
	s.focus("acad.exe", "25-125", now.Add(-time.Hour), time.Hour)
	b := daily(t, dir, now.Add(-2*time.Hour), now.Add(time.Hour))
	var total float64
	for _, d := range b.Days {
		total += d.TotalMinutes
	}
	if total != 60 {
		t.Errorf("total %v min, want 60", total)
	}
}

func TestWeekBoundariesAreLocal(t *testing.T) {
	for _, now := range []time.Time{
		time.Date(2026, 3, 8, 20, 0, 0, 0, pacific), // Sunday evening, Monday in UTC
		time.Date(2026, 3, 2, 0, 5, 0, 0, pacific),
		time.Date(2026, 3, 4, 12, 0, 0, 0, pacific),
	} {
		want := time.Date(2026, 3, 2, 0, 0, 0, 0, pacific)
		if got := mondayOf(now); !got.Equal(want) {
			t.Errorf("mondayOf(%v) = %v, want %v", now, got, want)
		}
	}
	ws, err := ParseWeekStart("2026-03-02")
	if err != nil || ws.Location() != time.Local {
		t.Errorf("ParseWeekStart = %v, %v; want local midnight", ws, err)
	}
}

func TestDaily_UsesSettings(t *testing.T) {
	dir := t.TempDir()
	s := newSeed(t, dir, "PC")
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, pacific)
	s.focus("acad.exe", "Acme lobby.dwg", at, time.Hour)
	s.focus("acad.exe", "25-125.dwg", at.Add(time.Hour), time.Hour)
	from, to := at.Add(-9*time.Hour), at.Add(15*time.Hour)
	projects := func() string {
		out := ""
		for _, p := range daily(t, dir, from, to).Days[0].Attributed {
			out += p.ProjectNumber + ";"
		}
		return out
	}
	if got := projects(); got != "25-125;" {
		t.Errorf("no settings: %s", got)
	}
	file := filepath.Join(dir, "timewarp-settings.txt")
	os.WriteFile(file, []byte("[projects]\nAcme\n"), 0o644)
	if got := projects(); got != "Acme;" {
		t.Errorf("listed project only: %s", got)
	}
	os.WriteFile(file, []byte("[project]\nAcme\n"), 0o644)
	if _, err := GetDailyBreakdown(dir, from, to); err == nil {
		t.Error("a mistake in the settings was ignored")
	}
}

package db

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

type row struct {
	title   string
	project string
	secs    float64
}

func focusRows(t *testing.T, d *sql.DB) []row {
	t.Helper()
	rs, err := d.Query(`SELECT window_title, COALESCE(project_number,''), duration_seconds FROM focus_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.title, &r.project, &r.secs); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// player feeds one tick per second to a tracker.
type player struct {
	tr  *Tracker
	now time.Time
}

func (p *player) show(proc, title string, secs int) {
	for i := 0; i < secs; i++ {
		p.tr.RecordFocus("HOST", "user", proc, title, p.now)
		p.now = p.now.Add(time.Second)
	}
}

func newPlayer(t *testing.T) *player {
	tr, _ := tempTracker(t)
	t.Cleanup(func() { tr.Close() })
	return &player{tr: tr, now: time.Date(2026, 3, 2, 17, 0, 0, 0, time.UTC)}
}

func TestTitleSwitch_CreditsEachDocument(t *testing.T) {
	for _, proc := range []string{"acad.exe", "EXCEL.EXE", "WINWORD.EXE", "Revu.exe"} {
		p := newPlayer(t)
		p.show(proc, "25-125_E101", 60)
		p.show(proc, "26-104_E201", 30)
		p.show("chrome.exe", "Google", 1)
		got := focusRows(t, p.tr.db)
		want := []row{{"25-125_E101", "25-125", 60}, {"26-104_E201", "26-104", 30}}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: got %v, want %v", proc, got, want)
		}
	}
}

func TestTitleSwitch_FastChangingTitleLosesNoTime(t *testing.T) {
	p := newPlayer(t)
	for i := 0; i < 20; i++ {
		p.show("chrome.exe", fmt.Sprintf("page %c", 'a'+i), 3)
	}
	p.show("notepad.exe", "x", 1)
	var total float64
	for _, r := range focusRows(t, p.tr.db) {
		total += r.secs
	}
	if total != 60 {
		t.Errorf("recorded %v s of 60 s", total)
	}
}

func TestTitleSwitch_CosmeticChangesDoNotSplit(t *testing.T) {
	for _, titles := range [][]string{
		{"25-125 Report.docx - Word", "25-125 Report.docx * - Word", "25-125 Report.docx - Word (Not Responding)"},
		{"(1) Inbox - Outlook", "(12) Inbox - Outlook", "Inbox - Outlook"},
		{"Copying 4% done", "Copying 57% done"},
		{"Call 00:15 - Zoom", "Call 1:02:15 - Zoom"},
	} {
		p := newPlayer(t)
		for _, title := range titles {
			p.show("app.exe", title, 15)
		}
		p.show("notepad.exe", "x", 1)
		if n := len(focusRows(t, p.tr.db)); n != 1 {
			t.Errorf("%v: got %d rows, want 1", titles, n)
		}
	}
}

func TestTitleSwitch_SheetNumbersStillSplit(t *testing.T) {
	p := newPlayer(t)
	p.show("acad.exe", "E101.dwg", 15)
	p.show("acad.exe", "E102.dwg", 15)
	p.show("notepad.exe", "x", 1)
	if n := len(focusRows(t, p.tr.db)); n != 2 {
		t.Errorf("got %d rows, want 2", n)
	}
}

func TestTitleSwitch_ShortBlipReturnsToSameRow(t *testing.T) {
	// A glance at another drawing, or another app, does not cut the session.
	for _, blip := range []struct{ proc, title string }{{"acad.exe", "26-104"}, {"chrome.exe", "Google"}} {
		p := newPlayer(t)
		p.show("acad.exe", "25-125", 60)
		p.show(blip.proc, blip.title, 4)
		p.show("acad.exe", "25-125", 60)
		p.show("notepad.exe", "x", 1)
		got := focusRows(t, p.tr.db)
		if len(got) != 1 || got[0].secs != 124 {
			t.Errorf("%s: got %v, want one 124 s row", blip.proc, got)
		}
	}
}

func TestTitleSwitch_ShortTailStaysWithApp(t *testing.T) {
	p := newPlayer(t)
	p.show("acad.exe", "25-125", 60)
	p.show("acad.exe", "Drawing1", 5)
	p.show("chrome.exe", "Google", 1)
	got := focusRows(t, p.tr.db)
	if len(got) != 1 || got[0].secs != 65 || got[0].project != "25-125" {
		t.Errorf("got %v, want one 65 s row on 25-125", got)
	}
}

func TestTitleSwitch_MeetingSurvivesChatTab(t *testing.T) {
	p := newPlayer(t)
	p.show("ms-teams.exe", "Meeting 25-019 Design Review", 1800)
	p.show("ms-teams.exe", "Chat | Microsoft Teams", 30)
	p.show("chrome.exe", "Google", 1)
	var secs float64
	p.tr.db.QueryRow(`SELECT COALESCE(SUM(duration_seconds),0) FROM meeting_sessions`).Scan(&secs)
	if secs != 1800 {
		t.Errorf("meeting recorded as %v s, want 1800", secs)
	}
}

func TestCheckpoint_LongSessionSavedBeforeItEnds(t *testing.T) {
	// Shutting the PC down kills the tracker without a Close.
	p := newPlayer(t)
	p.show("acad.exe", "25-125", 3600)
	got := focusRows(t, p.tr.db)
	if len(got) != 1 || got[0].secs < 3600-300 {
		t.Fatalf("got %v, want one row covering all but the last 5 minutes", got)
	}
	p.show("chrome.exe", "Google", 1)
	got = focusRows(t, p.tr.db)
	if len(got) != 1 || got[0].secs != 3600 {
		t.Errorf("after the session ends got %v, want the same row at 3600 s", got)
	}
}

func TestCheckpoint_OpenInactivitySaved(t *testing.T) {
	p := newPlayer(t)
	p.show("acad.exe", "25-125", 60)
	start := p.now
	p.tr.RecordInactivityStart(start)
	p.show("acad.exe", "25-125", 3600)
	idle := func() (n int, secs float64) {
		p.tr.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(duration_seconds),0) FROM inactivity_periods`).Scan(&n, &secs)
		return
	}
	if n, secs := idle(); n != 1 || secs < 3600-300 {
		t.Fatalf("open idle period: %d rows, %v s", n, secs)
	}
	p.tr.RecordInactivityEnd("HOST", "user", start.Add(time.Hour))
	if n, secs := idle(); n != 1 || secs != 3600 {
		t.Errorf("closed idle period: %d rows, %v s, want 1 row of 3600", n, secs)
	}
}

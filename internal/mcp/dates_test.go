package mcp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/vinistoisr/timewarp/internal/db"
)

func TestDateRange(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.Local) }
	for _, c := range []struct {
		name, from, to string
		last           time.Time
		wantFrom       time.Time
		wantTo         time.Time
	}{
		{"last day is included", "2026-03-02", "2026-03-06", time.Time{}, day(2), day(7)},
		{"one day", "2026-03-04", "2026-03-04", time.Time{}, day(4), day(5)},
		{"default is a week", "2026-03-02", "", time.Time{}, day(2), day(9)},
		{"default last day", "", "", day(4), day(2), day(5)},
	} {
		from, to, err := dateRange(c.from, c.to, day(2), c.last)
		if err != nil || !from.Equal(c.wantFrom) || !to.Equal(c.wantTo) {
			t.Errorf("%s: got %v to %v, %v", c.name, from, to, err)
		}
	}
	if _, _, err := dateRange("2026-03-06", "2026-03-02", day(2), time.Time{}); err == nil {
		t.Error("reversed range accepted")
	}
}

func TestFocusTimeIncludesLastDay(t *testing.T) {
	dir := t.TempDir()
	tr, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 6, 20, 0, 0, 0, time.Local) // Friday evening
	for i := 0; i <= 600; i++ {
		tr.RecordFocus("PC", "u", "acad.exe", "25-125", at.Add(time.Duration(i)*time.Second))
	}
	tr.Close()
	raw, err := callGetFocusTime(dir, json.RawMessage(`{"process_name":"acad.exe","date_from":"2026-03-02","date_to":"2026-03-06"}`))
	if err != nil {
		t.Fatal(err)
	}
	var r db.FocusTimeResult
	json.Unmarshal(raw, &r)
	if r.TotalMinutes != 10 || r.DateTo != "2026-03-06" {
		t.Errorf("got %+v, want 10 minutes through 2026-03-06", r)
	}
}

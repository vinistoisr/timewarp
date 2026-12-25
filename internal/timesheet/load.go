package timesheet

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/vinistoisr/timewarp/internal/db"
)

// Focus is one focused-window span from focus_events.
type Focus struct {
	Host, Process, Title, Project string
	Interval
}

// HostSpan is an interval on one PC (inactivity periods).
type HostSpan struct {
	Host string
	Interval
}

// Data is everything the attribution needs for a date range, from every PC.
type Data struct {
	Focus  []Focus
	Idle   []HostSpan
	Events []db.ClaudeEvent
}

// Load reads focus events, inactivity periods and Claude events overlapping
// [from, to) from every timewarp-*.db in dbpath, skipping *.bak* files.
func Load(dbpath string, from, to time.Time) (Data, error) {
	files, err := db.Files(dbpath)
	if err != nil {
		return Data{}, err
	}
	if len(files) == 0 {
		return Data{}, fmt.Errorf("no timewarp-*.db files found in %s", dbpath)
	}
	var d Data
	lo, hi := db.PaddedRange(from, to)
	for _, m := range files {
		conn, err := db.OpenReadOnly(m)
		if err != nil {
			return Data{}, fmt.Errorf("open %s: %w", m, err)
		}
		err = loadOne(conn, lo, hi, from, to, &d)
		conn.Close()
		if err != nil {
			return Data{}, fmt.Errorf("read %s: %w", m, err)
		}
	}
	return d, nil
}

func overlaps(i Interval, from, to time.Time) bool {
	return i.End.After(from) && i.Start.Before(to)
}

func loadOne(conn *sql.DB, lo, hi string, from, to time.Time, d *Data) error {
	rows, err := conn.Query(`SELECT hostname, process_name, window_title, COALESCE(project_number,''), started_at, ended_at
		FROM focus_events WHERE started_at >= ? AND started_at < ?`, lo, hi)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f Focus
		var s, e any
		if err := rows.Scan(&f.Host, &f.Process, &f.Title, &f.Project, &s, &e); err != nil {
			rows.Close()
			return err
		}
		if f.Interval, err = parseSpan(s, e); err != nil {
			continue // a zero start would bill from year 1
		}
		if overlaps(f.Interval, from, to) {
			d.Focus = append(d.Focus, f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = conn.Query(`SELECT hostname, started_at, ended_at FROM inactivity_periods
		WHERE started_at >= ? AND started_at < ?`, lo, hi)
	if err != nil {
		return err
	}
	for rows.Next() {
		var h HostSpan
		var s, e any
		if err := rows.Scan(&h.Host, &s, &e); err != nil {
			rows.Close()
			return err
		}
		if h.Interval, err = parseSpan(s, e); err != nil {
			continue
		}
		if overlaps(h.Interval, from, to) {
			d.Idle = append(d.Idle, h)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	var hasTable int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='claude_events'`).Scan(&hasTable); err != nil {
		return err
	}
	if hasTable == 0 {
		return nil
	}
	// Whole sessions that were active in the range, so a project number set
	// before the range still decides the billing code inside it.
	rows, err = conn.Query(`SELECT ts, hostname, username, session_id, session_title, event, ref_kind, ref_number, ref_source
		FROM claude_events WHERE session_id IN
			(SELECT DISTINCT session_id FROM claude_events WHERE ts >= ? AND ts < ?)
		ORDER BY ts, id`, lo, hi)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ev db.ClaudeEvent
		var ts any
		if err := rows.Scan(&ts, &ev.Hostname, &ev.Username, &ev.SessionID, &ev.SessionTitle,
			&ev.Event, &ev.RefKind, &ev.RefNumber, &ev.RefSource); err != nil {
			return err
		}
		if ev.TS, err = db.ParseTime(ts); err != nil {
			continue
		}
		d.Events = append(d.Events, ev)
	}
	return rows.Err()
}

func parseSpan(s, e any) (Interval, error) {
	start, err := db.ParseTime(s)
	if err != nil {
		return Interval{}, err
	}
	end, err := db.ParseTime(e)
	if err != nil {
		return Interval{}, err
	}
	return Interval{start, end}, nil
}

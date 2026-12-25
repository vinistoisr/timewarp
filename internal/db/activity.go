package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/vinistoisr/timewarp/internal/settings"
)

// Files lists the database of every PC in dbpath. Backup copies (names
// containing .bak) are left out because they would count the same work twice.
func Files(dbpath string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dbpath, "timewarp-*.db"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		if !strings.Contains(strings.ToLower(filepath.Base(m)), ".bak") {
			out = append(out, m)
		}
	}
	return out, nil
}

// OpenReadOnly opens one database file for reading.
func OpenReadOnly(file string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=ro&_pragma=busy_timeout(5000)")
}

// PaddedRange returns text bounds for started_at that cover [from, to) plus a
// day each side. Stored times are UTC text, which sorts chronologically;
// callers clip to the exact range afterwards.
func PaddedRange(from, to time.Time) (lo, hi string) {
	return isoDate(from.UTC().AddDate(0, 0, -1)), isoDate(to.UTC().AddDate(0, 0, 1))
}

// ParseTime accepts a time.Time or the text forms stored by the Go driver.
func ParseTime(v any) (time.Time, error) {
	switch t := v.(type) {
	case time.Time:
		return t, nil
	case []byte:
		v = string(t)
	}
	s, ok := v.(string)
	if !ok {
		return time.Time{}, fmt.Errorf("unsupported time value %T", v)
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999 -0700 MST", time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable time %q", s)
}

type span struct{ start, end time.Time }

// within returns how much of the span lies inside [from, to).
func (s span) within(from, to time.Time) time.Duration {
	if s.start.Before(from) {
		s.start = from
	}
	if s.end.After(to) {
		s.end = to
	}
	if !s.end.After(s.start) {
		return 0
	}
	return s.end.Sub(s.start)
}

type session struct {
	span
	host, process, title, project string
}

// activity is what every PC recorded around a date range.
type activity struct {
	focus    []session
	meetings []session
	idle     map[string][]span // by host, in order, without overlaps
}

// worked returns the time in a session inside [from, to), without time away.
// Meetings count in full: people listen without touching the mouse.
func (a activity) worked(f session, from, to time.Time) time.Duration {
	d := f.within(from, to)
	if d == 0 || IsMeetingWindow(f.process, f.title) {
		return d
	}
	for _, i := range a.idle[f.host] {
		if i.end.Sub(i.start) < AwayThreshold {
			continue
		}
		if i.start.Before(f.start) {
			i.start = f.start
		}
		if i.end.After(f.end) {
			i.end = f.end
		}
		d -= i.within(from, to)
	}
	return d
}

// loadActivity reads every PC's database. A file that cannot be read is an
// error: leaving it out would look like time not worked. Projects come from the
// settings as they are now, so a change applies to past weeks too.
func loadActivity(dbpath string, from, to time.Time) (activity, error) {
	a := activity{idle: map[string][]span{}}
	files, err := Files(dbpath)
	if err != nil {
		return a, err
	}
	if len(files) == 0 {
		return a, fmt.Errorf("no timewarp-*.db files found in %s", dbpath)
	}
	rules, err := settings.Load(dbpath)
	if err != nil {
		return a, err
	}
	lo, hi := PaddedRange(from, to)
	for _, file := range files {
		if err := a.loadFile(file, lo, hi); err != nil {
			return a, fmt.Errorf("read %s: %w", file, err)
		}
	}
	for i := range a.focus {
		a.focus[i].project = rules.WindowProject(a.focus[i].title, a.focus[i].project)
	}
	for host := range a.idle {
		a.idle[host] = mergeSpans(a.idle[host])
	}
	return a, nil
}

func (a *activity) loadFile(file, lo, hi string) error {
	conn, err := OpenReadOnly(file)
	if err != nil {
		return err
	}
	defer conn.Close()

	read := func(query string, use func(session)) error {
		rows, err := conn.Query(query+` WHERE started_at >= ? AND started_at < ?`, lo, hi)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s session
			var start, end any
			if err := rows.Scan(&s.host, &s.process, &s.title, &s.project, &start, &end); err != nil {
				return err
			}
			var startErr, endErr error
			s.start, startErr = ParseTime(start)
			s.end, endErr = ParseTime(end)
			if startErr != nil || endErr != nil {
				continue // one damaged row; a zero time would add years
			}
			use(s)
		}
		return rows.Err()
	}

	if err := read(`SELECT hostname, process_name, window_title, COALESCE(project_number,''), started_at, ended_at FROM focus_events`,
		func(s session) { a.focus = append(a.focus, s) }); err != nil {
		return err
	}
	if err := read(`SELECT hostname, process_name, subject, '', started_at, ended_at FROM meeting_sessions`,
		func(s session) { a.meetings = append(a.meetings, s) }); err != nil {
		return err
	}
	return read(`SELECT hostname, '', '', '', started_at, ended_at FROM inactivity_periods`,
		func(s session) { a.idle[s.host] = append(a.idle[s.host], s.span) })
}

// mergeSpans sorts spans and joins the ones that overlap.
func mergeSpans(in []span) []span {
	sort.Slice(in, func(i, j int) bool { return in[i].start.Before(in[j].start) })
	var out []span
	for _, s := range in {
		if n := len(out); n > 0 && s.start.Before(out[n-1].end) {
			if s.end.After(out[n-1].end) {
				out[n-1].end = s.end
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

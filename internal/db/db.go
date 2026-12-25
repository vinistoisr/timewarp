package db

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

)

const (
	// bridgeThreshold is the longest absence that still counts as one session.
	bridgeThreshold = 30 * time.Second
	// minimumDuration is the shortest session that gets its own row.
	minimumDuration = 10 * time.Second
	// contiguousGap is the longest time between ticks with nothing missed.
	contiguousGap = 3 * time.Second
	// checkpointInterval is how often an open session is saved.
	checkpointInterval = 5 * time.Minute
)

var suppressedProcesses = map[string]bool{
	"mstsc.exe":                true,
	"applicationframehost.exe": true,
	"shellexperiencehost.exe":  true,
	"lockapp.exe":              true,
	"logonui.exe":              true,
}

var projectNumberRe = regexp.MustCompile(`(?:^|\D)(\d{2}-\d{3})(?:\D|$)`)

// Tracker holds the database connection and in-memory pending session state.
type Tracker struct {
	db *sql.DB
	mu sync.Mutex

	hostname, username string

	pending *pendingSession
	last    *pendingSession // most recent session written and closed

	// inactivity tracking
	inactiveStart *time.Time
	inactiveID    int64 // row already written by a checkpoint, or 0

	checkpointAt time.Time // last checkpoint
}

type pendingSession struct {
	hostname    string
	username    string
	processName string
	windowTitle string
	startedAt   time.Time
	lastSeen    time.Time

	// Rows already written for this session, or 0.
	focusID   int64
	meetingID int64
}

func (p *pendingSession) duration() time.Duration { return p.lastSeen.Sub(p.startedAt) }

// shows reports whether the session is for this app and document.
func (p *pendingSession) shows(processName, windowTitle string) bool {
	return strings.EqualFold(p.processName, processName) && titleKey(p.windowTitle) == titleKey(windowTitle)
}

func Open(dbpath string) (*Tracker, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, fmt.Errorf("db: hostname: %w", err)
	}

	dbFile := fmt.Sprintf("timewarp-%s.db", hostname)
	dsn := fmt.Sprintf("file:%s/%s?_pragma=busy_timeout(5000)", dbpath, dbFile)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("db: open: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := initSchema(db); err != nil {
		db.Close()
		return nil, err
	}

	return &Tracker{db: db}, nil
}

func initSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS focus_events (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			hostname        TEXT NOT NULL,
			username        TEXT NOT NULL,
			process_name    TEXT NOT NULL,
			window_title    TEXT NOT NULL,
			project_number  TEXT,
			started_at      DATETIME NOT NULL,
			ended_at        DATETIME NOT NULL,
			duration_seconds REAL NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS inactivity_periods (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			hostname        TEXT NOT NULL,
			username        TEXT NOT NULL,
			started_at      DATETIME NOT NULL,
			ended_at        DATETIME NOT NULL,
			duration_seconds REAL NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS meeting_sessions (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			hostname        TEXT NOT NULL,
			username        TEXT NOT NULL,
			process_name    TEXT NOT NULL,
			subject         TEXT NOT NULL,
			started_at      DATETIME NOT NULL,
			ended_at        DATETIME NOT NULL,
			duration_seconds REAL NOT NULL
		)`,
		claudeEventsTable,
		claudeEventsIndex,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("db: schema: %w", err)
		}
	}
	return nil
}

// RecordFocus is called every tick with the current window info. It groups
// ticks into one session per app and window title and writes them to the DB.
//
// A title shown for less than minimumDuration never gets its own row. Its time
// goes to the title that follows it in the same app, so an app whose title
// changes every few seconds loses nothing.
func (t *Tracker) RecordFocus(hostname, username, processName, windowTitle string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.hostname, t.username = hostname, username
	defer t.checkpoint(now)

	if suppressedProcesses[strings.ToLower(processName)] {
		return
	}

	p := t.pending
	if p == nil {
		t.startPending(processName, windowTitle, now)
		return
	}

	gap := now.Sub(p.lastSeen)
	contiguous := gap >= 0 && gap <= contiguousGap
	if gap <= bridgeThreshold && p.shows(processName, windowTitle) {
		p.lastSeen = now
		p.windowTitle = windowTitle
		return
	}
	if contiguous {
		p.lastSeen = now // the old window was in front until this tick
	}

	if p.duration() < minimumDuration {
		// A blip. If the user is back where they were, carry on that session.
		if l := t.last; l != nil && l.shows(processName, windowTitle) && now.Sub(l.lastSeen) <= bridgeThreshold {
			l.lastSeen = now
			l.windowTitle = windowTitle
			t.pending, t.last = l, nil
			return
		}
		if contiguous && strings.EqualFold(p.processName, processName) {
			p.windowTitle = windowTitle
			return
		}
	}

	t.flushPending()
	t.startPending(processName, windowTitle, now)
}

func (t *Tracker) startPending(processName, windowTitle string, now time.Time) {
	t.pending = &pendingSession{
		hostname:    t.hostname,
		username:    t.username,
		processName: processName,
		windowTitle: windowTitle,
		startedAt:   now,
		lastSeen:    now,
	}
}

// checkpoint saves the open session and open idle period every few minutes.
// Windows ends the tracker without warning at shutdown, which would otherwise
// lose everything since the last window change. Both are saved together so
// that idle time is never billed because only the session was saved.
func (t *Tracker) checkpoint(now time.Time) {
	if t.checkpointAt.IsZero() {
		t.checkpointAt = now
	}
	if now.Sub(t.checkpointAt) < checkpointInterval {
		return
	}
	t.checkpointAt = now
	if t.pending != nil && t.pending.duration() >= minimumDuration {
		t.saveSession(t.pending)
	}
	if t.inactiveStart != nil {
		t.saveInactivity(t.hostname, t.username, now)
	}
}

// RecordInactivityStart marks the beginning of an inactivity period.
func (t *Tracker) RecordInactivityStart(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inactiveStart == nil {
		t.inactiveStart = &now
	}
}

// RecordInactivityEnd marks the end of an inactivity period and writes it to the DB.
func (t *Tracker) RecordInactivityEnd(hostname, username string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endInactivity(hostname, username, now)
}

func (t *Tracker) endInactivity(hostname, username string, now time.Time) {
	if t.inactiveStart == nil {
		return
	}
	if now.Sub(*t.inactiveStart) >= time.Second {
		t.saveInactivity(hostname, username, now)
	}
	t.inactiveStart, t.inactiveID = nil, 0
}

// saveInactivity writes the open inactivity period, updating its row if a
// checkpoint already created one.
func (t *Tracker) saveInactivity(hostname, username string, now time.Time) {
	start := *t.inactiveStart
	secs := now.Sub(start).Seconds()
	t.upsert("inactivity_periods", &t.inactiveID,
		[]string{"hostname", "username", "started_at", "ended_at", "duration_seconds"},
		hostname, username, start.UTC(), now.UTC(), secs)
}

// flushPending closes the pending session. A session too short for its own row
// is added to the session just before it when that was the same app, otherwise
// it is dropped.
func (t *Tracker) flushPending() {
	p := t.pending
	t.pending = nil
	if p == nil {
		return
	}
	if p.duration() >= minimumDuration {
		t.saveSession(p)
		t.last = p
		return
	}
	if l := t.last; l != nil && strings.EqualFold(l.processName, p.processName) && l.lastSeen.Equal(p.startedAt) {
		l.lastSeen = p.lastSeen
		t.saveSession(l)
	}
}

// saveSession writes a session, updating its rows if they already exist.
func (t *Tracker) saveSession(p *pendingSession) {
	secs := p.duration().Seconds()
	if IsMeetingWindow(p.processName, p.windowTitle) {
		t.upsert("meeting_sessions", &p.meetingID,
			[]string{"hostname", "username", "process_name", "subject", "started_at", "ended_at", "duration_seconds"},
			p.hostname, p.username, p.processName, extractMeetingSubject(p.windowTitle),
			p.startedAt.UTC(), p.lastSeen.UTC(), secs)
	}

	var projNum *string
	if matches := projectNumberRe.FindStringSubmatch(p.windowTitle); len(matches) > 1 {
		projNum = &matches[1]
	}
	t.upsert("focus_events", &p.focusID,
		[]string{"hostname", "username", "process_name", "window_title", "project_number", "started_at", "ended_at", "duration_seconds"},
		p.hostname, p.username, p.processName, p.windowTitle, projNum,
		p.startedAt.UTC(), p.lastSeen.UTC(), secs)
}

// upsert inserts a row and stores its id in *id, or updates that row when *id is set.
func (t *Tracker) upsert(table string, id *int64, cols []string, vals ...any) {
	if *id != 0 {
		if _, err := t.db.Exec("UPDATE "+table+" SET "+strings.Join(cols, "=?, ")+"=? WHERE id=?", append(vals, *id)...); err != nil {
			log.Printf("db: %s update: %v", table, err)
		}
		return
	}
	res, err := t.db.Exec("INSERT INTO "+table+" ("+strings.Join(cols, ", ")+") VALUES (?"+strings.Repeat(",?", len(cols)-1)+")", vals...)
	if err != nil {
		log.Printf("db: %s insert: %v", table, err)
		return
	}
	if n, err := res.LastInsertId(); err == nil {
		*id = n
	}
}

// IsMeetingWindow reports whether a window is a Teams or Zoom meeting.
func IsMeetingWindow(processName, windowTitle string) bool {
	return (strings.EqualFold(processName, "ms-teams.exe") || strings.EqualFold(processName, "zoom.exe")) &&
		strings.Contains(windowTitle, "Meeting")
}

func extractMeetingSubject(title string) string {
	re := regexp.MustCompile(`Meeting\s*(.*)`)
	matches := re.FindStringSubmatch(title)
	if len(matches) > 1 {
		return strings.TrimSpace(matches[1])
	}
	return title
}

// Close writes the pending session and any open inactivity period, then closes
// the database.
func (t *Tracker) Close() error {
	t.mu.Lock()
	t.flushPending()
	t.endInactivity(t.hostname, t.username, time.Now())
	t.mu.Unlock()
	return t.db.Close()
}

// DB returns the underlying sql.DB for use by queries.
func (t *Tracker) DB() *sql.DB {
	return t.db
}

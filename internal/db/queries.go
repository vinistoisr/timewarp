package db

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AwayThreshold is the shortest idle period treated as time away from the PC.
// Shorter ones, such as reading a drawing, still count as work.
const AwayThreshold = 10 * time.Minute

type WeeklySummary struct {
	Week               string              `json:"week"`
	Machines           []string            `json:"machines"`
	Attributed         []AttributedProject `json:"attributed"`
	Unattributed       []UnattributedApp   `json:"unattributed"`
	Meetings           []MeetingSummary    `json:"meetings"`
	InactivityMinutes  float64             `json:"inactivity_minutes"`
}

type AttributedProject struct {
	ProjectNumber string   `json:"project_number"`
	TotalMinutes  float64  `json:"total_minutes"`
	Processes     []string `json:"processes"`
	SampleTitles  []string `json:"sample_titles"`
}

type UnattributedApp struct {
	Process      string   `json:"process"`
	TotalMinutes float64  `json:"total_minutes"`
	SampleTitles []string `json:"sample_titles"`
}

type MeetingSummary struct {
	Subject      string  `json:"subject"`
	TotalMinutes float64 `json:"total_minutes"`
	Sessions     int     `json:"sessions"`
}

type FocusTimeResult struct {
	ProcessName  string  `json:"process_name"`
	TotalMinutes float64 `json:"total_minutes"`
	DateFrom     string  `json:"date_from"`
	DateTo       string  `json:"date_to"`
}

type TopApp struct {
	ProcessName  string  `json:"process_name"`
	TotalMinutes float64 `json:"total_minutes"`
}

type DailyBreakdown struct {
	DateFrom string             `json:"date_from"`
	DateTo   string             `json:"date_to"`
	Days     []DayEntry         `json:"days"`
}

type DayEntry struct {
	Date              string              `json:"date"`
	Attributed        []AttributedProject `json:"attributed"`
	Unattributed      []UnattributedApp   `json:"unattributed"`
	Meetings          []MeetingSummary    `json:"meetings"`
	InactivityMinutes float64             `json:"inactivity_minutes"`
	TotalMinutes      float64             `json:"total_minutes"`
}

// GetWeeklySummary totals the seven days from weekStart, in weekStart's time zone.
func GetWeeklySummary(dbpath string, weekStart time.Time) (json.RawMessage, error) {
	weekEnd := weekStart.AddDate(0, 0, 7)
	a, err := loadActivity(dbpath, weekStart, weekEnd)
	if err != nil {
		return nil, err
	}
	s := a.summarize(weekStart, weekEnd)
	return json.Marshal(WeeklySummary{
		Week:              isoDate(weekStart) + "/" + lastDay(weekEnd),
		Machines:          s.machines,
		Attributed:        s.attributed,
		Unattributed:      s.unattributed,
		Meetings:          s.meetings,
		InactivityMinutes: s.inactivity,
	})
}

// GetFocusTime totals one process over [from, to).
func GetFocusTime(dbpath string, processName string, from, to time.Time) (json.RawMessage, error) {
	a, err := loadActivity(dbpath, from, to)
	if err != nil {
		return nil, err
	}
	var total time.Duration
	for _, f := range a.focus {
		if strings.EqualFold(f.process, processName) {
			total += a.worked(f, from, to)
		}
	}
	return json.Marshal(FocusTimeResult{
		ProcessName:  processName,
		TotalMinutes: minutes(total),
		DateFrom:     isoDate(from),
		DateTo:       lastDay(to),
	})
}

// ListTopApps returns the ten most used processes in the week from weekStart.
func ListTopApps(dbpath string, weekStart time.Time) (json.RawMessage, error) {
	weekEnd := weekStart.AddDate(0, 0, 7)
	a, err := loadActivity(dbpath, weekStart, weekEnd)
	if err != nil {
		return nil, err
	}
	totals := map[string]time.Duration{}
	for _, f := range a.focus {
		if d := a.worked(f, weekStart, weekEnd); d > 0 {
			totals[f.process] += d
		}
	}
	result := []TopApp{}
	for _, proc := range byDuration(totals) {
		if len(result) == 10 {
			break
		}
		result = append(result, TopApp{ProcessName: proc, TotalMinutes: minutes(totals[proc])})
	}
	return json.Marshal(result)
}

// GetDailyBreakdown totals each day in [from, to), in from's time zone.
func GetDailyBreakdown(dbpath string, from, to time.Time) (json.RawMessage, error) {
	a, err := loadActivity(dbpath, from, to)
	if err != nil {
		return nil, err
	}
	days := []DayEntry{}
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		s := a.summarize(d, d.AddDate(0, 0, 1))
		days = append(days, DayEntry{
			Date:              isoDate(d),
			Attributed:        s.attributed,
			Unattributed:      s.unattributed,
			Meetings:          s.meetings,
			InactivityMinutes: s.inactivity,
			TotalMinutes:      s.total,
		})
	}
	return json.Marshal(DailyBreakdown{DateFrom: isoDate(from), DateTo: lastDay(to), Days: days})
}

type summary struct {
	machines     []string
	attributed   []AttributedProject
	unattributed []UnattributedApp
	meetings     []MeetingSummary
	inactivity   float64
	total        float64
}

type group struct {
	worked    time.Duration
	sessions  int
	processes map[string]time.Duration
	titles    map[string]time.Duration
}

// summarize totals the part of the activity inside [from, to).
func (a activity) summarize(from, to time.Time) summary {
	machines := map[string]time.Duration{}
	projects, apps, meetings := map[string]*group{}, map[string]*group{}, map[string]*group{}
	add := func(m map[string]*group, key, process, title string, d time.Duration) {
		g := m[key]
		if g == nil {
			g = &group{processes: map[string]time.Duration{}, titles: map[string]time.Duration{}}
			m[key] = g
		}
		g.worked += d
		g.sessions++
		g.processes[process] += d
		g.titles[title] += d
	}

	var total, idle time.Duration
	for _, f := range a.focus {
		d := a.worked(f, from, to)
		if d <= 0 {
			continue
		}
		machines[f.host] += d
		total += d
		if f.project != "" {
			add(projects, f.project, f.process, f.title, d)
		} else {
			add(apps, f.process, f.process, f.title, d)
		}
	}
	for _, m := range a.meetings {
		if d := m.within(from, to); d > 0 {
			add(meetings, m.title, m.process, m.title, d)
		}
	}
	for _, spans := range a.idle {
		for _, i := range spans {
			idle += i.within(from, to)
		}
	}

	s := summary{
		machines:     byDuration(machines),
		attributed:   []AttributedProject{},
		unattributed: []UnattributedApp{},
		meetings:     []MeetingSummary{},
		inactivity:   minutes(idle),
		// Meetings are also focus sessions, so they are already in the total.
		total: minutes(total),
	}
	sort.Strings(s.machines)
	for _, k := range groupsByDuration(projects) {
		g := projects[k]
		s.attributed = append(s.attributed, AttributedProject{ProjectNumber: k, TotalMinutes: minutes(g.worked),
			Processes: byDuration(g.processes), SampleTitles: first(byDuration(g.titles), 3)})
	}
	for _, k := range groupsByDuration(apps) {
		g := apps[k]
		s.unattributed = append(s.unattributed, UnattributedApp{Process: k, TotalMinutes: minutes(g.worked),
			SampleTitles: first(byDuration(g.titles), 3)})
	}
	for _, k := range groupsByDuration(meetings) {
		g := meetings[k]
		s.meetings = append(s.meetings, MeetingSummary{Subject: k, TotalMinutes: minutes(g.worked), Sessions: g.sessions})
	}
	return s
}

// byDuration returns the keys, longest first.
func byDuration(m map[string]time.Duration) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func groupsByDuration(m map[string]*group) []string {
	d := make(map[string]time.Duration, len(m))
	for k, g := range m {
		d[k] = g.worked
	}
	return byDuration(d)
}

func first(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func isoDate(t time.Time) string { return t.Format("2006-01-02") }

// lastDay returns the last date before the exclusive end of a range.
func lastDay(end time.Time) string { return isoDate(end.AddDate(0, 0, -1)) }

func minutes(d time.Duration) float64 { return math.Round(d.Minutes()*10) / 10 }

// CurrentWeekMonday returns local midnight on the Monday of the current week.
func CurrentWeekMonday() time.Time { return mondayOf(time.Now()) }

func mondayOf(now time.Time) time.Time {
	sinceMonday := (int(now.Weekday()) + 6) % 7
	return time.Date(now.Year(), now.Month(), now.Day()-sinceMonday, 0, 0, 0, 0, now.Location())
}

// ParseWeekStart parses an ISO date as local midnight and checks it is a Monday.
func ParseWeekStart(s string) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date: %w", err)
	}
	if t.Weekday() != time.Monday {
		return time.Time{}, fmt.Errorf("date %s is not a Monday", s)
	}
	return t, nil
}

// ExeDir returns the directory of the running executable.
func ExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

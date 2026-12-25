package timesheet

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vinistoisr/timewarp/internal/claude"
	"github.com/vinistoisr/timewarp/internal/db"
	"github.com/vinistoisr/timewarp/internal/settings"
)

const consultantSettings = `[options]
number format = P-####
[projects]
Acme Tower = acme, D:\Clients\Acme
Overhead = invoices
`

// record fills a data folder with an hour in each window, from 9:00.
func record(t *testing.T, dir string, windows ...[2]string) (from, to time.Time) {
	t.Helper()
	tr, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	day := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	at := day.Add(9 * time.Hour)
	for _, w := range windows {
		for i := 0; i < 3600; i++ {
			tr.RecordFocus("PC", "u", w[0], w[1], at)
			at = at.Add(time.Second)
		}
	}
	tr.RecordFocus("PC", "u", "x.exe", "x", at)
	return day, day.AddDate(0, 0, 1)
}

func generate(t *testing.T, dir string, from, to time.Time) Report {
	t.Helper()
	g := DefaultGenerateOptions()
	g.Loc = time.UTC
	r, err := Generate(dir, from, to, g)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func billed(r Report) map[string]float64 {
	out := map[string]float64{}
	for _, row := range r.Rows {
		out[row.Code] += row.RawHours
	}
	return out
}

func writeSettings(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(settings.Path(dir), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSettings_ListedProjectsNeedNoFolders(t *testing.T) {
	dir := t.TempDir()
	from, to := record(t, dir,
		[2]string{"acad.exe", "Acme lobby.dwg - AutoCAD"},
		[2]string{"EXCEL.EXE", "P-1042 load calc.xlsx - Excel"},
		[2]string{"Code.exe", "main.go - acme - Visual Studio Code"},
		[2]string{"chrome.exe", "News"})
	writeSettings(t, dir, consultantSettings)
	r := generate(t, dir, from, to)
	got := billed(r)
	if len(got) != 2 || got["Acme Tower"] != 2 || got["P-1042"] != 1 {
		t.Errorf("billed %v, want 2 h on Acme Tower and 1 h on P-1042", got)
	}
	if len(r.Warnings) != 0 {
		t.Errorf("warnings about Flow folders: %v", r.Warnings)
	}
	if len(r.Other) != 1 || len(r.Unassigned) != 0 {
		t.Errorf("other %v, unassigned %v; want only chrome.exe in other", r.Other, r.Unassigned)
	}
}

func TestSettings_ChangesApplyToPastTime(t *testing.T) {
	dir := t.TempDir()
	from, to := record(t, dir, [2]string{"acad.exe", "Acme lobby.dwg"})
	writeSettings(t, dir, "[projects]\nSomething else\n")
	if got := billed(generate(t, dir, from, to)); len(got) != 0 {
		t.Fatalf("billed %v before the project was listed", got)
	}
	writeSettings(t, dir, consultantSettings)
	if got := billed(generate(t, dir, from, to)); got["Acme Tower"] != 1 {
		t.Errorf("billed %v after listing the project, want 1 h", got)
	}
}

func TestSettings_MistakeStopsTheReport(t *testing.T) {
	dir := t.TempDir()
	from, to := record(t, dir, [2]string{"acad.exe", "Acme lobby.dwg"})
	writeSettings(t, dir, "[projects]\nAcme = \"acme\n")
	_, err := Generate(dir, from, to, DefaultGenerateOptions())
	if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), settings.FileName) {
		t.Errorf("error %v, want the file and line", err)
	}
}

func TestSettings_FlowPresetSameAsNoFile(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	os.MkdirAll(root+`\projects\2026\26-104 CBC`, 0o755)
	os.MkdirAll(root+`\proposals\VR\prop 26-555 Pointe`, 0o755)
	from, to := record(t, dir,
		[2]string{"acad.exe", "26-104_E101.dwg"}, [2]string{"WINWORD.EXE", "26-555 fee.docx"},
		[2]string{"EXCEL.EXE", "26-999 unknown.xlsx"}, [2]string{"chrome.exe", "News"})
	run := func() string {
		g := DefaultGenerateOptions()
		g.Loc, g.ProjectRoot, g.ProposalRoot = time.UTC, root+`\projects`, root+`\proposals`
		r, err := Generate(dir, from, to, g)
		if err != nil {
			t.Fatal(err)
		}
		return FormatTable(r)
	}
	without := run()
	for _, want := range []string{"26-104 CBC", "Admin", "26-999 unknown.xlsx"} {
		if !strings.Contains(without, want) {
			t.Fatalf("missing %q in\n%s", want, without)
		}
	}
	if _, err := settings.Create(dir, true); err != nil {
		t.Fatal(err)
	}
	if with := run(); with != without {
		t.Errorf("preset = flow changed the report\nwithout:\n%s\nwith:\n%s", without, with)
	}

	// The folders can come from the file instead of the command line.
	writeSettings(t, dir, "[options]\npreset = flow\nproject folder = "+root+`\projects`+"\nproposal folder = "+root+`\proposals`+"\n")
	if got := FormatTable(generate(t, dir, from, to)); got != without {
		t.Errorf("folders from the settings file:\n%s\nwant:\n%s", got, without)
	}
}

func TestSettings_ClaudeSessions(t *testing.T) {
	dir := t.TempDir()
	from, to := record(t, dir, [2]string{"chrome.exe", "News"})
	writeSettings(t, dir, consultantSettings)
	rules, err := settings.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := from.Add(14 * time.Hour)
	add := func(session, title, event, prompt, cwd string, min int) {
		in := claude.HookInput{SessionID: session, HookEventName: event, Prompt: prompt, Cwd: cwd}
		if _, err := tr.InsertClaudeEvents(claude.BuildEvents(rules, in, at.Add(time.Duration(min)*time.Minute), "PC", "u", title)); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "Lobby", "UserPromptSubmit", "size the feeder", `D:\Clients\Acme\calc`, 0)
	add("a", "Lobby", "Stop", "", `D:\Clients\Acme\calc`, 6)
	add("b", "Chase invoices", "UserPromptSubmit", "who is late", `C:\x`, 10) // only the title names it
	add("b", "Chase invoices", "Stop", "", `C:\x`, 16)
	add("c", "Holiday", "UserPromptSubmit", "project 26-104", `C:\x`, 20) // Flow numbers are off
	add("c", "Holiday", "Stop", "", `C:\x`, 26)
	tr.Close()

	r := generate(t, dir, from, to)
	got := billed(r)
	if len(got) != 2 || got["Acme Tower"] != 0.1 || got["Overhead"] != 0.1 {
		t.Errorf("billed %v, want 0.1 h each on Acme Tower and Overhead", got)
	}
	if len(r.Unassigned) != 1 || r.Unassigned[0].Notes[0] != "Holiday" {
		t.Errorf("unassigned %v, want Holiday", r.Unassigned)
	}
}

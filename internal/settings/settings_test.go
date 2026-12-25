package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

const sample = `
# notes
[options]
number format = P-####
Number Format = ####-###

[projects]
Acme Tower = acme, D:\Clients\Acme
Acme Tower Phase 2 = acme phase 2
Harbour Centre
Smith = "D:\Clients\Smith, Jones", smith & jones
`

func mustParse(t *testing.T, text string) Rules {
	t.Helper()
	r, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWindowProject(t *testing.T) {
	r := mustParse(t, sample)
	for title, want := range map[string]string{
		"ACME lobby.dwg - AutoCAD":            "Acme Tower",
		"Acme_lobby.dwg":                      "Acme Tower",
		"acme phase 2 budget.xlsx - Excel":    "Acme Tower Phase 2", // longest text wins
		"Acmeology 101":                       "",                   // whole words only
		"RE: Harbour Centre lighting":         "Harbour Centre",
		"P-1042 report.docx":                  "P-1042",
		"p-1042_report.docx":                  "P-1042",
		"P-10425 report.docx":                 "",
		"SP-1042 report.docx":                 "",
		"2025-013 site visit":                 "2025-013",
		"minutes 2025-013-04.docx":            "",
		"604-2025-013":                        "",
		"acme P-1042":                         "Acme Tower", // a listed project beats a number
		"25-125_E101.dwg":                     "",           // Flow numbers are off
		`D:/clients/acme/x.pdf`:               "Acme Tower",
		`D:\Clients\Smith, Jones\letter.docx`: "Smith",
		"":                                    "",
	} {
		if got := r.WindowProject(title, "25-125"); got != want {
			t.Errorf("%q: got %q, want %q", title, got, want)
		}
	}
}

func TestListedByFolder(t *testing.T) {
	r := mustParse(t, sample)
	for text, want := range map[string]string{
		`python "D:\\Clients\\Acme\\run.py"`: "Acme Tower",
		`ls d:/clients/acme`:                 "Acme Tower",
		`ls D:\Clients\Acme2`:                "",
		`ls /d/Clients/Acme && pwd`:          "Acme Tower",
		`ls /d/Clients/Acme2`:                "",
		`echo "acme sent a letter"`:          "",
	} {
		if got := r.ListedByFolder(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestFlowPreset(t *testing.T) {
	r := mustParse(t, "[options]\npreset = flow\nproject folder = \"P:\\Jobs\"\n[projects]\nOverhead = standup\n")
	if !r.Flow || r.ProjectFolder != `P:\Jobs` {
		t.Errorf("rules = %+v", r)
	}
	if got := r.WindowProject("26-104 calc.xlsx", "26-104"); got != "26-104" {
		t.Errorf("Flow number = %q", got)
	}
	if got := r.WindowProject("Standup 26-104", "26-104"); got != "Overhead" {
		t.Errorf("listed project = %q, want Overhead", got)
	}
}

func TestParse_MistakesNameTheLine(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"Acme = acme", "line 1: put this line under"},
		{"[option]\n", "line 1: unknown section"},
		{"[options]\npreset = flwo", "line 2: unknown preset"},
		{"[options]\nnumber formt = ##-###", "line 2: unknown option"},
		{"[options]\nnumber format = #-#", "at least three #"},
		{"[options]\npreset", "needs a value"},
		{"[options]\nproject folder = P:\\Jobs", "only work with preset = flow"},
		{"[projects]\nA1 = x1\na1 = y1", "line 3: project \"a1\" is listed twice"},
		{"[projects]\nOne = acme\nTwo = ACME", "listed for both \"One\" and \"Two\""},
		{"[projects]\nOne = a", "too short"},
		{"[projects]\nOne =", "nothing to match"},
		{"[projects]\nOne = \"abc", "never closed"},
		{"[projects]\n= abc", "name is missing"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %v, want %q", c.text, err, c.want)
		}
	}
}

func TestParse_FolderMustBeOnADrive(t *testing.T) {
	for _, key := range []string{"project folder", "Proposal Folder"} {
		for _, bad := range []string{`\\server\share`, `//server/share`, `"\\server\share"`, `\\?\UNC\server\share`, `\\.\pipe\x`, `\Jobs`, `Jobs`, `P:Jobs`} {
			r, err := Parse([]byte("[options]\npreset = flow\n" + key + " = " + bad + "\n"))
			if err == nil || r.ProjectFolder != "" || r.ProposalFolder != "" {
				t.Errorf("%s = %s was accepted: %+v", key, bad, r)
			}
		}
		for _, good := range []string{`P:\Jobs`, `p:/Jobs`} {
			if _, err := Parse([]byte("[options]\npreset = flow\n" + key + " = " + good + "\n")); err != nil {
				t.Errorf("%s = %s: %v", key, good, err)
			}
		}
	}
}

func TestParse_GoodLinesSurviveABadOne(t *testing.T) {
	r, err := Parse([]byte("[options]\npreset = flow\nbogus = 1\n[projects]\nAcme = acme\n"))
	if err == nil || !r.Flow || r.Listed("acme") != "Acme" {
		t.Errorf("rules %+v, error %v", r, err)
	}
}

func TestParse_NotepadEncodings(t *testing.T) {
	want := mustParse(t, "[projects]\nCafé = café du port\n")
	text := "[projects]\r\nCafé = café du port\r\n"
	utf16le := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(text)) {
		utf16le = append(utf16le, byte(u), byte(u>>8))
	}
	for name, data := range map[string][]byte{
		"UTF-8 with BOM": append([]byte{0xEF, 0xBB, 0xBF}, text...),
		"UTF-16":         utf16le,
	} {
		if got, err := Parse(data); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestLoad_NoFileMeansFlow(t *testing.T) {
	if r, err := Load(t.TempDir()); err != nil || !reflect.DeepEqual(r, FlowRules()) {
		t.Errorf("rules %+v, %v", r, err)
	}
}

func TestCreate(t *testing.T) {
	for _, flow := range []bool{true, false} {
		dir := t.TempDir()
		if made, err := Create(dir, flow); err != nil || !made {
			t.Fatal(made, err)
		}
		r, err := Load(dir)
		if err != nil || r.Flow != flow || len(r.Projects) != 0 {
			t.Errorf("flow=%v: starter file gives %+v, %v", flow, r, err)
		}
		if got := r.WindowProject("25-125_E101", "25-125"); got != "25-125" {
			t.Errorf("flow=%v: 25-125 gives %q", flow, got)
		}
		os.WriteFile(Path(dir), []byte("[projects]\nMine\n"), 0o644)
		if made, err := Create(dir, flow); err != nil || made {
			t.Errorf("second Create = %v, %v", made, err)
		}
		if r, _ := Load(dir); r.Listed("mine") != "Mine" {
			t.Error("Create overwrote the user's file")
		}
	}
}

func TestCopy(t *testing.T) {
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	os.WriteFile(Path(a), []byte("[projects]\nFrom A\n"), 0o644)
	os.WriteFile(Path(b), []byte("[projects]\nFrom B\n"), 0o644)
	for _, to := range []string{b, c} {
		if err := Copy(a, to); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ := Load(b); r.Listed("from b") == "" {
		t.Error("Copy replaced existing settings")
	}
	if r, _ := Load(c); r.Listed("from a") == "" {
		t.Error("Copy did not bring the settings along")
	}
	if err := Copy(t.TempDir(), c); err != nil {
		t.Errorf("nothing to copy: %v", err)
	}
}

func TestRememberFolder(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if got := RememberedFolder(); got != "" {
		t.Errorf("before saving: %q", got)
	}
	dir := filepath.Join(t.TempDir(), "Données")
	os.Mkdir(dir, 0o755)
	if err := RememberFolder(dir); err != nil {
		t.Fatal(err)
	}
	if got := RememberedFolder(); got != dir {
		t.Errorf("got %q, want %q", got, dir)
	}
	os.Remove(dir)
	if got := RememberedFolder(); got != "" {
		t.Errorf("a folder that is gone gave %q", got)
	}
}

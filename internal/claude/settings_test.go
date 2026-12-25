package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vinistoisr/timewarp/internal/db"
	"github.com/vinistoisr/timewarp/internal/settings"
)

func TestExtractRefs_ListedProjects(t *testing.T) {
	rules, err := settings.Parse([]byte("[options]\nnumber format = P-####\n[projects]\nAcme = acme, D:\\Clients\\Acme\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, prompt, tool, cwd string
		want                    []Ref
	}{
		{"prompt", "fix the Acme panel", "", "", []Ref{{"project", "Acme", "prompt"}}},
		{"number", "open p-1042", "", "", []Ref{{"project", "P-1042", "prompt"}}},
		{"working folder", "", "", `D:\Clients\Acme\calc`, []Ref{{"project", "Acme", "cwd"}}},
		{"file argument", "", `{"file_path":"C:\\work\\acme\\a.xlsx"}`, "", []Ref{{"project", "Acme", "path"}}},
		{"folder in a command", "", `{"command":"ls \"D:\\\\Clients\\\\Acme\""}`, "", []Ref{{"project", "Acme", "path"}}},
		{"name in file text is ignored", "", `{"file_path":"C:\\x.txt","content":"acme and P-1042"}`, "", []Ref{}},
		{"Flow rules are off", "project 26-104", "", `S:\PROJECT\2026\26-104 CBC`, []Ref{}},
	} {
		if got := ExtractRefs(rules, c.prompt, json.RawMessage(c.tool), c.cwd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRunHook_SettingsMistakeKeepsTheEvent(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(settings.Path(dir), []byte("[options]\npreset = flow\noops = 1\n[projects]\nAcme = acme\n"), 0o644)
	err := RunHook(strings.NewReader(`{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"acme lights"}`), dir)
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("error for the log = %v, want line 3", err)
	}
	files, _ := db.Files(dir)
	conn, err := db.OpenReadOnly(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var ref string
	conn.QueryRow(`SELECT ref_number FROM claude_events`).Scan(&ref)
	if ref != "Acme" {
		t.Errorf("recorded project %q, want Acme", ref)
	}
}

func TestBackfill_FindsProjectListedLater(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(root, "s.jsonl"), []byte(
		`{"type":"user","sessionId":"s","timestamp":"2026-03-02T20:00:00Z","message":{"content":"size the acme feeder"}}`+"\n"+
			`{"type":"assistant","sessionId":"s","timestamp":"2026-03-02T20:05:00Z","message":{"content":[{"type":"text","text":"ok"}]}}`+"\n"), 0o644)
	count := func() (n int) {
		files, _ := db.Files(dir)
		conn, err := db.OpenReadOnly(files[0])
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.QueryRow(`SELECT COUNT(*) FROM claude_events WHERE ref_kind = 'project' AND ref_number = 'Acme'`).Scan(&n)
		return n
	}
	for _, c := range []struct {
		text string
		want int
	}{{"[projects]\nOther job\n", 0}, {"[projects]\nOther job\nAcme\n", 1}, {"[projects]\nOther job\nAcme\n", 1}} {
		os.WriteFile(settings.Path(dir), []byte(c.text), 0o644)
		if _, _, err := Backfill(root, dir); err != nil {
			t.Fatal(err)
		}
		if got := count(); got != c.want {
			t.Errorf("%q: %d Acme events, want %d", c.text, got, c.want)
		}
	}
}

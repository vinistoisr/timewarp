// Package settings reads timewarp-settings.txt, which says how to tell which
// project a window or a Claude Code session belongs to.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// FileName is the settings file. It sits beside the databases, so every PC
// that shares the folder uses the same rules.
const FileName = "timewarp-settings.txt"

// Project is one listed project and the text that identifies it.
type Project struct {
	Name  string
	Match []string
}

// Rules decide which project a window title or a Claude Code session is for.
type Rules struct {
	// Flow turns on Flow Engineering's rules: YY-NNN numbers checked against
	// project and proposal folders, with proposals billed to Admin.
	Flow           bool
	ProjectFolder  string // Flow rules only; empty means the default
	ProposalFolder string // Flow rules only; empty means the default

	NumberFormats []string // such as P-####, where # is any digit
	Projects      []Project
}

// FlowRules are the rules used when there is no settings file.
func FlowRules() Rules { return Rules{Flow: true} }

// Path returns the settings file for a data folder.
func Path(dbpath string) string { return filepath.Join(dbpath, FileName) }

// Load reads the settings in dbpath. No file means the Flow rules, which are
// what Timewarp used before it had settings.
//
// When some lines are wrong it returns an error naming them, together with the
// rules from the other lines, so that recording can go on while reports stop.
func Load(dbpath string) (Rules, error) {
	data, err := os.ReadFile(Path(dbpath))
	if errors.Is(err, fs.ErrNotExist) {
		return FlowRules(), nil
	}
	if err != nil {
		return FlowRules(), fmt.Errorf("settings: %w", err)
	}
	r, err := Parse(data)
	if err != nil {
		return r, fmt.Errorf("%s has mistakes:\n%w", Path(dbpath), err)
	}
	return r, nil
}

// Parse reads the text of a settings file.
func Parse(data []byte) (Rules, error) {
	var r Rules
	var errs []error
	fail := func(line int, format string, args ...any) {
		errs = append(errs, fmt.Errorf("  line %d: %s", line, fmt.Sprintf(format, args...)))
	}
	section := ""
	owner := map[string]string{} // match text to project name
	names := map[string]bool{}

	for i, line := range strings.Split(decode(data), "\n") {
		n := i + 1
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			section = strings.ToLower(line)
			if section != "[options]" && section != "[projects]" {
				fail(n, "unknown section %s; use [options] or [projects]", line)
			}
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)

		switch section {
		case "[options]":
			if value == "" {
				fail(n, "%q needs a value, such as: number format = P-####", key)
				continue
			}
			switch strings.ToLower(key) {
			case "preset":
				switch strings.ToLower(value) {
				case "flow":
					r.Flow = true
				case "none":
					r.Flow = false
				default:
					fail(n, "unknown preset %q; use flow or none", value)
				}
			case "number format":
				if strings.Count(value, "#") < 3 {
					fail(n, "number format %q needs at least three # signs, one for each digit", value)
					continue
				}
				r.NumberFormats = append(r.NumberFormats, value)
			case "project folder", "proposal folder":
				folder := unquote(value)
				if !onDrive(folder) {
					fail(n, `%s must start with a drive letter, such as S:\Projects; for a network path use the -projectroot and -proposalroot flags`, strings.ToLower(key))
					continue
				}
				if strings.EqualFold(key, "project folder") {
					r.ProjectFolder = folder
				} else {
					r.ProposalFolder = folder
				}
			default:
				fail(n, "unknown option %q", key)
			}

		case "[projects]":
			if key == "" {
				fail(n, "the project name is missing before =")
				continue
			}
			if names[strings.ToLower(key)] {
				fail(n, "project %q is listed twice", key)
				continue
			}
			names[strings.ToLower(key)] = true
			p := Project{Name: key}
			phrases := []string{key}
			if hasValue {
				var err error
				if phrases, err = splitList(value); err != nil {
					fail(n, "%v", err)
					continue
				}
				if len(phrases) == 0 {
					fail(n, "%q has nothing to match after =", key)
					continue
				}
			}
			for _, m := range phrases {
				c := canonical(m)
				if len([]rune(c)) < 2 {
					fail(n, "%q is too short to match reliably", m)
					continue
				}
				if other, taken := owner[c]; taken && other != key {
					fail(n, "%q is listed for both %q and %q", m, other, key)
					continue
				}
				owner[c] = key
				p.Match = append(p.Match, m)
			}
			r.Projects = append(r.Projects, p)

		case "":
			fail(n, "put this line under [options] or [projects]")
		}
	}
	if (r.ProjectFolder != "" || r.ProposalFolder != "") && !r.Flow {
		errs = append(errs, errors.New("  project folder and proposal folder only work with preset = flow"))
	}
	return r, errors.Join(errs...)
}

// splitList splits on commas. Double quotes keep a comma inside one item.
func splitList(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quoted := false
	flush := func() {
		if v := strings.TrimSpace(cur.String()); v != "" {
			out = append(out, v)
		}
		cur.Reset()
	}
	for _, c := range s {
		switch {
		case c == '"':
			quoted = !quoted
		case c == ',' && !quoted:
			flush()
		default:
			cur.WriteRune(c)
		}
	}
	if quoted {
		return nil, errors.New(`a " is never closed`)
	}
	flush()
	return out, nil
}

func unquote(s string) string { return strings.TrimSpace(strings.Trim(s, `"`)) }

// onDrive reports whether path is a full path on a drive letter. The settings
// file is shared, and Windows signs in to any server it is told to read from,
// so a network path in the file could send this user's login to a server that
// someone else chose.
func onDrive(path string) bool {
	return len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') &&
		(path[0] >= 'a' && path[0] <= 'z' || path[0] >= 'A' && path[0] <= 'Z')
}

// decode accepts what Notepad writes: UTF-8 with or without a byte order
// mark, or UTF-16.
func decode(b []byte) string {
	if bytes.HasPrefix(b, []byte{0xFF, 0xFE}) {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u))
	}
	return string(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}))
}

const starterText = `# Timewarp settings
#
# Save this file and the next report uses it, for past weeks too.
# Lines that start with # are notes.

[options]
%s
[projects]
# One project per line, with the text that identifies it in window titles,
# folder names and Claude Code prompts. Separate several with commas. Only the
# text after = is matched, so repeat the name there if it should match too.
# A name on its own line matches that name. Capital letters do not matter.
#
# Acme Tower = acme, P-1042, D:\Clients\Acme
# Harbour Centre
`

const flowOptions = `# Flow Engineering's rules: YY-NNN numbers, checked against the project and
# proposal folders on S:. Proposals are billed to Admin.
preset = flow
`

const generalOptions = `# If your projects have numbers, put the format here with # for each digit.
# Any number in this format then counts as a project. Add a line for each
# format you use, or delete the line if you do not use numbers.
number format = ##-###
`

// Create writes a starter settings file unless one exists. It reports whether
// it wrote one.
func Create(dbpath string, flow bool) (bool, error) {
	options := generalOptions
	if flow {
		options = flowOptions
	}
	text := strings.ReplaceAll(fmt.Sprintf(starterText, options), "\n", "\r\n")
	f, err := os.OpenFile(Path(dbpath), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(text)
	return true, errors.Join(err, f.Close())
}

// Copy puts the settings of one data folder into another that has none.
func Copy(from, to string) error {
	data, err := os.ReadFile(Path(from))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(Path(to)); err == nil {
		return nil
	}
	return os.WriteFile(Path(to), data, 0o644)
}

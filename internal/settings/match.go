package settings

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// canonical makes text comparable: lower case, with every run of slashes as
// one backslash, so D:/Clients and "D:\\Clients" are the same folder.
func canonical(s string) string {
	var b strings.Builder
	slash := false
	for _, c := range strings.TrimSpace(s) {
		if c == '/' || c == '\\' {
			if !slash {
				b.WriteByte('\\')
			}
			slash = true
			continue
		}
		slash = false
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// gitBash turns d:\clients into \d\clients, the form of /d/Clients in the shell
// Claude Code often uses. Other text is returned as it is.
func gitBash(canonical string) string {
	if len(canonical) > 3 && canonical[1:3] == `:\` {
		return `\` + canonical[:1] + canonical[2:]
	}
	return canonical
}

func isWord(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }

// contains reports whether phrase is in text as whole words, so that P-104
// does not match P-1042. Both must be canonical.
func contains(text, phrase string) bool {
	first, _ := utf8.DecodeRuneInString(phrase)
	last, _ := utf8.DecodeLastRuneInString(phrase)
	for start := 0; ; {
		i := strings.Index(text[start:], phrase)
		if i < 0 {
			return false
		}
		i += start
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[i+len(phrase):])
		if !(isWord(first) && isWord(before)) && !(isWord(last) && isWord(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		start = i + size
	}
}

// Listed returns the listed project that text belongs to, or "". When several
// match, the one with the longest matching text wins, then the first listed.
func (r Rules) Listed(text string) string { return r.listed(text, false) }

// ListedByFolder is Listed using only match texts that are folder paths. It is
// for text such as commands and file contents, where a client's name may
// appear without the work being for that client.
func (r Rules) ListedByFolder(text string) string { return r.listed(text, true) }

func (r Rules) listed(text string, foldersOnly bool) string {
	if len(r.Projects) == 0 {
		return ""
	}
	text = canonical(text)
	best, length := "", 0
	for _, p := range r.Projects {
		for _, m := range p.Match {
			c := strings.TrimSuffix(canonical(m), `\`)
			if foldersOnly && !strings.Contains(c, `\`) {
				continue
			}
			if len(c) > length && (contains(text, c) || contains(text, gitBash(c))) {
				best, length = p.Name, len(c)
			}
		}
	}
	return best
}

// Number returns the first project number in text that fits a number format,
// written as in the format, or "".
func (r Rules) Number(text string) string {
	t := []rune(text)
	for i := range t {
		for _, format := range r.NumberFormats {
			f := []rune(format)
			if i+len(f) <= len(t) && fits(t[i:i+len(f)], f) && !joined(t, i, i+len(f)) {
				return strings.ToUpper(string(t[i : i+len(f)]))
			}
		}
	}
	return ""
}

func fits(t, format []rune) bool {
	for i, f := range format {
		if f == '#' {
			if t[i] < '0' || t[i] > '9' {
				return false
			}
		} else if unicode.ToLower(t[i]) != unicode.ToLower(f) {
			return false
		}
	}
	return true
}

// joined reports whether t[from:to] is part of something longer, such as a
// date: 26-104 in 2026-104, 26-1045 or 26-104-09.
func joined(t []rune, from, to int) bool {
	if from > 0 && isWord(t[from]) && isWord(t[from-1]) || to < len(t) && isWord(t[to-1]) && isWord(t[to]) {
		return true
	}
	digit := func(i int) bool { return i >= 0 && i < len(t) && unicode.IsDigit(t[i]) }
	return from > 0 && t[from-1] == '-' && digit(from-2) && digit(from) ||
		to < len(t) && t[to] == '-' && digit(to+1) && digit(to-1)
}

// WindowProject returns the project for a window title, or "". flowNumber is
// the YY-NNN number the tracker stored with the title.
func (r Rules) WindowProject(title, flowNumber string) string {
	if p := r.Listed(title); p != "" {
		return p
	}
	if r.Flow && flowNumber != "" {
		return flowNumber
	}
	return r.Number(title)
}

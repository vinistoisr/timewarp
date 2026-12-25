package db

import (
	"regexp"
	"strings"

	"github.com/vinistoisr/timewarp/internal/claudewin"
)

var (
	unreadRe   = regexp.MustCompile(`^\(\d+\+?\)\s*`)
	volatileRe = regexp.MustCompile(`\d+(?:\.\d+)?\s*%|\b\d{1,2}(?::\d{2}){1,2}\b`)
)

// titleKey reduces a window title to the part that says which document or page
// it shows. It drops what changes while the document stays the same: status
// glyphs, unsaved markers, unread counts, percentages and running clocks.
// Two titles with the same key belong to the same session.
func titleKey(title string) string {
	s := strings.ReplaceAll(title, "(Not Responding)", "")
	s = strings.ReplaceAll(s, "*", "")
	s = claudewin.NormalizeTitle(s)
	s = unreadRe.ReplaceAllString(s, "")
	s = volatileRe.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

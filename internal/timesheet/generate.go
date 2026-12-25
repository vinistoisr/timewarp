package timesheet

import (
	"fmt"
	"os"
	"time"

	"github.com/vinistoisr/timewarp/internal/settings"
)

// Folder roots given with -projectroot and -proposalroot. They win over the
// settings file; empty means not given.
var (
	ProjectRoot  string
	ProposalRoot string
)

// GenerateOptions configure a timesheet run.
type GenerateOptions struct {
	ProjectRoot  string
	ProposalRoot string
	Idle         time.Duration
	Loc          *time.Location
}

// DefaultGenerateOptions uses the configured roots, 10-minute idle and local time.
func DefaultGenerateOptions() GenerateOptions {
	return GenerateOptions{ProjectRoot: ProjectRoot, ProposalRoot: ProposalRoot,
		Idle: 10 * time.Minute, Loc: time.Local}
}

func firstSet(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// Generate builds the report for local dates [from, to).
func Generate(dbpath string, from, to time.Time, g GenerateOptions) (Report, error) {
	rules, err := settings.Load(dbpath)
	if err != nil {
		return Report{}, err
	}
	d, err := Load(dbpath, from, to)
	if err != nil {
		return Report{}, err
	}
	var f Folders
	var roots []string
	if rules.Flow {
		projects := firstSet(g.ProjectRoot, rules.ProjectFolder, DefaultProjectRoot)
		proposals := firstSet(g.ProposalRoot, rules.ProposalFolder, DefaultProposalRoot)
		roots = []string{projects, proposals}
		f = ScanFolders(projects, proposals)
	}
	o := DefaultOptions()
	o.Rules = rules
	if g.Idle > 0 {
		o.Idle = g.Idle
	}
	asg, clock := Attribute(d, f, o)
	r := BuildReport(asg, clock, f, g.Loc, from, to)
	for _, root := range roots {
		if _, err := os.ReadDir(root); err != nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf(
				"Folder %s could not be read: project names are missing and bare numbers go to Unassigned.", root))
		}
	}
	return r, nil
}

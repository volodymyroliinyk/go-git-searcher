package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	copyNewest    = "newest"
	copySame      = "same"      // the same last commit as the newest copy
	copyOlder     = "older"     // the last commit is older
	copyDifferent = "different" // another last commit with the same date
	copyUnknown   = "unknown"   // git could not read this copy
	nothingUnique = "nothing"
)

// Comparing reads whole files, so more would overload a spinning disk.
const maxCompareWorkers = 4

// projectGroup holds all copies of one project, the newest first.
type projectGroup struct {
	Name     string
	Remote   bool // at least one copy has a remote
	Projects []*GitProject
}

// computers returns the names of the computers that have a copy.
func (g *projectGroup) computers() []string {
	seen := map[string]bool{}
	var names []string
	for _, p := range g.Projects {
		if !seen[p.Computer] {
			seen[p.Computer] = true
			names = append(names, p.Computer)
		}
	}
	sort.Strings(names)
	return names
}

// groupProjects puts copies of one project together. Copies have the same
// remote or, if there is no remote, the same first commit. Groups without a
// remote come first.
func groupProjects(projects []*GitProject) []*projectGroup {
	// A copy without a remote belongs to a remote if its history points to
	// exactly one. Forks share a history, so several remotes are ambiguous.
	remotesOfHistory := map[string]map[string]bool{}
	for _, p := range projects {
		if key := remoteKey(p.RemoteRepo); key != "" && p.HistoryID != "" {
			if remotesOfHistory[p.HistoryID] == nil {
				remotesOfHistory[p.HistoryID] = map[string]bool{}
			}
			remotesOfHistory[p.HistoryID][key] = true
		}
	}

	byKey := map[string]*projectGroup{}
	var groups []*projectGroup
	for _, p := range projects {
		remote := remoteKey(p.RemoteRepo)
		if remote == "" && len(remotesOfHistory[p.HistoryID]) == 1 {
			for only := range remotesOfHistory[p.HistoryID] {
				remote = only
			}
		}
		key := "remote " + remote
		if remote == "" {
			key = "history " + p.HistoryID
			if p.HistoryID == "" { // nothing to compare
				key = "path " + p.Computer + " " + p.Path
			}
		}
		g := byKey[key]
		if g == nil {
			g = &projectGroup{Name: remote}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.Remote = g.Remote || p.RemoteRepo != ""
		g.Projects = append(g.Projects, p)
	}

	for _, g := range groups {
		sort.Slice(g.Projects, func(i, j int) bool { return newer(g.Projects[i], g.Projects[j]) })
		if g.Name == "" {
			g.Name = g.Projects[0].ProjectName
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.Remote != b.Remote {
			return !a.Remote
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Projects[0].Path < b.Projects[0].Path
	})
	return groups
}

// newer tells whether a should be kept rather than b.
func newer(a, b *GitProject) bool {
	if (a.Err == nil) != (b.Err == nil) {
		return a.Err == nil
	}
	if !a.LastCommitDate.Equal(b.LastCommitDate) {
		return a.LastCommitDate.After(b.LastCommitDate)
	}
	// Among equal copies prefer the one with work that is not saved elsewhere.
	if x, y := a.Uncommitted+a.Stashes+a.Unpushed, b.Uncommitted+b.Stashes+b.Unpushed; x != y {
		return x > y
	}
	if a.Computer != b.Computer {
		return a.Computer < b.Computer
	}
	return a.Path < b.Path
}

// markDuplicates compares every copy with the newest one. The
// functions tell what would be lost with the copy.
func markDuplicates(groups []*projectGroup, missingCommits, missingFiles func(newest, p *GitProject) (int, error),
	missingIgnored func(newest, p *GitProject) string) {
	parents := repoParents(groups)
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, maxCompareWorkers)
	for _, g := range groups {
		if len(g.Projects) < 2 {
			continue
		}
		newest := g.Projects[0]
		newest.Duplicate = copyNewest
		if newest.Err != nil {
			newest.Duplicate = copyUnknown
		}

		for _, p := range g.Projects[1:] {
			if p.Err != nil {
				p.Duplicate = copyUnknown
				p.OnlyHere = "unknown: git could not read this copy"
				continue
			}
			switch {
			case p.Commit == newest.Commit:
				p.Duplicate = copySame
			case p.LastCommitDate.Before(newest.LastCommitDate):
				p.Duplicate = copyOlder
			default:
				p.Duplicate = copyDifferent
			}

			// Each goroutine changes only its own p.
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				var only []string
				if n, err := missingCommits(newest, p); err != nil {
					only = append(only, "unknown commits: "+err.Error())
				} else if n > 0 {
					only = append(only, fmt.Sprintf("unpushed commits: %d", n))
				}
				if n, err := missingFiles(newest, p); err != nil {
					only = append(only, "unknown files: "+err.Error())
				} else if n > 0 {
					only = append(only, fmt.Sprintf("uncommitted files: %d", n))
				}
				if ignored := missingIgnored(newest, p); ignored != "" {
					only = append(only, "ignored files: "+ignored)
				}
				if p.Stashes > 0 {
					only = append(only, fmt.Sprintf("stashes: %d", p.Stashes))
				}
				if parents[p.Computer+"\x00"+p.Path] {
					only = append(only, "other repositories inside")
				}
				p.OnlyHere = nothingUnique
				if len(only) > 0 {
					p.OnlyHere = strings.Join(only, "; ")
				}
			}()
		}
	}
}

// repoParents returns every directory that has a repository somewhere below it.
func repoParents(groups []*projectGroup) map[string]bool {
	parents := map[string]bool{}
	for _, g := range groups {
		for _, p := range g.Projects {
			for dir := filepath.Dir(p.Path); !parents[p.Computer+"\x00"+dir]; dir = filepath.Dir(dir) {
				parents[p.Computer+"\x00"+dir] = true
			}
		}
	}
	return parents
}

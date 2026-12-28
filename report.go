package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const dateFormat = "2006-01-02 15:04:05"

var reportHeader = []string{
	"Project name", "Path", "Remote repository", "Last commit date",
	"Computer", "Duplicate", "Only in this copy",
	"Unpushed commits", "Uncommitted files", "Stashes",
	"Error", "Commit", "First commit", "Last commit date with time zone", "Ignored files",
}

func writeReport(path string, groups []*projectGroup, merged bool) error {
	header := reportHeader
	if merged {
		header = append(header[:len(header):len(header)], "Computers with a copy")
	}
	rows := [][]string{header}
	for _, g := range groups {
		for _, p := range g.Projects {
			row := reportRow(p)
			if merged {
				row = append(row, strings.Join(g.computers(), ", "))
			}
			rows = append(rows, row)
		}
	}
	var buf bytes.Buffer
	if err := csv.NewWriter(&buf).WriteAll(rows); err != nil {
		return err
	}
	return writeFileAtomically(path, buf.Bytes())
}

func reportRow(p *GitProject) []string {
	var date, exactDate, message string
	if !p.LastCommitDate.IsZero() {
		date = p.LastCommitDate.Format(dateFormat)
		exactDate = p.LastCommitDate.Format(time.RFC3339)
	}
	unpushed, uncommitted, stashes := strconv.Itoa(p.Unpushed), strconv.Itoa(p.Uncommitted), strconv.Itoa(p.Stashes)
	if p.Err != nil {
		message = p.Err.Error()
		unpushed, uncommitted, stashes = "", "", "" // unknown, not zero
	}
	return []string{
		p.ProjectName, p.Path, p.RemoteRepo, date,
		p.Computer, p.Duplicate, p.OnlyHere,
		unpushed, uncommitted, stashes,
		message, p.Commit, p.HistoryID, exactDate, p.Ignored,
	}
}

func readReport(path string) ([]*GitProject, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || strings.Join(rows[0], "|") != strings.Join(reportHeader, "|") {
		return nil, errors.New("not a report of this version, scan that computer again")
	}

	var projects []*GitProject
	for i, row := range rows[1:] {
		p := &GitProject{
			ProjectName: row[0], Path: row[1], RemoteRepo: row[2], Computer: row[4],
			Commit: row[11], HistoryID: row[12], Ignored: row[14],
		}
		if row[10] != "" {
			p.Err = errors.New(row[10])
		} else {
			for column, target := range map[int]*int{7: &p.Unpushed, 8: &p.Uncommitted, 9: &p.Stashes} {
				if *target, err = strconv.Atoi(row[column]); err != nil {
					return nil, fmt.Errorf("record %d, %s: %w", i+2, reportHeader[column], err)
				}
			}
		}
		if row[13] != "" {
			if p.LastCommitDate, err = time.Parse(time.RFC3339, row[13]); err != nil {
				return nil, fmt.Errorf("record %d: %w", i+2, err)
			}
		}
		projects = append(projects, p)
	}
	return projects, nil
}

// writeFileAtomically replaces a file only once the new one is completely written.
func writeFileAtomically(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing after a successful rename
	defer tmp.Close()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func printScanSummary(groups []*projectGroup) {
	var noRemote, unsaved, failed, duplicates []string
	for _, g := range groups {
		for _, p := range g.Projects {
			switch {
			case p.Err != nil:
				failed = append(failed, fmt.Sprintf("%s: %v", p.Path, p.Err))
			case p.RemoteRepo == "":
				note := ""
				if p.hasNoCommits() {
					note = " (no commits)"
				} else if g.Remote {
					note = " (copy of " + g.Name + ")"
				}
				noRemote = append(noRemote, p.Path+note)
			case p.Unpushed+p.Uncommitted+p.Stashes > 0:
				unsaved = append(unsaved, fmt.Sprintf("%s (unpushed commits: %d, uncommitted files: %d, stashes: %d)",
					p.Path, p.Unpushed, p.Uncommitted, p.Stashes))
			}
		}
		if len(g.Projects) > 1 {
			duplicates = append(duplicates, describeCopies(g, false))
		}
	}
	printList("⚠️ Without a remote repository", noRemote)
	printList("⚠️ With a remote, but not everything is pushed", unsaved)
	printList("❌ Git could not read", failed)
	printList("📚 Projects with several copies", duplicates)
}

func printMergeSummary(groups []*projectGroup) {
	onlyOn := map[string][]string{}
	var computers, shared []string
	for _, g := range groups {
		names := g.computers()
		if len(names) > 1 {
			shared = append(shared, describeCopies(g, true))
			continue
		}
		if onlyOn[names[0]] == nil {
			computers = append(computers, names[0])
		}
		onlyOn[names[0]] = append(onlyOn[names[0]], fmt.Sprintf("%s  %s", g.Name, g.Projects[0].Path))
	}
	for _, name := range computers {
		printList("💻 Only on "+name, onlyOn[name])
	}
	printList("📚 On several computers", shared)
}

func describeCopies(g *projectGroup, showComputer bool) string {
	var b strings.Builder
	b.WriteString(g.Name)
	for _, p := range g.Projects {
		date := "no commits"
		if !p.LastCommitDate.IsZero() {
			date = p.LastCommitDate.Format("2006-01-02")
		}
		fmt.Fprintf(&b, "\n    %-9s %s  ", p.Duplicate, date)
		if showComputer {
			fmt.Fprintf(&b, "[%s] ", p.Computer)
		}
		b.WriteString(p.Path)
		if p.OnlyHere != "" {
			fmt.Fprintf(&b, "\n              only here: %s", p.OnlyHere)
		}
	}
	return b.String()
}

func printList(title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Printf("\n%s (%d):\n", title, len(items))
	for _, item := range items {
		fmt.Printf("  %s\n", item)
	}
}

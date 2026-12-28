package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// More parallel git processes than this only makes spinning disks seek.
const maxGitWorkers = 8

type excluder struct {
	names map[string]bool
	paths map[string]bool
}

func newExcluder(excludes []string) excluder {
	// node_modules is huge and holds only downloaded code.
	e := excluder{names: map[string]bool{"node_modules": true}, paths: map[string]bool{}}
	for _, item := range excludes {
		if !strings.ContainsRune(item, filepath.Separator) {
			e.names[item] = true
		} else if path, err := resolvePath(item); err == nil {
			e.paths[path] = true
		} // else it does not exist here, so there is nothing to skip
	}
	return e
}

func (e excluder) skips(path string) bool {
	return e.names[filepath.Base(path)] || e.paths[path]
}

// resolvePath returns an absolute path without symlinks, because WalkDir does
// not enter a root that is a symlink.
func resolvePath(path string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func findAllRepos(directories []string, exclude excluder) ([]string, error) {
	var paths []string
	seen := map[string]bool{} // the given directories may overlap
	scanned := 0

	for _, dir := range directories {
		root, err := resolvePath(dir)
		if err == nil {
			var info os.FileInfo
			if info, err = os.Stat(root); err == nil && !info.IsDir() {
				err = errors.New("not a directory")
			}
		}
		if err != nil {
			fmt.Printf("🚫 Cannot scan '%s': %v\n", dir, err)
			continue
		}
		scanned++
		fmt.Printf("🔍 Scanning: %s\n", root)
		repos := findRepos(root, exclude)
		if len(repos) == 0 {
			fmt.Println("⚠️ No Git projects here. If this is an external disk, check that it is mounted.")
		}
		for _, path := range repos {
			if !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}

	// For example, an external disk is not mounted: keep the previous report.
	if scanned == 0 {
		return nil, errors.New("none of the directories could be scanned, the report was not changed")
	}
	return paths, nil
}

// findRepos returns every directory under root that contains a .git directory,
// including repositories nested in other repositories.
func findRepos(root string, exclude excluder) []string {
	var repos []string
	status := newProgress()
	defer status.clear()

	// The callback handles every error itself, so WalkDir never returns one.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			status.clear()
			fmt.Printf("🚫 Skipped due to error in %s: %v\n", path, err)
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == ".git" {
			repos = append(repos, filepath.Dir(path))
			return fs.SkipDir
		}
		if path != root && exclude.skips(path) {
			return fs.SkipDir
		}
		status.show(fmt.Sprintf("Found: %d", len(repos)), path)
		return nil
	})
	return repos
}

// inspectRepos asks git about several repositories at a time.
func inspectRepos(paths []string, computer string) []*GitProject {
	projects := make([]*GitProject, len(paths))
	jobs := make(chan int)
	status := newProgress()
	defer status.clear()
	var wg sync.WaitGroup

	for range min(runtime.NumCPU(), maxGitWorkers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				projects[i] = inspectRepo(paths[i])
				projects[i].Computer = computer
			}
		}()
	}
	for i, path := range paths {
		status.show(fmt.Sprintf("Checking: %d/%d", i+1, len(paths)), path)
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return projects
}

// progress is a status line that is redrawn in place, only in a terminal.
type progress struct {
	enabled bool
	last    time.Time
}

func newProgress() *progress {
	info, err := os.Stdout.Stat()
	return &progress{enabled: err == nil && info.Mode()&os.ModeCharDevice != 0}
}

func (p *progress) show(label, path string) {
	if !p.enabled || time.Since(p.last) < 100*time.Millisecond {
		return
	}
	p.last = time.Now()
	// Shortened so that the line does not wrap in an 80-column terminal.
	if r := []rune(path); len(r) > 50 {
		path = "…" + string(r[len(r)-49:])
	}
	fmt.Printf("\r\033[K%s  %s", label, path)
}

func (p *progress) clear() {
	if p.enabled {
		fmt.Print("\r\033[K")
	}
}

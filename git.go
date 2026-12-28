package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Checking for uncommitted files reads the whole project, which is slow on an
// external disk.
const gitTimeout = 2 * time.Minute

type GitProject struct {
	Path           string
	ProjectName    string
	Computer       string
	RemoteRepo     string
	LastCommitDate time.Time // zero when there are no commits or git failed
	Commit         string    // hash of the last commit
	HistoryID      string    // hash of the first commit, the same in every copy
	Unpushed       int       // commits of local branches that are on no remote
	Uncommitted    int       // changed and untracked files
	Stashes        int
	Ignored        string // names of files ignored by .gitignore, shortened
	ignoredPaths   []string
	Err            error // git could not read the repository; the counts are unknown

	Duplicate string // set by markDuplicates
	OnlyHere  string // set by markDuplicates
}

func (p *GitProject) hasNoCommits() bool {
	return p.Err == nil && p.Commit == "" && p.Unpushed == 0
}

func inspectRepo(path string) *GitProject {
	p := &GitProject{Path: path, ProjectName: filepath.Base(path)}
	p.Err = p.readFromGit()
	return p
}

func (p *GitProject) readFromGit() error {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	remotes, err := runGitCommand(ctx, p.Path, "remote", "-v")
	if err != nil {
		return err
	}
	p.RemoteRepo = pickRemote(remotes)

	localRefs := []string{"--branches"}
	last, err := runGitCommand(ctx, p.Path, "log", "-1", "--format=%H %cI")
	if err == nil {
		hash, date, _ := strings.Cut(last, " ")
		if p.LastCommitDate, err = time.Parse(time.RFC3339, date); err != nil {
			return fmt.Errorf("failed to parse commit date: %w", err)
		}
		p.Commit = hash
		localRefs = append(localRefs, "HEAD") // it may be detached

		roots, err := runGitCommand(ctx, p.Path, "rev-list", "--max-parents=0", "HEAD")
		if err != nil {
			return err
		}
		p.HistoryID = roots[strings.LastIndex(roots, "\n")+1:]
	} else if !strings.Contains(err.Error(), "does not have any commits yet") {
		return err
	}

	args := append([]string{"rev-list", "--count"}, localRefs...)
	count, err := runGitCommand(ctx, p.Path, append(args, "--not", "--remotes")...)
	if err != nil {
		return err
	}
	if p.Unpushed, err = strconv.Atoi(count); err != nil {
		return err
	}

	status, err := runGitCommand(ctx, p.Path, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=normal", "--ignored")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(status, "\x00") {
		file, ignored := strings.CutPrefix(entry, "!! ")
		if ignored && !replaceableDirs[filepath.Base(file)] {
			p.ignoredPaths = append(p.ignoredPaths, file)
		} else if !ignored && entry != "" {
			p.Uncommitted++
		}
	}
	p.Ignored = shortList(p.ignoredPaths)

	stashes, err := runGitCommand(ctx, p.Path, "stash", "list")
	if err != nil {
		return err
	}
	p.Stashes = countLines(stashes)
	return nil
}

// replaceableDirs hold downloaded or generated files, so losing them is fine.
var replaceableDirs = map[string]bool{
	"node_modules": true, "vendor": true, "venv": true, ".venv": true, "__pycache__": true, ".idea": true,
}

func shortList(items []string) string {
	const limit = 5
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:limit], ", "), len(items)-limit)
}

// ignoredMissingFrom lists the ignored files and directories of p whose
// content is not in the same place of newest.
func ignoredMissingFrom(newest, p *GitProject) string {
	var missing []string
	for _, item := range p.ignoredPaths {
		// Sizes first: most differences are found without reading the files.
		if !sameTree(p.Path, newest.Path, item, false) || !sameTree(p.Path, newest.Path, item, true) {
			missing = append(missing, item)
		}
	}
	return shortList(missing)
}

// sameTree tells whether every file of item, a file or a directory in root, is
// also in other. It stops at the first difference.
func sameTree(root, other, item string, readContent bool) bool {
	return filepath.WalkDir(filepath.Join(root, item), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if !sameFile(path, filepath.Join(other, relative), readContent) {
			return errors.New("different")
		}
		return nil
	}) == nil
}

// commitsMissingFrom counts the commits that were never pushed from p and are
// not in newest either.
func commitsMissingFrom(newest, p *GitProject) (int, error) {
	if p.Unpushed == 0 {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	withHead := func(p *GitProject, args ...string) []string {
		if p.Commit != "" {
			args = append(args, "HEAD")
		}
		return args
	}
	known, err := runGitCommand(ctx, newest.Path, withHead(newest, "rev-list", "--branches", "--remotes", "--tags")...)
	if err != nil {
		return 0, err
	}
	unpushed, err := runGitCommand(ctx, p.Path, append(withHead(p, "rev-list", "--branches"), "--not", "--remotes")...)
	if err != nil {
		return 0, err
	}
	inNewest := map[string]bool{}
	for _, hash := range strings.Fields(known) {
		inNewest[hash] = true
	}
	missing := 0
	for _, hash := range strings.Fields(unpushed) {
		if !inNewest[hash] {
			missing++
		}
	}
	return missing, nil
}

// filesMissingFrom counts the uncommitted files of p whose content is not in the
// same file of newest. Deleted files and changed permissions lose no data.
func filesMissingFrom(newest, p *GitProject) (int, error) {
	if p.Uncommitted == 0 {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	status, err := runGitCommand(ctx, p.Path, "-c", "core.fileMode=false",
		"status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return 0, err
	}
	missing := 0
	for entry := range strings.SplitSeq(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		staged, unstaged, file := entry[0], entry[1], entry[3:]
		if staged == ' ' && unstaged == 'D' || staged == 'D' && unstaged == ' ' {
			continue
		}
		// With both, the staged version differs from the file on the disk.
		twoVersions := staged != ' ' && staged != '?' && unstaged != ' '
		if twoVersions || !sameFile(filepath.Join(p.Path, file), filepath.Join(newest.Path, file), true) {
			missing++
		}
	}
	return missing, nil
}

// sameFile tells whether two files or symlinks have the same content. Anything
// that cannot be compared counts as different. Without readContent only the
// types and sizes of files are compared.
func sameFile(a, b string, readContent bool) bool {
	infoA, errA := os.Lstat(a)
	infoB, errB := os.Lstat(b)
	if errA != nil || errB != nil || infoA.Mode().Type() != infoB.Mode().Type() {
		return false
	}
	if infoA.Mode().Type() == fs.ModeSymlink {
		targetA, errA := os.Readlink(a)
		targetB, errB := os.Readlink(b)
		return errA == nil && errB == nil && targetA == targetB
	}
	if !infoA.Mode().IsRegular() || infoA.Size() != infoB.Size() {
		return false
	}
	return !readContent || sameContent(a, b)
}

func sameContent(a, b string) bool {
	fileA, err := os.Open(a)
	if err != nil {
		return false
	}
	defer fileA.Close()
	fileB, err := os.Open(b)
	if err != nil {
		return false
	}
	defer fileB.Close()

	bufA, bufB := make([]byte, 256*1024), make([]byte, 256*1024)
	for {
		nA, errA := io.ReadFull(fileA, bufA)
		nB, errB := io.ReadFull(fileB, bufB)
		if !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false
		}
		endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		if endA && endB {
			return true
		}
		if errA != nil || errB != nil {
			return false
		}
	}
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func runGitCommand(ctx context.Context, projectPath string, args ...string) (string, error) {
	// These settings of a repository could make git start other programs.
	name := args[0]
	if name == "-c" {
		name = args[2]
	}
	args = append([]string{"-c", "core.fsmonitor=false", "-c", "log.showSignature=false"}, args...)

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = projectPath
	cmd.Env = append(os.Environ(),
		"LC_ALL=C",              // readFromGit matches an English message
		"GIT_OPTIONAL_LOCKS=0",  // never write to the repository
		"GIT_NO_LAZY_FETCH=1",   // never download from the remote
		"GIT_TERMINAL_PROMPT=0", // never ask for a password
		// If this .git is broken, do not report the parent repository instead.
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(projectPath),
	)
	output, err := cmd.Output()
	if err == nil {
		// Leading spaces are part of the "git status" format.
		return strings.TrimRight(string(output), "\n"), nil
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("git %s timed out after %s", name, gitTimeout)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		message, _, _ := strings.Cut(strings.TrimSpace(string(exitErr.Stderr)), "\n")
		return "", fmt.Errorf("git %s: %s", name, message)
	}
	return "", fmt.Errorf("git %s: %w", name, err)
}

// pickRemote reads the output of "git remote -v" and returns the URL of
// origin, or of the first remote if there is no origin.
func pickRemote(output string) string {
	first := ""
	for line := range strings.Lines(output) {
		name, rest, _ := strings.Cut(line, "\t")
		address, _, isFetch := strings.Cut(rest, " (fetch)")
		if !isFetch {
			continue
		}
		if name == "origin" {
			return hidePassword(address)
		}
		if first == "" {
			first = hidePassword(address)
		}
	}
	return first
}

// hidePassword keeps passwords and tokens (https://user:token@host) out of the report.
func hidePassword(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User == nil {
		return address
	}
	if _, ok := u.User.Password(); !ok {
		return address
	}
	return u.Redacted()
}

// remoteKey makes different URLs of one repository equal: SSH and HTTPS, with
// and without a user or ".git". It is empty for a remote that is a local path.
func remoteKey(address string) string {
	var host, path string
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return address
		}
		host, path = u.Hostname(), u.Path
	} else {
		// git@host:owner/repo.git
		var ok bool
		host, path, ok = strings.Cut(address, ":")
		if !ok || strings.Contains(host, "/") {
			return ""
		}
		host = host[strings.LastIndex(host, "@")+1:]
	}
	if host == "" {
		return ""
	}
	host = strings.ToLower(host)
	// GitHub and Bitbucket serve SSH over port 443 on these hosts.
	host = strings.TrimPrefix(strings.TrimPrefix(host, "altssh."), "ssh.")
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	return host + "/" + strings.ToLower(path)
}

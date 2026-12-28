package main

import (
	"encoding/csv"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStringSliceFlag(t *testing.T) {
	t.Parallel()

	var f stringSliceFlag
	if err := f.Set("/tmp/a"); err != nil {
		t.Fatalf("Set returned error: %v", err)
	}
	if err := f.Set("/tmp/b"); err != nil {
		t.Fatalf("Set returned error: %v", err)
	}

	if got, want := f.String(), "/tmp/a,/tmp/b"; got != want {
		t.Fatalf("unexpected String(): got %q want %q", got, want)
	}
}

func TestInspectRepoSuccess(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	repoDir := t.TempDir()
	initGitRepoWithCommit(t, repoDir)
	runGit(t, repoDir, "remote", "add", "origin", "git@github.com:test/repo.git")

	p := inspectRepo(repoDir)
	remote, lastCommit, err := p.RemoteRepo, p.LastCommitDate, p.Err
	if err != nil {
		t.Fatalf("inspectRepo returned error: %v", err)
	}

	if remote != "git@github.com:test/repo.git" {
		t.Fatalf("unexpected remote: got %q", remote)
	}
	if lastCommit.IsZero() {
		t.Fatalf("last commit date must not be zero")
	}
}

func TestInspectRepoNoRemote(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	repoDir := t.TempDir()
	initGitRepoWithCommit(t, repoDir)

	p := inspectRepo(repoDir)
	remote, lastCommit, err := p.RemoteRepo, p.LastCommitDate, p.Err
	if err != nil {
		t.Fatalf("inspectRepo returned error: %v", err)
	}
	if remote != "" {
		t.Fatalf("expected empty remote, got %q", remote)
	}
	if lastCommit.IsZero() {
		t.Fatalf("last commit date must not be zero")
	}
}

func TestInspectRepoNoCommit(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	repoDir := t.TempDir()
	runGit(t, repoDir, "init")

	p := inspectRepo(repoDir)
	remote, lastCommit, err := p.RemoteRepo, p.LastCommitDate, p.Err
	if err != nil {
		t.Fatalf("a repo without commits is not an error, got: %v", err)
	}
	if remote != "" {
		t.Fatalf("expected empty remote, got %q", remote)
	}
	if !lastCommit.IsZero() {
		t.Fatalf("expected zero lastCommit, got %v", lastCommit)
	}
}

func TestInspectRepoBrokenRepoInsideAnother(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	parent := t.TempDir()
	initGitRepoWithCommit(t, parent)
	runGit(t, parent, "remote", "add", "origin", "git@github.com:test/parent.git")
	broken := filepath.Join(parent, "broken")
	mustMkdir(t, filepath.Join(broken, ".git"))

	p := inspectRepo(broken)
	remote, err := p.RemoteRepo, p.Err
	if err == nil || remote != "" {
		t.Fatalf("expected an error and no remote, got remote %q, err %v", remote, err)
	}
}

func TestPickRemote(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ output, want string }{
		"none":           {"", ""},
		"origin wins":    {"backup\tgit@a:x.git (fetch)\nbackup\tgit@a:x.git (push)\norigin\tgit@b:x.git (fetch)\norigin\tgit@b:x.git (push)", "git@b:x.git"},
		"no origin":      {"github\tgit@a:x.git (fetch)\ngithub\tgit@a:x.git (push)", "git@a:x.git"},
		"path w/ spaces": {"origin\t/mnt/my repos/x (fetch)", "/mnt/my repos/x"},
		"hides token":    {"origin\thttps://me:secret@host/x.git (fetch)", "https://me:xxxxx@host/x.git"},
		"keeps user":     {"origin\thttps://me@host/x.git (fetch)", "https://me@host/x.git"},
	}
	for name, tt := range tests {
		if got := pickRemote(tt.output); got != tt.want {
			t.Errorf("%s: got %q want %q", name, got, tt.want)
		}
	}
}

func TestFindRepos(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, dir := range []string{"a/.git/objects", "a/nested/.git", "a/node_modules/dep/.git", "a/skipped/x/.git", "b/old/x/.git"} {
		mustMkdir(t, filepath.Join(root, dir))
	}

	got := findRepos(root, newExcluder([]string{"skipped", filepath.Join(root, "b/old")}))
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "a/nested")}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestMainMissingDirectoryKeepsReport(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	workDir := t.TempDir()
	report := filepath.Join(workDir, "git_projects_report_test-pc.csv")
	if err := os.WriteFile(report, []byte("previous"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(buildBinary(t), "--config", writeConfig(t), "--directory", filepath.Join(workDir, "missing"))
	cmd.Dir = workDir
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected non-zero exit, got: %s", output)
	}
	if data, _ := os.ReadFile(report); string(data) != "previous" {
		t.Fatalf("the previous report was changed: %q", data)
	}
}

func TestMainOverlappingAndSymlinkedDirectories(t *testing.T) {
	t.Parallel()

	ensureGit(t)

	workDir := t.TempDir()
	root := filepath.Join(workDir, "root")
	repo := filepath.Join(root, "empty-repo")
	mustMkdir(t, repo)
	runGit(t, repo, "init")
	link := filepath.Join(workDir, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(buildBinary(t), "--config", writeConfig(t), "--directory", root, "--directory", link, "--directory", repo)
	cmd.Dir = workDir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run failed: %v\n%s", err, output)
	}
	rows := readCSV(t, filepath.Join(workDir, "git_projects_report_test-pc.csv"))
	if len(rows) != 2 || rows[1][0] != "empty-repo" || rows[1][3] != "" {
		t.Fatalf("expected one row without a date, got: %v", rows)
	}
}

func TestMainNoDirectoryFails(t *testing.T) {
	t.Parallel()

	binPath := buildBinary(t)
	cmd := exec.Command(binPath)
	cmd.Dir = t.TempDir() // without the config file of the developer
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit when no --directory provided")
	}

	if !strings.Contains(string(output), "Please provide at least one --directory=/path") {
		t.Fatalf("unexpected output: %s", string(output))
	}
}

func TestMainGeneratesCSV(t *testing.T) {
	ensureGit(t)

	binPath := buildBinary(t)
	searchRoot := t.TempDir()
	workDir := t.TempDir()

	repoA := filepath.Join(searchRoot, "repo-a")
	repoB := filepath.Join(searchRoot, "repo-b")
	mustMkdir(t, repoA)
	mustMkdir(t, repoB)
	initGitRepoWithCommit(t, repoA)
	initGitRepoWithCommit(t, repoB)
	runGit(t, repoA, "remote", "add", "origin", "git@github.com:test/repo-a.git")
	runGit(t, repoB, "remote", "add", "origin", "git@github.com:test/repo-b.git")

	cmd := exec.Command(binPath, "--config", writeConfig(t), "--directory", searchRoot)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run failed: %v\n%s", err, string(output))
	}

	reportPath := filepath.Join(workDir, "git_projects_report_test-pc.csv")
	rows := readCSV(t, reportPath)
	if len(rows) != 3 {
		t.Fatalf("unexpected row count: got %d want 3", len(rows))
	}

	wantHeader := []string{"Project name", "Path", "Remote repository", "Last commit date"}
	if strings.Join(rows[0][:4], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("unexpected csv header: %v", rows[0])
	}

	seen := map[string]bool{}
	for _, row := range rows[1:] {
		seen[row[0]] = true
		if row[1] == "" || row[2] == "" || row[3] == "" {
			t.Fatalf("csv row has empty required fields: %v", row)
		}
		if _, err := time.Parse("2006-01-02 15:04:05", row[3]); err != nil {
			t.Fatalf("unexpected date format %q: %v", row[3], err)
		}
	}

	if !seen["repo-a"] || !seen["repo-b"] {
		t.Fatalf("expected repo-a and repo-b in csv rows, got: %v", rows[1:])
	}
}

func writeConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"computer": "test-pc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func ensureGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available in PATH")
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get wd: %v", err)
	}
	return wd
}

func buildBinary(t *testing.T) string {
	t.Helper()

	moduleDir := mustGetwd(t)
	binPath := filepath.Join(t.TempDir(), "go-git-searcher-test-bin")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = moduleDir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build binary: %v\n%s", err, string(output))
	}

	return binPath
}

func initGitRepoWithCommit(t *testing.T, dir string) {
	t.Helper()

	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("test\n"), 0o644); err != nil {
		t.Fatalf("failed to create file in repo: %v", err)
	}

	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "initial commit")
}

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("failed to open csv: %v", err)
	}
	defer f.Close()

	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("failed to read csv rows: %v", err)
	}
	return rows
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(output))
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("failed to create directory %s: %v", dir, err)
	}
}

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoteKey(t *testing.T) {
	t.Parallel()

	const want = "github.com/me/repo"
	for _, address := range []string{
		"git@github.com:me/repo.git",
		"https://github.com/me/repo",
		"https://user@GitHub.com/Me/Repo.git/",
		"https://user:xxxxx@github.com/me/repo.git",
		"ssh://git@ssh.github.com:443/me/repo.git",
	} {
		if got := remoteKey(address); got != want {
			t.Errorf("%s: got %q", address, got)
		}
	}
	for _, address := range []string{"", "/mnt/my repos/x", "../x", "file:///mnt/x"} {
		if got := remoteKey(address); got != "" {
			t.Errorf("%s: got %q, want empty", address, got)
		}
	}
}

func TestGroupProjects(t *testing.T) {
	t.Parallel()

	day := func(d int) time.Time { return time.Date(2025, 1, d, 0, 0, 0, 0, time.UTC) }
	groups := groupProjects([]*GitProject{
		{Path: "ssh", RemoteRepo: "git@h:me/r.git", HistoryID: "1", LastCommitDate: day(1)},
		{Path: "https", RemoteRepo: "https://h/me/r", HistoryID: "1", LastCommitDate: day(3)},
		{Path: "no-remote", HistoryID: "1", LastCommitDate: day(2)},
		{Path: "broken", RemoteRepo: "https://h/me/r", Err: errors.New("x")},
		{Path: "fork-a", RemoteRepo: "https://h/a/f", HistoryID: "2"},
		{Path: "fork-b", RemoteRepo: "https://h/b/f", HistoryID: "2"},
		{Path: "ambiguous", ProjectName: "z", HistoryID: "2"},
		{Path: "empty-1", ProjectName: "e"},
		{Path: "empty-2", ProjectName: "e"},
	})
	var got []string
	for _, g := range groups {
		var paths []string
		for _, p := range g.Projects {
			paths = append(paths, p.Path)
		}
		got = append(got, strings.Join(paths, ","))
	}
	want := "empty-1|empty-2|ambiguous|fork-a|fork-b|https,no-remote,ssh,broken"
	if strings.Join(got, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
}

// The user deletes copies by this verdict, so it is tested on real repositories.
func TestOnlyInThisCopy(t *testing.T) {
	t.Parallel()
	ensureGit(t)

	root := t.TempDir()
	original := filepath.Join(root, "original")
	mustMkdir(t, original)
	initGitRepoWithCommit(t, original)

	copyRepo := func(name string) string {
		dir := filepath.Join(root, name)
		if out, err := exec.Command("cp", "-a", original, dir).CombinedOutput(); err != nil {
			t.Fatalf("cp: %v\n%s", err, out)
		}
		return dir
	}
	write := func(dir, text string) {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(dir, date string) {
		write(dir, date)
		cmd := exec.Command("git", "commit", "-am", "change")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	copyRepo("clean")
	write(copyRepo("dirty"), "changed")
	stashed := copyRepo("stashed")
	write(stashed, "changed")
	runGit(t, stashed, "stash")
	branch := copyRepo("branch")
	runGit(t, branch, "checkout", "-b", "feature")
	commit(branch, "2001-01-01T00:00:00Z")
	runGit(t, branch, "checkout", "-") // the extra commit is not on HEAD
	mustMkdir(t, filepath.Join(copyRepo("parent"), "ignored"))
	if err := os.WriteFile(filepath.Join(root, "parent/.git/info/exclude"), []byte("ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, filepath.Join(root, "parent/ignored"), "init")
	commit(original, "2099-01-01T00:00:00Z")
	copyRepo("same")
	// Ignored files: "same" has equal ones, "secrets" does not.
	secrets := copyRepo("secrets")
	for _, dir := range []string{original, filepath.Join(root, "same"), secrets} {
		mustMkdir(t, filepath.Join(dir, "uploads"))
		mustMkdir(t, filepath.Join(dir, "node_modules"))
		for path, text := range map[string]string{
			".git/info/exclude": ".env\nuploads\nnode_modules\n", ".env": "key", "uploads/a": "a", "node_modules/x": dir,
		} {
			if dir == secrets && path == "uploads/a" {
				text = "b"
			}
			if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The same uncommitted file is in the newest copy, so it is not lost.
	for dir, text := range map[string]string{"original": "x", "same": "x", "clean": "y"} {
		if err := os.WriteFile(filepath.Join(root, dir, "мій файл.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(original, "extra"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	deleted := filepath.Join(root, "deleted")
	runGit(t, root, "clone", "-q", filepath.Join(root, "dirty"), deleted)
	runGit(t, deleted, "remote", "remove", "origin")
	if err := os.Remove(filepath.Join(deleted, "README.md")); err != nil {
		t.Fatal(err)
	}

	paths := findRepos(root, newExcluder(nil))
	groups := groupProjects(inspectRepos(paths, "pc"))
	markDuplicates(groups, commitsMissingFrom, filesMissingFrom, ignoredMissingFrom)

	got := map[string]string{}
	for _, g := range groups {
		for _, p := range g.Projects {
			got[p.ProjectName] = p.Duplicate + ": " + p.OnlyHere
		}
	}
	for name, want := range map[string]string{
		"original": "newest: ",
		"same":     "same: nothing",
		"secrets":  "same: ignored files: uploads/",
		"clean":    "older: uncommitted files: 1",
		"deleted":  "older: nothing",
		"dirty":    "older: uncommitted files: 1",
		"stashed":  "older: stashes: 1",
		"branch":   "older: unpushed commits: 1",
		"parent":   "older: ignored files: ignored/; other repositories inside",
		"ignored":  ": ",
	} {
		if got[name] != want {
			t.Errorf("%s: got %q want %q", name, got[name], want)
		}
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	report := func(computer string, projects ...*GitProject) string {
		for _, p := range projects {
			p.Computer = computer
		}
		path := filepath.Join(dir, computer+".csv")
		if err := writeReport(path, groupProjects(projects), false); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// By local clock time "one" looks newer, but "two" is really newer.
	east := time.Date(2025, 1, 1, 12, 0, 0, 0, time.FixedZone("", 3*3600))
	west := time.Date(2025, 1, 1, 11, 0, 0, 0, time.FixedZone("", -5*3600))
	one := report("one",
		&GitProject{Path: "/a", RemoteRepo: "git@h:me/r.git", Commit: "c1", LastCommitDate: east, Unpushed: 2, Ignored: ".env"},
		&GitProject{Path: "/broken", RemoteRepo: "git@h:me/b.git", Err: errors.New("bad")})
	two := report("two", &GitProject{Path: "/b", RemoteRepo: "https://h/me/r", Commit: "c2", LastCommitDate: west})

	bin := buildBinary(t)
	run := func(args ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"--merge"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(one, two); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, row := range readCSV(t, filepath.Join(dir, "git_projects_merged.csv"))[1:] {
		got[row[1]] = strings.Join([]string{row[4], row[5], row[6], row[10], row[15]}, "|")
	}
	for path, want := range map[string]string{
		"/a":      "one|older|unpushed commits: 2; ignored files: .env||one, two",
		"/b":      "two|newest|||one, two",
		"/broken": "one|||bad|one",
	} {
		if got[path] != want {
			t.Errorf("%s: got %q want %q", path, got[path], want)
		}
	}
	if out, err := run(one, one); err == nil {
		t.Errorf("the same computer twice must fail: %s", out)
	}
}

func TestPushScript(t *testing.T) {
	t.Parallel()

	now := time.Now()
	script := buildPushScript(groupProjects([]*GitProject{
		{Path: "/x/it's $(touch hacked)", ProjectName: "Мій app", Commit: "1", HistoryID: "1", LastCommitDate: now},
		{Path: "/old/app", ProjectName: "app", Commit: "0", HistoryID: "1"},
		{Path: "/y/app", ProjectName: "app", Commit: "2", HistoryID: "2"},
		{Path: "/empty", ProjectName: "empty"},
		{Path: "/evil\ntouch hacked", ProjectName: "evil", Commit: "3", HistoryID: "3"},
		{Path: "/pushed", RemoteRepo: "git@h:me/r.git", Commit: "4", HistoryID: "4"},
	}))
	for _, want := range []string{
		`# push_repo '/x/it'\''s $(touch hacked)' 'app-2'`,
		`# push_repo '/y/app' 'app'`,
		"first: /empty",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"/old/app", "hacked\n", "/pushed"} {
		if strings.Contains(script, bad) {
			t.Errorf("unexpected %q", bad)
		}
	}
	if out, err := exec.Command("bash", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Errorf("bash syntax: %v\n%s", err, out)
	}
}

func TestLoadConfigRejectsTypos(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{"directory": ["/x"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("expected an error for an unknown field")
	}
}

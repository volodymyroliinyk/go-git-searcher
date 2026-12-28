package main

import (
	"fmt"
	"strings"
)

const pushScriptHeader = `#!/usr/bin/env bash
# Creates PRIVATE GitHub repositories for projects without a remote and pushes
# all their branches and tags. It needs the GitHub CLI: https://cli.github.com
#
# Nothing happens until you uncomment the projects you want. Before that, check
# that their history has no passwords or keys.

push_repo() {
    echo "== $1"
    (
        cd "$1" &&
        gh repo create "$2" --private --source=. --remote=origin &&
        git push origin --all &&
        git push origin --tags
    ) || echo "FAILED: $1" >&2
}
`

// buildPushScript lists the newest copy of every project without a remote.
func buildPushScript(groups []*projectGroup) string {
	var b strings.Builder
	b.WriteString(pushScriptHeader)
	used := map[string]bool{}
	for _, g := range groups {
		p := g.Projects[0]
		// A line break in the path would end the comment and run the rest.
		if g.Remote || p.Err != nil || strings.ContainsAny(p.Path, "\r\n") {
			continue
		}
		b.WriteString("\n")
		if p.hasNoCommits() {
			fmt.Fprintf(&b, "# No commits yet, commit something first: %s\n", p.Path)
			continue
		}
		if p.Uncommitted > 0 {
			fmt.Fprintf(&b, "# Uncommitted files, they will not be pushed: %d\n", p.Uncommitted)
		}
		base := repoName(p.ProjectName)
		name := base
		for i := 2; used[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		used[strings.ToLower(name)] = true
		fmt.Fprintf(&b, "# push_repo %s %s\n", shellQuote(p.Path), shellQuote(name))
	}
	return b.String()
}

// repoName keeps only the characters that GitHub allows in a name.
func repoName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r)) {
			return r
		}
		return '-'
	}, name)
	if name = strings.Trim(name, "-."); name == "" {
		return "project"
	}
	return name
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

# Go git searcher

Finds all Git repositories in one or many directories and shows:

- which projects have no remote repository, or have work that is not pushed
- which projects have several copies, which copy is the newest, and what would be lost with the others
- what differs between several computers

It never changes the repositories and never connects to a remote.

## Run

```bash
go run . --directory="/path/to/directory"
go run . --directory="/path/to/directory1" --directory="/path/to/directory2" --exclude=vendor
```

Or keep the settings in a file, a different one on each computer, and just use `go run .`:

```bash
cp git_searcher.example.json git_searcher.json
```

| Flag | Meaning |
|---|---|
| `--directory` | Directory to search, can be repeated. Replaces `directories` of the config file |
| `--exclude` | Directory name or full path to skip, can be repeated. Added to `exclude` of the config file. `node_modules` is always skipped |
| `--config` | Another config file instead of `git_searcher.json` |
| `--push-script` | Also write a script that creates private GitHub repositories for projects without a remote |
| `--merge` | Compare the reports of several computers |

## Report

The report is `git_projects_report_<computer>.csv` in the current directory. Projects without a remote come first. Copies of one project are together, the newest first.

| Column | Meaning |
|---|---|
| Duplicate | `newest`, `same` (same last commit), `older`, `different` (another commit with the same date), `unknown` (Git could not read it), or empty if there is one copy |
| Only in this copy | What the newest copy does not have: unpushed commits, uncommitted files, ignored files, stashes, other repositories inside. `nothing` if there is none of these |
| Unpushed commits | Commits of all local branches that are on no remote, as of the last fetch or push |
| Uncommitted files | Changed and untracked files |

Copies are recognized by the same remote (SSH and HTTPS are equal) or, without a remote, by the same first commit.

### Before you delete an old copy

Look at "Only in this copy". Files ignored by `.gitignore` (`.env`, database dumps, uploads) are listed there too if the newest copy has no identical file, except in `node_modules`, `vendor`, `venv`, `.venv`, `__pycache__` and `.idea`.

Commits that were pushed count as saved, so check that the remote repository still exists.

## Compare two computers

Run the search on each computer, copy the reports to one place, then:

```bash
go run . --merge git_projects_report_laptop-1.csv git_projects_report_laptop-2.csv
```

The result is `git_projects_merged.csv`. Here the files cannot be compared, so all unpushed commits, uncommitted and ignored files of a copy count as present only there. If both computers have the same host name, set `computer` in the config file.

## Push script

`--push-script` writes `git_projects_push_<computer>.sh`, replacing the previous one. Every project in it is commented out: uncomment the ones you want and run it with `bash`. It needs the [GitHub CLI](https://cli.github.com).

## Notes

- `origin` is reported; if there is no `origin`, the first other remote is used.
- Passwords in `https://user:password@host` URLs are hidden.
- Bare repositories, worktrees and submodules (where `.git` is a file) are not reported.

## Tests

```bash
go test ./...
```

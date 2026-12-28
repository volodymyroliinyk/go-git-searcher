package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func main() {
	var directories, excludes stringSliceFlag
	flag.Var(&directories, "directory", "Path to a directory to search (can be repeated); replaces the directories of the config file")
	flag.Var(&excludes, "exclude", "Directory name or full path to skip (can be repeated)")
	configPath := flag.String("config", "", "Config file (default "+defaultConfigFile+", if it exists)")
	pushScript := flag.Bool("push-script", false, "Also write a script that creates private GitHub repositories for projects without a remote")
	merge := flag.Bool("merge", false, "Compare reports of several computers: --merge report1.csv report2.csv")
	flag.Parse()

	var err error
	switch {
	case *merge:
		err = runMerge(flag.Args())
	case flag.NArg() > 0:
		err = fmt.Errorf("unexpected argument %q", flag.Arg(0))
	default:
		var cfg config
		if cfg, err = loadConfig(*configPath); err == nil {
			if len(directories) > 0 {
				cfg.Directories = directories
			}
			cfg.Exclude = append(cfg.Exclude, excludes...)
			err = runScan(cfg, *pushScript)
		}
	}
	if err != nil {
		fmt.Printf("❌ %v\n", err)
		os.Exit(1)
	}
}

func runScan(cfg config, pushScript bool) error {
	if len(cfg.Directories) == 0 {
		return errors.New("Please provide at least one --directory=/path or list directories in " + defaultConfigFile)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is required: %w", err)
	}
	computer, err := cfg.computerName()
	if err != nil {
		return err
	}

	paths, err := findAllRepos(cfg.Directories, newExcluder(cfg.Exclude))
	if err != nil {
		return err
	}
	projects := inspectRepos(paths, computer)
	groups := groupProjects(projects)
	fmt.Println("🔍 Comparing copies...")
	markDuplicates(groups, commitsMissingFrom, filesMissingFrom, ignoredMissingFrom)

	report := "git_projects_report_" + fileNamePart(computer) + ".csv"
	if err := writeReport(report, groups, false); err != nil {
		return fmt.Errorf("failed to save the report: %w", err)
	}
	printScanSummary(groups)
	fmt.Printf("\n✅ Projects found: %d. Report saved to '%s'\n", len(projects), report)

	if pushScript {
		name := "git_projects_push_" + fileNamePart(computer) + ".sh"
		if err := writeFileAtomically(name, []byte(buildPushScript(groups))); err != nil {
			return fmt.Errorf("failed to save the push script: %w", err)
		}
		fmt.Printf("✅ Push script saved to '%s'. Uncomment the projects you want, then run: bash '%s'\n", name, name)
	}
	return nil
}

func runMerge(files []string) error {
	if len(files) < 2 {
		return errors.New("--merge needs at least two reports: --merge report1.csv report2.csv")
	}
	var projects []*GitProject
	source := map[string]string{}
	for _, file := range files {
		loaded, err := readReport(file)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		fromThisFile := map[string]bool{}
		for _, p := range loaded {
			if other, ok := source[p.Computer]; ok && !fromThisFile[p.Computer] {
				return fmt.Errorf("%s and %s are both from computer %q; if these are different computers, set different \"computer\" names in %s",
					other, file, p.Computer, defaultConfigFile)
			}
			source[p.Computer] = file
			fromThisFile[p.Computer] = true
		}
		projects = append(projects, loaded...)
	}

	groups := groupProjects(projects)
	// The repositories of other computers are not reachable from here, so
	// everything that is not pushed counts as present only in that copy.
	markDuplicates(groups,
		func(_, p *GitProject) (int, error) { return p.Unpushed, nil },
		func(_, p *GitProject) (int, error) { return p.Uncommitted, nil },
		func(_, p *GitProject) string { return p.Ignored })

	const report = "git_projects_merged.csv"
	if err := writeReport(report, groups, true); err != nil {
		return fmt.Errorf("failed to save the report: %w", err)
	}
	printMergeSummary(groups)
	fmt.Printf("\n✅ Reports compared: %d. Result saved to '%s'\n", len(files), report)
	return nil
}

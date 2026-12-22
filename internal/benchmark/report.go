package benchmark

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

// Report is the result of validating one benchmark suite.
type Report struct {
	SchemaVersion int                `json:"schema_version"`
	Path          string             `json:"path"`
	Status        findings.Status    `json:"status"`
	Findings      []findings.Finding `json:"findings"`
	Suite         *Suite             `json:"suite,omitempty"`
}

// Counts returns the number of error and warning findings.
func (r Report) Counts() (errorCount, warningCount int) {
	return findings.Counts(r.Findings)
}

func (r *Report) add(fs ...findings.Finding) {
	r.Findings = append(r.Findings, fs...)
}

func (r *Report) finalize() {
	findings.Sort(r.Findings)
	r.Status = findings.DeriveStatus(r.Findings)
}

// Inspect loads and validates the benchmark suite at location, which may be a
// suite directory or the suite.yaml file itself. It reads files and never executes
// anything. A passing report means the suite is well formed; it does not mean the
// suite is safe to execute or that its checks are correct.
func Inspect(location string) Report {
	r := Report{SchemaVersion: ReportSchemaVersion, Path: location}

	file, root, locateIssues := locateSuite(location)
	r.add(locateIssues...)
	if file == "" {
		r.finalize()
		return r
	}

	content, ok, readIssues := readSuite(file)
	r.add(readIssues...)
	if !ok {
		r.finalize()
		return r
	}

	suite, parseIssues := ParseSuite(content)
	r.add(parseIssues...)
	r.add(ValidateSuite(suite)...)
	r.add(checkFixtures(root, suite)...)
	r.Suite = &suite
	r.finalize()
	return r
}

// locateSuite resolves the suite file and the real suite directory. It returns
// an empty file path when the suite cannot be located.
func locateSuite(location string) (file, root string, issues []findings.Finding) {
	info, err := os.Stat(location)
	if err != nil {
		return "", "", []findings.Finding{fsFinding(RuleSuiteMissing, findings.SeverityError, location,
			"benchmark suite cannot be accessed: "+err.Error(),
			"Check that the path exists and is readable.")}
	}

	file = location
	if info.IsDir() {
		file = filepath.Join(location, SuiteFileName)
	}

	fileInfo, err := os.Lstat(file)
	if err != nil {
		return "", "", []findings.Finding{fsFinding(RuleSuiteMissing, findings.SeverityError, SuiteFileName,
			"suite.yaml not found: "+err.Error(),
			"Create suite.yaml in the suite directory.")}
	}
	if fileInfo.Mode()&fs.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
		return "", "", []findings.Finding{fsFinding(RuleSuiteNotRegular, findings.SeverityError, SuiteFileName,
			"suite.yaml must be a regular file, not a symbolic link or special file",
			"Replace the entry with a regular file.")}
	}
	if fileInfo.Size() > MaxSuiteFileBytes {
		return "", "", []findings.Finding{fsFinding(RuleSuiteTooLarge, findings.SeverityError, SuiteFileName,
			fmt.Sprintf("suite.yaml is %d bytes; the limit is %d bytes", fileInfo.Size(), MaxSuiteFileBytes),
			"Split the suite into smaller suites.")}
	}

	root, err = filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return "", "", []findings.Finding{fsFinding(RuleSuiteMissing, findings.SeverityError, SuiteFileName,
			"cannot resolve the suite directory: "+err.Error(),
			"Check that the suite directory is readable.")}
	}
	return file, root, nil
}

// readSuite reads suite.yaml. It reads at most one byte beyond the limit so an
// oversized file is detected without loading all of it.
func readSuite(file string) (content []byte, ok bool, issues []findings.Finding) {
	f, err := os.Open(file)
	if err != nil {
		return nil, false, []findings.Finding{fsFinding(RuleReadError, findings.SeverityError, SuiteFileName,
			"cannot open suite.yaml: "+err.Error(), "Check file permissions.")}
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxSuiteFileBytes+1))
	if err != nil {
		return nil, false, []findings.Finding{fsFinding(RuleReadError, findings.SeverityError, SuiteFileName,
			"cannot read suite.yaml: "+err.Error(), "Check file permissions.")}
	}
	if len(data) > MaxSuiteFileBytes {
		return nil, false, []findings.Finding{fsFinding(RuleSuiteTooLarge, findings.SeverityError, SuiteFileName,
			fmt.Sprintf("suite.yaml exceeds the %d byte limit", MaxSuiteFileBytes),
			"Split the suite into smaller suites.")}
	}
	return data, true, nil
}

// checkFixtures checks the fixture directory of every task that declares one.
// Syntactically invalid fixture paths are skipped here because ValidateSuite has
// already reported them. Each distinct fixture is checked once.
func checkFixtures(root string, suite Suite) []findings.Finding {
	var issues []findings.Finding
	checked := make(map[string]bool)
	for i, t := range suite.Tasks {
		if t.Workspace == nil {
			continue
		}
		fixture := t.Workspace.Fixture
		field := fmt.Sprintf("tasks[%d].workspace.fixture", i)
		if fixture == "" || len(checkRelativePath(field, fixture)) > 0 {
			continue
		}
		if checked[fixture] {
			continue
		}
		checked[fixture] = true
		issues = append(issues, checkFixture(root, fixture, field)...)
	}
	return issues
}

func checkFixture(root, fixture, field string) []findings.Finding {
	target := filepath.Join(root, filepath.FromSlash(fixture))

	info, err := os.Lstat(target)
	if err != nil {
		return []findings.Finding{fsFinding(RuleFixtureMissing, findings.SeverityError, fixture,
			fmt.Sprintf("fixture %q does not exist (referenced by %s)", fixture, field),
			"Create the fixture directory or correct the path.")}
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return []findings.Finding{fsFinding(RuleFixtureSymlink, findings.SeverityError, fixture,
			"fixture directory is a symbolic link, which is not allowed",
			"Replace the symlink with a real directory.")}
	}

	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return []findings.Finding{fsFinding(RuleFixtureMissing, findings.SeverityError, fixture,
			"fixture cannot be resolved: "+err.Error(),
			"Create the fixture directory or correct the path.")}
	}
	if !isWithin(root, resolved) {
		return []findings.Finding{fsFinding(RuleFixtureEscape, findings.SeverityError, fixture,
			"fixture resolves outside the suite directory",
			"Keep fixtures inside the suite directory.")}
	}
	if resolvedInfo, err := os.Stat(resolved); err != nil || !resolvedInfo.IsDir() {
		return []findings.Finding{fsFinding(RuleFixtureMissing, findings.SeverityError, fixture,
			"fixture must be a directory",
			"Point the fixture at a directory.")}
	}

	return walkFixture(resolved, fixture)
}

// walkFixture enforces the fixture file rules: no symlinks, regular files only,
// and bounded file count and size. It never follows a symlink.
func walkFixture(dir, fixture string) []findings.Finding {
	var issues []findings.Finding
	count := 0
	countReported := false

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			issues = append(issues, fsFinding(RuleReadError, findings.SeverityError, fixture,
				"cannot read fixture: "+walkErr.Error(), "Check file permissions."))
			return nil
		}
		if p == dir {
			return nil
		}

		rel, relErr := filepath.Rel(dir, p)
		if relErr != nil {
			return nil
		}
		display := path.Join(fixture, filepath.ToSlash(rel))

		info, statErr := os.Lstat(p)
		if statErr != nil {
			issues = append(issues, fsFinding(RuleReadError, findings.SeverityError, display,
				"cannot inspect fixture entry: "+statErr.Error(), "Check file permissions."))
			return nil
		}

		mode := info.Mode()
		switch {
		case mode&fs.ModeSymlink != 0:
			issues = append(issues, fsFinding(RuleFixtureSymlink, findings.SeverityError, display,
				"fixture contains a symbolic link, which is not allowed",
				"Replace the symlink with a regular file or directory."))
			return nil
		case d.IsDir():
			return nil
		case !mode.IsRegular():
			issues = append(issues, fsFinding(RuleFixtureLimit, findings.SeverityError, display,
				"fixture contains an unsupported file type",
				"Remove devices, sockets and pipes from the fixture."))
			return nil
		}

		count++
		if count > MaxFixtureFiles && !countReported {
			countReported = true
			issues = append(issues, fsFinding(RuleFixtureLimit, findings.SeverityError, fixture,
				fmt.Sprintf("fixture has more than %d files", MaxFixtureFiles),
				"Keep fixtures small and focused."))
		}
		if info.Size() > MaxFixtureFileBytes {
			issues = append(issues, fsFinding(RuleFixtureLimit, findings.SeverityError, display,
				fmt.Sprintf("file is %d bytes; the fixture limit is %d bytes", info.Size(), MaxFixtureFileBytes),
				"Shrink or remove the file."))
		}
		return nil
	})
	if err != nil {
		issues = append(issues, fsFinding(RuleReadError, findings.SeverityError, fixture,
			"cannot walk fixture: "+err.Error(), "Check file permissions."))
	}
	return issues
}

// isWithin reports whether p is root or lies beneath it. Both must be clean absolute paths.
func isWithin(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

package benchmark

import (
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

// checkRelativePath checks that p is a clean, relative, slash-separated path
// that cannot leave the suite directory. It is purely syntactic. Whether the path
// exists, and whether it is safe on disk, is checked by the filesystem loader.
func checkRelativePath(field, p string) []findings.Finding {
	switch {
	case p == "":
		return []findings.Finding{suiteFinding(RuleRequiredMissing, findings.SeverityError, 0, field,
			"path is required", "Provide a relative path inside the suite directory.")}
	case hasControl(p) || strings.ContainsRune(p, '\\'):
		return []findings.Finding{suiteFinding(RuleInvalidPath, findings.SeverityError, 0, field,
			"path contains a control character or a backslash",
			"Use forward slashes and printable characters.")}
	case strings.HasPrefix(p, "/") || filepath.IsAbs(p) || strings.Contains(p, ":"):
		return []findings.Finding{suiteFinding(RuleAbsolutePath, findings.SeverityError, 0, field,
			"path "+quote(p)+" is absolute or names a drive",
			"Use a relative path inside the suite directory, such as fixtures/my-task.")}
	}

	for _, segment := range strings.Split(p, "/") {
		if segment == ".." {
			return []findings.Finding{suiteFinding(RuleTraversal, findings.SeverityError, 0, field,
				"path "+quote(p)+" uses '..' and would leave the suite directory",
				"Keep every path inside the suite directory.")}
		}
	}

	if path.Clean(p) != p {
		return []findings.Finding{suiteFinding(RuleInvalidPath, findings.SeverityError, 0, field,
			"path "+quote(p)+" is not normalized",
			"Remove '.' segments, repeated slashes and trailing slashes.")}
	}
	return nil
}

// IsSafeRelativePath reports whether p satisfies the same syntactic rules that
// validation applies to suite paths. Execution uses it so that both stages share
// one definition of a safe relative path.
func IsSafeRelativePath(p string) bool {
	return len(checkRelativePath("path", p)) == 0
}

// hasControl reports whether s contains any Unicode control character.
func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// isShell reports whether argv0 names a common command shell.
func isShell(argv0 string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(argv0, "\\", "/")))
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "fish",
		"cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return true
	default:
		return false
	}
}

func quote(s string) string {
	return "\"" + s + "\""
}

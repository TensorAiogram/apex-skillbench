package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// trustedExecutableDirs returns the fixed directories searched for bare
// command names. The parent process PATH is never used for resolution.
func trustedExecutableDirs() []string {
	if runtime.GOOS == "windows" {
		root := strings.TrimSpace(os.Getenv("SystemRoot"))
		if root == "" {
			return nil
		}
		return []string{
			filepath.Join(root, "System32"),
			root,
		}
	}
	return []string{"/usr/local/bin", "/usr/bin", "/bin"}
}

// trustedSearchPath is the PATH value given to child processes. It contains
// only the fixed trusted executable directories, never the inherited PATH.
func trustedSearchPath() string {
	return strings.Join(trustedExecutableDirs(), string(os.PathListSeparator))
}

// hasPathSeparator reports whether name explicitly includes a path.
func hasPathSeparator(name string) bool {
	if strings.ContainsRune(name, '/') {
		return true
	}
	return runtime.GOOS == "windows" && strings.ContainsRune(name, '\\')
}

func executableNameCandidates(name string) []string {
	if runtime.GOOS != "windows" {
		return []string{name}
	}
	return []string{name, name + ".exe", name + ".com", name + ".bat", name + ".cmd"}
}

func isExecutableFile(info os.FileInfo) bool {
	if info.IsDir() || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// resolveExecutable resolves argv[0] under a predictable policy:
//
//   - An absolute path is used as given.
//   - A relative path containing a separator is resolved inside workspaceDir
//     and must not escape it.
//   - A bare name is searched only in trustedExecutableDirs. The inherited
//     parent PATH is never consulted.
func resolveExecutable(workspaceDir, name string) (string, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid executable name %q", name)
	}
	if filepath.IsAbs(name) {
		return filepath.Clean(name), nil
	}
	if hasPathSeparator(name) {
		absWorkspace, err := filepath.Abs(workspaceDir)
		if err != nil {
			return "", fmt.Errorf("cannot resolve workspace root: %v", err)
		}
		cleaned := filepath.Clean(filepath.FromSlash(name))
		if cleaned == "." || cleaned == ".." || filepath.IsAbs(cleaned) ||
			strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("relative executable path %q must stay inside the workspace", name)
		}
		candidate := filepath.Join(absWorkspace, cleaned)
		rel, err := filepath.Rel(absWorkspace, candidate)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", fmt.Errorf("relative executable path %q escapes the workspace", name)
		}
		cur := absWorkspace
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			info, statErr := os.Lstat(cur)
			if statErr != nil {
				return "", fmt.Errorf("cannot inspect relative executable path %q: %v", name, statErr)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("relative executable path %q contains a symbolic link", name)
			}
		}
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			return "", fmt.Errorf("cannot inspect relative executable path %q: %v", name, statErr)
		}
		if !isExecutableFile(info) {
			return "", fmt.Errorf("relative executable path %q is not an executable file", name)
		}
		return candidate, nil
	}

	dirs := trustedExecutableDirs()
	for _, dir := range dirs {
		for _, candidateName := range executableNameCandidates(name) {
			candidate := filepath.Join(dir, candidateName)
			info, err := os.Stat(candidate)
			if err != nil {
				continue
			}
			if isExecutableFile(info) {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("executable %q not found in trusted search path %q", name, trustedSearchPath())
}

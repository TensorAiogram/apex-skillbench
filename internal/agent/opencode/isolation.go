package opencode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
)

// verifyIsolationInputs rejects system-wide OpenCode configuration and any
// instruction or Skill roots outside the submitted project. OpenCode has no
// supported switch that disables every managed/system source, so silently
// proceeding when one is present would make the run's inputs ambiguous.
func verifyIsolationInputs(workDir string, allowedSkills []string) error {
	if err := verifySystemConfigPaths(systemConfigLocations()); err != nil {
		return err
	}
	if err := verifyNoAmbientAncestors(workDir); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return fmt.Errorf("cannot canonicalize submission for discovery checks: %w", err)
	}
	return verifyProjectDiscoverySources(resolved, allowedSkills)
}

func verifySystemConfigPaths(paths []string) error {
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("system-level OpenCode configuration source %q exists and cannot be isolated reliably", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot inspect system-level OpenCode configuration source %q: %w", path, err)
		}
	}
	return nil
}

func systemConfigLocations() []string {
	switch runtime.GOOS {
	case "linux":
		return []string{"/etc/opencode"}
	case "darwin":
		paths := []string{
			"/Library/Application Support/opencode",
			"/Library/Managed Preferences/ai.opencode.managed.plist",
		}
		for _, user := range []string{os.Getenv("USER"), os.Getenv("USERNAME")} {
			if user != "" {
				paths = append(paths, filepath.Join("/Library/Managed Preferences", user, "ai.opencode.managed.plist"))
			}
		}
		return paths
	case "windows":
		programData := os.Getenv("ProgramData")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return []string{filepath.Join(programData, "opencode")}
	default:
		return nil
	}
}

func verifyNoAmbientAncestors(workDir string) error {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return fmt.Errorf("cannot resolve submission path: %w", err)
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("cannot canonicalize submission path for discovery checks: %w", err)
	}
	cur := filepath.Dir(abs)
	for {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
			path := filepath.Join(cur, name)
			if _, statErr := os.Lstat(path); statErr == nil {
				return fmt.Errorf("ambient instruction file %q exists above the submission and may be discovered by OpenCode", path)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return fmt.Errorf("cannot inspect ambient instruction file %q: %w", path, statErr)
			}
		}
		for _, rel := range []string{
			filepath.Join(".opencode", "skills"),
			filepath.Join(".opencode", "skill"),
			filepath.Join(".opencode", "plugins"),
			filepath.Join(".opencode", "instructions"),
			filepath.Join(".opencode", "agents"), filepath.Join(".opencode", "tools"), filepath.Join(".opencode", "commands"),
			filepath.Join(".agents", "skills"), filepath.Join(".agents", "AGENTS.md"),
			filepath.Join(".claude", "skills"), filepath.Join(".claude", "CLAUDE.md"), filepath.Join(".claude", "AGENTS.md"),
			"opencode.json", "opencode.jsonc",
			filepath.Join(".opencode", "opencode.json"), filepath.Join(".opencode", "opencode.jsonc"),
		} {
			path := filepath.Join(cur, rel)
			if _, statErr := os.Lstat(path); statErr == nil {
				return fmt.Errorf("ambient OpenCode/Skill discovery source %q exists above the submission and cannot be ruled out", path)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return fmt.Errorf("cannot inspect ambient discovery source %q: %w", path, statErr)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func verifyProjectDiscoverySources(workDir string, allowedSkills []string) error {
	if err := agent.VerifyNoProjectInstructions(workDir); err != nil {
		return err
	}
	for _, name := range []string{".opencode", ".agents", ".claude"} {
		path := filepath.Join(workDir, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect project discovery root %q: %w", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("project discovery root %q is not a real directory", name)
		}
	}
	for _, rel := range []string{
		filepath.Join(".opencode", "skill"),
		filepath.Join(".agents", "skills"), filepath.Join(".claude", "skills"),
		filepath.Join(".opencode", "plugins"), filepath.Join(".opencode", "instructions"),
		filepath.Join(".opencode", "agents"), filepath.Join(".opencode", "tools"), filepath.Join(".opencode", "commands"),
		filepath.Join(".opencode", "opencode.json"), filepath.Join(".opencode", "opencode.jsonc"),
	} {
		path := filepath.Join(workDir, rel)
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("project discovery source %q is present; only explicit APEX Skills may be exposed", rel)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot inspect project discovery source %q: %w", rel, err)
		}
	}
	root := filepath.Join(workDir, ".opencode", "skills")
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		if len(allowedSkills) != 0 {
			return fmt.Errorf("explicit Skills were requested but the project Skill root is missing")
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot inspect project Skill root: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("project Skill root is not a real directory")
	}
	allowed := make(map[string]bool, len(allowedSkills))
	for _, id := range allowedSkills {
		allowed[id] = true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("cannot enumerate project Skills: %w", err)
	}
	for _, entry := range entries {
		if !allowed[entry.Name()] || !entry.IsDir() {
			return fmt.Errorf("unlisted project Skill %q is present and may contaminate the benchmark", entry.Name())
		}
	}
	if len(entries) != len(allowed) {
		return fmt.Errorf("project Skill root does not match the explicitly supplied Skill set")
	}
	return nil
}

func createPrivateEnvironmentRoot() (string, func(), error) {
	root, err := os.MkdirTemp("", "apex-opencode-private-*")
	if err != nil {
		return "", nil, fmt.Errorf("cannot create private OpenCode environment: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	if err := os.Chmod(root, 0o700); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("cannot restrict private OpenCode environment: %w", err)
	}
	for _, path := range []string{
		"home", "config", filepath.Join("config", "opencode"), filepath.Join("config", "appdata"),
		"data", filepath.Join("data", "local"), filepath.Join("config", "xdg"),
		filepath.Join("data", "xdg"), filepath.Join("cache", "xdg"), filepath.Join("state", "xdg"),
		"cache", "state", "tmp", "runtime",
	} {
		if err := os.MkdirAll(filepath.Join(root, path), 0o700); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("cannot create private OpenCode directory %q: %w", path, err)
		}
	}
	return root, cleanup, nil
}

func baseEnvironment(profilePath string) []string {
	root := filepath.Dir(profilePath)
	home := filepath.Join(root, "home")
	config := filepath.Join(root, "config")
	data := filepath.Join(root, "data")
	cache := filepath.Join(root, "cache")
	state := filepath.Join(root, "state")
	private := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + home,
		"USERPROFILE=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(config, "xdg"),
		"XDG_DATA_HOME=" + filepath.Join(data, "xdg"),
		"XDG_CACHE_HOME=" + filepath.Join(cache, "xdg"),
		"XDG_STATE_HOME=" + filepath.Join(state, "xdg"),
		"XDG_RUNTIME_DIR=" + filepath.Join(root, "runtime"),
		"TMPDIR=" + filepath.Join(root, "tmp"),
		"TMP=" + filepath.Join(root, "tmp"),
		"TEMP=" + filepath.Join(root, "tmp"),
		"APPDATA=" + filepath.Join(config, "appdata"),
		"LOCALAPPDATA=" + filepath.Join(data, "local"),
	}
	if runtime.GOOS == "windows" {
		private[0] = "PATH=" + windowsSystemPath()
		drive := filepath.VolumeName(home)
		if drive != "" {
			private = append(private, "HOMEDRIVE="+drive, "HOMEPATH="+strings.TrimPrefix(home, drive))
		}
	}
	allowedExact := map[string]bool{
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "COMSPEC": true, "PATHEXT": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true,
		"OPENAI_API_KEY": true, "OPENAI_BASE_URL": true,
		"ANTHROPIC_API_KEY": true, "ANTHROPIC_BASE_URL": true,
		"GEMINI_API_KEY": true, "GOOGLE_API_KEY": true, "GOOGLE_GENERATIVE_AI_API_KEY": true,
		"OPENROUTER_API_KEY": true, "OPENCODE_API_KEY": true,
		"AZURE_OPENAI_API_KEY": true, "AZURE_OPENAI_ENDPOINT": true,
		"MISTRAL_API_KEY": true, "GROQ_API_KEY": true, "DEEPSEEK_API_KEY": true,
		"XAI_API_KEY": true, "COHERE_API_KEY": true, "TOGETHER_API_KEY": true,
		"FIREWORKS_API_KEY": true, "PERPLEXITY_API_KEY": true, "OLLAMA_HOST": true,
	}
	seen := make(map[string]bool, len(private))
	for _, entry := range private {
		if i := strings.IndexByte(entry, '='); i > 0 {
			seen[strings.ToUpper(entry[:i])] = true
		}
	}
	for _, entry := range os.Environ() {
		i := strings.IndexByte(entry, '=')
		if i <= 0 {
			continue
		}
		key := strings.ToUpper(entry[:i])
		if allowedExact[key] && !seen[key] {
			private = append(private, entry)
			seen[key] = true
		}
	}
	return append(private,
		"OPENCODE_CONFIG="+profilePath,
		"OPENCODE_CONFIG_DIR="+filepath.Join(config, "opencode"),
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_CONFIG_PROJECT_DISABLE=1",
		"OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_DISABLE_MODELS_FETCH=true",
		"OPENCODE_DISABLE_CLAUDE_CODE=true",
		"OPENCODE_DISABLE_CLAUDE_CODE_SKILLS=true",
	)
}

func windowsSystemPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32")
}

package experiment

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Inspect(apexDir, experimentID string) (*Experiment, *ExperimentState, *TrialPlanSet, error) {
	manifest, err := readManifestArtifact(apexDir, experimentID)
	if err != nil {
		return nil, nil, nil, err
	}
	snapshot, err := loadValidatedSnapshotWithManifest(apexDir, experimentID, manifest)
	if err != nil {
		return nil, nil, nil, err
	}
	if snapshot.state.PlanningComplete && snapshot.plans == nil {
		return manifest, snapshot.state, nil, fmt.Errorf("%w: completed planning artifacts are missing", ErrCorrupt)
	}
	if snapshot.plans != nil && snapshot.plans.ExperimentHash != manifest.ManifestHash {
		return manifest, snapshot.state, nil, fmt.Errorf("%w: trial plan hash differs from experiment manifest", ErrCorrupt)
	}
	return snapshot.manifest, snapshot.state, snapshot.plans, nil
}

// EnsureNoSymlinkComponents rejects symbolic links in any existing component
// of path. Missing trailing components are allowed so callers can create them.
func EnsureNoSymlinkComponents(path string) error {
	return ensureNoSymlinkComponents(path)
}

func ensureNoSymlinkComponents(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	vol := filepath.VolumeName(abs)
	cur := vol + string(filepath.Separator)
	if vol == "" {
		cur = string(filepath.Separator)
	}
	rel, err := filepath.Rel(cur, abs)
	if err != nil {
		return err
	}
	for _, part := range splitSafe(rel) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path contains symbolic link: %s", cur)
		}
	}
	return nil
}

func splitSafe(rel string) []string {
	if rel == "" || rel == "." {
		return nil
	}
	return strings.Split(rel, string(filepath.Separator))
}

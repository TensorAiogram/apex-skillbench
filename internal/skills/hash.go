package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
)

// hashManifestHeader versions the manifest format. Change it if the manifest
// layout ever changes, so old and new digests cannot be confused.
const hashManifestHeader = "apex-skill-content v1\n"

// ContentHash returns the hex-encoded SHA-256 digest of a Skill's content.
//
// The digest covers every file and symlink entry under the Skill root, including
// SKILL.md, and nothing else. Directories and file modes are not included, and
// neither are timestamps, owners, or absolute paths. The manifest is built as:
//
//	apex-skill-content v1
//	file <relative-path> <sha256-of-file-bytes>     (one line per regular file)
//	symlink <relative-path> <raw-link-target>       (one line per symlink)
//
// Lines are sorted by relative path using byte order. Paths use forward slashes.
// The input order of entries does not affect the result.
func ContentHash(entries []Entry) string {
	sorted := make([]Entry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})

	h := sha256.New()
	h.Write([]byte(hashManifestHeader))
	for _, e := range sorted {
		switch e.Kind {
		case KindFile:
			fmt.Fprintf(h, "file %s %s\n", e.Path, e.SHA256)
		case KindSymlink:
			fmt.Fprintf(h, "symlink %s %s\n", e.Path, e.LinkTarget)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

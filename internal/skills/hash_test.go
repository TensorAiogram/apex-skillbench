package skills

import (
	"path/filepath"
	"testing"
)

func TestContentHashIsDeterministicAcrossLocations(t *testing.T) {
	a := Inspect(makeSkillDir(t, "my-skill", validSkillMD))
	b := Inspect(makeSkillDir(t, "my-skill", validSkillMD))
	if a.Skill == nil || b.Skill == nil {
		t.Fatal("both reports should contain a Skill")
	}
	if a.Skill.ContentHash != b.Skill.ContentHash {
		t.Fatalf("same content in different locations hashed differently: %s vs %s",
			a.Skill.ContentHash, b.Skill.ContentHash)
	}
	if len(a.Skill.ContentHash) != 64 {
		t.Fatalf("expected 64 hex characters, got %d", len(a.Skill.ContentHash))
	}
}

func TestContentHashChangesWhenFileChanges(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	before := Inspect(dir).Skill.ContentHash

	writeTestFile(t, filepath.Join(dir, SkillFileName), validSkillMD+"An extra sentence.\n")
	after := Inspect(dir).Skill.ContentHash

	if before == after {
		t.Fatal("hash did not change after SKILL.md was modified")
	}
}

func TestContentHashChangesWhenFileAdded(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	before := Inspect(dir).Skill.ContentHash

	writeTestFile(t, filepath.Join(dir, "references", "notes.md"), "reference\n")
	after := Inspect(dir).Skill.ContentHash

	if before == after {
		t.Fatal("hash did not change after a file was added")
	}
}

func TestContentHashIncludesFileNames(t *testing.T) {
	dir := makeSkillDir(t, "my-skill", validSkillMD)
	writeTestFile(t, filepath.Join(dir, "a.txt"), "same bytes")
	before := Inspect(dir).Skill.ContentHash

	if err := renameFile(filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")); err != nil {
		t.Fatalf("rename: %v", err)
	}
	after := Inspect(dir).Skill.ContentHash

	if before == after {
		t.Fatal("renaming a file without changing its bytes must change the hash")
	}
}

func TestContentHashIgnoresEntryOrder(t *testing.T) {
	entries := []Entry{
		{Path: "SKILL.md", Kind: KindFile, SHA256: "aa"},
		{Path: "references/a.md", Kind: KindFile, SHA256: "bb"},
		{Path: "link", Kind: KindSymlink, LinkTarget: "references/a.md"},
	}
	reversed := []Entry{entries[2], entries[1], entries[0]}

	if ContentHash(entries) != ContentHash(reversed) {
		t.Fatal("hash depends on input order; it must be order independent")
	}
}

func TestContentHashCoversSymlinkTargets(t *testing.T) {
	base := []Entry{{Path: "SKILL.md", Kind: KindFile, SHA256: "aa"}}
	withLink := append(append([]Entry{}, base...), Entry{Path: "link", Kind: KindSymlink, LinkTarget: "x.md"})
	withOtherLink := append(append([]Entry{}, base...), Entry{Path: "link", Kind: KindSymlink, LinkTarget: "y.md"})

	if ContentHash(base) == ContentHash(withLink) {
		t.Fatal("adding a symlink must change the hash")
	}
	if ContentHash(withLink) == ContentHash(withOtherLink) {
		t.Fatal("changing a symlink target must change the hash")
	}
}

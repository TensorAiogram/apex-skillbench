package skills

import (
	"testing"
)

func TestParseDocumentValid(t *testing.T) {
	doc, findings := ParseDocument([]byte(validSkillMD))
	if len(findings) != 0 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
	if !doc.HasFrontmatter || doc.Frontmatter == nil {
		t.Fatalf("frontmatter not parsed: %+v", doc)
	}
	if doc.Body != "\nUse this skill to summarize PDF files.\n" {
		t.Fatalf("body = %q", doc.Body)
	}
	if doc.BodyLines != 2 {
		t.Fatalf("BodyLines = %d, want 2", doc.BodyLines)
	}
}

func TestParseDocumentEmptyFrontmatterIsPresentButEmpty(t *testing.T) {
	doc, findings := ParseDocument([]byte("---\n---\nbody\n"))
	if len(findings) != 0 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
	if !doc.HasFrontmatter {
		t.Fatal("empty frontmatter should count as present")
	}
	if doc.Frontmatter != nil {
		t.Fatal("empty frontmatter should have a nil mapping node")
	}
}

func TestParseDocumentMissingFrontmatter(t *testing.T) {
	doc, findings := ParseDocument([]byte("# Just markdown\n"))
	if doc.HasFrontmatter {
		t.Fatal("document without frontmatter must not report HasFrontmatter")
	}
	assertFindingRule(t, findings, RuleFrontmatterMissing)
}

func TestParseDocumentEmptyFile(t *testing.T) {
	_, findings := ParseDocument([]byte(""))
	assertFindingRule(t, findings, RuleFrontmatterMissing)
}

func TestParseDocumentUnclosedFrontmatter(t *testing.T) {
	_, findings := ParseDocument([]byte("---\nname: my-skill\ndescription: x\n"))
	assertFindingRule(t, findings, RuleFrontmatterUnclosed)
}

func TestParseDocumentInvalidYAMLReportsLine(t *testing.T) {
	_, findings := ParseDocument([]byte("---\nname: [unclosed\ndescription: x\n---\n"))
	if len(findings) != 1 || findings[0].RuleID != RuleYAMLInvalid {
		t.Fatalf("expected one %s finding, got %+v", RuleYAMLInvalid, findings)
	}
	if findings[0].Line <= 0 {
		t.Fatalf("expected a positive line number, got %d", findings[0].Line)
	}
}

func TestParseDocumentFrontmatterMustBeMapping(t *testing.T) {
	_, findings := ParseDocument([]byte("---\n- one\n- two\n---\nbody\n"))
	assertFindingRule(t, findings, RuleFrontmatterNotMap)
}

func TestParseDocumentRejectsMalformedUTF8(t *testing.T) {
	content := []byte("---\nname: my-skill\ndescription: x\n---\n\xff\xfe broken\n")
	_, findings := ParseDocument(content)
	assertFindingRule(t, findings, RuleNotUTF8)
}

func TestParseDocumentAcceptsBOMAndCRLF(t *testing.T) {
	content := "\ufeff---\r\nname: my-skill\r\ndescription: Example.\r\n---\r\nBody text.\r\n"
	doc, findings := ParseDocument([]byte(content))
	if len(findings) != 0 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
	if !doc.HasFrontmatter {
		t.Fatal("BOM and CRLF document should parse")
	}
}

func TestCountLines(t *testing.T) {
	cases := map[string]int{
		"":         0,
		"a":        1,
		"a\nb":     2,
		"a\nb\n":   2,
		"a\n\nb\n": 3,
	}
	for input, want := range cases {
		if got := countLines(input); got != want {
			t.Errorf("countLines(%q) = %d, want %d", input, got, want)
		}
	}
}

func assertFindingRule(t *testing.T, findings []Finding, ruleID string) {
	t.Helper()
	for _, f := range findings {
		if f.RuleID == ruleID {
			return
		}
	}
	t.Fatalf("expected rule %s; findings: %+v", ruleID, findings)
}

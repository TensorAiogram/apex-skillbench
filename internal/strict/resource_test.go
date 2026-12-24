package strict

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResourcePolicyRequiresEveryExplicitApprovedCeiling(t *testing.T) {
	p := validPolicyFixture()
	if err := p.Validate(); err != nil {
		t.Fatalf("valid fixture rejected: %v", err)
	}
	if err := p.ExecutionAllowed(); err == nil {
		t.Fatal("structurally approved policy allowed execution without approval authenticity or enforcement")
	}
	if err := p.RequireEnforceableApproval(); err == nil {
		t.Fatal("structurally approved policy passed enforceable approval seam")
	}
	h1, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}

	p2 := p
	p2.Approved = false
	if err := p2.ExecutionAllowed(); err == nil {
		t.Fatal("unapproved policy allowed execution")
	}
	if err := p2.Validate(); err != nil {
		t.Fatalf("unapproved but structurally complete policy should validate: %v", err)
	}

	fields := []struct {
		name string
		ptr  func(*ResourcePolicy) **int64
	}{
		{"cpu", func(p *ResourcePolicy) **int64 { return &p.CPUQuotaMicrosecondsPerPeriod }},
		{"memory", func(p *ResourcePolicy) **int64 { return &p.MemoryMaxBytes }},
		{"swap", func(p *ResourcePolicy) **int64 { return &p.MemorySwapMaxBytes }},
		{"tasks", func(p *ResourcePolicy) **int64 { return &p.TasksMax }},
		{"files", func(p *ResourcePolicy) **int64 { return &p.OpenFilesMax }},
		{"file size", func(p *ResourcePolicy) **int64 { return &p.FileSizeMaxBytes }},
		{"workspace", func(p *ResourcePolicy) **int64 { return &p.WorkspaceMaxBytes }},
		{"wall", func(p *ResourcePolicy) **int64 { return &p.WallTimeSeconds }},
		{"output", func(p *ResourcePolicy) **int64 { return &p.OutputMaxBytes }},
		{"io read", func(p *ResourcePolicy) **int64 { return &p.IOReadBandwidthMaxBytesPerSecond }},
		{"io write", func(p *ResourcePolicy) **int64 { return &p.IOWriteBandwidthMaxBytesPerSecond }},
	}
	for _, f := range fields {
		t.Run("missing "+f.name, func(t *testing.T) {
			x := p
			*f.ptr(&x) = nil
			if err := x.Validate(); err == nil {
				t.Fatalf("missing %s ceiling passed structural validation", f.name)
			}
			if err := x.ExecutionAllowed(); err == nil {
				t.Fatalf("missing %s ceiling accepted", f.name)
			}
		})
		t.Run("zero "+f.name, func(t *testing.T) {
			x := p
			z := int64(0)
			*f.ptr(&x) = &z
			err := x.Validate()
			if f.name == "swap" {
				if err != nil {
					t.Fatalf("explicit zero swap should be structurally valid: %v", err)
				}
				if err := x.ExecutionAllowed(); err == nil {
					t.Fatal("structurally valid swap-zero policy allowed execution")
				}
			} else if err == nil {
				t.Fatalf("zero %s ceiling passed structural validation", f.name)
			}
		})
		t.Run("negative "+f.name, func(t *testing.T) {
			x := p
			n := int64(-1)
			*f.ptr(&x) = &n
			if err := x.Validate(); err == nil {
				t.Fatalf("negative %s ceiling passed structural validation", f.name)
			}
			if err := x.ExecutionAllowed(); err == nil {
				t.Fatalf("negative %s ceiling accepted", f.name)
			}
		})
	}

	x := p
	x.SchemaVersion = "2"
	if err := x.Validate(); err == nil {
		t.Fatal("unknown resource policy schema accepted")
	}
	x = p
	x.ApprovalRef = "line\nbreak"
	if err := x.Validate(); err == nil {
		t.Fatal("multiline approval reference accepted")
	}
	x = p
	x.Revision = 0
	if err := x.Validate(); err == nil {
		t.Fatal("zero revision accepted")
	}
	x = p
	x.PolicyID = "bad id"
	if err := x.Validate(); err == nil {
		t.Fatal("invalid policy id accepted")
	}

	// Hash binds approval reference and every ceiling.
	x = p
	x.ApprovalRef = "test-approval-record-2"
	h2, err := x.Hash()
	if err != nil || h2 == h1 {
		t.Fatalf("approval ref not bound to hash: %v", err)
	}
	x = p
	v := int64(12345)
	x.WallTimeSeconds = &v
	h3, err := x.Hash()
	if err != nil || h3 == h1 {
		t.Fatalf("ceiling not bound to hash: %v", err)
	}
}

func TestResourcePolicyStrictDecode(t *testing.T) {
	p := validPolicyFixture()
	if err := p.ExecutionAllowed(); err == nil {
		t.Fatal("structurally approved policy allowed execution without authenticity/enforcement")
	}
	if err := p.RequireEnforceableApproval(); err == nil {
		t.Fatal("structurally approved policy claimed enforceable without approval authenticity or runtime enforcement")
	}
	unapproved := p
	unapproved.Approved = false
	if err := unapproved.RequireEnforceableApproval(); err == nil {
		t.Fatal("unapproved policy passed enforceable approval seam")
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseResourcePolicy(data)
	if err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := got.ExecutionAllowed(); err == nil {
		t.Fatal("parsed structurally approved policy allowed execution")
	}

	unknown := strings.TrimSuffix(string(data), "}") + `,"default_wall_seconds":60}`
	if _, err := ParseResourcePolicy([]byte(unknown)); err == nil {
		t.Fatal("unknown field accepted")
	}
	dup := strings.Replace(string(data), `"revision":1`, `"revision":1,"revision":1`, 1)
	if _, err := ParseResourcePolicy([]byte(dup)); err == nil {
		t.Fatal("duplicate key accepted")
	}
	trailing := append(append([]byte(nil), data...), []byte(`{"x":1}`)...)
	if _, err := ParseResourcePolicy(trailing); err == nil {
		t.Fatal("trailing data accepted")
	}
	overflow := strings.Replace(string(data), `"tasks_max":64`, `"tasks_max":9223372036854775808`, 1)
	if _, err := ParseResourcePolicy([]byte(overflow)); err == nil {
		t.Fatal("overflowing integer ceiling accepted")
	}
	negative := strings.Replace(string(data), `"tasks_max":64`, `"tasks_max":-1`, 1)
	if _, err := ParseResourcePolicy([]byte(negative)); err == nil {
		t.Fatal("negative integer ceiling accepted")
	}
}

func TestResourcePolicyDefensiveBounds(t *testing.T) {
	base := validPolicyFixture()
	fields := []struct {
		name string
		ptr  func(*ResourcePolicy) **int64
		max  int64
	}{
		{"cpu", func(p *ResourcePolicy) **int64 { return &p.CPUQuotaMicrosecondsPerPeriod }, maxCPUQuotaMicrosecondsPerPeriod},
		{"memory", func(p *ResourcePolicy) **int64 { return &p.MemoryMaxBytes }, maxMemoryOrStorageBytes},
		{"swap", func(p *ResourcePolicy) **int64 { return &p.MemorySwapMaxBytes }, maxMemoryOrStorageBytes},
		{"tasks", func(p *ResourcePolicy) **int64 { return &p.TasksMax }, maxTasksOrOpenFiles},
		{"files", func(p *ResourcePolicy) **int64 { return &p.OpenFilesMax }, maxTasksOrOpenFiles},
		{"file size", func(p *ResourcePolicy) **int64 { return &p.FileSizeMaxBytes }, maxMemoryOrStorageBytes},
		{"workspace", func(p *ResourcePolicy) **int64 { return &p.WorkspaceMaxBytes }, maxMemoryOrStorageBytes},
		{"wall", func(p *ResourcePolicy) **int64 { return &p.WallTimeSeconds }, maxWallTimeSeconds},
		{"output", func(p *ResourcePolicy) **int64 { return &p.OutputMaxBytes }, maxMemoryOrStorageBytes},
		{"io read", func(p *ResourcePolicy) **int64 { return &p.IOReadBandwidthMaxBytesPerSecond }, maxIOBytesPerSecond},
		{"io write", func(p *ResourcePolicy) **int64 { return &p.IOWriteBandwidthMaxBytesPerSecond }, maxIOBytesPerSecond},
	}
	for _, f := range fields {
		t.Run("at max "+f.name, func(t *testing.T) {
			x := base
			v := f.max
			*f.ptr(&x) = &v
			if err := x.Validate(); err != nil {
				t.Fatalf("defensive maximum for %s should be structurally valid: %v", f.name, err)
			}
		})
		t.Run("above max "+f.name, func(t *testing.T) {
			x := base
			v := f.max + 1
			*f.ptr(&x) = &v
			if err := x.Validate(); err == nil {
				t.Fatalf("value above defensive maximum for %s accepted", f.name)
			}
		})
		t.Run("int64 max "+f.name, func(t *testing.T) {
			x := base
			v := int64(1<<63 - 1)
			*f.ptr(&x) = &v
			if err := x.Validate(); err == nil {
				t.Fatalf("int64 maximum for %s accepted as a policy ceiling", f.name)
			}
		})
	}

	x := base
	x.Approved = false
	x.ApprovalRef = "ignored-while-unapproved"
	if err := x.Validate(); err != nil {
		t.Fatalf("unapproved policy without approval ref should be structurally valid: %v", err)
	}
	x = base
	x.Approved = true
	x.ApprovalRef = "   "
	if err := x.Validate(); err == nil {
		t.Fatal("blank approval reference accepted")
	}
}

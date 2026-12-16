package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func versionSource(v string) string {
	return fmt.Sprintf("// Package version holds the application's semantic version.\npackage version\n\nconst Version = %q\n", v)
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"0.2.1", "0.2.1", false},
		{"10.20.30", "10.20.30", false},
		{"0.0.0", "0.0.0", false},
		{"1.2", "", true},
		{"v1.2.3", "", true},
		{"01.2.3", "", true},
		{"1.02.3", "", true},
		{"1.2.3-beta", "", true},
		{"-1.2.3", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, err := parseVersion(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseVersion(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got.String() != tt.want {
			t.Errorf("parseVersion(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestParseSource(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    string
		wantErr bool
	}{
		{"standard", versionSource("0.2.1"), "0.2.1", false},
		{"trailing comment", "const Version = \"1.2.3\" // current\n", "1.2.3", false},
		{"missing", "package version\n", "", true},
		{"duplicate", "const Version = \"1.2.3\"\nconst Version = \"1.2.4\"\n", "", true},
		{"invalid value", versionSource("0.2"), "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSource(tt.src)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseSource() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got.String() != tt.want {
				t.Fatalf("parseSource() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRunVersion(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	if err := runVersion(); err != nil {
		t.Fatalf("runVersion() error = %v", err)
	}
}

func TestRequiredBump(t *testing.T) {
	tests := []struct {
		msg  string
		want string
	}{
		{"feat: add thing", "minor"},
		{"feat(ui): add thing", "minor"},
		{"FEAT: add thing", "minor"},
		{"fix: repair thing", "patch"},
		{"fix(ci): repair thing", "patch"},
		{"perf: speed thing", "patch"},
		{"feat!: replace thing", "major"},
		{"fix(api)!: replace thing", "major"},
		{"chore: tidy\n\nBREAKING CHANGE: replaced", "major"},
		{"chore: tidy\n\nBREAKING-CHANGE: replaced", "major"},
		{"chore: tidy", ""},
		{"docs: explain thing", ""},
		{"Merge branch 'main'", ""},
		{"feat without colon", ""},
		{"http://example.com", ""},
	}
	for _, tt := range tests {
		if got := requiredBump(tt.msg); got != tt.want {
			t.Errorf("requiredBump(%q) = %q, want %q", tt.msg, got, tt.want)
		}
	}
}

func TestCheckVersion(t *testing.T) {
	tests := []struct {
		name    string
		head    string
		next    string
		hasHead bool
		touched bool
		msg     string
		wantErr string
	}{
		{"feat minor", "0.2.1", "0.3.0", true, true, "feat: add x", ""},
		{"feat major", "0.2.1", "1.0.0", true, true, "feat: add x", ""},
		{"feat missing bump", "0.2.1", "0.2.1", true, false, "feat: add x", "minor or major"},
		{"feat patch only", "0.2.1", "0.2.2", true, true, "feat: add x", "minor or major"},
		{"fix patch", "0.2.1", "0.2.2", true, true, "fix: x", ""},
		{"fix minor", "0.2.1", "0.3.0", true, true, "fix: x", ""},
		{"fix missing bump", "0.2.1", "0.2.1", true, false, "fix(ci): x", "version bump"},
		{"perf patch", "0.2.1", "0.2.2", true, true, "perf: x", ""},
		{"breaking exclamation major", "0.2.1", "1.0.0", true, true, "fix!: x", ""},
		{"breaking exclamation minor", "0.2.1", "0.3.0", true, true, "fix!: x", "major"},
		{"breaking footer major", "0.2.1", "1.0.0", true, true, "chore: x\n\nBREAKING CHANGE: y", ""},
		{"breaking footer minor", "0.2.1", "0.3.0", true, true, "chore: x\n\nBREAKING-CHANGE: y", "major"},
		{"chore unchanged", "0.2.1", "0.2.1", true, false, "chore: x", ""},
		{"chore bumped", "0.2.1", "0.2.2", true, true, "chore(release): bump", ""},
		{"non conventional bumped", "0.2.1", "0.2.2", true, true, "Update thing", ""},
		{"touched unchanged", "0.2.1", "0.2.1", true, true, "chore: x", "stayed"},
		{"downgrade", "0.2.1", "0.2.0", true, true, "chore: x", "must not decrease"},
		{"invalid next", "0.2.1", "0.3", true, true, "feat: x", "invalid semantic version"},
		{"invalid head", "bad", "0.3.0", true, true, "chore: x", "invalid semantic version"},
		{"leading zero", "0.2.1", "0.03.0", true, true, "feat: x", "invalid semantic version"},
		{"initial valid", "", "0.1.0", false, true, "feat: init", ""},
		{"initial invalid", "", "v0.1.0", false, true, "feat: init", "invalid semantic version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			head := ""
			if tt.hasHead {
				head = versionSource(tt.head)
			}
			err := checkVersion(head, versionSource(tt.next), tt.hasHead, tt.touched, tt.msg)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("checkVersion() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("checkVersion() error = nil, want containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("checkVersion() error = %q, want containing %q", err, tt.wantErr)
			}
		})
	}
}

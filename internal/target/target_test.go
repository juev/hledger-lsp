package target

import "testing"

func TestFromVersion(t *testing.T) {
	tests := []struct {
		version string
		want    Target
	}{
		{"", V1},
		{"latest", V1},
		{"1", V1},
		{"1.52.4", V1},
		{"1.99.5", V1},
		{"2", V2},
		{"2.0", V2},
		{"2.0.0", V2},
		{"2.0.1", V201},
		{"2.1", V201},
		{"3.0", V201},
	}
	for _, tt := range tests {
		if got := FromVersion(tt.version); got != tt.want {
			t.Errorf("FromVersion(%q) = %v, want %v", tt.version, got, tt.want)
		}
	}
}

func TestTargetString(t *testing.T) {
	if got := V1.String(); got != "1" {
		t.Errorf("V1.String() = %q", got)
	}
	if got := V2.String(); got != "2" {
		t.Errorf("V2.String() = %q", got)
	}
	if got := V201.String(); got != "2.0.1" {
		t.Errorf("V201.String() = %q", got)
	}
}

func TestTargetIsV2(t *testing.T) {
	if V1.IsV2() {
		t.Error("V1.IsV2() = true")
	}
	if !V2.IsV2() {
		t.Error("V2.IsV2() = false")
	}
	if !V201.IsV2() {
		t.Error("V201.IsV2() = false")
	}
}

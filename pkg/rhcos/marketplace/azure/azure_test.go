package azure

import "testing"

func TestConvertToSemver(t *testing.T) {
	tests := []struct {
		version string
		want    string
	}{
		{version: "4.17.2024101109", want: "v4.17.2024101109"},
		{version: "418.94.20250122", want: "v4.18.20250122"},
		{version: "9.4.20250122", want: "v9.4.20250122"},
		{version: "10.0.1", want: "v10.0.1"},
		{version: "418"},
		{version: "418.94"},
		{version: ""},
	}

	for _, tc := range tests {
		t.Run(tc.version, func(t *testing.T) {
			if got := convertToSemver(tc.version); got != tc.want {
				t.Fatalf("convertToSemver(%q) = %q, want %q", tc.version, got, tc.want)
			}
		})
	}
}

func TestCheckIfNewer(t *testing.T) {
	tests := []struct {
		name      string
		candidate string
		release   string
		want      bool
	}{
		{name: "newer minor version", candidate: "v4.18.1", release: "4.17", want: true},
		{name: "older minor version", candidate: "v4.16.1", release: "4.17", want: false},
		{name: "RHEL image is not filtered", candidate: "v9.4.1", release: "4", want: false},
		{name: "release without minor version", candidate: "v4.18.1", release: "4", want: true},
		{name: "invalid candidate", candidate: "not-semver", release: "4.18", want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkIfNewer(tc.candidate, tc.release); got != tc.want {
				t.Fatalf("checkIfNewer(%q, %q) = %t, want %t", tc.candidate, tc.release, got, tc.want)
			}
		})
	}
}

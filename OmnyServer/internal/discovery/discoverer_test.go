package discovery

import "testing"

func TestMetadataMatches(t *testing.T) {
	cases := []struct {
		rule     string
		metadata string
		want     bool
	}{
		{"linux", "linux nginx", true},
		{"linux nginx", "linux nginx production", true},
		{"linux nginx", "linux", false},
		{"", "linux", false},
		{"LINUX", "Linux Nginx", true},
	}
	for _, c := range cases {
		if got := metadataMatches(c.rule, c.metadata); got != c.want {
			t.Errorf("metadataMatches(%q, %q) = %v, want %v", c.rule, c.metadata, got, c.want)
		}
	}
}

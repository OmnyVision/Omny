package discovery

import "testing"

func TestParseIPRange(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"192.168.1.1-3", 3},
		{"10.0.0.1", 1},
		{"192.168.1.0/30", 4},
	}
	for _, c := range cases {
		got, err := ParseIPRange(c.in)
		if err != nil {
			t.Fatalf("ParseIPRange(%q): %v", c.in, err)
		}
		if len(got) != c.want {
			t.Errorf("ParseIPRange(%q) = %d IPs, want %d", c.in, len(got), c.want)
		}
	}
}

func TestParseIPRangeRange(t *testing.T) {
	got, err := ParseIPRange("192.168.1.1-3")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.1.1", "192.168.1.2", "192.168.1.3"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseIPRangeInvalid(t *testing.T) {
	for _, s := range []string{"", "not-an-ip", "192.168.1.5-1"} {
		if _, err := ParseIPRange(s); err == nil {
			t.Errorf("ParseIPRange(%q) expected error", s)
		}
	}
}

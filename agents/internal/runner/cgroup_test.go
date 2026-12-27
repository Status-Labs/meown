package runner

import "testing"

func TestParseBytes(t *testing.T) {
	for s, want := range map[string]int64{"1500m": 1500 << 20, "2G": 2 << 30, "4096": 4096, "10k": 10240, "": 0, "m": 0, "-1g": 0, "1.5g": 0} {
		if got, err := ParseBytes(s); got != want || (err != nil) != (want == 0) {
			t.Errorf("%q = %d, %v", s, got, err)
		}
	}
}

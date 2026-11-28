package humansize

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		input string
		want  int64
	}{
		{"512", 512},
		{"512B", 512},
		{"1KB", 1 << 10},
		{"100MB", 100 << 20},
		{"100 mb", 100 << 20},
		{"20GiB", 20 << 30},
		{"20g", 20 << 30},
		{"1.5GiB", 3 << 29},
		{"2TB", 2 << 40},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			got, err := Parse(test.input)
			if err != nil || got != test.want {
				t.Fatalf("Parse(%q) = %d, %v; want %d", test.input, got, err, test.want)
			}
		})
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "invalid size"},
		{"GB", "invalid size"},
		{"-1GB", "invalid size"},
		{"1.2.3GB", "invalid size"},
		{"1XB", "unknown unit"},
		{"0", "greater than zero"},
		{"99999999999TB", "too large"},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			_, err := Parse(test.input)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Parse(%q) error = %v, want one containing %q", test.input, err, test.want)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	tests := map[int64]string{
		0:       "0 B",
		1023:    "1023 B",
		1024:    "1.0 KiB",
		1536:    "1.5 KiB",
		5 << 30: "5.0 GiB",
	}

	for size, want := range tests {
		if got := Format(size); got != want {
			t.Errorf("Format(%d) = %q, want %q", size, got, want)
		}
	}
}

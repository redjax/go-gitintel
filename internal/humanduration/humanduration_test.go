package humanduration

import (
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		input string
		want  time.Duration
	}{
		{"30s", 30 * time.Second},
		{"30m", 30 * time.Minute},
		{"90m", 90 * time.Minute},
		{"12h", 12 * time.Hour},
		{"3d", 3 * Day},
		{"4w", 4 * Week},
		{"6mo", 6 * Month},
		{"1y", Year},
		{"1d12h", 36 * time.Hour},
		{"1mo2w", Month + 2*Week},
		{" 5m ", 5 * time.Minute},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			got, err := Parse(test.input)
			if err != nil || got != test.want {
				t.Fatalf("Parse(%q) = %v, %v; want %v", test.input, got, err, test.want)
			}
		})
	}
}

func TestParseMinutesAndMonthsAreDifferent(t *testing.T) {
	minutes, _ := Parse("6m")
	months, _ := Parse("6mo")

	if minutes != 6*time.Minute || months != 6*Month {
		t.Fatalf("6m = %v, 6mo = %v", minutes, months)
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "empty"},
		{"30", "invalid duration"},
		{"m", "invalid duration"},
		{"5x", "invalid duration"},
		{"1.5h", "invalid duration"},
		{"-1d", "invalid duration"},
		{"6M", "invalid duration"},
		{"1h 30m", "invalid duration"},
		{"0d", "greater than zero"},
		{"999999999999y", "too large"},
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

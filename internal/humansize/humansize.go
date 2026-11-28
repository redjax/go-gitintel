// Package humansize parses and formats byte sizes such as 500MB or 20GiB.
// Every unit is binary: KB and KiB are both 1024 bytes.
package humansize

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var multipliers = map[string]float64{
	"": 1, "b": 1,
	"k": 1 << 10, "kb": 1 << 10, "kib": 1 << 10,
	"m": 1 << 20, "mb": 1 << 20, "mib": 1 << 20,
	"g": 1 << 30, "gb": 1 << 30, "gib": 1 << 30,
	"t": 1 << 40, "tb": 1 << 40, "tib": 1 << 40,
}

var pattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([A-Za-z]*)$`)

// Parse converts text such as "20GiB" or "512" (bytes) to a byte count.
func Parse(input string) (int64, error) {
	match := pattern.FindStringSubmatch(strings.TrimSpace(input))
	if match == nil {
		return 0, fmt.Errorf(
			"invalid size %q: expected a number with an optional unit, for example 500MB or 20GiB",
			input,
		)
	}

	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: %w", input, err)
	}

	multiplier, ok := multipliers[strings.ToLower(match[2])]
	if !ok {
		return 0, fmt.Errorf("invalid size %q: unknown unit %q (use B, KB, MB, GB, or TB)", input, match[2])
	}

	value := number * multiplier
	if value >= float64(math.MaxInt64) {
		return 0, fmt.Errorf("size %q is too large", input)
	}

	size := int64(value)
	if size <= 0 {
		return 0, fmt.Errorf("size %q must be greater than zero", input)
	}

	return size, nil
}

// Format renders a byte count such as "1.5 GiB".
func Format(size int64) string {
	const unit = 1024

	if size < unit {
		return fmt.Sprintf("%d B", size)
	}

	divisor, exponent := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		divisor *= unit
		exponent++
	}

	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(divisor), "KMGTPE"[exponent])
}

// Package humanduration parses ages such as 30m, 12h, 3d, 4w, 6mo, or 1y.
//
// Go's time.ParseDuration has no day, week, month, or year units. Here "m" is
// minutes and "mo" is months. A month is 30 days and a year is 365 days.
package humanduration

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	Day   = 24 * time.Hour
	Week  = 7 * Day
	Month = 30 * Day
	Year  = 365 * Day
)

var units = map[string]time.Duration{
	"s":  time.Second,
	"m":  time.Minute,
	"h":  time.Hour,
	"d":  Day,
	"w":  Week,
	"mo": Month,
	"y":  Year,
}

// "mo" must be tried before "m".
var component = regexp.MustCompile(`^(\d+)(mo|[smhdwy])`)

const syntaxHelp = "expected whole numbers followed by s, m, h, d, w, mo, or y (for example 30m, 12h, 3d, 4w, 6mo)"

// Parse returns the total of every number-and-unit pair in input, so 1d12h is
// 36 hours. The result must be greater than zero.
func Parse(input string) (time.Duration, error) {
	rest := strings.TrimSpace(input)
	if rest == "" {
		return 0, errors.New("duration is empty")
	}

	var total time.Duration

	for rest != "" {
		match := component.FindStringSubmatch(rest)
		if match == nil {
			return 0, fmt.Errorf("invalid duration %q: %s", input, syntaxHelp)
		}

		count, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: %w", input, err)
		}

		unit := units[match[2]]
		if count > math.MaxInt64/int64(unit) {
			return 0, fmt.Errorf("duration %q is too large", input)
		}

		part := time.Duration(count) * unit
		if total > math.MaxInt64-part {
			return 0, fmt.Errorf("duration %q is too large", input)
		}

		total += part
		rest = rest[len(match[0]):]
	}

	if total <= 0 {
		return 0, fmt.Errorf("duration %q must be greater than zero", input)
	}

	return total, nil
}

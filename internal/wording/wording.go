// Package wording words values for text a person reads, for the packages
// that serve sentences and those that publish them.
package wording

import (
	"math"
	"strconv"
	"strings"
)

// Series joins names as prose: one as is, two with "and", more with commas and
// a final ", and".
func Series(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}

// Span words a span of seconds in at most two units. NaN and infinite spans
// read as unknown.
func Span(seconds float64) string {
	switch {
	case math.IsNaN(seconds) || math.IsInf(seconds, 0):
		return "unknown"
	case seconds < 1:
		return "under 1s"
	case seconds < 10:
		return strings.TrimSuffix(strconv.FormatFloat(math.Round(seconds*10)/10, 'f', 1, 64), ".0") + "s"
	case seconds < 59.5:
		return strconv.FormatFloat(math.Round(seconds), 'f', 0, 64) + "s"
	}

	minutes := int(math.Round(seconds / 60))
	if minutes < 60 {
		return strconv.Itoa(minutes) + "m"
	}
	hours := minutes / 60
	if minutes < 24*60 {
		return unitPair(hours, "h", minutes%60, "m")
	}
	return unitPair(hours/24, "d", hours%24, "h")
}

// unitPair joins a major and a minor unit, dropping a minor part of zero.
func unitPair(major int, majorUnit string, minor int, minorUnit string) string {
	text := strconv.Itoa(major) + majorUnit
	if minor == 0 {
		return text
	}
	return text + " " + strconv.Itoa(minor) + minorUnit
}

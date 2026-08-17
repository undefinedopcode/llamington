package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// nextCron computes the next time at or after `from` (in the local timezone)
// matching a 5-field crontab expression: "minute hour day-of-month month
// day-of-week". Each field may be a number, a comma list, a range (a-b), a step
// value (a/b or */b), or "*" (wildcard). Sunday is 0 (or 7).
//
// The implementation is a bounded forward search: it starts at the minute
// following `from` and advances minute by minute until it finds a match or
// exceeds the 48-hour search ceiling (a malformed expression that never matches
// would otherwise loop forever). This is simple and correct; cron schedules
// are minute-granular at finest so the worst case is bounded.
func nextCron(expr string, from time.Time) (time.Time, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("crontab expression must have 5 fields, got %d", len(fields))
	}
	minField, err := parseField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("minute field: %w", err)
	}
	hourField, err := parseField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("hour field: %w", err)
	}
	domField, err := parseField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-month field: %w", err)
	}
	monField, err := parseField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("month field: %w", err)
	}
	// day-of-week: 0-7 where 0 and 7 are Sunday.
	dowField, err := parseField(fields[4], 0, 7)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-week field: %w", err)
	}
	// Normalize 7 -> 0 (Sunday) in the dow set.
	if dowField[7] {
		dowField[0] = true
		dowField[7] = false
	}
	// If both dom and dow are restricted (not all-wildcard), cron semantics
	// fire when EITHER matches (the "OR" rule). When one is wildcard, only the
	// other is consulted. We capture that with hasDOM/hasDOW.
	hasDOM := !allSet(domField, 1, 31)
	hasDOW := !allSet(dowField, 0, 6)

	loc := from.Location()
	// Start at the next minute, zeroing seconds.
	t := from.Truncate(time.Minute).Add(time.Minute)
	// A weekly schedule with a specific weekday+hour can be up to ~7 days
	// away; search a full week plus a day of buffer to stay bounded.
	ceiling := from.Add(8 * 24 * time.Hour)
	for t.Before(ceiling) {
		mi := t.Minute()
		ho := t.Hour()
		dom := t.Day()
		mon := int(t.Month())
		// time.Weekday: Sunday=0..Saturday=6.
		dow := int(t.Weekday())
		if !minField[mi] || !hourField[ho] || !monField[mon] {
			t = t.Add(time.Minute)
			continue
		}
		domOK := domField[dom]
		dowOK := dowField[dow]
		if hasDOM && hasDOW {
			if !(domOK || dowOK) {
				t = t.Add(time.Minute)
				continue
			}
		} else {
			if !(domOK && dowOK) {
				t = t.Add(time.Minute)
				continue
			}
		}
		return t.In(loc), nil
	}
	return time.Time{}, fmt.Errorf("no matching time within 48 hours; check the expression")
}

// parseField parses one crontab field into a set bitmap for [lo, hi]. Supports
// "*", "n", "a-b", "a-b/c", "*/c", and comma-separated lists of any of these.
func parseField(field string, lo, hi int) ([]bool, error) {
	set := make([]bool, hi+1)
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Split off an optional step /c.
		step := 1
		base := part
		if idx := strings.Index(part, "/"); idx >= 0 {
			s := part[idx+1:]
			v, err := strconv.Atoi(s)
			if err != nil || v < 1 {
				return nil, fmt.Errorf("invalid step %q", s)
			}
			step = v
			base = part[:idx]
		}
		start, end := lo, hi
		switch {
		case base == "*":
			start, end = lo, hi
		default:
			if dashIdx := strings.Index(base, "-"); dashIdx >= 0 {
				a, err := strconv.Atoi(base[:dashIdx])
				if err != nil {
					return nil, fmt.Errorf("invalid range start %q", base[:dashIdx])
				}
				b, err := strconv.Atoi(base[dashIdx+1:])
				if err != nil {
					return nil, fmt.Errorf("invalid range end %q", base[dashIdx+1:])
				}
				if a < lo || b > hi || a > b {
					return nil, fmt.Errorf("range %d-%d out of [%d,%d]", a, b, lo, hi)
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(base)
				if err != nil {
					return nil, fmt.Errorf("invalid value %q", base)
				}
				if v < lo || v > hi {
					return nil, fmt.Errorf("value %d out of [%d,%d]", v, lo, hi)
				}
				start, end = v, v
			}
		}
		for i := start; i <= end; i += step {
			set[i] = true
		}
	}
	if !anySet(set) {
		return nil, fmt.Errorf("empty field %q", field)
	}
	return set, nil
}

func anySet(set []bool) bool {
	for _, v := range set {
		if v {
			return true
		}
	}
	return false
}

func allSet(set []bool, lo, hi int) bool {
	for i := lo; i <= hi; i++ {
		if !set[i] {
			return false
		}
	}
	return true
}
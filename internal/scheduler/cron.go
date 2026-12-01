package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// cronSpec is a parsed cron expression. A five-field expression uses
// minute/hour/day-of-month/month/day-of-week; a six-field expression prepends
// seconds; a seven-field expression appends a year field, which is validated
// but not used for iteration (the search window is bounded well below it).
type cronSpec struct {
	seconds, minutes, hours, dom, months, dow, years map[int]bool
	secWild, domWild, dowWild                        bool
	hasSeconds                                       bool
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// parseCron validates and parses a 5-, 6- or 7-field expression. All fields are
// interpreted in UTC (the scheduler never applies a display timezone).
func parseCron(expr string) (*cronSpec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 && len(fields) != 6 && len(fields) != 7 {
		return nil, fmt.Errorf("cron must have 5, 6 or 7 fields, got %d", len(fields))
	}
	c := &cronSpec{hasSeconds: len(fields) >= 6}
	idx := 0
	if c.hasSeconds {
		sec, wild, err := parseField(fields[idx], 0, 59, nil)
		if err != nil {
			return nil, fmt.Errorf("seconds: %w", err)
		}
		c.seconds, c.secWild = sec, wild
		idx++
	} else {
		c.seconds, c.secWild = map[int]bool{0: true}, false
	}
	min, _, err := parseField(fields[idx], 0, 59, nil)
	if err != nil {
		return nil, fmt.Errorf("minutes: %w", err)
	}
	c.minutes = min
	idx++
	hr, _, err := parseField(fields[idx], 0, 23, nil)
	if err != nil {
		return nil, fmt.Errorf("hours: %w", err)
	}
	c.hours = hr
	idx++
	c.dom, c.domWild, err = parseField(fields[idx], 1, 31, nil)
	if err != nil {
		return nil, fmt.Errorf("day-of-month: %w", err)
	}
	idx++
	c.months, _, err = parseField(fields[idx], 1, 12, monthNames)
	if err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	idx++
	c.dow, c.dowWild, err = parseField(fields[idx], 0, 7, dowNames)
	if err != nil {
		return nil, fmt.Errorf("day-of-week: %w", err)
	}
	if c.dow[7] {
		c.dow[0] = true
		delete(c.dow, 7)
	}
	if len(fields) == 7 {
		if _, _, err := parseField(fields[idx], 1970, 9999, nil); err != nil {
			return nil, fmt.Errorf("year: %w", err)
		}
	}
	return c, nil
}

func parseField(field string, min, max int, names map[string]int) (map[int]bool, bool, error) {
	field = strings.ToLower(strings.TrimSpace(field))
	if field == "" {
		return nil, false, fmt.Errorf("empty field")
	}
	wildcard := field == "*"
	set := make(map[int]bool)
	for _, part := range strings.Split(field, ",") {
		step := 1
		if i := strings.IndexByte(part, '/'); i >= 0 {
			raw := part[i+1:]
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				return nil, false, fmt.Errorf("invalid step %q", raw)
			}
			step = n
			part = part[:i]
		}
		lo, hi := min, max
		switch {
		case part == "*":
			// keep full range
		case strings.Contains(part, "-"):
			bounds := strings.SplitN(part, "-", 2)
			a, errA := fieldValue(bounds[0], names)
			b, errB := fieldValue(bounds[1], names)
			if errA != nil || errB != nil {
				return nil, false, fmt.Errorf("invalid range %q", part)
			}
			lo, hi = a, b
		default:
			v, err := fieldValue(part, names)
			if err != nil {
				return nil, false, err
			}
			lo, hi = v, v
		}
		if lo < min || hi > max || lo > hi {
			return nil, false, fmt.Errorf("value out of range in %q", part)
		}
		for v := lo; v <= hi; v += step {
			set[v] = true
		}
	}
	return set, wildcard, nil
}

func fieldValue(s string, names map[string]int) (int, error) {
	s = strings.TrimSpace(s)
	if names != nil {
		if v, ok := names[s]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", s)
	}
	return v, nil
}

// nextCron returns the first instant strictly after from that matches the
// expression, in UTC. It searches minutes for 5-field expressions and seconds
// for 6/7-field expressions, bounded so a never-matching expression fails
// instead of looping forever.
func nextCron(c *cronSpec, from time.Time) (time.Time, error) {
	from = from.UTC()
	if !c.hasSeconds {
		t := from.Truncate(time.Minute).Add(time.Minute)
		limit := t.AddDate(5, 0, 0)
		for ; t.Before(limit); t = t.Add(time.Minute) {
			if c.matches(t) {
				return t, nil
			}
		}
		return time.Time{}, fmt.Errorf("cron expression has no match within 5 years")
	}
	t := from.Truncate(time.Second).Add(time.Second)
	limit := t.AddDate(1, 0, 0)
	for ; t.Before(limit); t = t.Add(time.Second) {
		if c.matches(t) {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cron expression has no match within 1 year")
}

func (c *cronSpec) matches(t time.Time) bool {
	if !c.seconds[t.Second()] || !c.minutes[t.Minute()] || !c.hours[t.Hour()] || !c.months[int(t.Month())] {
		return false
	}
	domOK := c.dom[t.Day()]
	dowOK := c.dow[int(t.Weekday())]
	// POSIX: when both day fields are restricted, either may match.
	if !c.domWild && !c.dowWild {
		return domOK || dowOK
	}
	return domOK && dowOK
}

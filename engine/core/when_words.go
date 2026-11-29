package mywant

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// When words: a datetime parameter said the way a person says it —
// 「明日」「土曜の朝」「明日 9時半」「12/3 18:00」 — read into the instant it
// names (RFC3339, the datetime subType).
//
// By a fixed dictionary, not by a model: the words a day and a time of day are
// said in are few and known, and arithmetic on them (which day 「土曜」 is from
// today) is not a language model's to do. A word not in it is not guessed at:
// the reading fails, and the value is refused where it came in.
//
// A day said without a time is its middle (12:00); a time said without a day
// is the next time that clock comes round (see nextOccurrenceOf).

// PersonNow is now where the person is: MYWANT_TIMEZONE (an IANA name — a
// server on Fly runs in UTC) else the server's own.
func PersonNow() time.Time {
	now := time.Now()
	if tz := strings.TrimSpace(os.Getenv("MYWANT_TIMEZONE")); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return now.In(loc)
		}
	}
	return now
}

// IsDatetimeValue is whether s is already a datetime (RFC3339).
func IsDatetimeValue(s string) bool {
	_, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	return err == nil
}

// The days said by name, as days from today.
var whenDayWords = []struct {
	word string
	days int
}{
	// Longest first: 明々後日 before 明後日 before 明日.
	{"明々後日", 3}, {"明明後日", 3}, {"しあさって", 3},
	{"明後日", 2}, {"あさって", 2},
	{"明日", 1}, {"あした", 1}, {"あす", 1},
	{"今日", 0}, {"きょう", 0}, {"本日", 0},
}

// The parts of a day, as the hour they stand for when no clock time is said;
// pm: a clock time said with them is after noon (夜 9時 is 21:00).
var whenPartWords = []struct {
	word string
	hour int
	pm   bool
}{
	{"今夜", 21, true}, {"今晩", 21, true},
	{"夕方", 17, true}, {"正午", 12, false}, {"午前", 9, false}, {"午後", 15, true},
	{"朝", 9, false}, {"昼", 12, false}, {"夜", 21, true}, {"晩", 21, true},
}

var whenWeekdays = map[string]time.Weekday{
	"日": time.Sunday, "月": time.Monday, "火": time.Tuesday, "水": time.Wednesday,
	"木": time.Thursday, "金": time.Friday, "土": time.Saturday,
}

var (
	whenISO       = regexp.MustCompile(`(\d{4})[-/](\d{1,2})[-/](\d{1,2})`)
	whenMonthDay  = regexp.MustCompile(`(\d{1,2})月(\d{1,2})日`)
	whenSlashMD   = regexp.MustCompile(`(^|[^\d:])(\d{1,2})/(\d{1,2})($|[^\d])`)
	whenDaysLater = regexp.MustCompile(`(\d{1,2})日後`)
	whenWeekday   = regexp.MustCompile(`(来週|今週)?の?([日月火水木金土])曜`)
	whenClock     = regexp.MustCompile(`(\d{1,2}):(\d{2})`)
	whenHour      = regexp.MustCompile(`(\d{1,2})時(半|(\d{1,2})分)?`)
)

// ReadWhenWords reads words naming a moment into that moment, `now` being the
// person's now. ok false when nothing in them is a day or a time it knows.
func ReadWhenWords(s string, now time.Time) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	s = toHalfWidthDigits(s)
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	// The day.
	var day time.Time
	hasDay := false
	if m := whenISO.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		day, hasDay = time.Date(y, time.Month(mo), d, 0, 0, 0, 0, loc), true
		s = strings.Replace(s, m[0], " ", 1)
	} else if m := whenMonthDay.FindStringSubmatch(s); m != nil {
		day, hasDay = monthDayAhead(m[1], m[2], today), true
	} else if m := whenSlashMD.FindStringSubmatch(s); m != nil {
		day, hasDay = monthDayAhead(m[2], m[3], today), true
		s = strings.Replace(s, m[2]+"/"+m[3], " ", 1)
	} else if m := whenDaysLater.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		day, hasDay = today.AddDate(0, 0, n), true
	} else if m := whenWeekday.FindStringSubmatch(s); m != nil {
		ahead := (int(whenWeekdays[m[2]]) - int(today.Weekday()) + 7) % 7
		if m[1] == "来週" {
			// Next week's: the one in the week after this (Monday to Sunday).
			mondayNext := today.AddDate(0, 0, (8-int(today.Weekday()))%7)
			if today.Weekday() == time.Monday {
				mondayNext = today.AddDate(0, 0, 7)
			}
			off := (int(whenWeekdays[m[2]]) + 6) % 7 // Monday 0 … Sunday 6
			day = mondayNext.AddDate(0, 0, off)
		} else {
			day = today.AddDate(0, 0, ahead)
		}
		hasDay = true
	} else {
		for _, w := range whenDayWords {
			if strings.Contains(s, w.word) {
				day, hasDay = today.AddDate(0, 0, w.days), true
				break
			}
		}
	}

	// The part of the day.
	partHour, partPM, hasPart := 0, false, false
	for _, p := range whenPartWords {
		if strings.Contains(s, p.word) {
			partHour, partPM, hasPart = p.hour, p.pm, true
			if (p.word == "今夜" || p.word == "今晩") && !hasDay {
				day, hasDay = today, true
			}
			break
		}
	}

	// The clock time.
	h, mi, hasClock := 0, 0, false
	if m := whenClock.FindStringSubmatch(s); m != nil {
		h, _ = strconv.Atoi(m[1])
		mi, _ = strconv.Atoi(m[2])
		hasClock = true
	} else if m := whenHour.FindStringSubmatch(s); m != nil {
		h, _ = strconv.Atoi(m[1])
		switch {
		case m[2] == "半":
			mi = 30
		case m[3] != "":
			mi, _ = strconv.Atoi(m[3])
		}
		hasClock = true
	}
	if hasClock && (h > 24 || mi > 59) {
		return time.Time{}, false
	}
	if hasClock && hasPart && partPM && h < 12 {
		h += 12
	}

	switch {
	case hasDay && hasClock:
		return day.Add(time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute), true
	case hasDay && hasPart:
		return day.Add(time.Duration(partHour) * time.Hour), true
	case hasDay:
		return day.Add(12 * time.Hour), true
	case hasClock || hasPart:
		if !hasClock {
			h = partHour
		}
		at := today.Add(time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute)
		if at.Before(now) {
			at = at.AddDate(0, 0, 1)
		}
		return at, true
	}
	return time.Time{}, false
}

// monthDayAhead is month m, day d, this year — or next, once this year's has
// gone.
func monthDayAhead(m, d string, today time.Time) time.Time {
	mo, _ := strconv.Atoi(m)
	dd, _ := strconv.Atoi(d)
	t := time.Date(today.Year(), time.Month(mo), dd, 0, 0, 0, 0, today.Location())
	if t.Before(today) {
		t = t.AddDate(1, 0, 0)
	}
	return t
}

// toHalfWidthDigits turns ０-９ and ： into their ASCII forms.
func toHalfWidthDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '０' && r <= '９':
			b.WriteRune('0' + (r - '０'))
		case r == '：':
			b.WriteRune(':')
		case r == '／':
			b.WriteRune('/')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

package server

// bed_alarm.go — a bed's alarm clock. A bed set to a time (its parameter
// alarm, "07:00") rings then, once a day, if someone is in it: its timing
// alarm, pushed to the devices though the board is quiet (bed_quiet.go wakes
// for it). Whoever gets out of it near that time — from an hour before to
// three after — has woken: its woke_at and woke_by, read by a character that
// looks after the bed (its capability woke: Secretary comes to say good
// morning, and the morning's news with it).
//
// Looked at every themeTick, with the characters' watch.

import (
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

const (
	bedAlarmParam    = "alarm"
	bedAlarmTiming   = "alarm"
	bedAlarmRangAt   = "alarm_rang_at"
	bedWokeAt        = "woke_at"
	bedWokeBy        = "woke_by"
	bedWakeEarliest  = time.Hour     // got out this long before it rang: woke
	bedWakeLatest    = 3 * time.Hour // and this long after
	bedAlarmRingsFor = 3 * time.Hour // not rung later than this (the server was down)
)

// bedsIn is who was in each bed when last looked at: getting out is told by
// the difference. Nothing at first: a restart wakes nobody.
var bedsIn = struct {
	sync.Mutex
	in map[string][]string
}{in: map[string][]string{}}

// bedAlarmAt is today's time of the alarm ("07:00"); false when none is set.
func bedAlarmAt(alarm string, now time.Time) (time.Time, bool) {
	t, err := time.ParseInLocation("15:04", strings.TrimSpace(alarm), now.Location())
	if err != nil {
		return time.Time{}, false
	}
	y, m, d := now.Date()
	return time.Date(y, m, d, t.Hour(), t.Minute(), 0, 0, now.Location()), true
}

func sameDay(rfc string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, rfc)
	return err == nil && t.In(now.Location()).Format(time.DateOnly) == now.Format(time.DateOnly)
}

// bedAlarmStep is what a bed does now: ring, and who woke ("" none). before
// is who was in it, in who is now; looked is false the first time.
func bedAlarmStep(alarm, rangAt, wokeAt string, before, in []string, looked bool, now time.Time) (ring bool, woke string) {
	at, ok := bedAlarmAt(alarm, now)
	if !ok {
		return false, ""
	}
	ring = len(in) > 0 && !now.Before(at) && now.Sub(at) < bedAlarmRingsFor && !sameDay(rangAt, now)
	if looked && !sameDay(wokeAt, now) && !now.Before(at.Add(-bedWakeEarliest)) && now.Before(at.Add(bedWakeLatest)) {
		for _, id := range before {
			if !containsString(in, id) {
				return ring, id
			}
		}
	}
	return ring, ""
}

// bedAlarms rings the beds whose time it is and notes who woke.
func (s *Server) bedAlarms(now time.Time) {
	if s.globalBuilder == nil {
		return
	}
	bedsIn.Lock()
	defer bedsIn.Unlock()
	for _, w := range s.globalBuilder.GetWants() {
		if w.Metadata.Type != bedType || w.IsArchived() {
			continue
		}
		id := w.Metadata.ID
		in := characterIDsOf(w)
		before, looked := bedsIn.in[id]
		bedsIn.in[id] = append([]string{}, in...)
		alarm := w.GetStringParam(bedAlarmParam, "")
		if alarm == "" {
			continue
		}
		ring, woke := bedAlarmStep(alarm,
			mywant.GetState[string](w, bedAlarmRangAt, ""), mywant.GetState[string](w, bedWokeAt, ""),
			before, in, looked, now)
		if ring {
			w.SetCurrent(bedAlarmRangAt, now.Format(time.RFC3339))
		}
		if woke != "" {
			w.SetCurrent(bedWokeBy, woke)
			w.SetCurrent(bedWokeAt, now.Format(time.RFC3339))
		}
		if ring || woke != "" {
			s.globalBuilder.TriggerSave()
		}
	}
}

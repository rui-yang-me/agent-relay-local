package main

import "time"

// Only the dispatch loop owns traces. Persist a bounded summary with the normal start write.
type scheduleTrace map[string]*waitSample
type waitSample struct {
	at        time.Time
	reason    string
	durations map[string]time.Duration
	changes   []capacityChange
}
type capacityChange struct {
	At    time.Time `json:"at"`
	From  int       `json:"from"`
	To    int       `json:"to"`
	Cause string    `json:"cause"`
}

func (s *scheduleTrace) begin(now time.Time, jobs []Job) {
	if len(*s) == 0 {
		return
	}
	live := map[string]bool{}
	for _, j := range jobs {
		if j.State == queueStateQueued && !j.Cancel {
			live[j.ID] = true
		}
	}
	for id := range *s {
		if !live[id] {
			delete(*s, id)
		}
	}
}
func (s *scheduleTrace) entry(id string) *waitSample {
	if *s == nil {
		*s = scheduleTrace{}
	}
	v := (*s)[id]
	if v == nil && len(*s) < 4096 {
		v = &waitSample{durations: map[string]time.Duration{}}
		(*s)[id] = v
	}
	return v
}
func (s *scheduleTrace) mark(id, why string, now time.Time) {
	v := s.entry(id)
	if v == nil || now.Before(v.at) || v.reason == why {
		return
	}
	if v.reason != "" {
		v.durations[v.reason] += now.Sub(v.at)
	}
	v.at, v.reason = now, why
}
func (s *scheduleTrace) capacity(id string, n int, cause string, now time.Time) {
	v := s.entry(id)
	if v == nil {
		return
	}
	prev := 0
	if l := len(v.changes); l > 0 {
		last := v.changes[l-1]
		prev = last.To
		if prev == n && last.Cause == cause {
			return
		}
		if l >= 8 {
			copy(v.changes, v.changes[1:])
			v.changes = v.changes[:7]
		}
	}
	v.changes = append(v.changes, capacityChange{now, prev, n, cause})
}
func (s *scheduleTrace) finish(j *Job, now time.Time) {
	if (*s)[j.ID] == nil {
		return
	}
	s.mark(j.ID, "", now)
	v := (*s)[j.ID]
	delete(*s, j.ID)
	j.Capacity = v.changes
	j.WaitMS = nil
	for r, d := range v.durations {
		if d.Milliseconds() > 0 {
			if j.WaitMS == nil {
				j.WaitMS = map[string]int64{}
			}
			j.WaitMS[r] = d.Milliseconds()
		}
	}
}

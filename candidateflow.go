package main

import "time"

func addTimes(j *Job, delta map[string]int64) {
	if j.Stages == nil {
		j.Stages = map[string]int64{}
	}
	for k, v := range delta {
		j.Stages[k] += v
	}
}

// One worker owns one agy identity. A demo never consumes a recovery probe.
func (s *scheduler) gate(channel string) *outageGate {
	if channel == "" {
		channel = "auto"
	}
	if s.gates == nil {
		s.gates = map[string]*outageGate{}
	}
	if s.gates[channel] == nil {
		s.gates[channel] = new(outageGate)
	}
	return s.gates[channel]
}
func (s *scheduler) beginGate(j Job, now time.Time) {
	r := dispatchRequest(j)
	if !r.Demo {
		for _, k := range gateKeys(r) {
			s.gate(k).start(j.ID, now)
		}
	}
}
func (s *scheduler) cooling(now time.Time) bool {
	for _, g := range s.gates {
		if !g.allow(now) {
			return true
		}
	}
	return false
}

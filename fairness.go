package main

import "time"

func agedCapacity(j Job, now time.Time, running int, base int, performanceAllowed bool, rem float64) int {
	if !performanceAllowed || running <= 0 || j.Created.IsZero() || now.Sub(j.Created) <= 60*time.Second {
		return base
	}
	return max(base, min(6, quotaCap(rem)))
}

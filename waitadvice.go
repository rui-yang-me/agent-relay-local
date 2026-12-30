package main

import (
	"strings"
	"time"
)

const (
	waitQueueDelayMS       int64 = 60_000
	waitPreflightDelayMS   int64 = 30_000
	waitSetupDelayMS       int64 = 30_000
	waitFirstOutputDelayMS int64 = 120_000
)

func waitAdvice(j Job, now time.Time) string {
	if j.Cancel || j.Mail.Paused {
		return ""
	}
	state := strings.TrimSpace(j.State)
	if state != queueStateQueued && state != queueStateRunning {
		return ""
	}
	if strings.TrimSpace(j.Phase) == "paused" {
		return ""
	}
	p := jobProgress(j, now)
	switch state {
	case queueStateQueued:
		if p.PhaseMS > waitQueueDelayMS {
			return "queue_delay"
		}
	case queueStateRunning:
		switch p.Phase {
		case "models", "quota":
			if p.PhaseMS > waitPreflightDelayMS {
				return "preflight_delay"
			}
		case "acp_setup":
			if p.PhaseMS > waitSetupDelayMS {
				return "setup_delay"
			}
		case "acp_prompt":
			if strings.TrimSpace(j.Output) == "" && p.PhaseMS > waitFirstOutputDelayMS {
				return "first_output_delay"
			}
		case "acp_quiet":
			return "quiet"
		}
	}
	return ""
}

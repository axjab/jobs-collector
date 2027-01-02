package doctor

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"jobscollector/internal/state"
)

func (c *checker) deliveryChecks(context.Context) []Check {
	checks := []Check{c.stateFile(), c.outbox()}
	if argv := c.cfg.Delivery.Hook.Cmd; len(argv) > 0 {
		command := argv[0]
		// The hook runs in state_dir, so a relative path resolves from there.
		if !filepath.IsAbs(command) && strings.ContainsRune(command, filepath.Separator) {
			if stateDir, err := filepath.Abs(c.cfg.Paths.StateDir); err == nil {
				command = filepath.Join(stateDir, command)
			}
		}
		checks = append(checks, commandCheck("hook", "Hook", command))
	}
	if argv := c.cfg.Notifications.AlertCmd; len(argv) > 0 {
		checks = append(checks, commandCheck("alert_cmd", "Alert", argv[0]))
	}
	return checks
}

func commandCheck(name, label, command string) Check {
	path, err := exec.LookPath(command)
	if err != nil {
		return Check{Name: name, Label: label, Status: Fail, Message: err.Error(), Advice: "Install it or correct the command in the config."}
	}
	return Check{Name: name, Label: label, Status: OK, Message: path}
}

func (c *checker) stateFile() Check {
	check := Check{Name: "state", Label: "State", Status: OK}
	switch {
	case c.stateErr != nil:
		check.Status = Fail
		check.Message = c.stateErr.Error()
		check.Advice = "Restore state.json from a backup. The daemon will not start with it."
		return check
	case !c.exists && !c.daemonUp():
		check.Status = Info
		check.Message = "no state yet"
		return check
	}
	check.Message = fmt.Sprintf("%d seen · %d pending", len(c.st.Seen), len(c.st.PendingDelivery))
	var waiting []string
	for _, sc := range c.cfg.Sources {
		if !c.st.Meta.Providers[sc.ID].BackfillDone {
			waiting = append(waiting, sc.ID)
		}
	}
	if len(waiting) > 0 {
		slices.Sort(waiting)
		check.Status = Warn
		check.Message += " · first full pass pending: " + strings.Join(waiting, ", ")
		check.Advice = "New postings count only after the first full pass of a source."
	}
	return check
}

func (c *checker) outbox() Check {
	check := Check{Name: "outbox", Label: "Outbox", Status: Info, Message: "not checked"}
	if c.stateErr != nil {
		return check
	}
	sink := state.SinkSpool
	if c.cfg.Delivery.Mode == "nats" {
		sink = state.SinkNATS
	}
	var size int64
	var otherSink string
	var mismatched, retrying int
	for _, p := range c.st.PendingDelivery {
		size += int64(len(p.Event))
		if p.Sink != sink {
			otherSink = p.Sink
			mismatched++
		}
		if p.Attempts > 0 {
			retrying++
		}
	}
	count := len(c.st.PendingDelivery)
	maxEvents, maxBytes := c.cfg.Delivery.Outbox.MaxEvents, c.cfg.Delivery.Outbox.MaxBytes
	usage := fmt.Sprintf("%d of %d events, %s of %s", count, maxEvents, formatBytes(size), formatBytes(maxBytes))
	switch {
	case count >= maxEvents || size >= maxBytes:
		check.Status, check.Message = Fail, "full: "+usage
		check.Advice = "Discovery is paused. Fix the delivery target; the queue then drains by itself."
	case mismatched > 0:
		check.Status, check.Message = Warn, fmt.Sprintf("%d pending for %s", mismatched, otherSink)
		check.Advice = "These will be marked failed. Switch delivery.mode back to deliver them first."
	case retrying > 0:
		check.Status, check.Message = Warn, fmt.Sprintf("%d retrying", retrying)
		check.Advice = "The delivery target is rejecting events. Check the logs."
	// Divide the cap rather than multiply the usage, which could overflow.
	case count >= maxEvents-maxEvents/5 || size >= maxBytes-maxBytes/5:
		check.Status, check.Message = Warn, usage
		check.Advice = "Discovery pauses when the outbox is full."
	case count == 0:
		check.Status, check.Message = OK, "empty"
	default:
		check.Status, check.Message = OK, fmt.Sprintf("%d pending", count)
	}
	return check
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"jobscollector/internal/state"
)

const (
	healthTimeout    = 3 * time.Second
	minStallAge      = 15 * time.Minute
	stallFastPeriods = 10
)

func (c *checker) daemonChecks(ctx context.Context) []Check {
	return []Check{c.process(), c.health(ctx), c.activity()}
}

// startedAt is when the lock holder started, zero when unknown.
func (c *checker) startedAt() time.Time {
	if c.lock.Info == nil {
		return time.Time{}
	}
	started, err := time.Parse(time.RFC3339Nano, c.lock.Info.StartedAt)
	if err != nil {
		return time.Time{}
	}
	return started
}

func (c *checker) process() Check {
	check := Check{Name: "daemon", Label: "Process", Status: Fail}
	info := c.lock.Info
	switch {
	case c.lockErr != nil:
		check.Message = c.lockErr.Error()
		check.Advice = "Run doctor as the user that owns the daemon."
	case c.lock.Held && info == nil:
		check.Status = Warn
		check.Message = "running, PID not recorded"
		check.Advice = "It was started by an older version. Restart it."
	case c.lock.Held && info.Mode != state.ModeDaemon:
		check.Message = fmt.Sprintf("not running; a one-shot run (pid %d) holds the lock", info.PID)
		check.Advice = "Wait for it to finish, then run: jobs-collector run -d" + c.opts.CommandSuffix
	case !c.lock.Held:
		check.Message = "not running"
		if info != nil {
			check.Message += fmt.Sprintf("; pid %d exited without a clean shutdown", info.PID)
		}
		check.Advice = "Start it: jobs-collector run -d" + c.opts.CommandSuffix
	default:
		started := c.startedAt()
		changed, err := os.Stat(c.opts.ConfigPath)
		if err == nil && !started.IsZero() && changed.ModTime().Truncate(time.Millisecond).After(started) {
			check.Status = Warn
			check.Message = "running, but the config changed since it started"
			check.Advice = "Restart the daemon to apply it."
			break
		}
		check.Status = OK
		where := "foreground"
		if info.LogPath != "" {
			where = "background"
		}
		check.Message = fmt.Sprintf("running in %s · pid %d", where, info.PID)
		if !started.IsZero() {
			layout := "2006-01-02 15:04"
			if started.Local().Format(time.DateOnly) == c.opts.Now().Local().Format(time.DateOnly) {
				layout = "15:04"
			}
			check.Message += " · since " + started.Local().Format(layout)
		}
		if info.LogPath != "" {
			check.Message += " · log " + info.LogPath
		}
	}
	return check
}

func (c *checker) health(ctx context.Context) Check {
	check := Check{Name: "health", Label: "Health", Status: Info}
	switch {
	case !c.daemonUp() || c.lock.Info == nil:
		check.Message = "not checked"
		return check
	case c.lock.Info.HealthAddr == "":
		check.Message = "endpoint disabled"
		return check
	}
	fail := func(message string) Check {
		check.Status = Fail
		check.Message = message
		check.Advice = "The daemon holds its lock but does not answer. Check the logs."
		return check
	}

	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.lock.Info.HealthAddr+"/health", nil)
	if err != nil {
		return fail(err.Error())
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return fail(err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
		return fail("health endpoint returned " + resp.Status)
	}
	var body struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return fail("unreadable health response: " + err.Error())
	}
	switch body.Status {
	case "ok":
		check.Status, check.Message = OK, "ok"
	case "starting":
		check.Status, check.Message = Warn, "starting"
		check.Advice = "The first cycle has not finished. Run doctor again in a few minutes."
	case "stale":
		check.Status, check.Message = Warn, "stale"
		check.Advice = "Normal during a long full pass. Check the logs if it stays."
	case "degraded":
		check.Status, check.Message = Fail, "degraded: "+body.Reason
		check.Advice = "See the Delivery and Network cards."
	default:
		return fail(fmt.Sprintf("unknown health status %q", body.Status))
	}
	return check
}

// activity detects a daemon that stopped saving progress.
func (c *checker) activity() Check {
	check := Check{Name: "activity", Label: "Activity", Status: Info, Message: "not checked"}
	if !c.daemonUp() {
		return check
	}
	last := c.startedAt()
	if c.modTime.After(last) {
		last = c.modTime
	}
	if last.IsZero() {
		return check
	}
	age := max(c.opts.Now().Sub(last), 0).Round(time.Second)
	limit := max(minStallAge, stallFastPeriods*time.Duration(c.cfg.Polling.FastIntervalSeconds)*time.Second)
	if age > limit {
		check.Status = Fail
		check.Message = fmt.Sprintf("no progress for %s", age)
		check.Advice = "Check the logs, then restart the daemon."
		return check
	}
	check.Status = OK
	check.Message = fmt.Sprintf("last progress %s ago", age)
	return check
}

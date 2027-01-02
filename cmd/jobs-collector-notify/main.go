package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/notify"
)

var notificationTypes = []string{
	"event_emitted",
	"event_emitted-degraded",
	"anomaly",
	"nats_unavailable",
	"nats_connected",
	"outbox_full",
	"delivery_expired",
	"delivery_sink_mismatch",
	"event_file_missing",
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jobs-collector-notify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, rawURL, msgType string
	var listTypes bool
	fs.StringVar(&configPath, "config", "", "path to YAML or JSON config file")
	fs.StringVar(&rawURL, "url", "", "ntfy topic URL (overrides config/default)")
	fs.StringVar(&msgType, "type", "event_emitted", "notification type to send (use --list to see all)")
	fs.BoolVar(&listTypes, "list", false, "list supported notification types and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: jobs-collector-notify [--config <path>] [--url <ntfy-url>] [--type <type>] [--list] [config]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if listTypes {
		for _, typ := range notificationTypes {
			fmt.Fprintln(stdout, typ)
		}
		return 0
	}
	if fs.NArg() > 0 {
		if configPath != "" || rawURL != "" || fs.NArg() > 1 {
			fmt.Fprintln(stderr, "jobs-collector-notify: unexpected argument")
			fs.Usage()
			return 2
		}
		configPath = fs.Arg(0)
	}

	msg, err := notificationMessage(msgType, time.Now())
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector-notify: %v\n", err)
		fmt.Fprintln(stderr, "use --list to see supported notification types")
		return 2
	}

	type target struct {
		url     string
		timeout time.Duration
	}
	var targets []target
	if rawURL != "" {
		targets = append(targets, target{url: rawURL, timeout: time.Duration(config.DefaultNotificationTimeoutSecs) * time.Second})
	} else if configPath != "" {
		cfg, err := config.Load(configPath)
		if err != nil {
			fmt.Fprintf(stderr, "jobs-collector-notify: %v\n", err)
			return 1
		}
		for _, n := range cfg.Notifications.Channels {
			if n.Type != "ntfy" {
				continue
			}
			timeout := time.Duration(n.TimeoutSeconds) * time.Second
			if timeout <= 0 {
				timeout = time.Duration(config.DefaultNotificationTimeoutSecs) * time.Second
			}
			targets = append(targets, target{url: n.URL, timeout: timeout})
		}
		if len(targets) == 0 {
			fmt.Fprintln(stderr, "jobs-collector-notify: no ntfy notification channel configured")
			return 1
		}
	} else {
		targets = append(targets, target{url: config.DefaultNtfyURL, timeout: time.Duration(config.DefaultNotificationTimeoutSecs) * time.Second})
	}

	for _, t := range targets {
		ch := notify.NewNtfy(t.url, t.timeout)
		if err := ch.Send(context.Background(), msg); err != nil {
			fmt.Fprintf(stderr, "jobs-collector-notify: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "sent %s notification to %s\n", msg.Kind, notify.RedactURL(t.url))
	}
	return 0
}

func notificationMessage(kind string, now time.Time) (notify.Message, error) {
	switch kind {
	case "posting":
		kind = "event_emitted"
	case "posting-degraded", "degraded":
		kind = "event_emitted-degraded"
	}
	switch kind {
	case "event_emitted":
		return notify.PostingMessage(sampleEvent(now)), nil
	case "event_emitted-degraded":
		e := sampleEvent(now)
		e.Job.DescriptionComplete = false
		e.Job.Status = event.StatusUnknown
		e.Job.ClosesOn = nil
		e.Job.Description = nil
		return notify.PostingMessage(e), nil
	case "anomaly":
		fields := map[string]any{
			"kind":           "count_mismatch",
			"source":         "rbc",
			"sitemap_unique": 905,
			"widgets_total":  973,
		}
		return notify.AnomalyMessage("rbc", "count_mismatch",
			"[rbc] unique sitemap reqIds (905) != widgets totalHits (973)", fields), nil
	case "nats_unavailable":
		fields := map[string]any{
			"error": "natsdeliver: connect: nats: no servers available for connection",
		}
		return notify.SignificantMessageForLevel(kind, "jobs-collector NATS unavailable", "error", fields), nil
	case "nats_connected":
		return notify.SignificantMessageForLevel(kind, "jobs-collector NATS connected", "info", map[string]any{"source": "rbc"}), nil
	case "outbox_full":
		fields := map[string]any{
			"pending_events": 1000,
			"pending_bytes":  67108864,
		}
		return notify.SignificantMessageForLevel(kind, "jobs-collector delivery outbox full", "warn", fields), nil
	case "delivery_expired":
		fields := map[string]any{
			"event_id":   "06c407b1-248a-4b34-a01d-81f14f465e3f",
			"posting_id": "rbc:R-0000195394",
			"sink":       "nats",
			"attempts":   19,
			"expires_at": "2026-12-30T17:17:07.144Z",
			"error":      "delivery deadline exceeded",
			"source":     "rbc",
		}
		return notify.SignificantMessageForLevel(kind, "jobs-collector delivery expired", "error", fields), nil
	case "delivery_sink_mismatch":
		fields := map[string]any{
			"event_id":        "06c407b1-248a-4b34-a01d-81f14f465e3f",
			"posting_id":      "rbc:R-0000195394",
			"sink":            "spool",
			"configured_sink": "nats",
			"attempts":        3,
			"error":           "pending delivery sink does not match configured delivery mode",
			"source":          "rbc",
		}
		return notify.SignificantMessageForLevel(kind, "jobs-collector delivery sink mismatch", "error", fields), nil
	case "event_file_missing":
		fields := map[string]any{
			"event_id":   "06c407b1-248a-4b34-a01d-81f14f465e3f",
			"posting_id": "rbc:R-0000195394",
			"sink":       "nats",
			"error":      "daemon: pending event payload unavailable",
		}
		return notify.SignificantMessageForLevel(kind, "jobs-collector event payload unavailable", "error", fields), nil
	default:
		return notify.Message{}, fmt.Errorf("unknown notification type %q", kind)
	}
}

func sampleEvent(now time.Time) event.Event {
	url := "https://jobs.rbc.com/ca/en/job/R-0000195394/Director-Transaction-Services"
	return event.Event{
		EventID: "06c407b1-248a-4b34-a01d-81f14f465e3f",
		Job: event.Job{
			SchemaVersion: event.SchemaVersion,
			ID:            "phenom:jobs.rbc.com:R-0000195394",
			Source: event.Source{
				Provider: "phenom", Board: "jobs.rbc.com",
				PostingID: "R-0000195394", URL: url,
			},
			RequisitionID: new("R-0000195394"),
			URL:           url,
			Title:         "Director, Transaction Services",
			Company:       event.Company{Name: new("RBC"), Domain: new("rbc.com")},
			Locations: []event.Location{{
				Text:    "TORONTO, Ontario, Canada",
				City:    new("Toronto"),
				Region:  new("ON"),
				Country: new("CA"),
			}},
			PostedOn:            new("2026-12-01"),
			ClosesOn:            new("2027-01-31"),
			DescriptionComplete: true,
			Status:              event.StatusOpen,
			ObservedAt:          now.UTC().Format("2006-01-02T15:04:05.000Z"),
		},
	}
}

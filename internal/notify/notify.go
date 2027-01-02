// Package notify implements best-effort notification channels. Only ntfy is
// implemented in this iteration; future channels (terminal, hook, webhook,
// SMTP) implement Channel and can be added behind config without changing the
// daemon's event/delivery state machine.
package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jobscollector/internal/event"
)

// Message is the channel-neutral notification description.
type Message struct {
	Kind     string
	Title    string
	Body     string
	Tags     []string
	Priority int // ntfy priority: 1 min .. 5 max; 3 default
	Click    string
}

// Channel sends one notification. Implementations must be safe for concurrent
// use if handed to a Dispatcher.
type Channel interface {
	Name() string
	Send(ctx context.Context, msg Message) error
}

// Ntfy sends notifications to an ntfy topic URL using the plain-text publish
// protocol: POST <topic URL> with Title/Priority/Tags/Click headers and body.
type Ntfy struct {
	URL     string
	Timeout time.Duration
	Client  *http.Client
}

// NewNtfy creates an ntfy channel. timeout <= 0 disables the per-send timeout
// (the caller's context still controls cancellation).
func NewNtfy(rawURL string, timeout time.Duration) *Ntfy {
	return &Ntfy{URL: rawURL, Timeout: timeout}
}

func (n *Ntfy) Name() string { return "ntfy" }

func (n *Ntfy) Send(ctx context.Context, msg Message) error {
	if n == nil || strings.TrimSpace(n.URL) == "" {
		return errors.New("notify: empty ntfy URL")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if n.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, n.Timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, strings.NewReader(msg.Body))
	if err != nil {
		return fmt.Errorf("notify: ntfy request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if title := headerValue(msg.Title, 250); title != "" {
		req.Header.Set("Title", title)
	}
	if msg.Priority >= 1 && msg.Priority <= 5 {
		req.Header.Set("Priority", strconv.Itoa(msg.Priority))
	}
	if tags := sanitizeTags(msg.Tags); len(tags) > 0 {
		req.Header.Set("Tags", strings.Join(tags, ","))
	}
	if click := safeClick(msg.Click); click != "" {
		req.Header.Set("Click", click)
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: n.Timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("notify: ntfy send timed out after %s", n.Timeout)
		}
		return fmt.Errorf("notify: ntfy send: %s", redactSendError(err.Error(), n.URL))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail := strings.TrimSpace(string(body))
		if len(detail) > 300 {
			detail = detail[:300]
		}
		if detail != "" {
			return fmt.Errorf("notify: ntfy HTTP %d: %s", resp.StatusCode, detail)
		}
		return fmt.Errorf("notify: ntfy HTTP %d", resp.StatusCode)
	}
	return nil
}

// PostingMessage formats a new-posting change exactly as it is sent to users.
func PostingMessage(e event.Event) Message {
	p := e.Job
	title := "New job posting"
	if plainString(p.Title) != "" {
		title = "New job: " + plainString(p.Title)
		if c := plain(p.Company.Name); c != "" {
			title += " at " + c
		}
	} else if c := plain(p.Company.Name); c != "" {
		title = "New job posting at " + c
	}
	var b strings.Builder
	if c := plain(p.Company.Name); c != "" {
		fmt.Fprintf(&b, "Company: %s\n", c)
	}
	if t := plainString(p.Title); t != "" {
		fmt.Fprintf(&b, "Title: %s\n", t)
	}
	if locs := LocationLabels(p.Locations); locs != "" {
		fmt.Fprintf(&b, "Location: %s\n", locs)
	}
	if p.WorkMode != nil && plain(p.WorkMode) != "" {
		fmt.Fprintf(&b, "Work mode: %s\n", plain(p.WorkMode))
	}
	if p.PostedOn != nil && plain(p.PostedOn) != "" {
		fmt.Fprintf(&b, "Posted: %s\n", plain(p.PostedOn))
	}
	if p.ClosesOn != nil && plain(p.ClosesOn) != "" {
		fmt.Fprintf(&b, "Closes: %s\n", plain(p.ClosesOn))
	}
	if u := safeClick(p.URL); u != "" {
		fmt.Fprintf(&b, "URL: %s\n", u)
	}
	fmt.Fprintf(&b, "Posting ID: %s\n", plainString(p.ID))
	fmt.Fprintf(&b, "Event ID: %s\n", plainString(e.EventID))
	degraded := p.Status == event.StatusUnknown
	if degraded {
		b.WriteString("Detail: unavailable (fallback fields)\n")
	} else {
		b.WriteString("Detail: complete\n")
	}
	tags := []string{"briefcase"}
	if degraded {
		tags = append(tags, "warning")
	}
	return Message{
		Kind:     "event_emitted",
		Title:    title,
		Body:     strings.TrimRight(b.String(), "\n"),
		Tags:     tags,
		Priority: 3,
		Click:    safeClick(p.URL),
	}
}

// AnomalyMessage formats a provider anomaly notification.
func AnomalyMessage(sourceID, kind, message string, fields map[string]any) Message {
	title := "jobs-collector anomaly"
	if sourceID != "" {
		title += " [" + plainString(sourceID) + "]"
	}
	if kind != "" {
		title += ": " + plainString(kind)
	}
	body := plainString(message)
	if kv := FieldsBody(fields); kv != "" {
		body += "\n" + kv
	}
	return Message{
		Kind:     "anomaly",
		Title:    title,
		Body:     body,
		Tags:     []string{"warning"},
		Priority: 4,
	}
}

// AnomalyItem is one anomaly entry inside a pass digest.
type AnomalyItem struct {
	Kind    string
	Message string
	Fields  map[string]any
}

// AnomalyDigestMessage formats all unsuppressed anomalies from one daemon pass
// as a single notification. A single anomaly keeps the existing per-anomaly
// title and body shape.
func AnomalyDigestMessage(sourceID string, items []AnomalyItem) Message {
	if len(items) == 0 {
		return Message{Kind: "anomaly"}
	}
	if len(items) == 1 {
		it := items[0]
		return AnomalyMessage(sourceID, it.Kind, it.Message, it.Fields)
	}
	titleKind := fmt.Sprintf("%d anomalies", len(items))
	if items[0].Kind != "" {
		sameKind := true
		for _, it := range items[1:] {
			if it.Kind != items[0].Kind {
				sameKind = false
				break
			}
		}
		if sameKind {
			titleKind = fmt.Sprintf("%s (%d)", plainString(items[0].Kind), len(items))
		}
	}
	title := "jobs-collector anomaly"
	if sourceID != "" {
		title += " [" + plainString(sourceID) + "]"
	}
	title += ": " + titleKind
	var body strings.Builder
	for i, it := range items {
		if i > 0 {
			body.WriteString("\n\n")
		}
		body.WriteString(plainString(it.Message))
		if kv := FieldsBody(it.Fields); kv != "" {
			body.WriteString("\n")
			body.WriteString(kv)
		}
	}
	return Message{
		Kind:     "anomaly",
		Title:    title,
		Body:     plainBody(body.String()),
		Tags:     []string{"warning"},
		Priority: 4,
	}
}

// SignificantMessage formats a daemon lifecycle/failure notification.
func SignificantMessage(kind, title, body string, priority int, tags ...string) Message {
	if priority < 1 || priority > 5 {
		priority = 3
	}
	return Message{
		Kind:     kind,
		Title:    title,
		Body:     plainBody(body),
		Tags:     tags,
		Priority: priority,
	}
}

// SignificantMessageForLevel formats a significant notification using the
// daemon's level-to-priority/tag mapping.
func SignificantMessageForLevel(kind, title, level string, fields map[string]any) Message {
	priority := 3
	tags := []string{"information"}
	if level == "error" {
		priority = 4
		tags = []string{"rotating_light"}
	} else if level == "warn" {
		priority = 4
		tags = []string{"warning"}
	}
	body := FieldsBody(fields)
	if body == "" {
		body = kind
	}
	return SignificantMessage(kind, title, body, priority, tags...)
}

// FieldsBody renders scalar fields as sorted key=value lines for notification
// bodies. It intentionally omits maps/slices and caps each value.
func FieldsBody(fields map[string]any) string {
	if len(fields) == 0 {
		return ""
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		v := fields[k]
		if v == nil {
			continue
		}
		var s string
		switch x := v.(type) {
		case string:
			s = plainString(x)
		case fmt.Stringer:
			s = plainString(x.String())
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, bool, float32, float64:
			s = fmt.Sprint(x)
		default:
			continue
		}
		if s == "" {
			continue
		}
		if len(s) > 500 {
			s = s[:500]
		}
		fmt.Fprintf(&b, "%s=%s\n", k, s)
	}
	return strings.TrimRight(b.String(), "\n")
}

// LocationLabels joins non-empty structured labels for display.
func LocationLabels(locs []event.Location) string {
	parts := make([]string, 0, len(locs))
	for _, loc := range locs {
		label := plainString(loc.Text)
		if label == "" && loc.City != nil {
			label = plain(loc.City)
		}
		if label != "" {
			parts = append(parts, label)
		}
	}
	return strings.Join(parts, "; ")
}

// Dispatcher serializes best-effort notification sends on a bounded queue.
type Dispatcher struct {
	channels []Channel
	queue    chan Message
	timeout  time.Duration
	onError  func(channel string, msg Message, err error)
	onDrop   func(msg Message)
	done     chan struct{}
}

// NewDispatcher starts a worker sending queued messages to each channel in
// order. Queue capacity <=0 uses 128. onError/onDrop may be nil.
func NewDispatcher(channels []Channel, timeout time.Duration, queueSize int, onError func(string, Message, error), onDrop func(Message)) *Dispatcher {
	if queueSize <= 0 {
		queueSize = 128
	}
	d := &Dispatcher{
		channels: append([]Channel(nil), channels...),
		queue:    make(chan Message, queueSize),
		timeout:  timeout,
		onError:  onError,
		onDrop:   onDrop,
		done:     make(chan struct{}),
	}
	go d.worker()
	return d
}

func (d *Dispatcher) worker() {
	defer close(d.done)
	for msg := range d.queue {
		for _, ch := range d.channels {
			ctx := context.Background()
			var cancel context.CancelFunc
			if d.timeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, d.timeout)
			}
			err := ch.Send(ctx, msg)
			if cancel != nil {
				cancel()
			}
			if err != nil && d.onError != nil {
				d.onError(ch.Name(), msg, err)
			}
		}
	}
}

// Notify enqueues a message without blocking. Returns false if the queue is
// full; the caller may log the drop through onDrop.
func (d *Dispatcher) Notify(msg Message) bool {
	if d == nil {
		return false
	}
	select {
	case d.queue <- msg:
		return true
	default:
		if d.onDrop != nil {
			d.onDrop(msg)
		}
		return false
	}
}

// Close drains queued notifications and stops the worker.
func (d *Dispatcher) Close() {
	if d == nil {
		return
	}
	close(d.queue)
	<-d.done
}

func plain(s *string) string {
	if s == nil {
		return ""
	}
	return plainString(*s)
}

func plainString(s string) string {
	return strings.TrimSpace(strings.Map(cleanRune, s))
}

func cleanRune(r rune) rune {
	if r == '\n' || r == '\r' || r == '\t' {
		return ' '
	}
	if r < 0x20 || r == 0x7f {
		return -1
	}
	return r
}

func plainBody(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' {
			return -1
		}
		if r < 0x20 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s))
}

func headerValue(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' || r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s))
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		s = string(r[:maxRunes-1]) + "…"
	}
	return s
}

func sanitizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(strings.Map(func(r rune) rune {
			if r == ',' || r == ' ' || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, tag))
		if tag != "" {
			out = append(out, tag)
		}
	}
	return out
}

func safeClick(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\r\n\t") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return raw
}

// RedactURL removes credentials from a URL for safe error/log output.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid URL)"
	}
	u.User = nil
	return u.String()
}

func redactSendError(msg, rawURL string) string {
	if rawURL == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, rawURL, RedactURL(rawURL))
	if u, err := url.Parse(rawURL); err == nil && u.User != nil {
		msg = strings.ReplaceAll(msg, u.User.String(), "***")
	}
	return msg
}

package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jobscollector/internal/event"
)

func TestNtfySendRealRequestShape(t *testing.T) {
	var got struct {
		method  string
		path    string
		headers http.Header
		body    string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.headers = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		got.body = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ch := NewNtfy(srv.URL+"/jobs-collector-test", 2*time.Second)
	msg := Message{
		Kind:     "event_emitted",
		Title:    "New job: Director at RBC",
		Body:     "Company: RBC\nTitle: Director",
		Tags:     []string{"briefcase", "warning"},
		Priority: 4,
		Click:    "https://jobs.rbc.com/ca/en/job/R-1/Role",
	}
	if err := ch.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got.method != http.MethodPost || got.path != "/jobs-collector-test" {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	if got.headers.Get("Title") != msg.Title ||
		got.headers.Get("Priority") != "4" ||
		got.headers.Get("Tags") != "briefcase,warning" ||
		got.headers.Get("Click") != msg.Click ||
		!strings.HasPrefix(got.headers.Get("Content-Type"), "text/plain") {
		t.Fatalf("headers = %#v", got.headers)
	}
	if got.body != msg.Body {
		t.Fatalf("body = %q, want %q", got.body, msg.Body)
	}
}

func TestNtfySendErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "topic unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ch := NewNtfy(srv.URL+"/topic", time.Second)
	err := ch.Send(context.Background(), Message{Title: "x", Body: "y"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") || !strings.Contains(err.Error(), "topic unavailable") {
		t.Fatalf("error = %v", err)
	}
	if err := (&Ntfy{}).Send(context.Background(), Message{}); err == nil {
		t.Fatal("empty URL should error")
	}
}

func TestNtfyHeaderSanitization(t *testing.T) {
	var headers http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
	}))
	defer srv.Close()
	ch := NewNtfy(srv.URL, time.Second)
	if err := ch.Send(context.Background(), Message{
		Title: "line one\r\nline two",
		Tags:  []string{"bad tag", "ok", "x\ny"},
		Click: "javascript:alert(1)",
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(headers.Get("Title"), "\n") || strings.Contains(headers.Get("Title"), "\r") {
		t.Fatalf("unsafe title header: %q", headers.Get("Title"))
	}
	if headers.Get("Tags") != "badtag,ok,xy" {
		t.Fatalf("tags = %q", headers.Get("Tags"))
	}
	if headers.Get("Click") != "" {
		t.Fatalf("unsafe click = %q", headers.Get("Click"))
	}
}

func TestPostingMessage(t *testing.T) {
	title := "Director, Transaction Services"
	company := "RBC"
	label := "TORONTO, Ontario, Canada"
	city := "Toronto"
	posted := "2026-12-01T00:00:00Z"
	url := "https://jobs.rbc.com/ca/en/job/R-0000195394/Role"
	e := event.Event{
		EventID:    "06c407b1-248a-4b34-a01d-81f14f465e3f",
		DetectedAt: "2026-12-30T17:17:07.144Z",
		Source:     "rbc",
		Posting: event.Posting{
			ID:             "rbc:R-0000195394",
			URL:            url,
			Company:        &company,
			Title:          &title,
			Locations:      []event.Location{{Label: &label, City: &city}},
			PostedAt:       &posted,
			Extra:          map[string]any{},
			DetailComplete: true,
		},
	}
	msg := PostingMessage(e)
	if msg.Kind != "event_emitted" || msg.Title != "New job: Director, Transaction Services at RBC" {
		t.Fatalf("message = %+v", msg)
	}
	for _, want := range []string{
		"Company: RBC",
		"Title: Director, Transaction Services",
		"Location: TORONTO, Ontario, Canada",
		"Posted: 2026-12-01T00:00:00Z",
		"URL: " + url,
		"Posting ID: rbc:R-0000195394",
		"Event ID: 06c407b1-248a-4b34-a01d-81f14f465e3f",
		"Detail: complete",
	} {
		if !strings.Contains(msg.Body, want) {
			t.Fatalf("body missing %q:\n%s", want, msg.Body)
		}
	}
	if strings.Contains(msg.Body, "description") {
		t.Fatalf("notification body must not include description text: %s", msg.Body)
	}
	if msg.Click != url || msg.Priority != 3 || len(msg.Tags) == 0 || msg.Tags[0] != "briefcase" {
		t.Fatalf("message metadata = %+v", msg)
	}

	degraded := e
	degraded.Posting.DetailComplete = false
	degraded.Posting.ClosesAt = nil
	dmsg := PostingMessage(degraded)
	if !strings.Contains(dmsg.Body, "Detail: unavailable") || !strings.Contains(strings.Join(dmsg.Tags, ","), "warning") {
		t.Fatalf("degraded message = %+v", dmsg)
	}
}

func TestAnomalyMessageAndFields(t *testing.T) {
	msg := AnomalyMessage("rbc", "count_mismatch", "[rbc] unique sitemap reqIds (1) != widgets totalHits (2)", map[string]any{
		"sitemap_unique": 1,
		"widgets_total":  2,
		"source":         "rbc",
		"kind":           "count_mismatch",
		"ignored":        []string{"x"},
	})
	if msg.Kind != "anomaly" || msg.Priority != 4 || msg.Title != "jobs-collector anomaly [rbc]: count_mismatch" {
		t.Fatalf("message = %+v", msg)
	}
	if !strings.Contains(msg.Body, "widgets_total=2") || !strings.Contains(msg.Body, "sitemap_unique=1") {
		t.Fatalf("body = %q", msg.Body)
	}
	if strings.Contains(msg.Body, "ignored=") {
		t.Fatalf("unsupported field leaked: %q", msg.Body)
	}
}

func TestAnomalyDigestMessage(t *testing.T) {
	single := AnomalyDigestMessage("rbc", []AnomalyItem{{
		Kind:    "count_mismatch",
		Message: "[rbc] unique sitemap reqIds (1) != widgets totalHits (2)",
		Fields:  map[string]any{"sitemap_unique": 1, "widgets_total": 2},
	}})
	if single.Title != "jobs-collector anomaly [rbc]: count_mismatch" ||
		!strings.Contains(single.Body, "widgets_total=2") {
		t.Fatalf("single digest = %+v", single)
	}

	digest := AnomalyDigestMessage("rbc", []AnomalyItem{
		{Kind: "widgets_failed", Message: "[rbc] widgets request failed for slice a",
			Fields: map[string]any{"kind": "widgets_failed", "slice": "a", "source": "rbc"}},
		{Kind: "widgets_failed", Message: "[rbc] widgets request failed for slice b",
			Fields: map[string]any{"kind": "widgets_failed", "slice": "b", "source": "rbc"}},
	})
	if digest.Title != "jobs-collector anomaly [rbc]: widgets_failed (2)" ||
		digest.Priority != 4 || strings.Join(digest.Tags, ",") != "warning" {
		t.Fatalf("digest metadata = %+v", digest)
	}
	for _, want := range []string{"slice a", "slice b", "slice=a", "slice=b"} {
		if !strings.Contains(digest.Body, want) {
			t.Fatalf("digest body missing %q:\n%s", want, digest.Body)
		}
	}

	mixed := AnomalyDigestMessage("rbc", []AnomalyItem{
		{Kind: "widgets_failed", Message: "[rbc] one"},
		{Kind: "sitemap_fetch_failed", Message: "[rbc] two"},
	})
	if mixed.Title != "jobs-collector anomaly [rbc]: 2 anomalies" {
		t.Fatalf("mixed digest title = %q", mixed.Title)
	}
}

func TestDispatcherDrainsAndReportsErrors(t *testing.T) {
	var mu sync.Mutex
	var got []Message
	var errs []string
	ch := &funcChannel{name: "fake", send: func(_ context.Context, msg Message) error {
		mu.Lock()
		got = append(got, msg)
		mu.Unlock()
		if msg.Kind == "bad" {
			return errors.New("send failed")
		}
		return nil
	}}
	d := NewDispatcher([]Channel{ch}, 0, 4,
		func(name string, msg Message, err error) {
			mu.Lock()
			errs = append(errs, name+":"+msg.Kind+":"+err.Error())
			mu.Unlock()
		}, nil)
	if !d.Notify(Message{Kind: "good"}) || !d.Notify(Message{Kind: "bad"}) {
		t.Fatal("Notify unexpectedly dropped")
	}
	d.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || len(errs) != 1 || !strings.Contains(errs[0], "send failed") {
		t.Fatalf("got=%+v errs=%+v", got, errs)
	}
}

func TestDispatcherDropAndCloseNil(t *testing.T) {
	var dropped int
	block := make(chan struct{})
	ch := &funcChannel{name: "block", send: func(ctx context.Context, _ Message) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil
	}}
	d := NewDispatcher([]Channel{ch}, 0, 1, nil, func(Message) { dropped++ })
	if !d.Notify(Message{Kind: "one"}) {
		t.Fatal("first notify should queue")
	}
	if d.Notify(Message{Kind: "two"}) {
		t.Fatal("second notify should be dropped while queue full")
	}
	close(block)
	d.Close()
	if dropped != 1 {
		t.Fatalf("dropped = %d", dropped)
	}
	var nilD *Dispatcher
	nilD.Notify(Message{})
	nilD.Close()
}

func TestRedactURL(t *testing.T) {
	if got := RedactURL("https://user:secret@ntfy.sh/topic"); got != "https://ntfy.sh/topic" {
		t.Fatalf("RedactURL = %q", got)
	}
	if got := RedactURL("://bad"); got != "(invalid URL)" {
		t.Fatalf("invalid RedactURL = %q", got)
	}
}

type funcChannel struct {
	name string
	send func(context.Context, Message) error
}

func (f *funcChannel) Name() string { return f.name }
func (f *funcChannel) Send(ctx context.Context, msg Message) error {
	return f.send(ctx, msg)
}

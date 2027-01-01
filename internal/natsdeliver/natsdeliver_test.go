package natsdeliver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func TestRedactsURLCredentials(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		secrets      []string
		wantContains []string
	}{
		{
			name:         "user and password",
			raw:          "nats://alice:s3cret@nats.example:4222",
			secrets:      []string{"alice", "s3cret"},
			wantContains: []string{"nats://nats.example:4222"},
		},
		{
			name:         "token as username",
			raw:          "nats://tok3n@nats.example:4222",
			secrets:      []string{"tok3n"},
			wantContains: []string{"nats://nats.example:4222"},
		},
		{
			name:         "multiple servers",
			raw:          "nats://alice:pw1@a.example:4222, tls://bob:pw2@b.example:4223",
			secrets:      []string{"alice", "pw1", "bob", "pw2"},
			wantContains: []string{"nats://a.example:4222", "tls://b.example:4223"},
		},
		{
			name:         "malformed encoded userinfo",
			raw:          "nats://alice:s%zz@bad.example:4222",
			secrets:      []string{"alice", "s%zz"},
			wantContains: []string{"bad.example:4222"},
		},
		{
			name:         "no userinfo",
			raw:          "nats://plain.example:4222",
			wantContains: []string{"nats://plain.example:4222"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redactURL(tt.raw)
			for _, secret := range tt.secrets {
				if strings.Contains(got, secret) {
					t.Fatalf("redacted URL %q still contains secret %q", got, secret)
				}
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(got, want) {
					t.Fatalf("redacted URL %q missing %q", got, want)
				}
			}
		})
	}
}

func TestSanitizesConnectErrorsPreservingUnwrap(t *testing.T) {
	raw := "nats://alice:s3cret@nats.example:4222"
	inner := errors.New("server at " + raw + " rejected token s3cret for alice")
	err := wrapSanitized("natsdeliver: connect", inner, raw)
	got := err.Error()
	for _, secret := range []string{"alice", "s3cret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("error %q leaked %q", got, secret)
		}
	}
	if !strings.Contains(got, "nats://nats.example:4222") {
		t.Fatalf("error %q missing redacted URL", got)
	}
	if !errors.Is(err, inner) {
		t.Fatal("wrapped error must unwrap to the original error")
	}
}

func TestOptionsDefaultsAndValidation(t *testing.T) {
	p := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if p.opts.PublishTimeout != defaultPublishTimeout {
		t.Fatalf("PublishTimeout = %s, want %s", p.opts.PublishTimeout, defaultPublishTimeout)
	}
	p = New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs", PublishTimeout: -time.Second})
	if p.opts.PublishTimeout != defaultPublishTimeout {
		t.Fatalf("negative PublishTimeout = %s, want %s", p.opts.PublishTimeout, defaultPublishTimeout)
	}
	p = New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs", PublishTimeout: 2 * time.Second})
	if p.opts.PublishTimeout != 2*time.Second {
		t.Fatalf("PublishTimeout = %s, want 2s", p.opts.PublishTimeout)
	}

	invalidOptions := []Options{
		{},
		{URL: "nats://example:4222"},
		{URL: "nats://example:4222", Stream: "JOBS"},
		{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "bad prefix"},
		{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs.>"},
		{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs."},
		{URL: "http://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"},
		{URL: "nats://", Stream: "JOBS", SubjectPrefix: "jobs"},
		{URL: "nats://example:4222,", Stream: "JOBS", SubjectPrefix: "jobs"},
	}
	for _, opts := range invalidOptions {
		err := New(opts).Publish(context.Background(), "jobs.rbc", "id-1", []byte(`{}`))
		if err == nil {
			t.Fatalf("Publish with options %+v succeeded, want validation error", opts)
		}
	}

	valid := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	invalidSubjects := []struct {
		subject string
		msgID   string
	}{
		{subject: "", msgID: "id-1"},
		{subject: "jobs", msgID: "id-1"},
		{subject: "jobs.", msgID: "id-1"},
		{subject: "other.rbc", msgID: "id-1"},
		{subject: "jobs..rbc", msgID: "id-1"},
		{subject: "jobs.*", msgID: "id-1"},
		{subject: "jobs.rbc", msgID: ""},
		{subject: "jobs.rbc", msgID: "id\n1"},
	}
	for _, tt := range invalidSubjects {
		if err := valid.validatePublish(tt.subject, tt.msgID); err == nil {
			t.Fatalf("validatePublish(%q, %q) succeeded, want error", tt.subject, tt.msgID)
		}
	}
	if err := valid.validatePublish("jobs.rbc", "id-1"); err != nil {
		t.Fatalf("validatePublish valid message: %v", err)
	}
}

func TestBuildMessage(t *testing.T) {
	payload := []byte(`{"event_id":"evt-1"}`)
	msg := buildMessage("jobs.rbc", "evt-1", payload)
	if msg.Subject != "jobs.rbc" {
		t.Fatalf("subject = %q", msg.Subject)
	}
	if string(msg.Data) != string(payload) {
		t.Fatalf("data = %q", msg.Data)
	}
	if got := msg.Header.Get(contentTypeHeader); got != contentTypeJSON {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := msg.Header.Get(nats.MsgIdHdr); got != "evt-1" {
		t.Fatalf("Nats-Msg-Id = %q", got)
	}
}

func TestStreamConfigAndSubjectCheck(t *testing.T) {
	cfg := streamConfig(Options{Stream: "JOBS", SubjectPrefix: "jobs.ingress"})
	if cfg.Name != "JOBS" {
		t.Fatalf("stream name = %q", cfg.Name)
	}
	if cfg.Storage != nats.FileStorage {
		t.Fatalf("storage = %v, want file storage", cfg.Storage)
	}
	if cfg.Replicas != 1 {
		t.Fatalf("replicas = %d, want 1", cfg.Replicas)
	}
	if len(cfg.Subjects) != 1 || cfg.Subjects[0] != "jobs.ingress.>" {
		t.Fatalf("subjects = %v", cfg.Subjects)
	}

	info := &nats.StreamInfo{Config: nats.StreamConfig{Name: "JOBS", Subjects: []string{"jobs.ingress.>"}}}
	if err := checkStreamSubjects(info, "jobs.ingress"); err != nil {
		t.Fatalf("matching subjects rejected: %v", err)
	}
	subjects := []string{"other.>"}
	mismatch := &nats.StreamInfo{Config: nats.StreamConfig{Name: "JOBS", Subjects: subjects}}
	err := checkStreamSubjects(mismatch, "jobs.ingress")
	if err == nil {
		t.Fatal("mismatching subjects accepted")
	}
	if !strings.Contains(err.Error(), "jobs.ingress.>") {
		t.Fatalf("error %q does not name required subject", err)
	}
	if len(subjects) != 1 || subjects[0] != "other.>" {
		t.Fatalf("existing stream subjects mutated: %v", subjects)
	}
	if err := checkStreamSubjects(nil, "jobs.ingress"); err == nil {
		t.Fatal("nil stream info accepted")
	}
}

func TestConnectValidationAndClose(t *testing.T) {
	var nilPublisher *Publisher
	if err := nilPublisher.Connect(context.Background()); err == nil {
		t.Fatal("nil publisher Connect succeeded")
	}
	closed := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed Connect error = %v", err)
	}
	bad := New(Options{URL: "http://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := bad.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Fatalf("bad URL Connect error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := p.Connect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Connect error = %v", err)
	}
}

func TestEnsureStreamValidationAndClose(t *testing.T) {
	var nilPublisher *Publisher
	if err := nilPublisher.EnsureStream(context.Background()); err == nil {
		t.Fatal("nil publisher EnsureStream succeeded")
	}
	closed := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.EnsureStream(context.Background()); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed EnsureStream error = %v", err)
	}
	bad := New(Options{URL: "http://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := bad.EnsureStream(context.Background()); err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Fatalf("bad URL EnsureStream error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := New(Options{URL: "nats://example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if err := p.EnsureStream(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled EnsureStream error = %v", err)
	}
}

func TestSafeNilAndClose(t *testing.T) {
	var nilPublisher *Publisher
	if nilPublisher.Connected() {
		t.Fatal("nil publisher reports connected")
	}
	if err := nilPublisher.Close(); err != nil {
		t.Fatalf("nil Close: %v", err)
	}
	if err := nilPublisher.Publish(context.Background(), "jobs.rbc", "id-1", nil); err == nil {
		t.Fatal("nil publisher Publish succeeded")
	}

	zero := &Publisher{}
	if zero.Connected() {
		t.Fatal("zero publisher reports connected")
	}
	if err := zero.Close(); err != nil {
		t.Fatalf("zero Close: %v", err)
	}

	p := New(Options{URL: "nats://alice:s3cret@example:4222", Stream: "JOBS", SubjectPrefix: "jobs"})
	if p.Connected() {
		t.Fatal("new publisher must not connect")
	}
	if err := p.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := p.Publish(context.Background(), "jobs.rbc", "id-1", []byte(`{}`)); err == nil {
		t.Fatal("Publish after Close succeeded")
	} else if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("Publish after Close error = %q", err)
	}
}

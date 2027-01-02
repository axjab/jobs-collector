// Package natsdeliver publishes jobs-collector events to NATS JetStream.
package natsdeliver

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	defaultPublishTimeout = 5 * time.Second
	contentTypeHeader     = "Content-Type"
	contentTypeJSON       = "application/json"
	redactedMarker        = "[redacted]"
)

// Options configures a Publisher.
type Options struct {
	URL            string
	Stream         string
	SubjectPrefix  string
	CredsFile      string
	PublishTimeout time.Duration
}

// Publisher lazily connects to NATS and publishes JetStream messages.
type Publisher struct {
	mu          sync.Mutex
	opts        Options
	nc          *nats.Conn
	js          nats.JetStreamContext
	streamReady bool
	closed      bool
}

// New returns a Publisher configured with opts. It performs no network I/O.
func New(opts Options) *Publisher {
	if opts.PublishTimeout <= 0 {
		opts.PublishTimeout = defaultPublishTimeout
	}
	return &Publisher{opts: opts}
}

// Connect establishes the NATS connection without publishing. It performs no
// stream modification and is safe to call repeatedly.
func (p *Publisher) Connect(ctx context.Context) error {
	if p == nil {
		return errors.New("natsdeliver: nil publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("natsdeliver: publisher is closed")
	}
	if err := validateOptions(p.opts); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.ensureConnectedLocked(ctx)
}

// EnsureStream verifies the configured stream and creates it if missing. It
// connects lazily if needed, is safe to call repeatedly, and refuses to modify
// an existing stream whose subject filter is incompatible.
func (p *Publisher) EnsureStream(ctx context.Context) error {
	if p == nil {
		return errors.New("natsdeliver: nil publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateOptions(p.opts); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("natsdeliver: publisher is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.ensureConnectedLocked(ctx); err != nil {
		return err
	}
	streamCtx, cancel := context.WithTimeout(ctx, p.publishTimeout())
	defer cancel()
	return p.ensureStreamLocked(streamCtx)
}

// CheckStream reports whether the configured stream exists, without creating or
// modifying it. An existing stream with an incompatible subject filter returns
// true and an error.
func (p *Publisher) CheckStream(ctx context.Context) (bool, error) {
	if p == nil {
		return false, errors.New("natsdeliver: nil publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateOptions(p.opts); err != nil {
		return false, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false, errors.New("natsdeliver: publisher is closed")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := p.ensureConnectedLocked(ctx); err != nil {
		return false, err
	}
	streamCtx, cancel := context.WithTimeout(ctx, p.publishTimeout())
	defer cancel()
	info, err := p.js.StreamInfo(p.opts.Stream, nats.Context(streamCtx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		return false, nil
	}
	if err != nil {
		return false, wrapSanitized(fmt.Sprintf("natsdeliver: inspect stream %q", p.opts.Stream), err, p.opts.URL)
	}
	return true, checkStreamSubjects(info, p.opts.SubjectPrefix)
}

// Publish sends payload to subject as a JetStream message with the standard
// JSON content type and msgID for publisher-retry deduplication within the
// stream's duplicate window, waiting for the PubAck confirming stream storage.
// It does not confirm downstream consumption.
func (p *Publisher) Publish(ctx context.Context, subject, msgID string, payload []byte) error {
	if p == nil {
		return errors.New("natsdeliver: nil publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := p.validatePublish(subject, msgID); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("natsdeliver: publisher is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.ensureConnectedLocked(ctx); err != nil {
		return err
	}

	pubCtx, cancel := context.WithTimeout(ctx, p.publishTimeout())
	defer cancel()
	if err := p.ensureStreamLocked(pubCtx); err != nil {
		return err
	}

	msg := buildMessage(subject, msgID, payload)
	if _, err := p.js.PublishMsg(msg, nats.Context(pubCtx)); err != nil {
		if p.nc != nil && !p.nc.IsConnected() {
			p.dropConnLocked()
		}
		return wrapSanitized(fmt.Sprintf("natsdeliver: publish to %q", subject), err, p.opts.URL)
	}
	return nil
}

// Connected reports whether the publisher currently has a live NATS
// connection. It never initiates a connection.
func (p *Publisher) Connected() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nc != nil && p.nc.IsConnected()
}

// Close drains and closes the connection. It is safe to call repeatedly or on
// a nil Publisher.
func (p *Publisher) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	nc := p.nc
	p.nc = nil
	p.js = nil
	p.streamReady = false
	if nc == nil || nc.IsClosed() || nc.IsDraining() {
		return nil
	}
	if err := nc.Drain(); err != nil {
		if !nc.IsClosed() {
			nc.Close()
		}
		if errors.Is(err, nats.ErrConnectionClosed) || errors.Is(err, nats.ErrConnectionReconnecting) {
			return nil
		}
		return wrapSanitized("natsdeliver: drain", err, p.opts.URL)
	}
	return nil
}

func (p *Publisher) publishTimeout() time.Duration {
	if p.opts.PublishTimeout <= 0 {
		return defaultPublishTimeout
	}
	return p.opts.PublishTimeout
}

func (p *Publisher) validatePublish(subject, msgID string) error {
	if err := validateOptions(p.opts); err != nil {
		return err
	}
	if strings.TrimSpace(subject) == "" {
		return errors.New("natsdeliver: subject is required")
	}
	if strings.ContainsAny(subject, " \t\r\n") {
		return fmt.Errorf("natsdeliver: subject %q contains whitespace", subject)
	}
	if strings.ContainsAny(subject, "*>") {
		return fmt.Errorf("natsdeliver: subject %q must not contain wildcards", subject)
	}
	prefix := p.opts.SubjectPrefix + "."
	if !strings.HasPrefix(subject, prefix) || len(subject) == len(prefix) {
		return fmt.Errorf("natsdeliver: subject %q is not under configured prefix %q", subject, p.opts.SubjectPrefix)
	}
	if hasEmptySubjectToken(subject) {
		return fmt.Errorf("natsdeliver: subject %q has an empty token", subject)
	}
	if strings.TrimSpace(msgID) == "" {
		return errors.New("natsdeliver: message ID is required")
	}
	if strings.ContainsAny(msgID, "\r\n") {
		return errors.New("natsdeliver: message ID must not contain newlines")
	}
	return nil
}

func validateOptions(opts Options) error {
	if strings.TrimSpace(opts.URL) == "" {
		return errors.New("natsdeliver: URL is required")
	}
	if err := validateNatsURLs(opts.URL); err != nil {
		return err
	}
	if strings.TrimSpace(opts.Stream) == "" {
		return errors.New("natsdeliver: Stream is required")
	}
	if strings.TrimSpace(opts.SubjectPrefix) == "" {
		return errors.New("natsdeliver: SubjectPrefix is required")
	}
	if strings.ContainsAny(opts.SubjectPrefix, " \t\r\n") {
		return fmt.Errorf("natsdeliver: SubjectPrefix %q contains whitespace", opts.SubjectPrefix)
	}
	if strings.ContainsAny(opts.SubjectPrefix, "*>") {
		return fmt.Errorf("natsdeliver: SubjectPrefix %q must not contain wildcards", opts.SubjectPrefix)
	}
	if strings.HasPrefix(opts.SubjectPrefix, ".") || strings.HasSuffix(opts.SubjectPrefix, ".") || strings.Contains(opts.SubjectPrefix, "..") {
		return fmt.Errorf("natsdeliver: SubjectPrefix %q is not a valid subject prefix", opts.SubjectPrefix)
	}
	return nil
}

func validateNatsURLs(raw string) error {
	for _, part := range strings.Split(raw, ",") {
		server := strings.TrimSpace(part)
		if server == "" {
			return errors.New("natsdeliver: URL contains an empty server URL")
		}
		u, err := url.Parse(server)
		if err != nil {
			return errors.New("natsdeliver: URL is not valid")
		}
		switch strings.ToLower(u.Scheme) {
		case "nats", "tls":
		default:
			return errors.New("natsdeliver: URL must use nats:// or tls:// scheme")
		}
		if u.Hostname() == "" {
			return errors.New("natsdeliver: URL must include a host")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 {
				return errors.New("natsdeliver: URL contains an invalid port")
			}
		}
	}
	return nil
}

func hasEmptySubjectToken(subject string) bool {
	for _, token := range strings.Split(subject, ".") {
		if token == "" {
			return true
		}
	}
	return false
}

func (p *Publisher) ensureConnectedLocked(ctx context.Context) error {
	if p.nc != nil {
		if p.nc.IsClosed() || p.nc.IsDraining() || !p.nc.IsConnected() {
			p.dropConnLocked()
		} else {
			return nil
		}
	}
	timeout := p.publishTimeout()
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ctx.Err()
		}
		if remaining < timeout {
			timeout = remaining
		}
	}

	opts := []nats.Option{
		nats.Timeout(timeout),
		nats.Name("jobs-collector"),
		nats.ErrorHandler(func(*nats.Conn, *nats.Subscription, error) {}),
	}
	if p.opts.CredsFile != "" {
		opts = append(opts, nats.UserCredentials(p.opts.CredsFile))
	}
	nc, err := nats.Connect(p.opts.URL, opts...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return wrapSanitized("natsdeliver: connect", err, p.opts.URL)
	}
	if err := ctx.Err(); err != nil {
		nc.Close()
		return err
	}
	js, err := nc.JetStream()
	if err != nil {
		nc.Close()
		return wrapSanitized("natsdeliver: jetstream", err, p.opts.URL)
	}
	p.nc = nc
	p.js = js
	p.streamReady = false
	return nil
}

func (p *Publisher) dropConnLocked() {
	if p.nc != nil && !p.nc.IsClosed() {
		p.nc.Close()
	}
	p.nc = nil
	p.js = nil
	p.streamReady = false
}

func (p *Publisher) ensureStreamLocked(ctx context.Context) error {
	if p.streamReady {
		return nil
	}
	info, err := p.js.StreamInfo(p.opts.Stream, nats.Context(ctx))
	if err == nil {
		if err := checkStreamSubjects(info, p.opts.SubjectPrefix); err != nil {
			return err
		}
		p.streamReady = true
		return nil
	}
	if !errors.Is(err, nats.ErrStreamNotFound) {
		return wrapSanitized(fmt.Sprintf("natsdeliver: inspect stream %q", p.opts.Stream), err, p.opts.URL)
	}

	if _, err := p.js.AddStream(streamConfig(p.opts), nats.Context(ctx)); err != nil {
		if errors.Is(err, nats.ErrStreamNameAlreadyInUse) {
			info, infoErr := p.js.StreamInfo(p.opts.Stream, nats.Context(ctx))
			if infoErr == nil {
				if checkErr := checkStreamSubjects(info, p.opts.SubjectPrefix); checkErr != nil {
					return checkErr
				}
				p.streamReady = true
				return nil
			}
		}
		return wrapSanitized(fmt.Sprintf("natsdeliver: create stream %q", p.opts.Stream), err, p.opts.URL)
	}
	p.streamReady = true
	return nil
}

func streamConfig(opts Options) *nats.StreamConfig {
	return &nats.StreamConfig{
		Name:     opts.Stream,
		Subjects: []string{opts.SubjectPrefix + ".>"},
		Storage:  nats.FileStorage,
		Replicas: 1,
	}
}

func checkStreamSubjects(info *nats.StreamInfo, prefix string) error {
	required := prefix + ".>"
	if info == nil {
		return fmt.Errorf("natsdeliver: stream info missing while verifying subject %q", required)
	}
	for _, subject := range info.Config.Subjects {
		if subject == required {
			return nil
		}
	}
	return fmt.Errorf("natsdeliver: stream %q does not include required subject %q (configured subjects: %v); refusing to modify existing stream", info.Config.Name, required, info.Config.Subjects)
}

func buildMessage(subject, msgID string, payload []byte) *nats.Msg {
	msg := nats.NewMsg(subject)
	msg.Data = payload
	msg.Header.Set(contentTypeHeader, contentTypeJSON)
	msg.Header.Set(nats.MsgIdHdr, msgID)
	return msg
}

// redactURL removes userinfo credentials from a comma-separated NATS URL list.
func redactURL(raw string) string {
	parts := strings.Split(raw, ",")
	for i, part := range parts {
		parts[i] = redactURLPart(strings.TrimSpace(part))
	}
	return strings.Join(parts, ",")
}

func redactURLPart(part string) string {
	if part == "" {
		return part
	}
	if u, err := url.Parse(part); err == nil {
		if u.User == nil {
			return part
		}
		u.User = nil
		return u.String()
	}
	if i := strings.Index(part, "://"); i >= 0 {
		schemeEnd := i + 3
		rest := part[schemeEnd:]
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			return part[:schemeEnd] + rest[at+1:]
		}
		return part
	}
	if at := strings.LastIndex(part, "@"); at >= 0 {
		return part[at+1:]
	}
	return part
}

// wrapSanitized wraps err while redacting any URL credentials from the
// rendered error message. The returned error still unwraps to err.
func wrapSanitized(prefix string, err error, rawURL string) error {
	if err == nil {
		return nil
	}
	return &redactedError{
		msg: prefix + ": " + sanitizeErrorMessage(err.Error(), rawURL),
		err: err,
	}
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func sanitizeErrorMessage(message, rawURL string) string {
	type replacement struct {
		old string
		new string
	}
	replacements := make([]replacement, 0, 8)
	seen := make(map[string]struct{})
	add := func(old, new string) {
		if old == "" || old == new {
			return
		}
		if _, ok := seen[old]; ok {
			return
		}
		seen[old] = struct{}{}
		replacements = append(replacements, replacement{old: old, new: new})
	}

	add(rawURL, redactURL(rawURL))
	for _, rawPart := range strings.Split(rawURL, ",") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		add(part, redactURLPart(part))
		u, err := url.Parse(part)
		if err != nil || u.User == nil {
			continue
		}
		userInfo := u.User.String()
		add(userInfo, redactedMarker)
		username := u.User.Username()
		add(username, redactedMarker)
		if password, ok := u.User.Password(); ok {
			add(password, redactedMarker)
			add(username+":"+password, redactedMarker)
		}
		if decoded, err := url.PathUnescape(userInfo); err == nil {
			add(decoded, redactedMarker)
		}
		if decoded, err := url.PathUnescape(username); err == nil {
			add(decoded, redactedMarker)
		}
		if password, ok := u.User.Password(); ok {
			if decoded, err := url.PathUnescape(password); err == nil {
				add(decoded, redactedMarker)
			}
		}
	}
	if len(replacements) == 0 {
		return message
	}
	sort.Slice(replacements, func(i, j int) bool {
		if len(replacements[i].old) != len(replacements[j].old) {
			return len(replacements[i].old) > len(replacements[j].old)
		}
		return replacements[i].old < replacements[j].old
	})
	pairs := make([]string, 0, len(replacements)*2)
	for _, r := range replacements {
		pairs = append(pairs, r.old, r.new)
	}
	return strings.NewReplacer(pairs...).Replace(message)
}

package doctor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/natsdeliver"
)

const connectTimeout = 5 * time.Second

// checkNATSStream is the production Options.CheckStream.
func checkNATSStream(ctx context.Context, cfg config.Config) (bool, error) {
	nats := cfg.Delivery.NATS
	publisher := natsdeliver.New(natsdeliver.Options{
		URL:            nats.URL,
		Stream:         nats.Stream,
		SubjectPrefix:  nats.SubjectPrefix,
		CredsFile:      nats.CredsFile,
		PublishTimeout: time.Duration(nats.PublishTimeoutSeconds) * time.Second,
	})
	defer publisher.Close()
	return publisher.CheckStream(ctx)
}

func (c *checker) networkChecks(ctx context.Context) []Check {
	first := 0
	if c.cfg.Delivery.Mode == "nats" {
		first = 1
	}
	sources, channels := len(c.cfg.Sources), len(c.cfg.Notifications.Channels)
	checks := make([]Check, first+sources+channels)
	var wg sync.WaitGroup
	run := func(i int, check func(context.Context) Check) {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, connectTimeout)
			defer cancel()
			checks[i] = check(ctx)
		})
	}
	if first == 1 {
		run(0, c.stream)
	}
	for i, sc := range c.cfg.Sources {
		run(first+i, func(ctx context.Context) Check {
			// Every adapter names its site base_url.
			var options struct {
				BaseURL string `json:"base_url"`
			}
			check := Check{Name: "source:" + sc.ID, Label: sc.ID, Status: OK}
			err := json.Unmarshal(sc.Options, &options)
			if err == nil {
				check.Message, err = connect(ctx, options.BaseURL)
			}
			if err != nil {
				check.Status, check.Message = Warn, err.Error()
				check.Advice = "Check the network, or whether the site is down."
			}
			return check
		})
	}
	for i, channel := range c.cfg.Notifications.Channels {
		run(first+sources+i, func(ctx context.Context) Check {
			check := Check{Name: fmt.Sprintf("notify:%d", i), Label: channel.Type, Status: OK}
			// connect names only the host: the topic in the path is private.
			message, err := connect(ctx, channel.URL)
			check.Message = message
			if err != nil {
				check.Status, check.Message = Warn, err.Error()
				check.Advice = "Notifications are lost until it is back. Events are not affected."
			}
			return check
		})
	}
	wg.Wait()

	sourceChecks := checks[first : first+sources]
	for _, check := range sourceChecks {
		if check.Status == OK {
			return checks
		}
	}
	for i := range sourceChecks {
		sourceChecks[i].Status = Fail
	}
	return checks
}

func (c *checker) stream(ctx context.Context) Check {
	check := Check{Name: "nats", Label: "NATS", Status: OK}
	name := c.cfg.Delivery.NATS.Stream
	exists, err := c.opts.CheckStream(ctx, c.cfg)
	switch {
	case err != nil:
		check.Status, check.Message = Fail, err.Error()
		check.Advice = "Check delivery.nats and that the server runs with JetStream."
	case !exists:
		check.Status, check.Message = Warn, fmt.Sprintf("stream %s does not exist yet", name)
		check.Advice = "The daemon creates it on start."
	default:
		check.Message = fmt.Sprintf("stream %s ready", name)
	}
	return check
}

// connect opens a connection to the host of rawURL the way the daemon's HTTP
// clients would, without sending a request. Its messages name hosts only.
func connect(ctx context.Context, rawURL string) (string, error) {
	target, err := url.Parse(rawURL)
	if err != nil || target.Hostname() == "" {
		return "", errors.New("no usable URL configured")
	}
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: target})
	if err != nil {
		return "", errors.New("invalid proxy in the environment")
	}
	if proxy != nil {
		if err := dial(ctx, proxy, false); err != nil {
			return "", fmt.Errorf("proxy %s unreachable: %w", proxy.Host, err)
		}
		return fmt.Sprintf("proxy %s reachable; site not checked", proxy.Host), nil
	}
	if err := dial(ctx, target, target.Scheme == "https"); err != nil {
		return "", fmt.Errorf("%s unreachable: %w", target.Host, err)
	}
	return target.Host + " reachable", nil
}

func dial(ctx context.Context, u *url.URL, verifyTLS bool) error {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	address := net.JoinHostPort(u.Hostname(), port)
	var conn net.Conn
	var err error
	if verifyTLS {
		conn, err = (&tls.Dialer{}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	return conn.Close()
}

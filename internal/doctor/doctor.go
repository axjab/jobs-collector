// Package doctor checks the daemon and its environment. It only looks: it
// creates no files, publishes nothing, sends no notification and fetches no
// source page.
package doctor

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/state"
)

// Status is the outcome of a check, in rising order of severity.
type Status string

const (
	Info Status = "info" // a plain fact, or a check that does not apply
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
)

func (s Status) rank() int {
	switch s {
	case Fail:
		return 3
	case Warn:
		return 2
	case OK:
		return 1
	}
	return 0
}

// Check is one line of the report.
type Check struct {
	Name    string `json:"name"` // stable, for scripts
	Label   string `json:"-"`    // shown on the card
	Status  Status `json:"status"`
	Message string `json:"message"`
	Advice  string `json:"advice,omitempty"` // set on every warn and fail
}

// Section is a titled group of checks.
type Section struct {
	Title  string  `json:"title"`
	Checks []Check `json:"checks"`
	run    func(context.Context) []Check
}

// Run performs the section's checks.
func (s Section) Run(ctx context.Context) []Check { return s.run(ctx) }

// Worst is the most severe status of the section's checks, at least OK.
func (s Section) Worst() Status {
	worst := OK
	for _, c := range s.Checks {
		if c.Status.rank() > worst.rank() {
			worst = c.Status
		}
	}
	return worst
}

// Report is the whole result.
type Report struct {
	Status   Status    `json:"status"`
	Sections []Section `json:"sections"`
}

// Options describes the invocation being diagnosed.
type Options struct {
	ConfigPath, ConfigSource, Filter string
	CommandSuffix                    string // appended to commands in advice
	Now                              func() time.Time
	// CheckStream inspects the NATS stream; nil uses natsdeliver.
	CheckStream func(context.Context, config.Config) (exists bool, err error)
}

// snapshot is the local state shared read-only by the section functions.
type snapshot struct {
	lock     state.LockStatus
	lockErr  error
	st       *state.State
	exists   bool
	stateErr error
	modTime  time.Time // of state.json; zero when missing
}

// daemonUp reports whether a continuous daemon holds the lock. A holder that
// recorded nothing is an older daemon.
func (s snapshot) daemonUp() bool {
	return s.lockErr == nil && s.lock.Held && (s.lock.Info == nil || s.lock.Info.Mode == state.ModeDaemon)
}

func takeSnapshot(stateDir string) snapshot {
	var s snapshot
	s.lock, s.lockErr = state.InspectLock(stateDir)
	s.st, s.exists, s.stateErr = state.Load(stateDir)
	if info, err := os.Stat(filepath.Join(stateDir, "state.json")); err == nil {
		s.modTime = info.ModTime()
	}
	return s
}

type checker struct {
	cfg  config.Config
	opts Options
	snapshot
}

// Sections takes a snapshot of the local state and returns the sections to run.
// They are independent and may run concurrently.
func Sections(cfg config.Config, opts Options) []Section {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.CheckStream == nil {
		opts.CheckStream = checkNATSStream
	}
	c := &checker{cfg: cfg, opts: opts, snapshot: takeSnapshot(cfg.Paths.StateDir)}
	return []Section{
		{Title: "Daemon", run: c.daemonChecks},
		{Title: "Configuration", run: c.configChecks},
		{Title: "Delivery", run: c.deliveryChecks},
		{Title: "Storage", run: c.storageChecks},
		{Title: "Network", run: c.networkChecks},
	}
}

// NewReport assembles run sections into a report.
func NewReport(sections []Section) Report {
	r := Report{Status: OK, Sections: sections}
	for _, s := range sections {
		if worst := s.Worst(); worst.rank() > r.Status.rank() {
			r.Status = worst
		}
	}
	return r
}

// Collect runs all sections concurrently and keeps their order.
func Collect(ctx context.Context, sections []Section) Report {
	var wg sync.WaitGroup
	for i := range sections {
		wg.Go(func() { sections[i].Checks = sections[i].Run(ctx) })
	}
	wg.Wait()
	return NewReport(sections)
}

// existingDir returns path or its nearest existing ancestor.
func existingDir(path string) (string, fs.FileInfo, error) {
	for {
		info, err := os.Stat(path)
		parent := filepath.Dir(path)
		if err == nil || parent == path || !os.IsNotExist(err) {
			return path, info, err
		}
		path = parent
	}
}

package daemon

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/filter"
	"jobscollector/internal/proximity"
)

// errDistanceWithoutHome rejects a distance filter when no home is configured.
var errDistanceWithoutHome = errors.New(`filter field "distance" requires home`)

type filterReloader struct {
	path    string
	hasHome bool
	current atomic.Pointer[filter.Matcher]
	loaded  os.FileInfo
	failed  bool
	failKey string
}

type filterReloadResult struct {
	Reloaded   bool
	Config     config.FilterConfig
	Err        error
	LogFailure bool
}

// newRunnerFilter builds the runner's filter state. A standalone filter_file
// is loaded and validated at startup; the initial matcher also covers direct
// runner construction without config.Load.
func newRunnerFilter(cfg config.Config) (*filterReloader, config.FilterConfig, error) {
	hasHome := cfg.Home != (proximity.Settings{})
	if cfg.FilterFile != "" {
		before, _ := os.Stat(cfg.FilterFile)
		loaded, err := config.LoadFilterFile(cfg.FilterFile)
		if err != nil {
			return nil, config.FilterConfig{}, fmt.Errorf("daemon: load filter_file: %w", err)
		}
		if loaded.UsesDistance() && !hasHome {
			return nil, config.FilterConfig{}, errDistanceWithoutHome
		}
		fr := newFilterReloader(cfg.FilterFile, loaded)
		fr.hasHome = hasHome
		if before != nil {
			fr.loaded = before
		}
		return fr, loaded, nil
	}
	initial := cfg.Filter
	if initial.UsesDistance() && !hasHome {
		return nil, config.FilterConfig{}, errDistanceWithoutHome
	}
	return newFilterReloader("", initial), initial, nil
}

func newFilterReloader(path string, initial config.FilterConfig) *filterReloader {
	f := &filterReloader{path: path}
	f.current.Store(filter.New(initial))
	if path != "" {
		if info, err := os.Stat(path); err == nil {
			f.loaded = info
		}
	}
	return f
}

func (f *filterReloader) Matches(posting event.Job, d filter.Distance) bool {
	if f == nil {
		return true
	}
	m := f.current.Load()
	if m == nil {
		return true
	}
	return m.Matches(posting, d)
}

func (f *filterReloader) Explain(posting event.Job, d filter.Distance) filter.Explanation {
	var m *filter.Matcher
	if f != nil {
		m = f.current.Load()
	}
	if m == nil {
		return (*filter.Matcher)(nil).Explain(posting, d)
	}
	return m.Explain(posting, d)
}

// reloadIfChanged checks the filter file at a pass boundary. It only replaces
// the compiled matcher after the file parses and validates successfully; any
// failure keeps the previous matcher. Repeated identical failures log once.
func (f *filterReloader) reloadIfChanged() filterReloadResult {
	if f == nil || f.path == "" {
		return filterReloadResult{}
	}
	info, err := os.Stat(f.path)
	if err != nil {
		key := "stat:" + err.Error()
		shouldLog := !f.failed || f.failKey != key
		f.failed = true
		f.failKey = key
		return filterReloadResult{Err: err, LogFailure: shouldLog}
	}
	if f.loaded != nil && !f.failed && sameFilterFile(f.loaded, info) {
		return filterReloadResult{}
	}
	cfg, err := config.LoadFilterFile(f.path)
	if err == nil && cfg.UsesDistance() && !f.hasHome {
		err = errDistanceWithoutHome
	}
	if err != nil {
		key := fmt.Sprintf("%d|%d|%d|%s", info.Size(), info.ModTime().UnixNano(), info.Mode(), err.Error())
		shouldLog := !f.failed || f.failKey != key
		f.failed = true
		f.failKey = key
		return filterReloadResult{Err: err, LogFailure: shouldLog}
	}
	f.current.Store(filter.New(cfg))
	f.loaded = info
	f.failed = false
	f.failKey = ""
	return filterReloadResult{Reloaded: true, Config: cfg}
}

func sameFilterFile(a, b os.FileInfo) bool {
	return a != nil && b != nil &&
		os.SameFile(a, b) &&
		a.Mode() == b.Mode() &&
		a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime())
}

func (r *runner) reloadFilter() {
	if r.filter == nil || r.filter.path == "" {
		return
	}
	res := r.filter.reloadIfChanged()
	if res.Reloaded {
		r.log("info", "filter_reloaded", "new posting filter detected and loaded", nil)
		if res.Config.ExplicitlyEmpty() {
			r.log("warn", "filter_empty", "filter configured without conditions; matching every posting", nil)
		}
		return
	}
	if res.Err != nil && res.LogFailure {
		r.log("warn", "filter_reload_failed", "posting filter reload failed; keeping previous filter", map[string]any{
			"error": safeError(res.Err),
		})
	}
}

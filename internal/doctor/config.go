package doctor

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"jobscollector/internal/registry"
)

func (c *checker) configChecks(context.Context) []Check {
	sources := Check{Name: "sources_config", Label: "Sources", Status: OK, Message: plural(len(c.cfg.Sources), "source")}
	if _, err := registry.Build(c.cfg); err != nil {
		sources.Status = Fail
		sources.Message = err.Error()
		sources.Advice = "Correct this source in the config."
	}

	// Names only: values may be secrets.
	var names []string
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "JOBS_COLLECTOR_") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	overrides := "none"
	if len(names) > 0 {
		overrides = strings.Join(names, ", ")
	}

	return []Check{
		{Name: "config", Label: "File", Status: OK, Message: fmt.Sprintf("%s (%s)", c.opts.ConfigPath, c.opts.ConfigSource)},
		{Name: "filter", Label: "Filter", Status: Info, Message: c.opts.Filter},
		sources,
		{Name: "environment", Label: "Overrides", Status: Info, Message: overrides + " (the daemon may have others)"},
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

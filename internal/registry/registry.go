package registry

import (
	"fmt"

	"jobscollector/internal/config"
	"jobscollector/internal/rbc"
	"jobscollector/internal/scotiabank"
	"jobscollector/internal/source"
)

// Build constructs every configured source provider from its adapter options.
func Build(cfg config.Config) (map[string]source.Provider, error) {
	httpSettings := source.HTTPSettings{
		UserAgent:             cfg.UserAgent,
		RequestTimeoutSeconds: cfg.RequestTimeoutSeconds,
		MaxRetries:            cfg.MaxRetries,
		DetailMinIntervalMS:   cfg.DetailMinIntervalMS,
	}
	providers := make(map[string]source.Provider, len(cfg.Sources))
	for _, sc := range cfg.Sources {
		switch sc.Type {
		case "rbc":
			p, err := rbc.NewProvider(sc.Options, httpSettings)
			if err != nil {
				return nil, fmt.Errorf("source %q: %w", sc.ID, err)
			}
			providers[sc.ID] = p
		case "scotiabank":
			p, err := scotiabank.NewProvider(sc.Options, httpSettings)
			if err != nil {
				return nil, fmt.Errorf("source %q: %w", sc.ID, err)
			}
			providers[sc.ID] = p
		default:
			return nil, fmt.Errorf("source %q: unknown source type %q", sc.ID, sc.Type)
		}
	}
	return providers, nil
}

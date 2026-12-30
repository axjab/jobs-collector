package daemon

import (
	"context"
	"io"

	"rbcjobs/internal/config"
)

// Run is implemented in T05.
func Run(ctx context.Context, cfg config.Config, once, full bool, stderr io.Writer) error {
	return nil
}

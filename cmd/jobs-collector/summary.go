package main

import (
	"fmt"
	"io"
	"os"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"jobscollector/internal/config"
)

var summaryKeyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))

func writeConfigSummary(w io.Writer, resolved configPathResolution, cfg config.Config) {
	out := colorprofile.NewWriter(w, os.Environ())
	fmt.Fprintf(out, "%s %s\n", summaryKeyStyle.Render("Config:"), resolved.Path+" ("+resolved.Source+")")
	fmt.Fprintf(out, "%s %s\n", summaryKeyStyle.Render("Filter:"), describeFilter(cfg))
	fmt.Fprintf(out, "%s valid\n", summaryKeyStyle.Render("Status:"))
}

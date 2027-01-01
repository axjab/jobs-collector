package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

var (
	shortHelpSectionStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	shortHelpCommandStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.BrightBlue)
)

const shortHelpCommandColumn = 10
const shortHelpIndent = "          "

func printShortUsage(w io.Writer) {
	out := colorprofile.NewWriter(w, os.Environ())
	section := shortHelpSectionStyle.Render
	command := func(name string) string {
		return shortHelpCommandStyle.Render(name) + strings.Repeat(" ", shortHelpCommandColumn-len(name))
	}

	fmt.Fprintln(out, "jobs-collector — watch job sources and emit posting events")
	fmt.Fprintln(out)

	fmt.Fprintln(out, section("COMMANDS"))
	fmt.Fprintf(out, "  %sjobs-collector run [--config <path>] [--once] [--full]\n", command("run"))
	fmt.Fprintf(out, "  %sValidate silently, then run the daemon\n", shortHelpIndent)
	fmt.Fprintf(out, "  %sjobs-collector validate [--config <path>]\n", command("validate"))
	fmt.Fprintf(out, "  %sValidate config and filter, print the summary, exit 0/1/2\n", shortHelpIndent)
	fmt.Fprintf(out, "  %sjobs-collector\n", command("(none)"))
	fmt.Fprintf(out, "  %sOn a terminal, show config and prompt yes/no/help\n", shortHelpIndent)

	fmt.Fprintln(out)
	fmt.Fprintln(out, section("OPTIONS"))
	fmt.Fprintln(out, "  --config <path>  YAML or JSON config file (optional if a default exists)")
	fmt.Fprintln(out, "  --once           Run one cycle and exit")
	fmt.Fprintln(out, "  --full           Force the full pass first (requires --once)")
	fmt.Fprintln(out, "  -h               Print this short help and exit")
	fmt.Fprintln(out, "  --help           Print the full manual and exit")

	fmt.Fprintln(out)
	fmt.Fprintln(out, section("EXAMPLES"))
	fmt.Fprintln(out, "  jobs-collector validate")
	fmt.Fprintln(out, "  jobs-collector run --config config.yaml")
	fmt.Fprintln(out, "  jobs-collector run --once --full --config config.yaml")

	fmt.Fprintln(out)
	fmt.Fprintln(out, "Run 'jobs-collector --help' for config discovery, filters, and full details.")
}

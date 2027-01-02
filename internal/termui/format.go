package termui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

const (
	logTimestampLayout = "2006-01-02 15:04:05.000Z"
	levelColumnWidth   = 5
)

func formatLogLine(line []byte, profile colorprofile.Profile) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var record map[string]any
	if err := dec.Decode(&record); err != nil {
		return "", false
	}
	if record == nil {
		return "", false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", false
	}
	ts, ok := record["ts"].(string)
	if !ok {
		return "", false
	}
	level, ok := record["level"].(string)
	if !ok {
		return "", false
	}
	if _, ok := record["event"].(string); !ok {
		return "", false
	}
	message, ok := record["message"].(string)
	if !ok {
		return "", false
	}
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return "", false
	}

	timestamp := parsed.UTC().Format(logTimestampLayout)
	levelDisplay := fmt.Sprintf("%-*s", levelColumnWidth, strings.ToUpper(sanitizeControls(level)))
	messageDisplay := sanitizeControls(message)

	keys := make([]string, 0, len(record))
	for k := range record {
		switch k {
		case "ts", "level", "event", "message":
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	styled := profile >= colorprofile.ANSI
	faint := lipgloss.NewStyle().Faint(true)
	renderFaint := func(s string) string {
		if !styled {
			return s
		}
		return faint.Render(s)
	}
	var b strings.Builder
	b.WriteString(renderFaint(timestamp))
	b.WriteString("  ")
	if styled {
		b.WriteString(levelStyle(level).Render(levelDisplay))
	} else {
		b.WriteString(levelDisplay)
	}
	b.WriteString("  ")
	b.WriteString(messageDisplay)
	for _, k := range keys {
		b.WriteString(renderFaint(" · " + sanitizeControls(k) + "=" + formatValue(record[k])))
	}

	var out bytes.Buffer
	writer := colorprofile.Writer{Forward: &out, Profile: profile}
	if _, err := writer.Write([]byte(b.String())); err != nil {
		return "", false
	}
	return out.String(), true
}

func levelStyle(level string) lipgloss.Style {
	switch strings.ToLower(sanitizeControls(level)) {
	case "info":
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.BrightBlue)
	case "warn":
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.BrightYellow)
	case "error":
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.BrightRed)
	default:
		return lipgloss.NewStyle()
	}
}

func formatValue(v any) string {
	switch value := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(value)
	case json.Number:
		return sanitizeControls(value.String())
	case string:
		return formatStringValue(sanitizeControls(value))
	default:
		// For a reader, not a browser: keep <, > and & literal.
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(value); err != nil {
			return strconv.Quote(sanitizeControls(fmt.Sprint(value)))
		}
		return sanitizeControls(strings.TrimSuffix(b.String(), "\n"))
	}
}

func formatStringValue(s string) string {
	if s == "" {
		return strconv.Quote(s)
	}
	for _, r := range s {
		if unicode.IsSpace(r) || r == '"' || r == '\'' || r == '\\' {
			return strconv.Quote(s)
		}
	}
	return s
}

func sanitizeControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

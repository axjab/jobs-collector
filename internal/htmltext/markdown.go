// Package htmltext converts untrusted posting HTML to text.
package htmltext

import (
	"html"
	"regexp"
	"strings"
)

var (
	hiddenRE = regexp.MustCompile(`(?is)<!--.*?-->|<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>`)
	tagRE    = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9]*)[^>]*>|<[^>]*>`)
)

// Line strips tags and entities and collapses whitespace into one line.
func Line(raw string) string {
	s := tagRE.ReplaceAllString(hiddenRE.ReplaceAllString(raw, ""), " ")
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

// Markdown renders HTML as Markdown, keeping paragraphs, headings and lists.
// Inline emphasis and links are dropped so that phrases stay searchable. It
// returns nil when no text remains.
func Markdown(raw string) *string {
	s := hiddenRE.ReplaceAllString(raw, "")
	var w writer
	last := 0
	for _, m := range tagRE.FindAllStringSubmatchIndex(s, -1) {
		w.line.WriteString(s[last:m[0]])
		last = m[1]
		if m[4] >= 0 {
			w.tag(strings.ToLower(s[m[4]:m[5]]), m[3] > m[2])
		}
	}
	w.line.WriteString(s[last:])
	w.flush()
	if w.out.Len() == 0 {
		return nil
	}
	return new(w.out.String())
}

type writer struct {
	out, line strings.Builder
	prefix    string // list or heading marker waiting for its text
	gap       bool   // blank line wanted before the next line
	bullet    bool   // last written line started a list item
	depth     int
}

func (w *writer) tag(name string, closing bool) {
	switch name {
	case "br":
		if strings.TrimSpace(html.UnescapeString(w.line.String())) == "" {
			w.line.Reset()
			w.gap = true
		}
		w.flush()
	case "li":
		w.flush()
		w.prefix = ""
		if !closing {
			w.prefix = strings.Repeat("  ", max(w.depth-1, 0)) + "- "
		}
	case "ul", "ol":
		w.flush()
		if closing {
			w.depth = max(w.depth-1, 0)
		} else {
			w.depth++
		}
		w.gap = true
	case "h1", "h2", "h3", "h4", "h5", "h6":
		w.flush()
		w.prefix = ""
		if !closing {
			w.prefix = strings.Repeat("#", int(name[1]-'0')) + " "
		}
		w.gap = true
	case "p", "div", "table", "tr", "section":
		w.flush()
		w.gap = true
	case "td", "th":
		w.line.WriteByte(' ')
	}
}

// flush writes the pending line, collapsing HTML whitespace.
func (w *writer) flush() {
	text := strings.Join(strings.Fields(html.UnescapeString(w.line.String())), " ")
	w.line.Reset()
	if text == "" {
		return
	}
	bullet := strings.HasSuffix(w.prefix, "- ")
	if w.out.Len() > 0 {
		w.out.WriteByte('\n')
		if w.gap && !(bullet && w.bullet) {
			w.out.WriteByte('\n')
		}
	}
	w.out.WriteString(w.prefix)
	w.out.WriteString(text)
	w.prefix, w.gap, w.bullet = "", false, bullet
}

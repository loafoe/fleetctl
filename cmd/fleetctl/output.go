package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loafoe/fleetctl/pkg/client"
)

// print writes v in the chosen format; def applies without -o. fill builds the table
// format; without one, table falls back to yaml. Colour follows the output (colorOn).
func (g *globals) print(cmd *cobra.Command, v any, def string, fill func(t *table)) error {
	format := g.output
	if format == "" {
		format = def
	}
	w := cmd.OutOrStdout()
	switch format {
	case "json":
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, highlightJSON(string(raw)+"\n", painter(w)))
		return err
	case "yaml":
		return writeYAML(w, v)
	case "table":
		if fill == nil {
			return writeYAML(w, v)
		}
		t := &table{p: painter(w)}
		fill(t)
		return t.render(w)
	default:
		return fmt.Errorf("unknown output format %q (table, yaml or json)", format)
	}
}

// writeYAML renders v through its JSON form, so field names match the API's.
func writeYAML(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(generic); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	_, err = io.WriteString(w, highlightYAML(buf.String(), painter(w)))
	return err
}

// table is a column-aligned table that pads by visible width, so coloured cells line up
// (text/tabwriter counts escape codes as characters).
type table struct {
	p      paint
	header []string
	rows   [][]string
}

// Header sets the column titles (shown bold).
func (t *table) Header(cols ...string) { t.header = cols }

// Row adds a row; cells may be coloured with t.p.
func (t *table) Row(cols ...string) { t.rows = append(t.rows, cols) }

func (t *table) render(w io.Writer) error {
	all := t.rows
	if t.header != nil {
		head := make([]string, len(t.header))
		for i, h := range t.header {
			head[i] = t.p.Bold(h)
		}
		all = append([][]string{head}, t.rows...)
	}
	var widths []int
	for _, r := range all {
		for i, c := range r {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], visibleLen(c))
		}
	}
	var b strings.Builder
	for _, r := range all {
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-visibleLen(c)+3))
			}
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var (
	yamlKey    = regexp.MustCompile(`^(\s*)((?:- )*)([A-Za-z0-9_.\-/]+|"[^"]*"):(\s+(.*))?$`)
	yamlItem   = regexp.MustCompile(`^(\s*)((?:- )+)(.*)$`)
	yamlScalar = regexp.MustCompile(`^(true|false|null|-?[0-9]+(\.[0-9]+)?)$`)
	jsonKey    = regexp.MustCompile(`(?m)^(\s*)("(?:[^"\\]|\\.)*")(:)`)
)

// highlightYAML colours yaml.v3 output: keys cyan, numbers and booleans yellow, list dashes
// dim; block scalars (|, >) are left exactly as they are.
func highlightYAML(text string, p paint) string {
	if !p {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	block := -1 // indent of the key that opened a block scalar; -1: none
	for i, raw := range lines {
		line := strings.TrimSuffix(raw, "\n")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if block >= 0 {
			if strings.TrimSpace(line) == "" || indent > block {
				continue
			}
			block = -1
		}
		value := ""
		if m := yamlKey.FindStringSubmatch(line); m != nil {
			value = m[5]
			line = m[1] + p.Dim(m[2]) + p.Cyan(m[3]) + ":" + paintValue(m[4], m[5], p)
			if strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") {
				block = len(m[1]) + len(m[2])
			}
		} else if m := yamlItem.FindStringSubmatch(line); m != nil {
			line = m[1] + p.Dim(m[2]) + paintValue("", m[3], p)
		}
		lines[i] = line + raw[len(strings.TrimSuffix(raw, "\n")):]
	}
	return strings.Join(lines, "")
}

// paintValue colours a YAML value after its separator (sep keeps the spacing).
func paintValue(sep, value string, p paint) string {
	if value == "" {
		return sep
	}
	lead := strings.TrimSuffix(sep, value)
	if yamlScalar.MatchString(value) {
		return lead + p.Yellow(value)
	}
	return lead + value
}

// highlightJSON colours object keys cyan.
func highlightJSON(text string, p paint) string {
	if !p {
		return text
	}
	return jsonKey.ReplaceAllStringFunc(text, func(m string) string {
		sub := jsonKey.FindStringSubmatch(m)
		return sub[1] + p.Cyan(sub[2]) + sub[3]
	})
}

// imported reports an import: what was adopted, what changed in the stored stack file.
func (g *globals) imported(cmd *cobra.Command, res client.ImportResult, what, next string) error {
	if g.machineOutput() {
		return g.print(cmd, res, "yaml", nil)
	}
	w := cmd.ErrOrStderr()
	p := painter(w)
	fmt.Fprintf(w, "%s %s.\n", p.Green("Imported"), what)
	if len(res.Removed) > 0 {
		fmt.Fprintf(w, "Dropped from the stored stack file (machine-local): %s\n", strings.Join(res.Removed, ", "))
	}
	if len(res.Unmapped) > 0 {
		fmt.Fprintf(w, "Kept as-is, outside the spec: %s\n", strings.Join(res.Unmapped, ", "))
	}
	for _, warning := range res.Warnings {
		fmt.Fprintf(w, "%s %s\n", p.Yellow("Warning:"), warning)
	}
	fmt.Fprintf(w, "Next: %s\n", next)
	return nil
}

// age is kubectl-style: 45s, 12m, 5h, 3d.
func age(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return shortDuration(time.Since(t))
}

func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

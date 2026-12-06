// Package report renders audit results as text, JSON, GitHub annotations,
// Markdown or SARIF.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/amirparsadd/imgaudit/internal/audit"
)

// Output formats.
const (
	FormatText     = "text"
	FormatJSON     = "json"
	FormatGitHub   = "github"
	FormatMarkdown = "markdown"
	FormatSARIF    = "sarif"
)

// Formats lists every supported format.
var Formats = []string{FormatText, FormatJSON, FormatGitHub, FormatMarkdown, FormatSARIF}

// Options tweak rendering.
type Options struct {
	Offline bool
	Version string
}

// Write renders res to w in the given format.
func Write(w io.Writer, format string, res *audit.Result, opts Options) error {
	var s string
	switch format {
	case FormatText:
		s = text(res, opts)
	case FormatJSON:
		b, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		s = string(b) + "\n"
	case FormatGitHub:
		s = github(res)
	case FormatMarkdown:
		s = markdown(res)
	case FormatSARIF:
		b, err := sarif(res, opts)
		if err != nil {
			return err
		}
		s = string(b) + "\n"
	default:
		return fmt.Errorf("unknown format %q", format)
	}
	_, err := io.WriteString(w, s)
	return err
}

func icon(s audit.Severity) string {
	switch s {
	case audit.SeverityError:
		return "✖"
	case audit.SeverityWarn:
		return "▲"
	case audit.SeverityInfo:
		return "ℹ"
	}
	return "-"
}

func text(res *audit.Result, opts Options) string {
	var b strings.Builder
	for _, f := range res.Findings {
		fmt.Fprintf(&b, "%s %s:%d  [%s]  %s\n", icon(f.Severity), f.File, f.Line, f.Rule, f.Message)
	}
	errs, warns := res.Counts()
	fmt.Fprintf(&b, "\n%d error(s), %d warning(s) · %d image reference(s)", errs, warns, res.Stats.References)
	if res.Stats.SkippedDynamic > 0 {
		fmt.Fprintf(&b, ", %d skipped (unresolvable variables)", res.Stats.SkippedDynamic)
	}
	if opts.Offline {
		b.WriteString(" · offline mode")
	}
	b.WriteString("\n")
	return b.String()
}

var (
	dataEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	propEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
)

func github(res *audit.Result) string {
	var b strings.Builder
	for _, f := range res.Findings {
		level := "error"
		switch f.Severity {
		case audit.SeverityWarn:
			level = "warning"
		case audit.SeverityInfo:
			level = "notice"
		case audit.SeverityError:
		}
		fmt.Fprintf(&b, "::%s file=%s,line=%d,title=%s::%s\n", level,
			propEscaper.Replace(f.File), f.Line, propEscaper.Replace("imgaudit "+f.Rule), dataEscaper.Replace(f.Message))
	}
	return b.String()
}

func markdown(res *audit.Result) string {
	var b strings.Builder
	b.WriteString("## imgaudit\n\n")
	if len(res.Findings) == 0 {
		fmt.Fprintf(&b, "✅ No image issues found across %d reference(s).\n", res.Stats.References)
		return b.String()
	}
	errs, warns := res.Counts()
	fmt.Fprintf(&b, "**%d error(s), %d warning(s)** across %d reference(s).\n\n", errs, warns, res.Stats.References)
	b.WriteString("| Severity | Location | Rule | Problem |\n|---|---|---|---|\n")
	for _, f := range res.Findings {
		fmt.Fprintf(&b, "| %s | `%s:%d` | `%s` | %s |\n", f.Severity, f.File, f.Line, f.Rule,
			strings.ReplaceAll(f.Message, "|", `\|`))
	}
	return b.String()
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

type sarifArtifact struct {
	URI string `json:"uri"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifDriver struct {
	Name    string      `json:"name"`
	Version string      `json:"version,omitempty"`
	Rules   []sarifRule `json:"rules"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

func sarif(res *audit.Result, opts Options) ([]byte, error) {
	ids := make([]string, 0, len(audit.RuleDescriptions))
	for id := range audit.RuleDescriptions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rules := make([]sarifRule, 0, len(ids))
	for _, id := range ids {
		rules = append(rules, sarifRule{ID: id, ShortDescription: sarifMessage{Text: audit.RuleDescriptions[id]}})
	}

	results := make([]sarifResult, 0, len(res.Findings))
	for _, f := range res.Findings {
		level := "error"
		switch f.Severity {
		case audit.SeverityWarn:
			level = "warning"
		case audit.SeverityInfo:
			level = "note"
		case audit.SeverityError:
		}
		results = append(results, sarifResult{
			RuleID:  f.Rule,
			Level:   level,
			Message: sarifMessage{Text: f.Message},
			Locations: []sarifLocation{{PhysicalLocation: sarifPhysical{
				ArtifactLocation: sarifArtifact{URI: f.File},
				Region:           sarifRegion{StartLine: f.Line},
			}}},
		})
	}

	run := sarifRun{Results: results}
	run.Tool.Driver = sarifDriver{Name: "imgaudit", Version: opts.Version, Rules: rules}
	return json.MarshalIndent(sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs:    []sarifRun{run},
	}, "", "  ")
}

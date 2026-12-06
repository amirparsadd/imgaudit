package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/amirparsadd/imgaudit/internal/audit"
)

func sample() *audit.Result {
	return &audit.Result{
		Findings: []audit.Finding{
			{File: "a.yml", Line: 3, Image: "nginx", Rule: "mutable-tag", Severity: audit.SeverityError, Message: "bad\nline | pipe"},
			{File: "b,c:d.yml", Line: 9, Image: "x", Rule: "eol", Severity: audit.SeverityWarn, Message: "soon"},
		},
		Stats: audit.Stats{References: 4},
	}
}

func render(t *testing.T, format string, res *audit.Result) string {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, format, res, Options{Version: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestGitHubEscaping(t *testing.T) {
	out := render(t, FormatGitHub, sample())
	if !strings.Contains(out, "::error file=a.yml,line=3,title=imgaudit mutable-tag::bad%0Aline | pipe\n") {
		t.Errorf("unexpected error annotation:\n%s", out)
	}
	if !strings.Contains(out, "::warning file=b%2Cc%3Ad.yml,line=9,") {
		t.Errorf("file property not escaped:\n%s", out)
	}
}

func TestMarkdownEscapesPipes(t *testing.T) {
	out := render(t, FormatMarkdown, sample())
	if !strings.Contains(out, `line \| pipe`) {
		t.Errorf("pipe not escaped:\n%s", out)
	}
	clean := render(t, FormatMarkdown, &audit.Result{Findings: []audit.Finding{}})
	if !strings.Contains(clean, "✅") {
		t.Errorf("clean report = %q", clean)
	}
}

func TestJSONAndSARIF(t *testing.T) {
	var j struct {
		Findings []audit.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(render(t, FormatJSON, sample())), &j); err != nil || len(j.Findings) != 2 {
		t.Fatalf("json: err=%v findings=%d", err, len(j.Findings))
	}

	var s struct {
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name    string `json:"name"`
					Version string `json:"version"`
					Rules   []struct {
						ID string `json:"id"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID string `json:"ruleId"`
				Level  string `json:"level"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(render(t, FormatSARIF, sample())), &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != "2.1.0" || len(s.Runs) != 1 {
		t.Fatalf("sarif header = %+v", s)
	}
	r := s.Runs[0]
	if r.Tool.Driver.Name != "imgaudit" || r.Tool.Driver.Version != "1.2.3" || len(r.Tool.Driver.Rules) != len(audit.AllRules) {
		t.Errorf("driver = %+v", r.Tool.Driver)
	}
	if len(r.Results) != 2 || r.Results[0].Level != "error" || r.Results[1].Level != "warning" {
		t.Errorf("results = %+v", r.Results)
	}
}

func TestTextSummary(t *testing.T) {
	out := render(t, FormatText, sample())
	if !strings.Contains(out, "1 error(s), 1 warning(s) · 4 image reference(s)") {
		t.Errorf("summary missing:\n%s", out)
	}
	if err := Write(&bytes.Buffer{}, "nope", sample(), Options{}); err == nil {
		t.Error("unknown format must fail")
	}
}

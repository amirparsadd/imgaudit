package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amirparsadd/imgaudit/internal/eol"
	"github.com/amirparsadd/imgaudit/internal/registry"
)

func mock(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/eol/postgresql.json":
			writeJSON(w, 200, []map[string]string{{"cycle": "16", "eol": "2099-01-01"}, {"cycle": "12", "eol": "2024-11-14"}})
			return
		case p == "/token":
			writeJSON(w, 200, map[string]string{"token": "tok"})
			return
		case !strings.HasPrefix(p, "/v2/"):
			writeJSON(w, 404, map[string]string{})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="mock"`)
			writeJSON(w, 401, map[string]string{})
			return
		}
		both := []any{
			map[string]any{"digest": "sha256:aaa", "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
			map[string]any{"digest": "sha256:bbb", "platform": map[string]string{"os": "linux", "architecture": "arm64"}},
		}
		switch {
		case strings.HasSuffix(p, "/manifests/missing"):
			writeJSON(w, 404, map[string]string{})
		case strings.HasSuffix(p, "/manifests/amd-only"):
			writeJSON(w, 200, map[string]any{"manifests": []any{
				both[0],
				map[string]any{"digest": "sha256:att", "platform": map[string]string{"os": "unknown", "architecture": "unknown"}},
			}})
		case strings.HasSuffix(p, "/manifests/sha256:aaa"), strings.HasSuffix(p, "/manifests/sha256:bbb"):
			writeJSON(w, 200, map[string]any{"config": map[string]string{"digest": "sha256:cfg"}})
		case strings.Contains(p, "/manifests/"):
			writeJSON(w, 200, map[string]any{"manifests": both}) // multi, latest, 12, 16, ...
		case strings.HasSuffix(p, "/blobs/sha256:cfg"):
			created := "2026-12-01T00:00:00Z"
			switch {
			case strings.Contains(p, "/old/"):
				created = "2019-01-01T00:00:00Z"
			case strings.Contains(p, "/epoch/"):
				created = "1970-01-01T00:00:00Z"
			}
			writeJSON(w, 200, map[string]string{"created": created, "architecture": "amd64", "os": "linux"})
		default:
			writeJSON(w, 404, map[string]string{})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func where(res *Result, rule string) []string {
	var out []string
	for _, f := range res.Findings {
		if f.Rule == rule {
			out = append(out, filepath.Base(f.File)+":"+strconv.Itoa(f.Line))
		}
	}
	sort.Strings(out)
	return out
}

func fixture(t *testing.T, host string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "docker-compose.yml", `services:
  a:
    image: `+host+`/team/app:missing
  b:
    image: `+host+`/team/app:amd-only
  c:
    image: `+host+`/team/app:latest
  d:
    image: `+host+`/library/postgres:12
  e:
    image: `+host+`/library/postgres:16
  f:
    image: `+host+`/old/thing:multi
  g:
    image: ${REGISTRY}/dynamic:1
  h:
    image: `+host+`/team/app:missing # imgaudit-ignore: tag-not-found
`)
	write(t, root, "Dockerfile", "ARG V=multi\nFROM "+host+"/team/app:${V} AS build\nFROM build\nFROM scratch\n")
	write(t, root, ".github/workflows/ci.yml", "jobs:\n  t:\n    container: "+host+"/team/app:missing\n    services:\n      db:\n        image: "+host+"/library/postgres:16\n")
	return root
}

func TestRunOnline(t *testing.T) {
	srv := mock(t)
	host := strings.TrimPrefix(srv.URL, "http://")
	root := fixture(t, host)

	res, err := Run(context.Background(), Options{
		Root:        root,
		Online:      true,
		Now:         time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
		MaxAgeDays:  730,
		EOLWarnDays: 90,
		Registry:    registry.NewClient(),
		EOL:         eol.NewClient(srv.URL + "/eol"),
	})
	if err != nil {
		t.Fatal(err)
	}

	expect := map[string][]string{
		RuleTagNotFound: {"ci.yml:3", "docker-compose.yml:3"}, // line 17 is suppressed inline
		RuleMutableTag:  {"docker-compose.yml:7"},
		RuleMissingArch: {"docker-compose.yml:5"}, // attestation entry must not count as a platform
		RuleEOL:         {"docker-compose.yml:9"}, // postgres:12 only
		RuleStaleImage:  {"docker-compose.yml:13"},
	}
	for rule, want := range expect {
		if got := where(res, rule); !reflect.DeepEqual(got, want) {
			t.Errorf("%s at %v, want %v", rule, got, want)
		}
	}
	if got := where(res, RuleUnverifiable); len(got) != 0 {
		t.Errorf("unexpected unverifiable findings: %v", got)
	}
	for _, f := range res.Findings {
		if strings.HasSuffix(f.File, "Dockerfile") {
			t.Errorf("Dockerfile (ARG default, stage alias, scratch) should be clean, got %+v", f)
		}
	}
	if res.Stats.SkippedDynamic != 1 {
		t.Errorf("skipped dynamic = %d, want 1", res.Stats.SkippedDynamic)
	}
	for _, f := range res.Findings {
		if f.Rule == RuleEOL && f.Severity != SeverityError {
			t.Errorf("past EOL must be an error, got %s", f.Severity)
		}
		if f.Rule == RuleMissingArch && !strings.Contains(f.Message, "linux/arm64") {
			t.Errorf("missing-arch message = %q", f.Message)
		}
	}
}

func TestEpochZeroCreatedNotStale(t *testing.T) {
	srv := mock(t)
	host := strings.TrimPrefix(srv.URL, "http://")
	root := t.TempDir()
	write(t, root, "docker-compose.yml", "services:\n  a:\n    image: "+host+"/epoch/thing:multi\n")

	res, err := Run(context.Background(), Options{
		Root:        root,
		Online:      true,
		Now:         time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
		MaxAgeDays:  730,
		EOLWarnDays: 90,
		Registry:    registry.NewClient(),
		EOL:         eol.NewClient(srv.URL + "/eol"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := where(res, RuleStaleImage); len(got) != 0 {
		t.Errorf("epoch-zero Created produced stale-image at %v", got)
	}
}

func TestRunOffline(t *testing.T) {
	root := fixture(t, "127.0.0.1:1")
	res, err := Run(context.Background(), Options{Root: root, Online: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Findings {
		if f.Rule != RuleMutableTag {
			t.Errorf("offline mode produced %s", f.Rule)
		}
	}
	if got := where(res, RuleMutableTag); !reflect.DeepEqual(got, []string{"docker-compose.yml:7"}) {
		t.Errorf("mutable-tag at %v", got)
	}
}

func TestIgnoreOptions(t *testing.T) {
	root := fixture(t, "127.0.0.1:1")
	res, err := Run(context.Background(), Options{Root: root, IgnoreRules: []string{RuleMutableTag}})
	if err != nil || len(res.Findings) != 0 {
		t.Fatalf("ignore-rule: err=%v findings=%v", err, res.Findings)
	}
	res, err = Run(context.Background(), Options{Root: root, IgnoreImages: []string{"127.0.0.1:1/team/*"}})
	if err != nil || len(res.Findings) != 0 {
		t.Fatalf("ignore-image: err=%v findings=%v", err, res.Findings)
	}
}

func TestMutableTagMessages(t *testing.T) {
	root := t.TempDir()
	write(t, root, "compose.yaml", "services:\n  a:\n    image: nginx\n  b:\n    image: redis:latest\n  c:\n    image: nginx@sha256:abc\n")
	res, err := Run(context.Background(), Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 2 {
		t.Fatalf("findings = %+v, want 2 (digest-pinned image is fine)", res.Findings)
	}
	if !strings.Contains(res.Findings[0].Message, "No tag given") || !strings.Contains(res.Findings[1].Message, "`latest`") {
		t.Errorf("messages = %q / %q", res.Findings[0].Message, res.Findings[1].Message)
	}
}

package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func mockRegistry(t *testing.T, tokenHits *atomic.Int32) string {
	t.Helper()
	var srv *httptest.Server
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenHits.Add(1)
			writeJSON(w, 200, map[string]string{"token": "tok"})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="mock",scope="repository:team/app:pull"`, srv.URL))
			writeJSON(w, 401, map[string]string{})
			return
		}
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/manifests/missing"):
			writeJSON(w, 404, map[string]string{})
		case strings.HasSuffix(p, "/manifests/forbidden"):
			writeJSON(w, 403, map[string]string{})
		case strings.HasSuffix(p, "/manifests/multi"):
			writeJSON(w, 200, map[string]any{"manifests": []any{
				map[string]any{"digest": "sha256:aaa", "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
				map[string]any{"digest": "sha256:bbb", "platform": map[string]string{"os": "linux", "architecture": "arm64", "variant": "v8"}},
				map[string]any{"digest": "sha256:att", "platform": map[string]string{"os": "unknown", "architecture": "unknown"}},
			}})
		case strings.HasSuffix(p, "/manifests/single"), strings.HasSuffix(p, "/manifests/sha256:aaa"):
			writeJSON(w, 200, map[string]any{"config": map[string]string{"digest": "sha256:cfg"}})
		case strings.HasSuffix(p, "/blobs/sha256:cfg"):
			writeJSON(w, 200, map[string]string{"created": "2020-01-02T03:04:05.123456789Z", "architecture": "amd64", "os": "linux"})
		default:
			writeJSON(w, 404, map[string]string{})
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestInspect(t *testing.T) {
	var hits atomic.Int32
	host := mockRegistry(t, &hits)
	c := NewClient()
	ctx := context.Background()

	multi := c.Inspect(ctx, host, "team/app", "multi")
	if multi.Status != StatusOK {
		t.Fatalf("multi status = %v (%s)", multi.Status, multi.Reason)
	}
	if want := []string{"linux/amd64", "linux/arm64/v8"}; !reflect.DeepEqual(multi.Platforms, want) {
		t.Errorf("platforms = %v, want %v (attestation entry must be ignored)", multi.Platforms, want)
	}
	if multi.Created.Year() != 2020 {
		t.Errorf("created = %v", multi.Created)
	}

	single := c.Inspect(ctx, host, "team/app", "single")
	if single.Status != StatusOK || !reflect.DeepEqual(single.Platforms, []string{"linux/amd64"}) {
		t.Errorf("single = %+v", single)
	}

	if got := c.Inspect(ctx, host, "team/app", "missing"); got.Status != StatusMissing {
		t.Errorf("missing status = %v", got.Status)
	}

	forbidden := c.Inspect(ctx, host, "team/app", "forbidden")
	if forbidden.Status != StatusUnverifiable || !strings.Contains(forbidden.Reason, "403") {
		t.Errorf("forbidden = %+v", forbidden)
	}

	if hits.Load() != 1 {
		t.Errorf("token endpoint hit %d times, want 1 (token must be cached per repository)", hits.Load())
	}
}

func TestInspectUnreachable(t *testing.T) {
	got := NewClient().Inspect(context.Background(), "127.0.0.1:1", "x/y", "1")
	if got.Status != StatusUnverifiable {
		t.Errorf("status = %v, want unverifiable", got.Status)
	}
}

func TestParseChallenge(t *testing.T) {
	got := parseChallenge(`Bearer realm="https://auth.docker.io/token",service="registry.docker.io"`)
	if got["realm"] != "https://auth.docker.io/token" || got["service"] != "registry.docker.io" {
		t.Errorf("got %v", got)
	}
	if parseChallenge(`Basic realm="x"`) != nil {
		t.Error("basic challenge must not be treated as bearer")
	}
}

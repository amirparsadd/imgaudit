package eol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newTestClient(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/postgresql.json":
			_, _ = w.Write([]byte(`[{"cycle":"16","eol":"2099-01-01"},{"cycle":"12","eol":"2024-11-14"},{"cycle":"15","eol":false}]`))
		case "/debian.json":
			_, _ = w.Write([]byte(`[{"cycle":"12","eol":"2028-06-30"},{"cycle":"10","eol":true}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL)
}

func TestLookup(t *testing.T) {
	c := newTestClient(t)
	ctx := context.Background()

	if l := c.Lookup(ctx, "library/postgres", "12-alpine"); l == nil || l.Cycle != "12" || l.EOL.IsZero() || l.EOL.Year() != 2024 {
		t.Errorf("postgres:12-alpine = %+v", l)
	}
	if l := c.Lookup(ctx, "library/postgres", "16.2"); l == nil || l.Cycle != "16" {
		t.Errorf("postgres:16.2 = %+v (should fall back to major cycle)", l)
	}
	if l := c.Lookup(ctx, "library/postgres", "15"); l == nil || !l.EOL.IsZero() {
		t.Errorf("postgres:15 = %+v, want a cycle without EOL date", l)
	}
	if l := c.Lookup(ctx, "library/postgres", "99"); l != nil {
		t.Errorf("unknown cycle = %+v, want nil", l)
	}
	if l := c.Lookup(ctx, "team/app", "1"); l != nil {
		t.Errorf("unknown image = %+v, want nil", l)
	}
	if l := c.Lookup(ctx, "library/postgres", "latest"); l != nil {
		t.Errorf("non-numeric tag = %+v, want nil", l)
	}
	if l := c.Lookup(ctx, "library/debian", "bookworm-slim"); l == nil || l.Cycle != "12" {
		t.Errorf("debian:bookworm-slim = %+v", l)
	}
	if l := c.Lookup(ctx, "library/debian", "10"); l == nil || l.EOL.IsZero() {
		t.Errorf("debian:10 (eol=true) = %+v", l)
	}
	if l := c.Lookup(ctx, "library/redis", "7"); l != nil {
		t.Errorf("api 404 = %+v, want nil", l)
	}
}

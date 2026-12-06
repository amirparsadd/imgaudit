package refs

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestParseRef(t *testing.T) {
	cases := []struct {
		in   string
		want Ref
	}{
		{"nginx", Ref{Registry: "docker.io", Repo: "library/nginx", Tag: "latest", ImplicitTag: true}},
		{"nginx:latest", Ref{Registry: "docker.io", Repo: "library/nginx", Tag: "latest"}},
		{"nginx:1.27", Ref{Registry: "docker.io", Repo: "library/nginx", Tag: "1.27"}},
		{"ghcr.io/org/app:v1", Ref{Registry: "ghcr.io", Repo: "org/app", Tag: "v1"}},
		{"localhost:5000/team/app:2", Ref{Registry: "localhost:5000", Repo: "team/app", Tag: "2"}},
		{"org/app@sha256:abc", Ref{Registry: "docker.io", Repo: "org/app", Digest: "sha256:abc"}},
		{"quay.io/a/b:1@sha256:abc", Ref{Registry: "quay.io", Repo: "a/b", Tag: "1", Digest: "sha256:abc"}},
	}
	for _, c := range cases {
		if got := ParseRef(c.in); got != c.want {
			t.Errorf("ParseRef(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestInterpolate(t *testing.T) {
	cases := []struct {
		in   string
		vars map[string]string
		want string
		ok   bool
	}{
		{"${REG:-docker.io}/app:${V:-1}", nil, "docker.io/app:1", true},
		{"${REG}/app", nil, "/app", false},
		{"$X", map[string]string{"X": "v"}, "v", true},
		{"${X:-d}", map[string]string{"X": "set"}, "set", true},
		{"plain:1", nil, "plain:1", true},
	}
	for _, c := range cases {
		got, ok := Interpolate(c.in, c.vars)
		if got != c.want || ok != c.ok {
			t.Errorf("Interpolate(%q) = %q,%v want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func refsOf(f []found) []string {
	var out []string
	for _, x := range f {
		out = append(out, x.ref)
	}
	return out
}

func TestParseDockerfile(t *testing.T) {
	src := "ARG V=1.2\n" +
		"FROM alpine:${V} AS build\n" +
		"FROM build\n" +
		"FROM scratch\n" +
		"FROM --platform=$BUILDPLATFORM golang:1.23 AS g\n" +
		"FROM ${UNSET}/base:1\n"
	got := parseDockerfile([]byte(src))
	if want := []string{"alpine:1.2", "golang:1.23", ""}; !reflect.DeepEqual(refsOf(got), want) {
		t.Fatalf("refs = %v, want %v", refsOf(got), want)
	}
	if got[0].line != 2 || got[1].line != 5 {
		t.Errorf("lines = %d,%d want 2,5", got[0].line, got[1].line)
	}
}

func TestParseComposeAndWorkflow(t *testing.T) {
	compose := `services:
  a:
    image: nginx:1.27
  b:
    image: "${REG:-ghcr.io/org}/app:2"
  c:
    build: .
---
services:
  d:
    image: redis:7 # trailing comment
`
	if got, want := refsOf(parseYAML([]byte(compose), false)), []string{"nginx:1.27", "ghcr.io/org/app:2", "redis:7"}; !reflect.DeepEqual(got, want) {
		t.Errorf("compose refs = %v, want %v", got, want)
	}

	workflow := `jobs:
  t:
    container: node:20
    steps:
      - uses: docker://alpine:3.19
      - uses: some/action@v1
        with:
          image: not-an-image-ref
      - run: echo
    services:
      db:
        image: postgres:16
  u:
    container:
      image: ruby:3.3
    runs-on: ${{ matrix.os }}
    steps:
      - uses: docker://${{ matrix.img }}
`
	got := refsOf(parseYAML([]byte(workflow), true))
	sort.Strings(got)
	want := []string{"alpine:3.19", "node:20", "postgres:16", "ruby:3.3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("workflow refs = %v, want %v", got, want)
	}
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

func TestCollect(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docker-compose.yml", "services:\n  a:\n    image: nginx # imgaudit-ignore: mutable-tag\n  b:\n    # imgaudit-ignore\n    image: redis\n  c:\n    image: mysql\n")
	write(t, root, "Dockerfile", "FROM alpine:3.20\n")
	write(t, root, ".github/workflows/ci.yml", "jobs:\n  t:\n    container: node:20\n")
	write(t, root, "node_modules/x/Dockerfile", "FROM should-be-skipped\n")
	write(t, root, "examples/Dockerfile", "FROM excluded-example\n")
	write(t, root, "README.md", "image: not-scanned\n")

	occ, err := Collect(root, []string{"examples"})
	if err != nil {
		t.Fatal(err)
	}
	byImage := map[string]Occurrence{}
	for _, o := range occ {
		byImage[o.Raw] = o
	}
	for _, skipped := range []string{"should-be-skipped", "excluded-example", "not-scanned"} {
		if _, found := byImage[skipped]; found {
			t.Errorf("%s should not have been scanned", skipped)
		}
	}
	for _, want := range []string{"nginx", "redis", "mysql", "alpine:3.20", "node:20"} {
		if _, found := byImage[want]; !found {
			t.Errorf("missing reference %s (got %d refs)", want, len(occ))
		}
	}
	if !reflect.DeepEqual(byImage["nginx"].Ignore, []string{"mutable-tag"}) {
		t.Errorf("same-line ignore = %v", byImage["nginx"].Ignore)
	}
	if !reflect.DeepEqual(byImage["redis"].Ignore, []string{"*"}) {
		t.Errorf("line-above ignore = %v", byImage["redis"].Ignore)
	}
	if len(byImage["mysql"].Ignore) != 0 {
		t.Errorf("ignore leaked onto next image: %v", byImage["mysql"].Ignore)
	}
	if byImage["node:20"].Kind != KindWorkflow {
		t.Errorf("workflow kind = %s", byImage["node:20"].Kind)
	}
}

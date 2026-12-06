package refs

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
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
	cases := []struct {
		name string
		src  string
		refs []string
		line []int
	}{
		{
			name: "stage aliases, scratch and dynamic refs",
			src: "ARG V=1.2\n" +
				"FROM alpine:${V} AS build\n" +
				"FROM build\n" +
				"FROM scratch\n" +
				"FROM --platform=$BUILDPLATFORM golang:1.23 AS g\n" +
				"FROM ${UNSET}/base:1\n",
			refs: []string{"alpine:1.2", "golang:1.23", ""},
			line: []int{2, 5, 0},
		},
		{
			name: "multi-line FROM continuation",
			src: "FROM python:3.14-slim@sha256:0123456789abcdef \\\n" +
				"    AS python-base\n" +
				"FROM python-base\n",
			refs: []string{"python:3.14-slim@sha256:0123456789abcdef"},
			line: []int{1},
		},
		{
			name: "ARG referencing another ARG",
			src: "ARG A=29.10\n" +
				"ARG B=${A}\n" +
				"FROM dockereng/cli-bin:${B}\n",
			refs: []string{"dockereng/cli-bin:29.10"},
			line: []int{3},
		},
		{
			name: "comment continues do not swallow the next instruction",
			src: "# a note \\\n" +
				"FROM alpine:3.20\n",
			refs: []string{"alpine:3.20"},
			line: []int{2},
		},
		{
			name: "stage alias built from ARG interpolation",
			src: "ARG UBUNTU_VER=22\n" +
				"FROM alpine:3.20 AS deps-22\n" +
				"FROM deps-${UBUNTU_VER} AS final\n",
			refs: []string{"alpine:3.20"},
			line: []int{2},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseDockerfile([]byte(c.src))
			if !reflect.DeepEqual(refsOf(got), c.refs) {
				t.Fatalf("refs = %v, want %v", refsOf(got), c.refs)
			}
			for i, line := range c.line {
				if line != 0 && got[i].line != line {
					t.Errorf("line %d = %d, want %d", i, got[i].line, line)
				}
			}
		})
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

func TestParseHCL(t *testing.T) {
	src := `variable "DHI_REF" {
  default = "dhi.io/node:22@sha256:0123456789abcdef"
}

variable "ALPINE_IMAGE" {
  default = "alpine:3.20"
}

variable "IMAGE_BASE_NAME" {
  default = "n8n"
}

variable "NODE_VERSION" {
  default = "22"
}

variable "MIRROR_IMAGE" {
  default = "${ALPINE_IMAGE}"
}

locals {
  PYTHON_IMAGE = "python:3.12-slim"
  IMAGE_TAG    = "latest"
}

target "x" {
  args = {
    BUILDER_IMAGE   = "n8n-builder:snapshot"
    N8N_VERSION     = "snapshot"
    NODE_IMAGE      = "node:22"
    RUNTIME_IMAGE   = DHI_REF
    IMAGE_BASE_NAME = "n8n"
  }
}

variable "REGISTRY_IMAGE" {
  default = "onyxdotapp/craft-runtime"
}
`
	got := parseHCL([]byte(src), "docker-bake.hcl")
	want := []struct {
		raw  string
		ref  string
		line int
	}{
		{"dhi.io/node:22@sha256:0123456789abcdef", "dhi.io/node:22@sha256:0123456789abcdef", 2},
		{"alpine:3.20", "alpine:3.20", 6},
		{"${ALPINE_IMAGE}", "alpine:3.20", 18},
		{"python:3.12-slim", "python:3.12-slim", 22},
		{"n8n-builder:snapshot", "n8n-builder:snapshot", 28},
		{"node:22", "node:22", 30},
		{"DHI_REF", "dhi.io/node:22@sha256:0123456789abcdef", 31},
	}
	if len(got) != len(want) {
		t.Fatalf("parseHCL returned %d refs, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].raw != w.raw || got[i].ref != w.ref || got[i].line != w.line {
			t.Errorf("ref %d = %q -> %q line %d, want %q -> %q line %d",
				i, got[i].raw, got[i].ref, got[i].line, w.raw, w.ref, w.line)
		}
	}
	if got := parseHCL([]byte("variable {"), "bad.hcl"); len(got) != 0 {
		t.Errorf("malformed HCL yielded %d refs, want 0", len(got))
	}
	for _, f := range got {
		if strings.Contains(f.raw, "onyxdotapp/craft-runtime") || strings.Contains(f.ref, "onyxdotapp/craft-runtime") {
			t.Errorf("output image name REGISTRY_IMAGE was flagged as a ref: %+v", f)
		}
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
	write(t, root, "docker-bake.hcl", "variable \"BASE_IMAGE\" {\n  default = \"alpine:3.20-bake\"\n}\n")
	write(t, root, "node_modules/x/Dockerfile", "FROM should-be-skipped\n")
	write(t, root, "dist/Dockerfile", "FROM dist-should-be-skipped\n")
	write(t, root, "build/Dockerfile", "FROM build-is-scanned\n")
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
	for _, skipped := range []string{"should-be-skipped", "dist-should-be-skipped", "excluded-example", "not-scanned"} {
		if _, found := byImage[skipped]; found {
			t.Errorf("%s should not have been scanned", skipped)
		}
	}
	for _, want := range []string{"nginx", "redis", "mysql", "alpine:3.20", "node:20", "alpine:3.20-bake", "build-is-scanned"} {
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
	if byImage["alpine:3.20-bake"].Kind != KindHCL {
		t.Errorf("hcl kind = %s", byImage["alpine:3.20-bake"].Kind)
	}
	if byImage["alpine:3.20-bake"].Line != 2 {
		t.Errorf("hcl line = %d, want 2", byImage["alpine:3.20-bake"].Line)
	}
}

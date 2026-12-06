// Package refs finds container image references in Dockerfiles, Compose files
// and GitHub Actions workflows.
package refs

import (
	"bytes"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Kind is the type of file a reference was found in.
type Kind string

// File kinds.
const (
	KindDockerfile Kind = "dockerfile"
	KindCompose    Kind = "compose"
	KindWorkflow   Kind = "workflow"
)

// Occurrence is a single image reference at a location in a file.
type Occurrence struct {
	File   string
	Kind   Kind
	Line   int
	Raw    string   // as written in the file
	Ref    string   // after variable interpolation; empty when it cannot be resolved
	Ignore []string // rule IDs suppressed by an inline comment; "*" suppresses all
}

type found struct {
	line int
	raw  string
	ref  string // empty when unresolvable
}

var skipDirs = map[string]bool{
	"node_modules": true, ".git": true, "vendor": true, "dist": true,
	"build": true, ".next": true, ".venv": true, "target": true,
}

var (
	dockerfileRe = regexp.MustCompile(`(?i)^(dockerfile(\..+)?|.+\.dockerfile|containerfile)$`)
	composeRe    = regexp.MustCompile(`(?i)^(docker-)?compose([.-].+)?\.ya?ml$`)
	workflowRe   = regexp.MustCompile(`(^|/)\.github/workflows/[^/]+\.ya?ml$`)
	argRe        = regexp.MustCompile(`(?i)^\s*ARG\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	fromRe       = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?`)
	commentRe    = regexp.MustCompile(`\s+#.*$`)
	ignoreRe     = regexp.MustCompile(`imgaudit-ignore:?[ \t]*([\w, \t-]*)`)
	varRe        = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?-)([^}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
)

func classify(p string) (Kind, bool) {
	base := filepath.Base(p)
	slash := filepath.ToSlash(p)
	switch {
	case dockerfileRe.MatchString(base):
		return KindDockerfile, true
	case workflowRe.MatchString(slash):
		return KindWorkflow, true
	case composeRe.MatchString(base):
		return KindCompose, true
	}
	return "", false
}

// Collect scans root (a directory or a single file) and returns every image
// reference it finds. Paths matching exclude (globs or directory prefixes,
// relative to root) are skipped.
func Collect(root string, exclude []string) ([]Occurrence, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	var files []string
	if info.IsDir() {
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				rel = p
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if p != root && (skipDirs[d.Name()] || excluded(rel, exclude)) {
					return filepath.SkipDir
				}
				return nil
			}
			if !excluded(rel, exclude) {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	} else {
		files = []string{root}
	}

	var out []Occurrence
	for _, f := range files {
		kind, ok := classify(f)
		if !ok {
			continue
		}
		occ, err := scanFile(f, kind)
		if err != nil {
			return nil, err
		}
		out = append(out, occ...)
	}
	return out, nil
}

func scanFile(f string, kind Kind) ([]Occurrence, error) {
	data, err := os.ReadFile(f)
	if err != nil {
		return nil, err
	}
	var fnd []found
	if kind == KindDockerfile {
		fnd = parseDockerfile(data)
	} else {
		fnd = parseYAML(data, kind == KindWorkflow)
	}
	lines := strings.Split(string(data), "\n")
	name := display(f)
	out := make([]Occurrence, 0, len(fnd))
	for _, r := range fnd {
		out = append(out, Occurrence{
			File: name, Kind: kind, Line: r.line, Raw: r.raw, Ref: r.ref,
			Ignore: ignoresFor(lines, r.line),
		})
	}
	return out, nil
}

// ignoresFor returns rule IDs suppressed by an `imgaudit-ignore` comment on
// the reference's own line or on a comment-only line directly above it.
func ignoresFor(lines []string, line int) []string {
	var out []string
	for _, i := range []int{line - 2, line - 1} {
		if i < 0 || i >= len(lines) {
			continue
		}
		if i == line-2 && !strings.HasPrefix(strings.TrimSpace(lines[i]), "#") {
			continue
		}
		m := ignoreRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		ids := strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
		if len(ids) == 0 {
			ids = []string{"*"}
		}
		out = append(out, ids...)
	}
	return out
}

func parseDockerfile(data []byte) []found {
	args := map[string]string{}
	stages := map[string]bool{}
	var out []found
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if m := argRe.FindStringSubmatch(line); m != nil {
			args[m[1]] = strings.Trim(strings.TrimSpace(commentRe.ReplaceAllString(m[2], "")), `"'`)
		}
		m := fromRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		raw, alias := m[1], strings.ToLower(m[2])
		skip := strings.EqualFold(raw, "scratch") || stages[strings.ToLower(raw)]
		if alias != "" {
			stages[alias] = true
		}
		if skip {
			continue
		}
		f := found{line: i + 1, raw: raw}
		if ref, ok := Interpolate(raw, args); ok {
			f.ref = ref
		}
		out = append(out, f)
	}
	return out
}

// parseYAML extracts image references from Compose files (any `image:` key)
// and workflows (`container:`, `services.*.image`, `uses: docker://…`).
func parseYAML(data []byte, workflow bool) []found {
	var out []found
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			break // malformed YAML is some other linter's job
		}
		walk(&doc, workflow, !workflow, &out)
	}
	return out
}

func walk(n *yaml.Node, workflow, inImages bool, out *[]found) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			walk(c, workflow, inImages, out)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind == yaml.ScalarNode && v.Kind == yaml.ScalarNode {
				switch {
				case k.Value == "image" && inImages:
					add(out, v, v.Value)
				case workflow && k.Value == "container":
					add(out, v, v.Value)
				case workflow && k.Value == "uses" && strings.HasPrefix(v.Value, "docker://"):
					add(out, v, strings.TrimPrefix(v.Value, "docker://"))
				}
			}
			next := inImages || (workflow && (k.Value == "container" || k.Value == "services"))
			walk(v, workflow, next, out)
		}
	case yaml.ScalarNode, yaml.AliasNode:
		// Leaf nodes carry no nested image references.
	}
}

func add(out *[]found, v *yaml.Node, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "${{") { // empty, or a workflow expression
		return
	}
	f := found{line: v.Line, raw: raw}
	if ref, ok := Interpolate(raw, nil); ok {
		f.ref = ref
	}
	*out = append(*out, f)
}

// Interpolate expands $VAR, ${VAR}, ${VAR:-default} and ${VAR-default} using
// vars. The boolean is false when a variable has no value and no default.
func Interpolate(s string, vars map[string]string) (string, bool) {
	ok := true
	out := varRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := varRe.FindStringSubmatch(m)
		name := sub[1]
		if name == "" {
			name = sub[4]
		}
		if v, has := vars[name]; has {
			return v
		}
		if sub[2] != "" {
			return sub[3]
		}
		ok = false
		return ""
	})
	return out, ok
}

// Ref is a parsed image reference.
type Ref struct {
	Registry    string
	Repo        string
	Tag         string
	Digest      string
	ImplicitTag bool // no tag and no digest were written, so Tag is "latest"
}

// ParseRef splits an image reference into registry, repository, tag and digest.
func ParseRef(s string) Ref {
	r := Ref{Registry: "docker.io"}
	rest := s
	if at := strings.Index(rest, "@"); at > -1 {
		r.Digest = rest[at+1:]
		rest = rest[:at]
	}
	if c := strings.LastIndex(rest, ":"); c > strings.LastIndex(rest, "/") {
		r.Tag = rest[c+1:]
		rest = rest[:c]
	}
	parts := strings.Split(rest, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		r.Registry = parts[0]
		parts = parts[1:]
	}
	r.Repo = strings.Join(parts, "/")
	if r.Registry == "docker.io" && !strings.Contains(r.Repo, "/") {
		r.Repo = "library/" + r.Repo
	}
	if r.Tag == "" && r.Digest == "" {
		r.Tag = "latest"
		r.ImplicitTag = true
	}
	return r
}

// Reference is what to ask the registry for: the digest if present, else the tag.
func (r Ref) Reference() string {
	if r.Digest != "" {
		return r.Digest
	}
	return r.Tag
}

func excluded(rel string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSuffix(filepath.ToSlash(p), "/")
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

func display(f string) string {
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, f); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(f)
}

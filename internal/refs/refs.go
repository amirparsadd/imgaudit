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
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"gopkg.in/yaml.v3"
)

// Kind is the type of file a reference was found in.
type Kind string

// File kinds.
const (
	KindDockerfile Kind = "dockerfile"
	KindCompose    Kind = "compose"
	KindWorkflow   Kind = "workflow"
	KindHCL        Kind = "hcl"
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
	".next": true, ".venv": true, "target": true,
}

var (
	dockerfileRe = regexp.MustCompile(`(?i)^(dockerfile(\..+)?|.+\.dockerfile|containerfile)$`)
	composeRe    = regexp.MustCompile(`(?i)^(docker-)?compose([.-].+)?\.ya?ml$`)
	workflowRe   = regexp.MustCompile(`(^|/)\.github/workflows/[^/]+\.ya?ml$`)
	hclRe        = regexp.MustCompile(`(?i)^.+\.hcl$`)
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
	case hclRe.MatchString(base):
		return KindHCL, true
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
	switch kind {
	case KindDockerfile:
		fnd = parseDockerfile(data)
	case KindHCL:
		fnd = parseHCL(data, f)
	case KindCompose, KindWorkflow:
		fnd = parseYAML(data, kind == KindWorkflow)
	default:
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
	for _, ll := range dockerfileLines(data) {
		if m := argRe.FindStringSubmatch(ll.text); m != nil {
			val := strings.Trim(strings.TrimSpace(commentRe.ReplaceAllString(m[2], "")), `"'`)
			if resolved, ok := Interpolate(val, args); ok {
				val = resolved
			}
			args[m[1]] = val
		}
		m := fromRe.FindStringSubmatch(ll.text)
		if m == nil {
			continue
		}
		raw, alias := m[1], strings.ToLower(m[2])
		resolved, ok := Interpolate(raw, args)
		skip := strings.EqualFold(raw, "scratch") || (ok && strings.EqualFold(resolved, "scratch")) ||
			stages[strings.ToLower(raw)] || (ok && stages[strings.ToLower(resolved)])
		if alias != "" {
			stages[alias] = true
		}
		if skip {
			continue
		}
		f := found{line: ll.line, raw: raw}
		if ok {
			f.ref = resolved
		}
		out = append(out, f)
	}
	return out
}

// dockerfileLines joins backslash-continued logical lines, keeping the line
// number where each instruction starts. Dockerfile instructions are routinely
// split such as `FROM image \` + newline + `    AS alias`.
func dockerfileLines(data []byte) []logicalLine {
	raw := strings.Split(string(data), "\n")
	out := make([]logicalLine, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		start := i
		text := strings.TrimRight(raw[i], " \t\r")
		// Docker comments do not support line continuations, so a trailing
		// backslash in a comment must not swallow the next instruction.
		for !strings.HasPrefix(strings.TrimSpace(text), "#") &&
			strings.HasSuffix(text, "\\") && i+1 < len(raw) {
			text = strings.TrimSuffix(text, "\\") + " " + strings.TrimRight(raw[i+1], " \t\r")
			i++
		}
		out = append(out, logicalLine{text: text, line: start + 1})
	}
	return out
}

type logicalLine struct {
	text string
	line int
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

// parseHCL extracts image references from Docker Bake HCL. It only considers
// top-level variable defaults, locals entries and target args whose key looks
// like an image reference; tags, contexts and output image names are ignored.
func parseHCL(data []byte, filename string) []found {
	file, diags := hclparse.NewParser().ParseHCL(data, filename)
	if file == nil || diags.HasErrors() {
		return nil // malformed HCL is some other linter's job
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil
	}

	// Collect literal defaults first so ${VAR} interpolations can be resolved.
	vars := map[string]string{}
	for _, block := range body.Blocks {
		switch block.Type {
		case "variable":
			if len(block.Labels) == 0 {
				continue
			}
			if attr, ok := block.Body.Attributes["default"]; ok {
				if s, ok := hclString(attr.Expr, vars); ok {
					vars[block.Labels[0]] = s
				}
			}
		case "locals":
			for name, attr := range block.Body.Attributes {
				if s, ok := hclString(attr.Expr, vars); ok {
					vars["local."+name] = s
				}
			}
		}
	}

	var out []found
	addRef := func(key string, expr hclsyntax.Expression, line int) {
		if !imageKey(key) {
			return
		}
		resolved, ok := hclString(expr, vars)
		if !ok || !imageValue(resolved) {
			return
		}
		raw := hclRaw(data, expr.Range())
		if raw == "" {
			raw = resolved
		}
		// resolved is authoritative: for a traversal such as RUNTIME_IMAGE =
		// DHI_REF, raw is only the variable name and must not replace the
		// digest-pinned value with itself.
		out = append(out, found{line: line, raw: raw, ref: resolved})
	}

	for _, block := range body.Blocks {
		switch block.Type {
		case "variable":
			if len(block.Labels) == 0 {
				continue
			}
			if attr, ok := block.Body.Attributes["default"]; ok {
				addRef(block.Labels[0], attr.Expr, attr.SrcRange.Start.Line)
			}
		case "locals":
			for name, attr := range block.Body.Attributes {
				addRef(name, attr.Expr, attr.SrcRange.Start.Line)
			}
		case "target":
			attr, ok := block.Body.Attributes["args"]
			if !ok {
				continue
			}
			obj, ok := attr.Expr.(*hclsyntax.ObjectConsExpr)
			if !ok {
				continue
			}
			for _, item := range obj.Items {
				key, ok := hclKey(item.KeyExpr)
				if !ok {
					continue
				}
				addRef(key, item.ValueExpr, item.ValueExpr.Range().Start.Line)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].line < out[j].line })
	return out
}

// hclString evaluates a string expression made only of literals, templates and
// simple variable traversals. Dynamic expressions are reported as unresolvable.
func hclString(expr hclsyntax.Expression, vars map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *hclsyntax.LiteralValueExpr:
		return ctyString(e.Val)
	case *hclsyntax.TemplateExpr:
		var b strings.Builder
		for _, part := range e.Parts {
			s, ok := hclString(part, vars)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	case *hclsyntax.ScopeTraversalExpr:
		var name string
		for _, step := range e.Traversal {
			switch t := step.(type) {
			case hcl.TraverseRoot:
				name = t.Name
			case hcl.TraverseAttr:
				if name != "" {
					name += "."
				}
				name += t.Name
			default:
				return "", false
			}
		}
		s, ok := vars[name]
		return s, ok
	case *hclsyntax.ParenthesesExpr:
		return hclString(e.Expression, vars)
	case *hclsyntax.TemplateWrapExpr:
		return hclString(e.Wrapped, vars)
	}
	return "", false
}

func hclRaw(data []byte, r hcl.Range) string {
	start, end := r.Start.Byte, r.End.Byte
	if start < 0 || end > len(data) || start >= end {
		return ""
	}
	s := string(data[start:end])
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	return s
}

func hclKey(expr hclsyntax.Expression) (string, bool) {
	if wrap, ok := expr.(*hclsyntax.ObjectConsKeyExpr); ok {
		if s, ok := hclString(wrap.Wrapped, nil); ok {
			return s, true
		}
	}
	v, diags := expr.Value(nil)
	if diags.HasErrors() {
		return "", false
	}
	return ctyString(v)
}

func ctyString(v cty.Value) (string, bool) {
	if v.IsNull() || !v.IsKnown() || v.Type() != cty.String {
		return "", false
	}
	return v.AsString(), true
}

// imageKey reports whether a variable, local or arg name holds an image ref
// rather than an output image name, version or platform list.
func imageKey(s string) bool {
	u := strings.ToUpper(s)
	// Output image names and tags are not base images, even though they end in
	// _IMAGE or contain IMAGE.
	if u == "REGISTRY_IMAGE" || u == "IMAGE_NAME" ||
		strings.HasSuffix(u, "_BASE_NAME") || strings.HasSuffix(u, "_TAG") {
		return false
	}
	return u == "IMAGE" || u == "REF" ||
		strings.HasSuffix(u, "_IMAGE") || strings.HasSuffix(u, "_REF") || strings.HasSuffix(u, "_DIGEST")
}

func imageValue(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	return strings.Contains(strings.ToLower(s), "@sha256:") || strings.ContainsAny(s, "/:")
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

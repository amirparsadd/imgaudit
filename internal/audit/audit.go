// Package audit runs the image rules over every reference found in a tree.
package audit

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/amirparsadd/imgaudit/internal/eol"
	"github.com/amirparsadd/imgaudit/internal/refs"
	"github.com/amirparsadd/imgaudit/internal/registry"
)

// Severity of a finding.
type Severity string

// Severities.
const (
	SeverityError Severity = "error"
	SeverityWarn  Severity = "warn"
	SeverityInfo  Severity = "info"
)

// Rule IDs.
const (
	RuleMutableTag   = "mutable-tag"
	RuleTagNotFound  = "tag-not-found"
	RuleMissingArch  = "missing-arch"
	RuleStaleImage   = "stale-image"
	RuleEOL          = "eol"
	RuleUnverifiable = "unverifiable"
)

// AllRules lists every rule ID.
var AllRules = []string{RuleMutableTag, RuleTagNotFound, RuleMissingArch, RuleStaleImage, RuleEOL, RuleUnverifiable}

// RuleDescriptions is a one-line description per rule.
var RuleDescriptions = map[string]string{
	RuleMutableTag:   "Tag is mutable (latest, none, stable, edge, main, ...) and no digest is pinned",
	RuleTagNotFound:  "The image tag or digest does not exist in the registry",
	RuleMissingArch:  "The image has no build for a required platform (default: linux/amd64 and linux/arm64)",
	RuleStaleImage:   "The pinned image was built longer ago than the allowed age (default: 730 days)",
	RuleEOL:          "The image version is end-of-life, or will be soon (per endoflife.date)",
	RuleUnverifiable: "The registry could not be queried (private image, rate limit, network)",
}

var mutableTags = map[string]bool{
	"latest": true, "stable": true, "edge": true, "main": true, "master": true,
	"nightly": true, "rolling": true, "dev": true, "canary": true, "next": true,
}

// Finding is one problem at one location.
type Finding struct {
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Image    string   `json:"image"`
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
}

// Stats summarises a run.
type Stats struct {
	References     int `json:"references"`
	SkippedDynamic int `json:"skippedDynamic"`
	ImagesChecked  int `json:"imagesChecked"`
}

// Result is the outcome of Run.
type Result struct {
	Findings []Finding `json:"findings"`
	Stats    Stats     `json:"stats"`
}

// Counts returns the number of error and warning findings.
func (r *Result) Counts() (errs, warns int) {
	for _, f := range r.Findings {
		switch f.Severity {
		case SeverityError:
			errs++
		case SeverityWarn:
			warns++
		case SeverityInfo:
		}
	}
	return errs, warns
}

// Options configure Run.
type Options struct {
	Root         string
	Online       bool
	Platforms    []string
	MaxAgeDays   int // <= 0 disables the stale-image rule
	EOLWarnDays  int
	Exclude      []string
	IgnoreRules  []string
	IgnoreImages []string
	Now          time.Time
	Registry     *registry.Client
	EOL          *eol.Client
	Concurrency  int
}

type adder func(oc refs.Occurrence, rule string, sev Severity, msg string)

// Run collects image references under o.Root and applies the rules.
func Run(ctx context.Context, o Options) (*Result, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if len(o.Platforms) == 0 {
		o.Platforms = []string{"linux/amd64", "linux/arm64"}
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 6
	}

	occs, err := refs.Collect(o.Root, o.Exclude)
	if err != nil {
		return nil, err
	}
	res := &Result{Findings: []Finding{}}
	res.Stats.References = len(occs)

	ignoredRules := map[string]bool{}
	for _, r := range o.IgnoreRules {
		ignoredRules[r] = true
	}

	var live []refs.Occurrence
	for _, oc := range occs {
		if oc.Ref == "" {
			res.Stats.SkippedDynamic++
			continue
		}
		if matchesImage(o.IgnoreImages, oc.Ref) {
			continue
		}
		live = append(live, oc)
	}

	add := func(oc refs.Occurrence, rule string, sev Severity, msg string) {
		if ignoredRules[rule] || hasIgnore(oc.Ignore, rule) {
			return
		}
		res.Findings = append(res.Findings, Finding{
			File: oc.File, Line: oc.Line, Image: oc.Ref, Rule: rule, Severity: sev, Message: msg,
		})
	}

	for _, oc := range live {
		p := refs.ParseRef(oc.Ref)
		if p.Digest == "" && mutableTags[p.Tag] {
			msg := fmt.Sprintf("Mutable tag `%s` can change under you. Pin a version.", p.Tag)
			if p.ImplicitTag {
				msg = "No tag given, so this resolves to `latest`. Pin a version."
			}
			add(oc, RuleMutableTag, SeverityError, msg)
		}
	}

	if o.Online {
		if o.Registry == nil {
			o.Registry = registry.NewClient()
		}
		if o.EOL == nil {
			o.EOL = eol.NewClient("")
		}
		checkOnline(ctx, o, live, res, add)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(res.Findings, func(i, j int) bool {
		a, b := res.Findings[i], res.Findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})
	return res, nil
}

type lookup struct {
	parsed refs.Ref
	info   registry.Info
	life   *eol.Life
}

func checkOnline(ctx context.Context, o Options, live []refs.Occurrence, res *Result, add adder) {
	seen := map[string]bool{}
	var order []string
	for _, oc := range live {
		if !seen[oc.Ref] {
			seen[oc.Ref] = true
			order = append(order, oc.Ref)
		}
	}

	results := make(map[string]lookup, len(order))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, o.Concurrency)
	for _, ref := range order {
		wg.Add(1)
		sem <- struct{}{}
		go func(ref string) {
			defer wg.Done()
			defer func() { <-sem }()
			p := refs.ParseRef(ref)
			info := o.Registry.Inspect(ctx, p.Registry, p.Repo, p.Reference())
			var life *eol.Life
			if info.Status != registry.StatusMissing {
				life = o.EOL.Lookup(ctx, p.Repo, p.Tag)
			}
			mu.Lock()
			results[ref] = lookup{parsed: p, info: info, life: life}
			mu.Unlock()
		}(ref)
	}
	wg.Wait()
	res.Stats.ImagesChecked = len(order)

	for _, oc := range live {
		r := results[oc.Ref]
		switch r.info.Status {
		case registry.StatusMissing:
			add(oc, RuleTagNotFound, SeverityError, fmt.Sprintf("`%s` does not exist in the registry.", oc.Ref))
			continue
		case registry.StatusUnverifiable:
			add(oc, RuleUnverifiable, SeverityInfo, fmt.Sprintf("Could not verify `%s`: %s.", oc.Ref, r.info.Reason))
		case registry.StatusOK:
			checkArch(o, oc, r, add)
			checkAge(o, oc, r, add)
		}
		checkEOL(o, oc, r, add)
	}
}

func checkArch(o Options, oc refs.Occurrence, r lookup, add adder) {
	if len(r.info.Platforms) == 0 {
		return
	}
	var missing []string
	for _, want := range o.Platforms {
		if !hasPlatform(r.info.Platforms, want) {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		add(oc, RuleMissingArch, SeverityWarn, fmt.Sprintf("No %s build (available: %s).",
			strings.Join(missing, ", "), strings.Join(r.info.Platforms, ", ")))
	}
}

func checkAge(o Options, oc refs.Occurrence, r lookup, add adder) {
	if o.MaxAgeDays <= 0 || r.info.Created.IsZero() || r.info.Created.Year() < 2000 || mutableTags[r.parsed.Tag] {
		return
	}
	age := int(o.Now.Sub(r.info.Created).Hours() / 24)
	if age > o.MaxAgeDays {
		add(oc, RuleStaleImage, SeverityWarn, fmt.Sprintf(
			"Built %d days ago (limit %d). Upstream may be abandoned or you are missing patches.", age, o.MaxAgeDays))
	}
}

func checkEOL(o Options, oc refs.Occurrence, r lookup, add adder) {
	if r.life == nil || r.life.EOL.IsZero() {
		return
	}
	date := r.life.EOL.Format("2006-01-02")
	if r.life.EOL.Before(o.Now) {
		add(oc, RuleEOL, SeverityError, fmt.Sprintf("%s %s reached end of life on %s.", r.life.Product, r.life.Cycle, date))
		return
	}
	days := int(r.life.EOL.Sub(o.Now).Hours() / 24)
	if days <= o.EOLWarnDays {
		add(oc, RuleEOL, SeverityWarn, fmt.Sprintf("%s %s reaches end of life in %d days (%s).", r.life.Product, r.life.Cycle, days, date))
	}
}

func hasPlatform(have []string, want string) bool {
	for _, h := range have {
		if h == want || strings.HasPrefix(h, want+"/") {
			return true
		}
	}
	return false
}

func hasIgnore(ids []string, rule string) bool {
	for _, id := range ids {
		if id == "*" || id == rule {
			return true
		}
	}
	return false
}

func matchesImage(patterns []string, ref string) bool {
	for _, p := range patterns {
		if strings.HasSuffix(p, "*") {
			if strings.HasPrefix(ref, strings.TrimSuffix(p, "*")) {
				return true
			}
		} else if p == ref {
			return true
		}
	}
	return false
}

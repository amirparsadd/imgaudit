// Package cli wires the imgaudit command line.
package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/amirparsadd/imgaudit/internal/audit"
	"github.com/amirparsadd/imgaudit/internal/config"
	"github.com/amirparsadd/imgaudit/internal/report"
)

// ExitError asks main to exit with Code without printing anything.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

type flags struct {
	version      string
	offline      bool
	platforms    []string
	maxAge       int
	eolWarn      int
	format       string
	failOn       string
	output       string
	configPath   string
	ignore       []string
	ignoreImages []string
	exclude      []string
}

// New builds the root command.
func New(version, commit, date string) *cobra.Command {
	f := flags{version: version}
	cmd := &cobra.Command{
		Use:   "imgaudit [path]",
		Short: "Audit container image references against the real registry",
		Long: `imgaudit reads every image reference in your Dockerfiles, Compose files,
Docker Bake HCL files and GitHub Actions workflows and asks the registry
whether each image:tag exists, builds for your platforms, is fresh, and is not
end-of-life.

path defaults to the current directory and may also be a single file.`,
		Example: `  imgaudit                      scan the repository
  imgaudit --offline            only flag mutable tags (instant, no network)
  imgaudit --format github      PR annotations plus a job summary
  imgaudit --format sarif -o imgaudit.sarif`,
		Args:          cobra.MaximumNArgs(1),
		Version:       fmt.Sprintf("%s (commit %s, built %s)", version, commit, date),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd, args, &f)
		},
	}

	fl := cmd.Flags()
	fl.BoolVar(&f.offline, "offline", false, "skip registry and end-of-life lookups")
	fl.StringSliceVar(&f.platforms, "platforms", []string{"linux/amd64", "linux/arm64"}, "platforms every image must support")
	fl.IntVar(&f.maxAge, "max-age", 730, "flag pinned images built more than this many days ago (0 disables)")
	fl.IntVar(&f.eolWarn, "eol-warn-days", 90, "warn when end-of-life is this many days away")
	fl.StringVarP(&f.format, "format", "f", report.FormatText, "output format: "+strings.Join(report.Formats, ", "))
	fl.StringVar(&f.failOn, "fail-on", "error", "exit 1 on: error, warn, none")
	fl.StringVarP(&f.output, "output", "o", "", "write the report to this file instead of stdout")
	fl.StringVar(&f.configPath, "config", "", "path to a config file (default: .imgaudit.yaml)")
	fl.StringSliceVar(&f.ignore, "ignore", nil, "rule IDs to skip (see `imgaudit rules`)")
	fl.StringSliceVar(&f.ignoreImages, "ignore-image", nil, "image references to skip; a trailing * matches a prefix")
	fl.StringSliceVar(&f.exclude, "exclude", nil, "paths to skip (globs or directory prefixes, relative to path)")

	cmd.AddCommand(rulesCmd())
	return cmd
}

func rulesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rules",
		Short: "List every rule",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ids := slices.Clone(audit.AllRules)
			sort.Strings(ids)
			for _, id := range ids {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%-16s %s\n", id, audit.RuleDescriptions[id]); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func run(cmd *cobra.Command, args []string, f *flags) error {
	root := "."
	if len(args) == 1 {
		root = args[0]
	}
	cfgDir := root
	if st, err := os.Stat(root); err == nil && !st.IsDir() {
		cfgDir = filepath.Dir(root)
	}
	cfg, cfgPath, err := config.Load(cfgDir, f.configPath)
	if err != nil {
		return err
	}
	if cfgPath == "" && cfgDir != "." {
		if cfg, _, err = config.Load(".", ""); err != nil {
			return err
		}
	}

	changed := cmd.Flags().Changed
	platforms := f.platforms
	if !changed("platforms") && len(cfg.Platforms) > 0 {
		platforms = cfg.Platforms
	}
	maxAge := f.maxAge
	if !changed("max-age") && cfg.MaxAge != nil {
		maxAge = *cfg.MaxAge
	}
	eolWarn := f.eolWarn
	if !changed("eol-warn-days") && cfg.EOLWarnDays != nil {
		eolWarn = *cfg.EOLWarnDays
	}
	failOn := f.failOn
	if !changed("fail-on") && cfg.FailOn != "" {
		failOn = cfg.FailOn
	}
	offline := f.offline
	if !changed("offline") && cfg.Offline != nil {
		offline = *cfg.Offline
	}
	ignore := append(slices.Clone(cfg.Ignore), f.ignore...)
	ignoreImages := append(slices.Clone(cfg.IgnoreImages), f.ignoreImages...)
	exclude := append(slices.Clone(cfg.Exclude), f.exclude...)

	if !slices.Contains([]string{"error", "warn", "none"}, failOn) {
		return fmt.Errorf("invalid --fail-on %q (use error, warn or none)", failOn)
	}
	if !slices.Contains(report.Formats, f.format) {
		return fmt.Errorf("invalid --format %q (use %s)", f.format, strings.Join(report.Formats, ", "))
	}
	for _, r := range ignore {
		if !slices.Contains(audit.AllRules, r) {
			return fmt.Errorf("unknown rule %q (run `imgaudit rules`)", r)
		}
	}

	res, err := audit.Run(cmd.Context(), audit.Options{
		Root:         root,
		Online:       !offline,
		Platforms:    platforms,
		MaxAgeDays:   maxAge,
		EOLWarnDays:  eolWarn,
		Exclude:      exclude,
		IgnoreRules:  ignore,
		IgnoreImages: ignoreImages,
	})
	if err != nil {
		return err
	}

	ropts := report.Options{Offline: offline, Version: f.version}
	if f.output != "" {
		file, err := os.Create(f.output)
		if err != nil {
			return err
		}
		werr := report.Write(file, f.format, res, ropts)
		if cerr := file.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return werr
		}
	} else if err := report.Write(cmd.OutOrStdout(), f.format, res, ropts); err != nil {
		return err
	}

	if f.format == report.FormatGitHub {
		if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
			if err := appendSummary(p, res, ropts); err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: could not write job summary:", err)
			}
		}
	}

	errs, warns := res.Counts()
	if (failOn == "error" && errs > 0) || (failOn == "warn" && errs+warns > 0) {
		return &ExitError{Code: 1}
	}
	return nil
}

func appendSummary(path string, res *audit.Result, opts report.Options) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	werr := report.Write(file, report.FormatMarkdown, res, opts)
	if cerr := file.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

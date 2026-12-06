package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services:\n  a:\n    image: nginx:latest\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := New("test", "abc", "today")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func exitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if err == nil {
		return 0
	}
	return -1
}

func TestFailOn(t *testing.T) {
	dir := project(t)
	if out, err := execute(t, dir, "--offline"); exitCode(err) != 1 || !strings.Contains(out, "mutable-tag") {
		t.Errorf("default: code=%d out=%s", exitCode(err), out)
	}
	if _, err := execute(t, dir, "--offline", "--fail-on", "none"); err != nil {
		t.Errorf("--fail-on none returned %v", err)
	}
	if _, err := execute(t, dir, "--offline", "--ignore", "mutable-tag"); err != nil {
		t.Errorf("--ignore returned %v", err)
	}
}

func TestConfigFile(t *testing.T) {
	dir := project(t)
	if err := os.WriteFile(filepath.Join(dir, ".imgaudit.yaml"), []byte("offline: true\nignore: [mutable-tag]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := execute(t, dir)
	if err != nil || !strings.Contains(out, "0 error(s)") {
		t.Errorf("config not applied: err=%v out=%s", err, out)
	}
	// An explicit flag beats the config file.
	if _, err := execute(t, dir, "--fail-on", "warn", "--ignore", "mutable-tag"); err != nil {
		t.Errorf("flag override failed: %v", err)
	}
}

func TestValidation(t *testing.T) {
	dir := project(t)
	for _, args := range [][]string{
		{dir, "--fail-on", "sometimes"},
		{dir, "--format", "xml"},
		{dir, "--ignore", "not-a-rule"},
		{filepath.Join(dir, "missing-dir"), "--offline"},
	} {
		if _, err := execute(t, args...); err == nil || exitCode(err) != -1 {
			t.Errorf("args %v: want a plain error, got %v", args, err)
		}
	}
}

func TestOutputFileAndRules(t *testing.T) {
	dir := project(t)
	target := filepath.Join(t.TempDir(), "report.json")
	if _, err := execute(t, dir, "--offline", "--fail-on", "none", "--format", "json", "-o", target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.Contains(string(data), `"rule": "mutable-tag"`) {
		t.Errorf("report file: err=%v data=%s", err, data)
	}
	out, err := execute(t, "rules")
	if err != nil || !strings.Contains(out, "missing-arch") || !strings.Contains(out, "eol") {
		t.Errorf("rules: err=%v out=%s", err, out)
	}
}

func TestStepSummary(t *testing.T) {
	dir := project(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	if _, err := execute(t, dir, "--offline", "--fail-on", "none", "--format", "github"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(summary)
	if err != nil || !strings.Contains(string(data), "## imgaudit") {
		t.Errorf("summary: err=%v data=%s", err, data)
	}
}

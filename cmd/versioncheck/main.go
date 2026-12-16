// Command versioncheck enforces semantic version bumps in git hooks and CI.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const versionFile = "internal/version/version.go"

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	sourcePattern  = regexp.MustCompile(`(?m)^[ \t]*const[ \t]+Version[ \t]*=[ \t]*"([^"]+)"[ \t]*(?://[^\r\n]*)?$`)
	commitPattern  = regexp.MustCompile(`^([A-Za-z]+)(?:\([^)\r\n]*\))?(!)?:[ \t]`)
)

type semver struct {
	major uint64
	minor uint64
	patch uint64
}

func (v semver) String() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

func parseVersion(s string) (semver, error) {
	m := versionPattern.FindStringSubmatch(s)
	if m == nil {
		return semver{}, fmt.Errorf("invalid semantic version %q (want MAJOR.MINOR.PATCH)", s)
	}
	major, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		return semver{}, fmt.Errorf("invalid semantic version %q: %w", s, err)
	}
	minor, err := strconv.ParseUint(m[2], 10, 64)
	if err != nil {
		return semver{}, fmt.Errorf("invalid semantic version %q: %w", s, err)
	}
	patch, err := strconv.ParseUint(m[3], 10, 64)
	if err != nil {
		return semver{}, fmt.Errorf("invalid semantic version %q: %w", s, err)
	}
	return semver{major: major, minor: minor, patch: patch}, nil
}

func parseSource(src string) (semver, error) {
	matches := sourcePattern.FindAllStringSubmatch(src, -1)
	switch len(matches) {
	case 0:
		return semver{}, errors.New(`no const Version = "..." declaration found`)
	case 1:
		return parseVersion(matches[0][1])
	default:
		return semver{}, errors.New("multiple const Version declarations found")
	}
}

func compareVersions(a, b semver) int {
	switch {
	case a.major != b.major:
		if a.major < b.major {
			return -1
		}
		return 1
	case a.minor != b.minor:
		if a.minor < b.minor {
			return -1
		}
		return 1
	case a.patch != b.patch:
		if a.patch < b.patch {
			return -1
		}
		return 1
	default:
		return 0
	}
}

// requiredBump returns the minimum bump implied by a conventional commit
// message: breaking changes need major, feat needs minor, and fix or perf
// need patch. Other types and non-conventional messages return "".
func requiredBump(message string) string {
	firstLine := message
	if i := strings.IndexByte(message, '\n'); i >= 0 {
		firstLine = message[:i]
	}
	firstLine = strings.TrimSuffix(firstLine, "\r")

	m := commitPattern.FindStringSubmatch(firstLine)
	if m == nil {
		return ""
	}

	breaking := m[2] == "!"
	if !breaking {
		for _, line := range strings.Split(message, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if strings.HasPrefix(line, "BREAKING CHANGE:") || strings.HasPrefix(line, "BREAKING-CHANGE:") {
				breaking = true
				break
			}
		}
	}
	if breaking {
		return "major"
	}

	switch strings.ToLower(m[1]) {
	case "feat":
		return "minor"
	case "fix", "perf":
		return "patch"
	default:
		return ""
	}
}

func checkVersion(headSrc, newSrc string, hasHead, touched bool, message string) error {
	next, err := parseSource(newSrc)
	if err != nil {
		return fmt.Errorf("%s: %w", versionFile, err)
	}
	if !hasHead {
		return nil
	}

	prev, err := parseSource(headSrc)
	if err != nil {
		return fmt.Errorf("%s at HEAD: %w", versionFile, err)
	}

	cmp := compareVersions(next, prev)
	if cmp < 0 {
		return fmt.Errorf("version must not decrease: %s -> %s", prev, next)
	}
	if touched && cmp == 0 {
		return fmt.Errorf("%s changed but Version stayed %s", versionFile, prev)
	}

	switch requiredBump(message) {
	case "patch":
		if cmp <= 0 {
			return fmt.Errorf("fix/perf commit requires a version bump (patch or higher): %s -> %s", prev, next)
		}
	case "minor":
		if next.major == prev.major && next.minor <= prev.minor {
			return fmt.Errorf("feat commit requires a minor or major version bump: %s -> %s", prev, next)
		}
	case "major":
		if next.major <= prev.major {
			return fmt.Errorf("breaking change requires a major version bump: %s -> %s", prev, next)
		}
	}
	return nil
}

//nolint:gosec // git is fixed; arguments are repository paths and refs, not shell input.
func gitOutput(args ...string) (string, error) {
	out, err := exec.CommandContext(context.Background(), "git", args...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

func gitHas(spec string) (bool, error) {
	//nolint:gosec // git is fixed; spec is a repository ref and path, not shell input.
	err := exec.CommandContext(context.Background(), "git", "cat-file", "-e", spec).Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, nil
	}
	return false, err
}

func readGit(spec string) (string, bool, error) {
	ok, err := gitHas(spec)
	if err != nil || !ok {
		return "", false, err
	}
	out, err := gitOutput("show", spec)
	if err != nil {
		return "", false, err
	}
	return out, true, nil
}

// isAmend reports whether the commit being checked is likely an amend. Git
// exposes no amend flag to commit-msg, but an amend keeps HEAD's author date
// in GIT_AUTHOR_DATE. Requiring that HEAD is older than now avoids mistaking
// a normal commit made in the same second as HEAD for an amend; an amend in
// that same second is still treated as normal and needs --no-verify.
func isAmend() bool {
	raw := os.Getenv("GIT_AUTHOR_DATE")
	if raw == "" {
		return false
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return false
	}
	ts, err := strconv.ParseInt(strings.TrimPrefix(fields[0], "@"), 10, 64)
	if err != nil {
		return false
	}
	out, err := gitOutput("show", "-s", "--format=%at", "HEAD")
	if err != nil {
		return false
	}
	headTS, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return err == nil && ts == headTS && headTS < time.Now().Unix()
}

func runHook(messagePath string) error {
	//nolint:gosec // path is git's commit-msg file argument.
	message, err := os.ReadFile(messagePath)
	if err != nil {
		return fmt.Errorf("read commit message: %w", err)
	}

	base := "HEAD"
	if isAmend() {
		base = "HEAD^"
	}
	headSrc, hasHead, err := readGit(base + ":" + versionFile)
	if err != nil {
		return err
	}
	stagedSrc, hasStaged, err := readGit(":" + versionFile)
	if err != nil {
		return err
	}
	if !hasStaged {
		return fmt.Errorf("%s is missing from the staged changes", versionFile)
	}

	touched := !hasHead || headSrc != stagedSrc
	return checkVersion(headSrc, stagedSrc, hasHead, touched, string(message))
}

func runCI(args []string) error {
	if len(args) > 1 {
		return errors.New("usage: versioncheck ci [base-revision]")
	}

	headSrc, ok, err := readGit("HEAD:" + versionFile)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s is missing at HEAD", versionFile)
	}
	next, err := parseSource(headSrc)
	if err != nil {
		return fmt.Errorf("%s at HEAD: %w", versionFile, err)
	}

	if len(args) == 1 && args[0] != "" {
		base := args[0]
		if _, err := gitOutput("rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			return fmt.Errorf("invalid base revision %q", base)
		}
		baseSrc, ok, err := readGit(base + ":" + versionFile)
		if err != nil {
			return err
		}
		if ok {
			prev, err := parseSource(baseSrc)
			if err != nil {
				return fmt.Errorf("%s at %s: %w", versionFile, base, err)
			}
			if compareVersions(next, prev) < 0 {
				return fmt.Errorf("version must not decrease: %s (%s) -> %s (HEAD)", prev, base, next)
			}
		}
	}

	fmt.Printf("version %s is valid\n", next)
	return nil
}

func runVersion() error {
	src, err := os.ReadFile(versionFile)
	if err != nil {
		return err
	}
	v, err := parseSource(string(src))
	if err != nil {
		return fmt.Errorf("%s: %w", versionFile, err)
	}
	fmt.Println(v.String())
	return nil
}

const usage = "usage: versioncheck hook <message-file> | ci [base-revision] | version"

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "hook":
		if len(args) != 2 {
			return errors.New("usage: versioncheck hook <message-file>")
		}
		return runHook(args[1])
	case "ci":
		return runCI(args[1:])
	case "version":
		if len(args) != 1 {
			return errors.New("usage: versioncheck version")
		}
		return runVersion()
	default:
		return fmt.Errorf("unknown command %q (%s)", args[0], usage)
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "versioncheck:", err)
		os.Exit(1)
	}
}

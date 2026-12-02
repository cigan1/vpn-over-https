// Package compliance holds the repository's own release gate.
//
// It exists because "we'll remember to add CONTRIBUTING before publishing" is
// not a gate. Everything here is checked by `go test ./...`, so a missing
// community file, an unpinned action, or a committed secret fails CI rather
// than being discovered after the repository is public.
package compliance

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("could not locate the repository root (no go.mod above the test)")
	return ""
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("%s is missing: %v", rel, err)
	}
	return string(b)
}

func TestRequiredCommunityFilesExist(t *testing.T) {
	root := repoRoot(t)
	required := []string{
		"README.md",
		"LICENSE",
		"CHANGELOG.md",
		"CONTRIBUTING.md",
		"CODE_OF_CONDUCT.md",
		"SECURITY.md",
		"MAINTAINERS.md",
		"SUPPORT.md",
		".github/CODEOWNERS",
		".github/dependabot.yml",
		".github/pull_request_template.md",
	}
	for _, rel := range required {
		if strings.TrimSpace(read(t, root, rel)) == "" {
			t.Errorf("%s exists but is empty", rel)
		}
	}
}

func TestLicenceIsApache20(t *testing.T) {
	root := repoRoot(t)
	lic := read(t, root, "LICENSE")
	for _, want := range []string{"Apache License", "Version 2.0"} {
		if !strings.Contains(lic, want) {
			t.Errorf("LICENSE does not contain %q", want)
		}
	}
}

// A floating tag can be repointed at any commit; a SHA cannot. This is the
// difference between a reproducible build and a supply-chain hole.
func TestEveryWorkflowActionIsPinnedToASHA(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("no workflows directory: %v", err)
	}
	shaRE := regexp.MustCompile(`uses:\s*[^@\s]+@([0-9a-f]{40})\s*(#.*)?$`)
	usesRE := regexp.MustCompile(`uses:\s*\S+`)
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		for i, line := range strings.Split(read(t, root, filepath.Join(".github", "workflows", e.Name())), "\n") {
			if !usesRE.MatchString(line) {
				continue
			}
			checked++
			if !shaRE.MatchString(strings.TrimSpace(line)) {
				t.Errorf("%s:%d action is not pinned to a full commit SHA: %s", e.Name(), i+1, strings.TrimSpace(line))
			}
		}
	}
	if checked == 0 {
		t.Error("no workflow steps use actions; CI is not validating anything")
	}
}

func TestWorkflowsDoNotGrantBroadPermissions(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, ".github", "workflows")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		body := read(t, root, filepath.Join(".github", "workflows", e.Name()))
		if strings.Contains(body, "write-all") {
			t.Errorf("%s grants write-all permissions", e.Name())
		}
	}
}

// A private key or env file committed once is in history forever, even after
// it is deleted from the working tree.
func TestNoRiskyFileIsTracked(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("git not available: %v", err)
	}
	risky := regexp.MustCompile(`(^|/)(\.env($|\.)|[^/]*\.(pem|key|p12|kubeconfig)$|id_rsa|\.netrc$)`)
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f == "" {
			continue
		}
		if risky.MatchString(f) {
			t.Errorf("tracked file looks like a secret: %s", f)
		}
	}
}

// The README is the contract with a new user: every verb it shows must exist.
func TestEveryDocumentedVerbExists(t *testing.T) {
	root := repoRoot(t)
	readme := read(t, root, "README.md")
	main := read(t, root, "cmd/vpnctl/main.go")

	caseRE := regexp.MustCompile(`case "([a-z]+)"`)
	known := map[string]bool{}
	for _, m := range caseRE.FindAllStringSubmatch(main, -1) {
		known[m[1]] = true
	}

	verbRE := regexp.MustCompile(`vpnctl ([a-z]+)`)
	for _, m := range verbRE.FindAllStringSubmatch(readme, -1) {
		verb := m[1]
		// "vpnctl status" etc. Flags and file names are not verbs.
		if !known[verb] {
			t.Errorf("README documents `vpnctl %s`, which the CLI does not implement", verb)
		}
	}
}

// Dependabot once bumped actions/checkout in one workflow and left another on an
// older SHA, both claiming the same version. Two pins for one action means one
// of them is stale, and nothing catches it until something breaks.
func TestWorkflowsUseOnePinPerAction(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("no workflows directory: %v", err)
	}
	useRE := regexp.MustCompile(`uses:\s*([^@\s]+)@([0-9a-f]{40})\s*(?:#\s*(.*))?$`)
	seen := map[string]map[string][]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		for _, line := range strings.Split(read(t, root, filepath.Join(".github", "workflows", e.Name())), "\n") {
			m := useRE.FindStringSubmatch(strings.TrimSpace(line))
			if m == nil {
				continue
			}
			action, sha, comment := m[1], m[2], strings.TrimSpace(m[3])
			if seen[action] == nil {
				seen[action] = map[string][]string{}
			}
			seen[action][sha] = append(seen[action][sha], e.Name()+" "+comment)
		}
	}
	for action, shas := range seen {
		if len(shas) > 1 {
			t.Errorf("%s is pinned to %d different commits: %v", action, len(shas), shas)
		}
	}
}

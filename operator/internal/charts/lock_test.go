package charts_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/grafana/alloy-operator/internal/charts"
)

func readLock(t *testing.T) *charts.Lock {
	t.Helper()
	f, err := os.Open("charts.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l, err := charts.ParseLock(f)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The lock is the source of truth for what the image embeds. These checks catch a bad edit (typo'd digest,
// default that is not embedded, duplicate versions) at review time instead of at image build time.
func TestLockIsConsistent(t *testing.T) {
	l := readLock(t)
	seen := map[string]bool{}
	hasDefault := false
	digest := regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	for _, e := range l.Entries {
		if seen[e.Version] {
			t.Errorf("duplicate version %s", e.Version)
		}
		seen[e.Version] = true
		if !digest.MatchString(e.Digest) {
			t.Errorf("%s: digest %q is not recorded or not a sha256 (run: go run ./cmd/fetchcharts -update)", e.Version, e.Digest)
		}
		if e.Version == l.Default {
			hasDefault = true
		}
	}
	if !hasDefault {
		t.Errorf("default %s is not one of the embedded versions", l.Default)
	}
}

// Every embedded tarball must match its pinned digest and contain the version it is filed under, and nothing
// may be embedded without being pinned. Needs the tarballs: go run ./cmd/fetchcharts.
func TestEmbeddedMatchesLock(t *testing.T) {
	l := readLock(t)
	files, _ := filepath.Glob("embedded/*.tgz")
	if len(files) == 0 {
		t.Skip("no embedded charts; run `go run ./cmd/fetchcharts`")
	}
	s, err := charts.NewStore()
	if err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for _, e := range l.Entries {
		want = append(want, e.Version)
		data, err := s.Tarball(e.Version)
		if err != nil {
			t.Errorf("%s: %v", e.Version, err)
			continue
		}
		if d := charts.DigestOf(data); d != e.Digest {
			t.Errorf("%s: tarball digest %s does not match the lock %s", e.Version, d, e.Digest)
		}
	}
	got = append(got, s.Versions()...)
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, ",") != strings.Join(got, ",") {
		t.Errorf("embedded versions %v differ from the lock %v", got, want)
	}
}

// The integration upgrade tests name chart versions. If the lock is pruned (e.g. by an update script) a test
// that depends on an embedded version would fail only in CI; fail here instead, with a pointer to the test.
func TestIntegrationTestsUseEmbeddedVersions(t *testing.T) {
	l := readLock(t)
	embedded := map[string]bool{}
	for _, e := range l.Entries {
		embedded[e.Version] = true
	}
	// tests that must start from / use an embedded chart; the "remote" ones are allowed to name anything
	need := map[string][]string{
		"alloy-upgrade-embedded":           {"values-first.yaml", "values-second.yaml"},
		"alloy-upgrade-embedded-to-remote": {"values-first.yaml"},
		"alloy-chart-unavailable":          {"values-first.yaml"},
	}
	ver := regexp.MustCompile(`(?m)^\s+version:\s*"?([0-9][^"\s]*)"?`)
	for dir, files := range need {
		for _, f := range files {
			p := filepath.Join("..", "..", "..", "tests", "integration", dir, f)
			data, err := os.ReadFile(p)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range ver.FindAllStringSubmatch(string(data), -1) {
				if !embedded[m[1]] {
					t.Errorf("%s pins chart %s, which is not embedded (charts.lock: %v)", p, m[1], keys(embedded))
				}
			}
		}
	}
}

func keys(m map[string]bool) []string {
	var k []string
	for v := range m {
		k = append(k, v)
	}
	sort.Strings(k)
	return k
}

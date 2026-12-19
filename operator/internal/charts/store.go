// Package charts resolves Alloy Helm charts: embedded in the image, cached, or pulled from an OCI registry.
package charts

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
)

//go:embed embedded charts.lock
var embeddedFS embed.FS

// Ref selects a chart. Zero value means the operator default.
type Ref struct {
	Version string
	Digest  string
}

// Info describes the chart that was resolved.
type Info struct {
	Version string
	Digest  string
	Source  string // embedded | cache | oci | helm-repo
}

// ErrUnavailable means the chart is neither embedded nor allowed/able to be fetched.
var ErrUnavailable = errors.New("chart unavailable")

type blob struct {
	data   []byte
	digest string
	source string
}

// Store resolves charts.
type Store struct {
	DefaultVersion string
	AllowRemote    bool
	Sources        Sources // remote chart sources, used only when AllowRemote
	CacheDir       string  // optional on-disk cache

	mu       sync.Mutex
	embedded map[string]*blob // by version
	byDigest map[string]*blob // embedded + cached, by digest
	byVer    map[string]*blob // cached, by version
	parsed   map[string]*chart.Chart
}

// NewStore builds a store from the embedded charts.
func NewStore() (*Store, error) {
	s := &Store{
		Sources:  Sources{Registry: DefaultRegistry, RepoURL: DefaultRepoURL},
		embedded: map[string]*blob{},
		byDigest: map[string]*blob{},
		byVer:    map[string]*blob{},
		parsed:   map[string]*chart.Chart{},
	}
	lf, err := embeddedFS.ReadFile("charts.lock")
	if err != nil {
		return nil, err
	}
	lock, err := ParseLock(bytes.NewReader(lf))
	if err != nil {
		return nil, err
	}
	s.DefaultVersion = lock.Default
	for _, e := range lock.Entries {
		data, err := embeddedFS.ReadFile("embedded/" + e.Version + ".tgz")
		if err != nil {
			return nil, fmt.Errorf("embedded chart %s missing (run `go run ./cmd/fetchcharts`): %w", e.Version, err)
		}
		d, err := embeddedFS.ReadFile("embedded/" + e.Version + ".digest")
		if err != nil {
			return nil, fmt.Errorf("embedded chart %s has no digest file: %w", e.Version, err)
		}
		b := &blob{data: data, digest: strings.TrimSpace(string(d)), source: "embedded"}
		if e.Digest != "-" && e.Digest != b.digest {
			return nil, fmt.Errorf("embedded chart %s digest %s does not match charts.lock %s", e.Version, b.digest, e.Digest)
		}
		s.embedded[e.Version] = b
		s.byDigest[b.digest] = b
	}
	if _, ok := s.embedded[s.DefaultVersion]; !ok {
		return nil, fmt.Errorf("default chart %s is not embedded", s.DefaultVersion)
	}
	return s, nil
}

// Versions lists embedded versions.
func (s *Store) Versions() []string {
	var v []string
	for k := range s.embedded {
		v = append(v, k)
	}
	return v
}

// Resolve returns the parsed chart for ref.
func (s *Store) Resolve(ctx context.Context, ref Ref) (*chart.Chart, Info, error) {
	if ref.Version == "" && ref.Digest == "" {
		ref.Version = s.DefaultVersion
	}
	b, err := s.find(ctx, ref)
	if err != nil {
		return nil, Info{}, err
	}
	info := Info{Version: ref.Version, Digest: b.digest, Source: b.source}

	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.parsed[b.digest]; ok {
		if info.Version == "" {
			info.Version = c.Metadata.Version
		}
		return c, info, nil
	}
	c, err := loader.LoadArchive(bytes.NewReader(b.data))
	if err != nil {
		return nil, Info{}, fmt.Errorf("loading chart: %w", err)
	}
	if ref.Version != "" && c.Metadata.Version != ref.Version {
		return nil, Info{}, fmt.Errorf("chart version mismatch: asked %s, got %s", ref.Version, c.Metadata.Version)
	}
	s.parsed[b.digest] = c
	if info.Version == "" {
		info.Version = c.Metadata.Version
	}
	return c, info, nil
}

func (s *Store) find(ctx context.Context, ref Ref) (*blob, error) {
	s.mu.Lock()
	var b *blob
	if ref.Digest != "" {
		b = s.byDigest[ref.Digest]
	} else {
		b = s.embedded[ref.Version]
		if b == nil {
			b = s.byVer[ref.Version]
		}
	}
	s.mu.Unlock()
	if b != nil {
		if ref.Digest != "" && ref.Version != "" && !s.digestMatchesVersion(b, ref.Version) {
			return nil, fmt.Errorf("digest %s is not chart version %s", ref.Digest, ref.Version)
		}
		return b, nil
	}
	if b = s.readDisk(ref); b != nil {
		return b, nil
	}
	if !s.AllowRemote {
		return nil, fmt.Errorf("%w: %s is not embedded and remote chart fetching is disabled", ErrUnavailable, describe(ref))
	}
	p, err := Fetch(ctx, s.Sources, ref.Version, ref.Digest)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	b = &blob{data: p.Data, digest: p.Digest, source: p.Source}
	s.mu.Lock()
	s.byDigest[b.digest] = b
	if ref.Version != "" {
		s.byVer[ref.Version] = b
	}
	s.mu.Unlock()
	s.writeDisk(ref, b)
	return b, nil
}

func (s *Store) digestMatchesVersion(b *blob, version string) bool {
	if e, ok := s.embedded[version]; ok {
		return e.digest == b.digest
	}
	return true // checked against chart metadata after loading
}

func describe(ref Ref) string {
	return strings.Trim(ref.Version+" "+ref.Digest, " ")
}

func (s *Store) diskPath(ref Ref) string {
	if s.CacheDir == "" {
		return ""
	}
	key := ref.Version
	if key == "" {
		key = strings.ReplaceAll(ref.Digest, ":", "-")
	}
	return filepath.Join(s.CacheDir, key)
}

func (s *Store) readDisk(ref Ref) *blob {
	p := s.diskPath(ref)
	if p == "" {
		return nil
	}
	data, err1 := os.ReadFile(p + ".tgz")
	dig, err2 := os.ReadFile(p + ".digest")
	if err1 != nil || err2 != nil {
		return nil
	}
	b := &blob{data: data, digest: strings.TrimSpace(string(dig)), source: "cache"}
	if ref.Digest != "" && ref.Digest != b.digest {
		return nil
	}
	s.mu.Lock()
	s.byDigest[b.digest] = b
	s.mu.Unlock()
	return b
}

func (s *Store) writeDisk(ref Ref, b *blob) {
	p := s.diskPath(ref)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(p+".tgz", b.data, 0o644)
	_ = os.WriteFile(p+".digest", []byte(b.digest), 0o644)
}

// Tarball returns the raw tarball of an embedded version (used by tests and tooling).
func (s *Store) Tarball(version string) ([]byte, error) {
	b, ok := s.embedded[version]
	if !ok {
		return nil, fmt.Errorf("chart %s is not embedded", version)
	}
	return b.data, nil
}

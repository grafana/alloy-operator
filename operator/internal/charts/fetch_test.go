package charts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// repoServer serves a classic Helm repo with one alloy version whose tarball is data.
func repoServer(t *testing.T, version string, data []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/index.yaml", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "apiVersion: v1\nentries:\n  alloy:\n    - version: %s\n      urls: [alloy-%s.tgz]\n", version, version)
	})
	mux.HandleFunc("/alloy-"+version+".tgz", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(data)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchFromHelmRepo(t *testing.T) {
	var hits atomic.Int32
	data := []byte("not really a chart")
	srv := repoServer(t, "9.9.9", data, &hits)
	src := Sources{RepoURL: srv.URL}

	p, err := Fetch(context.Background(), src, "9.9.9", "")
	if err != nil || p.Source != "helm-repo" || p.Digest != DigestOf(data) {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := Fetch(context.Background(), src, "9.9.9", DigestOf(data)); err != nil {
		t.Fatalf("matching digest: %v", err)
	}
	if _, err := Fetch(context.Background(), src, "9.9.9", "sha256:"+strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("wrong digest must be rejected, got %v", err)
	}
	if _, err := Fetch(context.Background(), src, "1.0.0", ""); err == nil || !strings.Contains(err.Error(), "not in repo index") {
		t.Fatalf("unknown version: %v", err)
	}
	if _, err := Fetch(context.Background(), Sources{}, "9.9.9", ""); err == nil {
		t.Fatal("no sources configured must fail")
	}
	if _, err := Fetch(context.Background(), src, "", ""); err == nil {
		t.Fatal("a version is required")
	}
}

func TestFetchRejectsOversizedAndBrokenServers(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "index.yaml") {
			fmt.Fprint(w, "entries:\n  alloy:\n    - version: 1.0.0\n      urls: [a.tgz]\n")
			return
		}
		_, _ = w.Write(make([]byte, maxChartBytes+10))
	}))
	defer big.Close()
	if _, err := Fetch(context.Background(), Sources{RepoURL: big.URL}, "1.0.0", ""); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized chart: %v", err)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }))
	defer down.Close()
	if _, err := Fetch(context.Background(), Sources{RepoURL: down.URL}, "1.0.0", ""); err == nil {
		t.Fatal("a failing repo must be an error")
	}
}

// A chart that is not embedded is fetched once, then served from memory, and from disk after a restart.
func TestStoreRemoteMemoryAndDiskCache(t *testing.T) {
	s := newStore(t)
	const version = "1.14.4"
	tgz, err := s.Tarball(version)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := repoServer(t, version, tgz, &hits)
	dir := t.TempDir()

	remoteOnly := func() *Store {
		r := newStore(t)
		delete(r.byDigest, r.embedded[version].digest)
		delete(r.embedded, version) // pretend it was not embedded
		r.AllowRemote, r.CacheDir, r.Sources = true, dir, Sources{RepoURL: srv.URL}
		return r
	}

	a := remoteOnly()
	if _, info, err := a.Resolve(context.Background(), Ref{Version: version}); err != nil || info.Source != "helm-repo" {
		t.Fatalf("first resolve: %+v %v", info, err)
	}
	if _, info, err := a.Resolve(context.Background(), Ref{Version: version}); err != nil || info.Source == "" {
		t.Fatalf("second resolve: %+v %v", info, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 download, got %d", hits.Load())
	}

	b := remoteOnly() // a restarted operator with the same cache directory
	if _, info, err := b.Resolve(context.Background(), Ref{Version: version}); err != nil || info.Source != "cache" {
		t.Fatalf("after restart: %+v %v", info, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("disk cache should avoid a second download, got %d", hits.Load())
	}
}

func TestStoreRemoteDisabledAndVersionMismatch(t *testing.T) {
	s := newStore(t)
	tgz, _ := s.Tarball("1.14.4")
	var hits atomic.Int32
	// The repo claims this tarball is 9.9.9, but the chart inside says 1.14.4.
	srv := repoServer(t, "9.9.9", tgz, &hits)
	s.Sources = Sources{RepoURL: srv.URL}

	if _, _, err := s.Resolve(context.Background(), Ref{Version: "9.9.9"}); !errors.Is(err, ErrUnavailable) || hits.Load() != 0 {
		t.Fatalf("remote disabled must not fetch: err=%v hits=%d", err, hits.Load())
	}
	s.AllowRemote = true
	if _, _, err := s.Resolve(context.Background(), Ref{Version: "9.9.9"}); err == nil || !strings.Contains(err.Error(), "version mismatch") {
		t.Fatalf("a chart whose metadata disagrees with the requested version must be rejected: %v", err)
	}
}

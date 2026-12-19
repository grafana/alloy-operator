package charts

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore()
	if err != nil {
		t.Fatalf("NewStore (run `go run ./cmd/fetchcharts`): %v", err)
	}
	return s
}

func TestResolveDefaultAndExplicit(t *testing.T) {
	s := newStore(t)
	ch, info, err := s.Resolve(context.Background(), Ref{})
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != s.DefaultVersion || info.Source != "embedded" || ch.Metadata.Version != s.DefaultVersion {
		t.Fatalf("default resolve: %+v", info)
	}
	for _, v := range s.Versions() {
		_, info, err := s.Resolve(context.Background(), Ref{Version: v})
		if err != nil || info.Version != v {
			t.Fatalf("version %s: %v %+v", v, err, info)
		}
		// By digest alone, and with a matching version.
		if _, _, err := s.Resolve(context.Background(), Ref{Digest: info.Digest}); err != nil {
			t.Fatalf("digest %s: %v", info.Digest, err)
		}
		if _, _, err := s.Resolve(context.Background(), Ref{Version: v, Digest: info.Digest}); err != nil {
			t.Fatalf("version+digest %s: %v", v, err)
		}
	}
}

func TestResolveRejectsMismatchAndUnknown(t *testing.T) {
	s := newStore(t)
	vs := s.Versions()
	_, a, _ := s.Resolve(context.Background(), Ref{Version: vs[0]})
	if _, _, err := s.Resolve(context.Background(), Ref{Version: vs[1], Digest: a.Digest}); err == nil {
		t.Fatal("digest of one version must not satisfy another version")
	}
	_, _, err := s.Resolve(context.Background(), Ref{Version: "0.0.1"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unknown version with remote disabled: want ErrUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("error should say remote fetching is disabled: %v", err)
	}
	if _, _, err := s.Resolve(context.Background(), Ref{Digest: "sha256:" + strings.Repeat("0", 64)}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unknown digest: %v", err)
	}
}

func TestParseLock(t *testing.T) {
	l, err := ParseLock(strings.NewReader("# c\ndefault 1.2.3\n1.2.3 sha256:abc\n1.2.2 -\n"))
	if err != nil || l.Default != "1.2.3" || len(l.Entries) != 2 || l.Entries[1].Digest != "-" {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{"1.0.0 -\n", "default\n", "default 1\nfoo bar baz\n"} {
		if _, err := ParseLock(strings.NewReader(bad)); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

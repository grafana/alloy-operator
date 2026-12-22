// Command fetchcharts pulls the charts pinned in charts.lock from OCI into the embed directory.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/grafana/alloy-operator/internal/charts"
)

func main() {
	lockPath := flag.String("lock", "internal/charts/charts.lock", "charts.lock path")
	out := flag.String("out", "internal/charts/embedded", "output directory")
	registry := flag.String("registry", charts.DefaultRegistry, "OCI registry reference (no scheme)")
	repo := flag.String("repo", charts.DefaultRepoURL, "classic Helm repo URL (fallback for versions not in OCI)")
	update := flag.Bool("update", false, "record fetched digests in charts.lock")
	flag.Parse()

	raw, err := os.ReadFile(*lockPath)
	check(err)
	lock, err := charts.ParseLock(strings.NewReader(string(raw)))
	check(err)
	check(os.MkdirAll(*out, 0o755))

	lines := strings.Split(string(raw), "\n")
	for _, e := range lock.Entries {
		ref := charts.Ref{Version: e.Version}
		if e.Digest != "-" {
			ref.Digest = e.Digest
		}
		p, err := charts.Fetch(context.Background(), charts.Sources{Registry: *registry, RepoURL: *repo}, ref.Version, ref.Digest)
		check(err)
		check(os.WriteFile(filepath.Join(*out, e.Version+".tgz"), p.Data, 0o644))
		check(os.WriteFile(filepath.Join(*out, e.Version+".digest"), []byte(p.Digest+"\n"), 0o644))
		fmt.Printf("%s %s (%d bytes, from %s)\n", e.Version, p.Digest, len(p.Data), p.Source)
		if *update && e.Digest == "-" {
			for i, l := range lines {
				if strings.TrimSpace(l) == e.Version+" -" {
					lines[i] = e.Version + " " + p.Digest
				}
			}
		}
	}
	if *update {
		check(os.WriteFile(*lockPath, []byte(strings.Join(lines, "\n")), 0o644))
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetchcharts:", err)
		os.Exit(1)
	}
}

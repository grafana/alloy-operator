package charts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/registry"
	"sigs.k8s.io/yaml"
)

const (
	// DefaultRegistry is where Grafana publishes recent Alloy chart versions as OCI artifacts.
	DefaultRegistry = "ghcr.io/grafana/helm-charts/alloy"
	// DefaultRepoURL is the classic Helm repository, which also has older versions (not all are in OCI).
	DefaultRepoURL = "https://grafana.github.io/helm-charts"

	maxChartBytes = 8 << 20
)

// Sources says where remote charts can be fetched from. Empty fields disable that source.
type Sources struct {
	Registry string // OCI reference without scheme
	RepoURL  string // classic Helm repo
}

// Pulled is a fetched chart tarball.
type Pulled struct {
	Data   []byte
	Digest string // sha256 of the tarball; identical across OCI and the Helm repo
	Source string
}

// DigestOf returns the digest used throughout the operator for a chart tarball.
func DigestOf(data []byte) string {
	h := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(h[:])
}

// Fetch downloads a chart version, trying OCI first and the Helm repo second.
// When wantDigest is set the result must match it.
func Fetch(ctx context.Context, src Sources, version, wantDigest string) (*Pulled, error) {
	if version == "" {
		return nil, fmt.Errorf("a chart version is required to fetch remotely")
	}
	var errs []string
	if src.Registry != "" {
		data, err := pullOCI(src.Registry, version)
		if err == nil {
			return verify(&Pulled{Data: data, Source: "oci"}, wantDigest)
		}
		errs = append(errs, "oci: "+err.Error())
	}
	if src.RepoURL != "" {
		data, err := pullRepo(ctx, src.RepoURL, version)
		if err == nil {
			return verify(&Pulled{Data: data, Source: "helm-repo"}, wantDigest)
		}
		errs = append(errs, "helm repo: "+err.Error())
	}
	if len(errs) == 0 {
		return nil, fmt.Errorf("no remote chart sources configured")
	}
	return nil, fmt.Errorf("fetching chart %s: %s", version, strings.Join(errs, "; "))
}

func verify(p *Pulled, want string) (*Pulled, error) {
	p.Digest = DigestOf(p.Data)
	if want != "" && want != p.Digest {
		return nil, fmt.Errorf("digest mismatch: wanted %s, got %s (from %s)", want, p.Digest, p.Source)
	}
	return p, nil
}

func pullOCI(registryRef, version string) ([]byte, error) {
	c, err := registry.NewClient()
	if err != nil {
		return nil, err
	}
	res, err := c.Pull(strings.TrimPrefix(registryRef, "oci://")+":"+version, registry.PullOptWithChart(true))
	if err != nil {
		return nil, err
	}
	if res.Chart == nil {
		return nil, fmt.Errorf("artifact has no chart layer")
	}
	return res.Chart.Data, nil
}

func pullRepo(ctx context.Context, repoURL, version string) ([]byte, error) {
	base := strings.TrimSuffix(repoURL, "/")
	idx, err := httpGet(ctx, base+"/index.yaml")
	if err != nil {
		return nil, err
	}
	var index struct {
		Entries map[string][]struct {
			Version string   `json:"version"`
			URLs    []string `json:"urls"`
		} `json:"entries"`
	}
	if err := yaml.Unmarshal(idx, &index); err != nil {
		return nil, fmt.Errorf("parsing index: %w", err)
	}
	for _, e := range index.Entries["alloy"] {
		if e.Version == version && len(e.URLs) > 0 {
			u := e.URLs[0]
			if !strings.Contains(u, "://") {
				u = base + "/" + strings.TrimPrefix(u, "/")
			}
			return httpGet(ctx, u)
		}
	}
	return nil, fmt.Errorf("version %s not in repo index", version)
}

func httpGet(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChartBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxChartBytes {
		return nil, fmt.Errorf("GET %s: chart larger than %d bytes", url, maxChartBytes)
	}
	return data, nil
}

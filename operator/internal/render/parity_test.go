package render_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart/common"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/render"
)

// TestParityWithHelmTemplate renders every ci/*-values.yaml scenario of every embedded chart with the operator's
// renderer and with `helm template`, and requires identical objects. It is the guard that lets us bundle a new
// Alloy chart without reading its diff: any behavioural difference between our renderer and Helm fails here.
func TestParityWithHelmTemplate(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not on PATH")
	}
	store, err := charts.NewStore()
	if err != nil {
		t.Fatalf("embedded charts: %v", err)
	}

	caps := common.DefaultCapabilities.Copy()
	kv, _ := common.ParseKubeVersion("v1.33.0")
	caps.KubeVersion = *kv
	apis := append(common.VersionSet{}, caps.APIVersions...)
	apis = append(apis, "autoscaling.k8s.io/v1", "monitoring.coreos.com/v1")
	caps.APIVersions = apis

	versions := store.Versions()
	sort.Strings(versions)
	for _, ver := range versions {
		ch, _, err := store.Resolve(context.Background(), charts.Ref{Version: ver})
		if err != nil {
			t.Fatal(err)
		}
		tgz := filepath.Join(t.TempDir(), "alloy.tgz")
		if err := writeEmbedded(store, ver, tgz); err != nil {
			t.Fatal(err)
		}
		scenarios := 0
		for _, f := range ch.Files {
			if !strings.HasPrefix(f.Name, "ci/") || !strings.HasSuffix(f.Name, "-values.yaml") {
				continue
			}
			scenarios++
			t.Run(ver+"/"+strings.TrimSuffix(strings.TrimPrefix(f.Name, "ci/"), "-values.yaml"), func(t *testing.T) {
				var values map[string]any
				if err := yaml.Unmarshal(f.Data, &values); err != nil {
					t.Fatal(err)
				}
				ours, ourErr := render.Render(ch, "alloy", "default", values, caps)

				valuesFile := filepath.Join(t.TempDir(), "values.yaml")
				_ = os.WriteFile(valuesFile, f.Data, 0o644)
				// The operator never renders CRDs, so mirror that for Helm.
				cmd := exec.Command(helm, "template", "alloy", tgz, "-n", "default", "-f", valuesFile,
					"--set", "crds.create=false", "--kube-version", "v1.33.0", "--api-versions", strings.Join(apis, ","))
				var out, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &stderr
				helmErr := cmd.Run()

				if (ourErr != nil) != (helmErr != nil) {
					t.Fatalf("error mismatch: operator=%v helm=%v %s", ourErr, helmErr, stderr.String())
				}
				if helmErr != nil {
					return // both rejected the values, as the chart intends
				}
				theirs, err := render.Parse(map[string]string{"helm.yaml": out.String()})
				if err != nil {
					t.Fatal(err)
				}
				a, b := index(t, ours), index(t, theirs)
				for k, av := range a {
					bv, ok := b[k]
					switch {
					case !ok:
						t.Errorf("only in operator render: %s", k)
					case av != bv:
						t.Errorf("differs: %s\n operator: %s\n helm:     %s", k, av, bv)
					}
				}
				for k := range b {
					if _, ok := a[k]; !ok {
						t.Errorf("only in helm render: %s", k)
					}
				}
			})
		}
		if scenarios == 0 {
			t.Errorf("chart %s has no ci scenarios", ver)
		}
	}
}

func index(t *testing.T, objs []*unstructured.Unstructured) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, o := range objs {
		b, err := json.Marshal(o.Object)
		if err != nil {
			t.Fatal(err)
		}
		k := fmt.Sprintf("%s/%s/%s/%s", o.GetAPIVersion(), o.GetKind(), o.GetNamespace(), o.GetName())
		m[k] = string(b)
	}
	return m
}

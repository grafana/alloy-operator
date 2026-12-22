package render_test

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart/common"
	"sigs.k8s.io/yaml"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/render"
)

type rule struct {
	APIGroups []string `json:"apiGroups"`
	Resources []string `json:"resources"`
	Verbs     []string `json:"verbs"`
}

// TestOperatorRBACCoversEveryRenderedKind guards the promise that bundling a new Alloy chart needs no operator
// change: every kind any CI scenario of any embedded chart renders must be creatable, patchable (server-side apply),
// deletable and watchable under the operator Helm chart's RBAC. A new Alloy chart that adds a resource kind fails
// here, instead of failing at runtime on someone's cluster.
func TestOperatorRBACCoversEveryRenderedKind(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not on PATH")
	}
	// Render the operator chart as a cluster-wide install, with the optional CRD-gated rules enabled.
	cmd := exec.Command(helm, "template", "op", "../../../charts/alloy-operator", "--set", "rbac.createClusterRoles=true",
		"--set", "crds.deployAlloyCRD=false", "--set", "crds.deployPodLogsCRD=false",
		"--api-versions", "autoscaling.k8s.io/v1,monitoring.coreos.com/v1")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("helm template of the operator chart: %v\n%s", err, stderr.String())
	}
	var rules []rule
	for _, doc := range bytes.Split(out.Bytes(), []byte("\n---")) {
		var o struct {
			Kind  string `json:"kind"`
			Rules []rule `json:"rules"`
		}
		if yaml.Unmarshal(doc, &o) == nil && (o.Kind == "ClusterRole" || o.Kind == "Role") {
			rules = append(rules, o.Rules...)
		}
	}
	if len(rules) == 0 {
		t.Fatal("found no RBAC rules in the operator chart")
	}
	allowed := func(group, resource, verb string) bool {
		for _, r := range rules {
			if contains(r.APIGroups, group) && contains(r.Resources, resource) && contains(r.Verbs, verb) {
				return true
			}
		}
		return false
	}

	caps := common.DefaultCapabilities.Copy()
	caps.APIVersions = append(append(common.VersionSet{}, caps.APIVersions...), "autoscaling.k8s.io/v1", "monitoring.coreos.com/v1")
	store, err := charts.NewStore()
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	for _, ver := range store.Versions() {
		ch, _, err := store.Resolve(context.Background(), charts.Ref{Version: ver})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range ch.Files {
			if !strings.HasPrefix(f.Name, "ci/") || !strings.HasSuffix(f.Name, "-values.yaml") {
				continue
			}
			var values map[string]any
			if err := yaml.Unmarshal(f.Data, &values); err != nil {
				t.Fatal(err)
			}
			objs, err := render.Render(ch, "alloy", "default", values, caps)
			if err != nil {
				continue // scenarios that the chart itself rejects
			}
			for _, o := range objs {
				group := o.GroupVersionKind().Group
				res := plural(o.GetKind())
				for _, verb := range []string{"get", "list", "watch", "create", "patch", "delete"} {
					if !allowed(group, res, verb) {
						missing[fmt.Sprintf("%s %s/%s (chart %s, %s)", verb, group, res, ver, f.Name)] = true
					}
				}
			}
		}
	}
	if len(missing) > 0 {
		var m []string
		for k := range missing {
			m = append(m, k)
		}
		sort.Strings(m)
		t.Fatalf("operator RBAC (charts/alloy-operator/templates/rbac/alloy-objects.yaml) does not allow:\n  %s", strings.Join(m, "\n  "))
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s || x == "*" {
			return true
		}
	}
	return false
}

// plural is enough for the kinds Alloy charts render; extend it (or switch to a RESTMapper) if a test fails on a new kind.
func plural(kind string) string {
	k := strings.ToLower(kind)
	switch {
	case strings.HasSuffix(k, "s"):
		return k + "es"
	case strings.HasSuffix(k, "y"):
		return strings.TrimSuffix(k, "y") + "ies"
	}
	return k + "s"
}

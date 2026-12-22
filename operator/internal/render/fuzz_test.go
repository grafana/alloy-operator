package render_test

import (
	"context"
	"testing"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/render"
	"helm.sh/helm/v4/pkg/chart/common"
	"sigs.k8s.io/yaml"
)

// FuzzParse feeds arbitrary "rendered template output" to the parser. It must return an error or objects, never
// panic.
func FuzzParse(f *testing.F) {
	f.Add("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n")
	f.Add("---\n---\n")
	f.Add("a: [")
	f.Add("{\"kind\":\"X\"}")
	f.Fuzz(func(t *testing.T, doc string) {
		_, _ = render.Parse(map[string]string{"alloy/templates/x.yaml": doc})
	})
}

// FuzzRenderValues renders the default embedded chart with arbitrary user-supplied values (the Alloy `spec`).
// A bad spec must produce an error, not crash the operator.
func FuzzRenderValues(f *testing.F) {
	s, err := charts.NewStore()
	if err != nil {
		f.Skip(err)
	}
	c, _, err := s.Resolve(context.Background(), charts.Ref{})
	if err != nil {
		f.Skip("no embedded chart: ", err)
	}
	caps := common.DefaultCapabilities.Copy()
	f.Add("controller:\n  type: statefulset\n")
	f.Add("alloy:\n  configMap:\n    content: 'x'\n")
	f.Add("crds: {create: true}\n")
	f.Add("controller: 5\n")
	f.Add("{{ .x }}: 1\n")
	f.Fuzz(func(t *testing.T, y string) {
		var v map[string]any
		if yaml.Unmarshal([]byte(y), &v) != nil {
			return
		}
		objs, err := render.Render(c, "alloy", "default", v, caps)
		if err != nil {
			return
		}
		for _, o := range objs {
			if o.GetKind() == "CustomResourceDefinition" {
				t.Fatalf("a spec rendered a CRD: the operator must never install CRDs")
			}
		}
	})
}

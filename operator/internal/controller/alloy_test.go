package controller

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestChartRef(t *testing.T) {
	d := "sha256:" + "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0e1f2"
	cases := []struct {
		name    string
		obj     map[string]any
		version string
		digest  string
		wantErr bool
	}{
		{"absent", map[string]any{}, "", "", false},
		{"version", map[string]any{"chart": map[string]any{"version": "1.2.3"}}, "1.2.3", "", false},
		{"v prefix trimmed", map[string]any{"chart": map[string]any{"version": "v1.2.3"}}, "1.2.3", "", false},
		{"digest", map[string]any{"chart": map[string]any{"digest": d}}, "", d, false},
		{"bad digest", map[string]any{"chart": map[string]any{"digest": "abc"}}, "", "", true},
		{"not an object", map[string]any{"chart": "1.2.3"}, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := chartRef(&unstructured.Unstructured{Object: c.obj})
			if (err != nil) != c.wantErr || r.Version != c.version || r.Digest != c.digest {
				t.Fatalf("got %+v err=%v", r, err)
			}
		})
	}
}

func TestRefRoundTrip(t *testing.T) {
	in := ref{"rbac.authorization.k8s.io/v1", "ClusterRole", "", "x"}
	out, ok := parseRef(in.String())
	if !ok || out != in {
		t.Fatalf("%+v %v", out, ok)
	}
	if _, ok := parseRef("bad"); ok {
		t.Fatal("expected parse failure")
	}
}

func TestMergeConditionKeepsTransitionTimeWhenStatusUnchanged(t *testing.T) {
	first := mergeCondition(nil, condition("True", "Applied"))
	t0 := first[0].(map[string]any)["lastTransitionTime"]
	second := mergeCondition(first, condition("True", "Applied"))
	if second[0].(map[string]any)["lastTransitionTime"] != t0 || len(second) != 1 {
		t.Fatalf("transition time changed: %v", second)
	}
	third := mergeCondition(second, condition("False", "ChartUnavailable"))
	if third[0].(map[string]any)["status"] != "False" || len(third) != 1 {
		t.Fatalf("%v", third)
	}
}

// Package render turns an Alloy chart plus values into Kubernetes objects using Helm's template engine.
package render

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	cutil "helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/engine"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// Render renders the chart as release `name` in `namespace`. It never renders the chart's CRDs.
func Render(c *chart.Chart, name, namespace string, values map[string]any, caps *common.Capabilities) ([]*unstructured.Unstructured, error) {
	vals := deepCopy(values)
	if vals == nil {
		vals = map[string]any{}
	}
	// The operator installs CRDs itself (alloy-crd chart); an Alloy instance must not.
	vals["crds"] = map[string]any{"create": false}

	rv, err := cutil.ToRenderValues(c, vals, common.ReleaseOptions{Name: name, Namespace: namespace, Revision: 1, IsInstall: true}, caps)
	if err != nil {
		return nil, fmt.Errorf("preparing values: %w", err)
	}
	files, err := engine.Render(c, rv)
	if err != nil {
		return nil, fmt.Errorf("rendering chart: %w", err)
	}
	return Parse(files)
}

// Parse decodes rendered template output into objects, skipping NOTES and empty documents, in install order.
func Parse(files map[string]string) ([]*unstructured.Unstructured, error) {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	var objs []*unstructured.Unstructured
	for _, n := range names {
		base := n[strings.LastIndex(n, "/")+1:]
		if strings.HasPrefix(base, "_") || strings.HasSuffix(base, "NOTES.txt") {
			continue
		}
		dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader([]byte(files[n])), 4096)
		for {
			obj := map[string]any{}
			if err := dec.Decode(&obj); err != nil {
				if err == io.EOF {
					break
				}
				return nil, fmt.Errorf("decoding %s: %w", n, err)
			}
			if len(obj) == 0 {
				continue
			}
			u := &unstructured.Unstructured{Object: obj}
			if u.GetKind() == "" {
				return nil, fmt.Errorf("%s: object without kind", n)
			}
			if u.IsList() {
				if err := u.EachListItem(func(o runtimeObject) error {
					objs = append(objs, o.(*unstructured.Unstructured))
					return nil
				}); err != nil {
					return nil, err
				}
				continue
			}
			objs = append(objs, u)
		}
	}
	sort.SliceStable(objs, func(i, j int) bool { return rank(objs[i].GetKind()) < rank(objs[j].GetKind()) })
	return objs, nil
}

var installOrder = []string{
	"Namespace", "ServiceAccount", "Secret", "ConfigMap", "ClusterRole", "ClusterRoleBinding", "Role", "RoleBinding",
	"Service", "DaemonSet", "Deployment", "StatefulSet", "HorizontalPodAutoscaler", "VerticalPodAutoscaler",
	"PodDisruptionBudget", "Ingress", "NetworkPolicy", "ServiceMonitor",
}

func rank(kind string) int {
	for i, k := range installOrder {
		if k == kind {
			return i
		}
	}
	return len(installOrder)
}

func deepCopy(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	return runtimeDeepCopy(in)
}

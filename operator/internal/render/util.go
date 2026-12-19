package render

import "k8s.io/apimachinery/pkg/runtime"

type runtimeObject = runtime.Object

func runtimeDeepCopy(in map[string]any) map[string]any {
	return runtime.DeepCopyJSON(in)
}

// Package controller reconciles Alloy custom resources.
package controller

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"helm.sh/helm/v4/pkg/chart/common"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/grafana/alloy-operator/internal/charts"
	"github.com/grafana/alloy-operator/internal/render"
)

// GVK is the Alloy custom resource.
var GVK = schema.GroupVersionKind{Group: "collectors.grafana.com", Version: "v1alpha1", Kind: "Alloy"}

const (
	fieldOwner = "alloy-operator"
	finalizer  = "collectors.grafana.com/finalizer"
	// legacyFinalizer was set by operator-sdk's helm-operator; nothing will ever remove it once that operator is gone.
	legacyFinalizer = "helm.sdk.operatorframework.io/uninstall-release"

	labelName      = "collectors.grafana.com/alloy-name"
	labelNamespace = "collectors.grafana.com/alloy-namespace"

	resyncAfter = 10 * time.Minute
)

// AlloyReconciler turns Alloy resources into the objects the Alloy Helm chart renders.
type AlloyReconciler struct {
	Client client.Client
	// Reader is an uncached reader, used to find legacy Helm release Secrets without caching every Secret.
	Reader    client.Reader
	Charts    *charts.Store
	Discovery discovery.DiscoveryInterface
	// WatchClusterScoped also watches ClusterRoles/Bindings (needs cluster-wide list/watch).
	WatchClusterScoped bool

	capsMu   sync.Mutex
	caps     *common.Capabilities
	capsTime time.Time
}

// SetupWithManager registers the controller and its watches.
func (r *AlloyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	alloy := &unstructured.Unstructured{}
	alloy.SetGroupVersionKind(GVK)

	b := ctrl.NewControllerManagedBy(mgr).Named("alloy").For(alloy)
	for _, o := range []client.Object{
		&appsv1.Deployment{}, &appsv1.DaemonSet{}, &appsv1.StatefulSet{},
		&corev1.ConfigMap{}, &corev1.Service{}, &corev1.ServiceAccount{},
		&autoscalingv2.HorizontalPodAutoscaler{}, &policyv1.PodDisruptionBudget{},
		&networkingv1.Ingress{}, &networkingv1.NetworkPolicy{},
		&rbacv1.Role{}, &rbacv1.RoleBinding{},
	} {
		b = b.Owns(o)
	}
	if r.WatchClusterScoped {
		// Cluster-scoped objects cannot have a namespaced owner, so map them back by label.
		for _, o := range []client.Object{&rbacv1.ClusterRole{}, &rbacv1.ClusterRoleBinding{}} {
			b = b.Watches(o, handler.EnqueueRequestsFromMapFunc(mapByLabels), builder.WithPredicates())
		}
	}
	return b.Complete(r)
}

func mapByLabels(_ context.Context, o client.Object) []reconcile.Request {
	l := o.GetLabels()
	if l[labelName] == "" || l[labelNamespace] == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: l[labelNamespace], Name: l[labelName]}}}
}

// Reconcile implements reconcile.Reconciler.
func (r *AlloyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	lg := log.FromContext(ctx)
	alloy := &unstructured.Unstructured{}
	alloy.SetGroupVersionKind(GVK)
	if err := r.Client.Get(ctx, req.NamespacedName, alloy); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !alloy.GetDeletionTimestamp().IsZero() {
		return ctrl.Result{}, r.finalize(ctx, alloy)
	}

	// Adopt: helm-operator's finalizer would block deletion forever, and we replace its semantics.
	if controllerutil.ContainsFinalizer(alloy, legacyFinalizer) || !controllerutil.ContainsFinalizer(alloy, finalizer) {
		migrating := controllerutil.ContainsFinalizer(alloy, legacyFinalizer)
		orig := alloy.DeepCopy()
		controllerutil.RemoveFinalizer(alloy, legacyFinalizer)
		controllerutil.AddFinalizer(alloy, finalizer)
		if err := r.Client.Patch(ctx, alloy, client.MergeFrom(orig)); err != nil {
			return ctrl.Result{}, err
		}
		if migrating {
			lg.Info("adopting release created by helm-operator")
		}
	}

	ref, err := chartRef(alloy)
	if err != nil {
		return r.fail(ctx, alloy, "InvalidChartRef", err, false)
	}
	ch, info, err := r.Charts.Resolve(ctx, ref)
	if err != nil {
		// Leave whatever is deployed alone; retry later (the registry may come back, or the user may fix the ref).
		return r.fail(ctx, alloy, "ChartUnavailable", err, errors.Is(err, charts.ErrUnavailable))
	}

	caps, err := r.capabilities()
	if err != nil {
		return ctrl.Result{}, err
	}
	values, _, _ := unstructured.NestedMap(alloy.Object, "spec")
	objs, err := render.Render(ch, alloy.GetName(), alloy.GetNamespace(), values, caps)
	if err != nil {
		return r.fail(ctx, alloy, "RenderFailed", err, false)
	}

	applied, err := r.apply(ctx, alloy, objs)
	if err != nil {
		return r.fail(ctx, alloy, "ApplyFailed", err, true)
	}
	if err := r.prune(ctx, alloy, applied); err != nil {
		return r.fail(ctx, alloy, "PruneFailed", err, true)
	}
	if err := r.cleanupLegacy(ctx, alloy); err != nil {
		return r.fail(ctx, alloy, "LegacyCleanupFailed", err, true)
	}
	if err := r.setStatus(ctx, alloy, info, applied, nil, ""); err != nil {
		return ctrl.Result{}, err
	}
	lg.V(1).Info("reconciled", "chart", info.Version, "source", info.Source, "objects", len(applied))
	return ctrl.Result{RequeueAfter: resyncAfter}, nil
}

// cleanupLegacy removes the Helm release Secrets that operator-sdk's helm-operator left behind. It runs only once the
// new objects are applied, and only while the CR still carries helm-operator's status (so it is a no-op afterwards).
func (r *AlloyReconciler) cleanupLegacy(ctx context.Context, alloy *unstructured.Unstructured) error {
	if _, found, _ := unstructured.NestedFieldNoCopy(alloy.Object, "status", "deployedRelease"); !found {
		return nil
	}
	secrets := &corev1.SecretList{}
	if err := r.Reader.List(ctx, secrets, client.InNamespace(alloy.GetNamespace()),
		client.MatchingLabels{"owner": "helm", "name": alloy.GetName()}); err != nil {
		return err
	}
	for i := range secrets.Items {
		sec := &secrets.Items[i]
		if sec.Type != "helm.sh/release.v1" {
			continue
		}
		if err := r.Client.Delete(ctx, sec); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		log.FromContext(ctx).Info("deleted legacy helm release secret", "secret", sec.Name)
	}
	return nil
}

func chartRef(alloy *unstructured.Unstructured) (charts.Ref, error) {
	m, found, err := unstructured.NestedMap(alloy.Object, "chart")
	if err != nil {
		return charts.Ref{}, fmt.Errorf("chart must be an object: %w", err)
	}
	if !found {
		return charts.Ref{}, nil
	}
	v, _ := m["version"].(string)
	d, _ := m["digest"].(string)
	if d != "" && !strings.HasPrefix(d, "sha256:") {
		return charts.Ref{}, fmt.Errorf("chart.digest must look like sha256:<hex>")
	}
	return charts.Ref{Version: strings.TrimPrefix(v, "v"), Digest: d}, nil
}

func (r *AlloyReconciler) capabilities() (*common.Capabilities, error) {
	r.capsMu.Lock()
	defer r.capsMu.Unlock()
	if r.caps != nil && time.Since(r.capsTime) < time.Minute {
		return r.caps, nil
	}
	caps, err := render.CapabilitiesFromDiscovery(r.Discovery)
	if err != nil {
		return nil, err
	}
	r.caps, r.capsTime = caps, time.Now()
	return caps, nil
}

// ref identifies an applied object.
type ref struct{ APIVersion, Kind, Namespace, Name string }

func (o ref) String() string {
	return strings.Join([]string{o.APIVersion, o.Kind, o.Namespace, o.Name}, "|")
}

func parseRef(s string) (ref, bool) {
	p := strings.Split(s, "|")
	if len(p) != 4 {
		return ref{}, false
	}
	return ref{p[0], p[1], p[2], p[3]}, true
}

func (r *AlloyReconciler) apply(ctx context.Context, alloy *unstructured.Unstructured, objs []*unstructured.Unstructured) ([]ref, error) {
	var applied []ref
	for _, obj := range objs {
		gvk := obj.GroupVersionKind()
		m, err := r.Client.RESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			if meta.IsNoMatchError(err) {
				return applied, fmt.Errorf("%s %q needs an API that is not installed in this cluster: %w", gvk.Kind, obj.GetName(), err)
			}
			return applied, err
		}
		namespaced := m.Scope.Name() == meta.RESTScopeNameNamespace
		if namespaced && obj.GetNamespace() == "" {
			obj.SetNamespace(alloy.GetNamespace())
		}
		labels := obj.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[labelName], labels[labelNamespace] = alloy.GetName(), alloy.GetNamespace()
		obj.SetLabels(labels)
		if namespaced && obj.GetNamespace() == alloy.GetNamespace() {
			if err := controllerutil.SetControllerReference(alloy, obj, r.Client.Scheme()); err != nil {
				return applied, err
			}
		}
		obj.SetManagedFields(nil)
		obj.SetResourceVersion("")
		if err := r.Client.Patch(ctx, obj, client.Apply, client.FieldOwner(fieldOwner), client.ForceOwnership); err != nil {
			return applied, fmt.Errorf("applying %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
		}
		applied = append(applied, ref{obj.GetAPIVersion(), obj.GetKind(), obj.GetNamespace(), obj.GetName()})
	}
	return applied, nil
}

// prune deletes objects recorded in status that the latest render no longer produces.
func (r *AlloyReconciler) prune(ctx context.Context, alloy *unstructured.Unstructured, current []ref) error {
	keep := map[ref]bool{}
	for _, c := range current {
		keep[c] = true
	}
	for _, s := range inventory(alloy) {
		old, ok := parseRef(s)
		if !ok || keep[old] {
			continue
		}
		if err := r.deleteRef(ctx, old); err != nil {
			return err
		}
	}
	return nil
}

func (r *AlloyReconciler) deleteRef(ctx context.Context, o ref) error {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(o.APIVersion)
	u.SetKind(o.Kind)
	u.SetNamespace(o.Namespace)
	u.SetName(o.Name)
	if err := r.Client.Delete(ctx, u); err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return fmt.Errorf("deleting %s %s/%s: %w", o.Kind, o.Namespace, o.Name, err)
	}
	return nil
}

func (r *AlloyReconciler) finalize(ctx context.Context, alloy *unstructured.Unstructured) error {
	if !controllerutil.ContainsFinalizer(alloy, finalizer) && !controllerutil.ContainsFinalizer(alloy, legacyFinalizer) {
		return nil
	}
	// Namespaced objects are garbage collected through owner references; cluster-scoped ones are not.
	for _, s := range inventory(alloy) {
		if o, ok := parseRef(s); ok && o.Namespace == "" {
			if err := r.deleteRef(ctx, o); err != nil {
				return err
			}
		}
	}
	orig := alloy.DeepCopy()
	controllerutil.RemoveFinalizer(alloy, finalizer)
	controllerutil.RemoveFinalizer(alloy, legacyFinalizer)
	return client.IgnoreNotFound(r.Client.Patch(ctx, alloy, client.MergeFrom(orig)))
}

func inventory(alloy *unstructured.Unstructured) []string {
	s, _, _ := unstructured.NestedStringSlice(alloy.Object, "status", "inventory")
	return s
}

func (r *AlloyReconciler) fail(ctx context.Context, alloy *unstructured.Unstructured, reason string, cause error, retry bool) (ctrl.Result, error) {
	log.FromContext(ctx).Error(cause, reason)
	if err := r.setStatus(ctx, alloy, charts.Info{}, nil, cause, reason); err != nil {
		return ctrl.Result{}, err
	}
	if retry {
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	}
	return ctrl.Result{}, nil // unchanged input will fail the same way; a spec/chart edit triggers a new reconcile
}

// setStatus records the outcome. On success (cause == nil) it also records the resolved chart and inventory;
// on failure it keeps the previous ones so the running release is still described accurately.
func (r *AlloyReconciler) setStatus(ctx context.Context, alloy *unstructured.Unstructured, info charts.Info, applied []ref, cause error, reason string) error {
	orig := alloy.DeepCopy()
	st, _, _ := unstructured.NestedMap(alloy.Object, "status")
	if st == nil {
		st = map[string]any{}
	}
	st["observedGeneration"] = alloy.GetGeneration()
	cond := metav1.Condition{Type: "Deployed", Status: metav1.ConditionTrue, Reason: "Applied", Message: "all objects applied",
		ObservedGeneration: alloy.GetGeneration()}
	if cause != nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, reason, cause.Error()
	} else {
		st["chart"] = map[string]any{"version": info.Version, "digest": info.Digest, "source": info.Source}
		inv := make([]string, 0, len(applied))
		for _, a := range applied {
			inv = append(inv, a.String())
		}
		sort.Strings(inv)
		st["inventory"] = toAny(inv)
	}
	delete(st, "deployedRelease") // helm-operator's field; stale once we own the release
	st["conditions"] = mergeCondition(onlyOurs(st["conditions"]), cond)
	if err := unstructured.SetNestedMap(alloy.Object, st, "status"); err != nil {
		return err
	}
	return client.IgnoreNotFound(r.Client.Status().Patch(ctx, alloy, client.MergeFrom(orig)))
}

// onlyOurs drops conditions written by helm-operator (Initialized, ReleaseFailed, Irreconcilable).
func onlyOurs(existing any) any {
	list, _ := existing.([]any)
	var out []any
	for _, e := range list {
		if m, _ := e.(map[string]any); m["type"] == "Deployed" {
			out = append(out, e)
		}
	}
	return out
}

func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func mergeCondition(existing any, c metav1.Condition) []any {
	now := metav1.Now()
	c.LastTransitionTime = now
	entry := func(c metav1.Condition) map[string]any {
		return map[string]any{
			"type": c.Type, "status": string(c.Status), "reason": c.Reason, "message": c.Message,
			"observedGeneration": c.ObservedGeneration, "lastTransitionTime": c.LastTransitionTime.UTC().Format(time.RFC3339),
		}
	}
	list, _ := existing.([]any)
	var out []any
	replaced := false
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m["type"] == c.Type {
			if m["status"] == string(c.Status) { // keep transition time unless the status flipped
				if t, ok := m["lastTransitionTime"].(string); ok {
					if pt, err := time.Parse(time.RFC3339, t); err == nil {
						c.LastTransitionTime = metav1.NewTime(pt)
					}
				}
			}
			out = append(out, entry(c))
			replaced = true
			continue
		}
		out = append(out, e)
	}
	if !replaced {
		out = append(out, entry(c))
	}
	return out
}

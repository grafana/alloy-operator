package render

import (
	"fmt"
	"sort"

	"helm.sh/helm/v4/pkg/chart/common"
	"k8s.io/client-go/discovery"
)

// CapabilitiesFromDiscovery builds Helm capabilities (kube version and available APIs) from a live cluster,
// so charts that gate on `.Capabilities` behave as `helm install` would.
func CapabilitiesFromDiscovery(d discovery.DiscoveryInterface) (*common.Capabilities, error) {
	sv, err := d.ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("discovering server version: %w", err)
	}
	kv, err := common.ParseKubeVersion(sv.GitVersion)
	if err != nil {
		return nil, err
	}
	kv.Major, kv.Minor = sv.Major, sv.Minor

	_, lists, err := d.ServerGroupsAndResources()
	if err != nil && len(lists) == 0 {
		return nil, fmt.Errorf("discovering API resources: %w", err)
	}
	set := map[string]struct{}{}
	for _, l := range lists {
		set[l.GroupVersion] = struct{}{}
		for _, r := range l.APIResources {
			set[l.GroupVersion+"/"+r.Kind] = struct{}{}
		}
	}
	vs := make(common.VersionSet, 0, len(set))
	for k := range set {
		vs = append(vs, k)
	}
	sort.Strings(vs)
	caps := common.DefaultCapabilities.Copy()
	caps.KubeVersion = *kv
	caps.APIVersions = vs
	return caps, nil
}

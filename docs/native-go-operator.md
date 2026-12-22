# Exploration: a native Go Alloy Operator (option 5)

Direction chosen after review: **native controller + Helm template engine as the renderer, with a pluggable chart
source** (see below). Typed per-resource builders were rejected.

Status: working spike on this branch (see "Spike results"). Earlier measurements were taken on 2026-12-18.

## Spike results (implemented in `operator/`)

The design below was built as a working spike and exercised on a `kind` cluster with the real operator Helm chart.
Everything in "Design" exists except where listed under "Not done".

| Question | Result |
|---|---|
| Does it render exactly what `helm template` does? | **Yes.** `internal/render/parity_test.go` renders every `ci/*-values.yaml` of every embedded chart (1.14.4, 1.15.0, 1.16.1, 1.17.0): 230 scenarios, identical objects. Breaking the renderer on purpose fails all 230. |
| Vulnerability surface | Trivy HIGH/CRITICAL: **0** (new image) vs **94** (current released image: 60 RPM + 34 Go). `govulncheck` binary mode: clean (after one `x/net` bump, which took one command). |
| Size | Image 61.5 MB (distroless base); binary ~40 MB with 4 embedded charts (~135 KB). Current image carries a 101 MB binary. |
| Instances behave as before? | Yes: create, spec change (DaemonSet to Deployment prunes the old one), drift repair (deleted ConfigMap recreated, manual scale reverted), delete (including cluster-scoped ClusterRole/Binding). |
| Chart version per instance | `chart: {version: "1.16.1"}` switches the release in place. Embedded, OCI, and Helm-repo sources all verified in-cluster. A digest mismatch or unavailable chart sets `Deployed=False` and leaves the running release untouched. |
| Takes over existing helm-operator installs? | **Yes, without a rollout**: same Deployment UID/generation/ReplicaSet/pod. The legacy finalizer is swapped, the old `sh.helm.release.v1.*` Secret and `deployedRelease` status are cleaned up. |
| Namespace-restricted mode (`WATCH_NAMESPACE`) | Works: instances in the watched namespace reconcile, others are ignored. |

Findings that changed the design:

* **OCI has only 3 Alloy chart versions** (1.16.0, 1.16.1, 1.17.0); the classic Helm repo (`grafana.github.io/helm-charts`)
  has all 68. The fetcher tries OCI first and falls back to the Helm repo.
* **A chart's digest is the sha256 of its tarball.** OCI and the Helm repo serve byte-identical tarballs, so this is
  source-independent and matches the repo index. (OCI manifest digests differ and are not used.)
* **Remote fetch needs a version**, not just a digest: the Helm repo is addressed by version, so a digest only verifies.
* The `x/crypto` finding seen in the first spike disappeared with a clean build; it was a stripped-binary scanner artifact.
* **Leader election:** without `LeaderElectionReleaseOnCancel`, a rollout waited about 30 s for the old lease. Fixed.
* helm-operator's CR status has `Initialized` and `Deployed` conditions plus `deployedRelease`. Ours has `Deployed`,
  `status.chart`, and `status.inventory`; the old keys are removed on adoption.

Not done (follow-ups, all CI/tooling rather than design risk):

* `.github/workflows/build-and-push-image.yaml` (reads the version from `operator/helm-charts`) and
  `trivy.yaml` (extracts `/usr/local/bin/helm-operator`) still assume the old image.
* `scripts/update-alloy.sh` should also add the new version to `internal/charts/charts.lock`, set `default`, and prune old entries.
* `operator/helm-charts/` is still used by the Makefile for `alloy-values.yaml` and chart versioning; retire it with the above.
* `.vex/` ledger can be emptied once the new image is the one scanned. CONTRIBUTING.md/README still describe operator-sdk.
* Not tested: `ownNamespaceOnly`, HA with 2 replicas, VPA/ServiceMonitor CRDs present, arm64 image, large clusters
  (watches are typed and the CR cache is unstructured; memory untested), Windows node values.
* Not implemented: cosign verification, `upgradePolicy` dry-run, version ranges (`1.x`), cache persistence across pod
  restarts (memory only unless `--chart-cache-dir` is mounted).

## Why

The image is `quay.io/operator-framework/helm-operator` plus our chart. All of the Go-side CVEs come from that
binary, which we cannot patch without forking or waiting on operator-sdk releases.

## What the spike measured

All binaries: `CGO_ENABLED=0`, `-trimpath -ldflags='-s -w'`, scanned with `govulncheck -mode=binary`.

| Binary                                                                       | Go      | Size   | Module deps | govulncheck findings                       |
|------------------------------------------------------------------------------|---------|--------|-------------|--------------------------------------------|
| Today: `helm-operator` v1.42.3 (operator-sdk)                                | 1.26.4  | 101 MB | 155         | **42**                                     |
| Spike A: controller-runtime + Helm v4 SDK (render only), latest of everything | 1.27.5 | 41 MB  | ~80 in go.mod | 3 in binary mode (2 fixed by an `x/net` bump; 1 is a module-version match on `x/crypto`, whose vulnerable `openpgp` package is not imported, with no tagged fix yet) |
| Spike B: controller-runtime + client-go only, `x/net` bumped                  | 1.27.5  | 29 MB  | ~54 in go.mod | **0**                                      |

Takeaways:

* The CVE problem is almost entirely "we can't bump anything". Owning `go.mod` takes 42 findings to 0 to 3 on day one.
* "Latest everything" is not automatically clean (two `x/net` findings existed on the newest releases when I ran it).
  The win is that a Renovate PR can fix it the same day, instead of waiting on a third party.
* Embedding the Helm SDK (loader + engine only) adds no reachable findings. Binary-mode scanners still flag the `x/crypto`
  module version (pulled in via `sprig`'s `bcrypt`) until a tagged fix ships; that needs a VEX entry, not code.
  Correction: an earlier draft blamed Helm's provenance package. That was wrong, openpgp is not in the binary.
* The VEX ledger (28 statements today) mostly goes away.

## What the operator has to do (the contract to reproduce)

Today `watches.yaml` maps `Alloy` to the chart in `operator/helm-charts/alloy`, and `spec` is passed as chart values
(the CRD is `x-kubernetes-preserve-unknown-fields`). helm-operator provides, and a native operator must replace:

1. Reconcile each `Alloy` CR as a release named after the CR, in the CR's namespace.
2. Create/update the rendered objects; delete them when the CR is deleted (finalizer or owner references).
3. Revert drift on owned objects (watch dependents).
4. Report status on the CR (conditions plus deployed-release info). Exact fields need checking against a live cluster
   before we promise compatibility.
5. `WATCH_NAMESPACE` (comma separated), leader election, `/healthz`, `/readyz`, metrics. The operator Helm chart already
   wires all of these.
6. Support what the upstream Alloy chart supports: 157 value keys, ~172 template branches, 59 CI scenarios in
   `alloy/ci/`. It uses `.Capabilities` (kube version, VPA API presence) in a few places, so a native version needs
   discovery instead of hard-coded versions.

Things that are **not** required: hooks, chart dependencies/subcharts (the `crds` dependency is already stripped),
`lookup`, random/generated secrets. The chart is simple enough to render with Helm's engine alone, no full Helm client.

## Requirements that decide the design

1. **Keep "the CRD is the chart's values."** `spec` stays arbitrary YAML passed as values. When Alloy changes its chart,
   we bundle the new version and neither the controller nor the CRD changes.
2. **Make the chart version a runtime choice.** Today only the embedded chart works, so adopting a newer (or older) chart
   needs a new operator release. Setting `spec.image.tag` only changes the image.

Consequence: typed Go builders (earlier options 5b/5c) are rejected. They would hard-code the chart's layout, so every
Alloy chart change becomes our code change, and they cannot support several chart versions at once. The Helm engine is
the renderer.

## Design

### Controller (replaces helm-operator)

controller-runtime reconciler. Per `Alloy` CR: resolve the chart (below), render it with Helm's engine
(`loader` + `engine` only, not the Helm client/action packages) using `spec` as values and real
`.Capabilities` from API discovery, decode the manifests, server-side apply with owner references and a fixed field
manager, then prune objects that disappeared from the render. Cluster-scoped objects need a finalizer because a
namespaced CR cannot own them. Status carries conditions plus `status.chart` (resolved version and digest).

### Chart selection

An optional top-level `chart:` field beside `spec` (for example `chart: {version: "1.18.0"}` or `{digest: "sha256:..."}`).
It cannot live inside `spec`, because that is the chart's values. No field means the operator's default version, so
existing CRs behave exactly as today. Zero-CRD-change fallback: an annotation
`collectors.grafana.com/chart-version`.

### Chart sources, in resolution order

1. **Embedded.** A window of recent Alloy chart versions plus the default is compiled into the image. No network.
2. **Cache.** Versions pulled earlier (disk or in-cluster object).
3. **Remote pull, opt-in (OCI, then the classic Helm repo).** Only when enabled on the operator (for example `chartSource.allowRemote: true`, with a
   configurable registry prefix so air-gapped users can point at an internal mirror). The Alloy chart is published at
   `oci://ghcr.io/grafana/helm-charts/alloy` (1.17.0 pulled successfully during this exploration). Verify by digest when
   the CR gives one (cosign if Grafana signs these charts; not yet checked), cache, then render. Fetch happens off the
   reconcile hot path with a timeout and backoff, so a registry outage never blocks other CRs.
4. **Otherwise** set a `ChartUnavailable` condition and leave the existing release running.

Upgrades between chart versions can rename or remove objects, so: record the resolved digest in status, keep the last good
version serving if an apply fails, and consider an opt-in `upgradePolicy` (dry-run/diff condition) for risky jumps.

### Embedding: how big, and dedup

Measured by downloading all 68 published versions (0.1.0 to 1.17.0):

| Format | Size |
|---|---|
| 68 separate `.tgz` (as published) | 1.80 MB |
| Raw files uncompressed | 6.97 MB |
| One `tar.gz -9` | 2.03 MB (gzip's 32 KB window cannot see cross-version repeats) |
| One `tar.zst -19 --long` | 178 KB |
| One `tar.xz -9e` | 138 KB (~13x smaller than separate) |
| Last 10 versions, `tar.xz` / `tar.gz` | 46 KB / 383 KB |

* Size is not a constraint: even all versions as separate tarballs is 1.8 MB against a ~29 MB binary.
* Cross-version dedup works well (about 95% shared text) but needs zstd or xz, which the Go standard library lacks.
  Do not add a decompression dependency until size matters; a contained change later.
* **Keep git small.** Commit only a pinned list of versions and digests (Renovate-bumpable). The image build pulls the
  charts from OCI, verifies each digest, and embeds them. This avoids ~7 MB of raw chart text and noisy diffs in the repo.
* Embed from a floor of 1.x onward at most. The 0.x charts have a different values layout.
* Suggested default: the last few minors plus the default version. Anything outside the window is an OCI pull.

## Test strategy

The model changes what can break: the renderer must match Helm, the controller owns lifecycle that helm-operator used
to own, and chart versions are now a runtime input. Tests by layer, with status:

| Layer | What it proves | Status |
|---|---|---|
| Parity (`internal/render/parity_test.go`) | The renderer produces exactly what `helm template` does, for every `ci/*-values.yaml` of every embedded chart | Done (230 scenarios) |
| RBAC coverage (`internal/render/rbac_test.go`) | Every kind any embedded chart renders is allowed by the operator chart's RBAC, so "just bundle the new chart" cannot fail at runtime on a missing permission | Done |
| Chart store and fetch (`internal/charts`) | Embedded/cache/remote resolution order, digest and version checks, OCI-to-Helm-repo fallback, size limit, memory and disk cache, remote disabled | Done (httptest repo; OCI itself is covered by the integration test) |
| Logging flags (`internal/logging`) | helm-operator's `--zap-*` flags and zap-style lowercase levels keep working | Done |
| Integration, existing suite | The full suite now runs against the image built from the branch (it used to test the published image) | Done in CI plumbing; first local runs below |
| Integration: `alloy-upgrade-embedded` | An instance moves between two embedded chart versions and the old chart's objects are gone | Done, passes locally |
| Integration: `alloy-upgrade-embedded-to-remote` | An instance moves from an embedded chart to one fetched at runtime (OCI) | Done, passes locally and in CI |
| Integration: `alloy-upgrade-embedded-to-helm-repo` | Same, to 1.13.1, which exists only in the classic Helm repository (the OCI-to-Helm-repo fallback) | Done, passes locally |
| Integration: `alloy-chart-unavailable` | A version that is not embedded, with remote fetching off, leaves the running instance on its old chart | Done, passes locally |
| Integration: `alloy-chart-digest-mismatch` | A digest that does not match the requested chart is refused and the running instance is untouched | Done |
| Integration: `operator-adoption` | The released (helm-operator) operator is upgraded to the branch image with a live instance; the new operator adopts it and removes the legacy Helm release Secrets | Done, passes locally |
| Go: `charts.lock` hygiene (`internal/charts/lock_test.go`) | Digests are recorded, the default is embedded, tarballs match the lock, nothing is embedded unpinned, and the upgrade tests only name embedded versions | Done (mutation-checked) |
| Go: fuzzing (`internal/render/fuzz_test.go`) | `render.Parse` and rendering with arbitrary `spec` values return errors, never panic or emit CRDs | Done; short run in CI |
| CI: `operator-test.yml` | gofmt, `go vet`, `go test -race`, a short fuzz run and `govulncheck` on every operator change (there was no Go CI before) | Done |

Recommended next, in rough priority order:

1. **Controller tests against a real API server (envtest).** Fast, no cluster: create, spec change prunes, drift repair,
   finalizer deletion including cluster-scoped objects, `ChartUnavailable` keeps the release, status conditions,
   `WATCH_NAMESPACE`. Today these are only exercised by hand on kind and by the integration tests above.
2. **CRD compatibility.** Every Alloy resource in `tests/` and `docs` validates against the new CRD (server-side dry run),
   and `spec` still accepts arbitrary values.
3. **Operator lifecycle.** Roll the operator with instances present (no restarts of managed workloads), failover with
   three replicas while a reconcile is in flight, restart during a chart fetch.
4. **Security and runtime.** Runs read-only and non-root (the chart's securityContext), OpenShift-style arbitrary UID,
   `--chart-cache-dir` on a read-only root filesystem, `ownNamespaceOnly`.
5. **Scale.** Hundreds of `Alloy` resources: reconcile latency and memory (the CR cache is unstructured).
6. **Release hygiene.** A CI check that `charts.lock` contains the chart version `Chart.yaml` says is current, and that
   `update-alloy.sh` keeps at least the last N versions embedded (the lock test already catches a pruned version that a
   test names, but not a missing newest one).

Known weak spot: a PR that changes only the tests or the chart, with the image unchanged, runs against the published image.
That is the old operator until this lands, so tests that use the `chart` field only pass when the image is rebuilt. Once the
native operator is released the published image is the right one and the distinction disappears.

### CRD version

The `chart` field is additive and optional, so `v1alpha1` stays: every existing resource is still valid, and no conversion
webhook or second served version is needed. Moving to `v1beta1` is a separate stability decision. One compatibility trap:
an operator that is upgraded while the old `alloy-crd` chart stays installed (the published 1.0.1 has no `chart` field) has
the field pruned by the API server, so a version pin is silently ignored and the default chart is used. The `alloy-crd`
release that adds the field must ship with, or before, the operator that needs it, and the operator chart should depend on
that version.

## Recommendation: stage it, with parity tests as the safety net

1. **Parity harness (1 to 2 days).** For each embedded chart version, render every `ci/*-values.yaml` with the engine
   and compare against `helm template` (normalized). This gates `update-alloy.sh` PRs and every new embedded version.
   Feed the same `.Capabilities` to both.
2. **Controller + embedded-only rendering.** Retire the helm-operator base image. Static binary in this repo, `go.mod`
   under Renovate, `govulncheck` source mode as a CI gate. Single embedded chart first, so behavior matches today.
3. **`chart:` field and multi-version embedding.** Version selection, status, upgrade handling.
4. **Opt-in OCI fetch and cache.** Measure the dependency and binary-size cost of the OCI client (Helm's registry client
   or `oras-go`) before committing; it could add back some of the surface we are shedding.
5. Typed status and validation (unknown top-level fields only; never constrain `spec`).

## Risks and open questions

* **Upgrade path for existing installs.** Objects were created by helm-operator releases (release Secrets,
  `meta.helm.sh` annotations). The new controller must adopt them without recreating workloads, or clean up the old
  release Secrets. Test on a live cluster (`tests/integration/`).
* **Status compatibility.** Check what helm-operator writes today (`kubectl get alloy -o yaml` on a running install).
* **Pruning semantics.** SSA with a fixed field manager plus an inventory (labels or owner refs); finalizer for
  cluster-scoped objects.
* **Runtime fetch trust.** Digest pinning vs cosign vs registry trust. Pulling by tag trusts the registry.
* **Old chart versions vs new operator.** An old chart may expect behavior the operator does not provide (Capabilities,
  Helm template functions). The parity harness per version is the guard; document a supported floor.
* **Egress and NetworkPolicy** for users enabling remote fetch.
* **Supply chain:** pin the Go toolchain; keep Trivy for the image and VEX for module-level scanner noise.

## Suggested layout

```text
operator/
  cmd/main.go                    # manager setup: scheme, WATCH_NAMESPACE, leader election, probes
  api/v1alpha1/alloy_types.go    # Alloy (spec = untyped values), chart ref, AlloyStatus (+ CRD)
  internal/controller/           # Reconcile: resolve chart, render, apply (SSA), prune, status
  internal/charts/               # embedded set, cache, OCI fetcher, digest verification
  internal/render/               # Helm engine wrapper, Capabilities from discovery
  internal/render/parity_test.go # engine vs `helm template` over each chart's ci/*-values.yaml
  charts.lock                    # pinned chart versions + digests, fetched at image build
  Dockerfile                     # golang builder, static binary, minimal runtime
```

## Next step

Scaffold the module, the parity harness, and the embedded-only controller on this branch (steps 1 and 2), then add
the `chart:` field. The spike code lives only in the session scratchpad and is not part of the repo.

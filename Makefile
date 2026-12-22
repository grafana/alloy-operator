HAS_ACTIONLINT := $(shell command -v actionlint;)
HAS_HELM_DOCS := $(shell command -v helm-docs;)
HAS_MARKDOWNLINT := $(shell command -v markdownlint-cli2;)
HAS_ZIZMOR := $(shell command -v zizmor;)
HAS_TRIVY := $(shell command -v trivy;)
HAS_GOVULNCHECK := $(shell command -v govulncheck;)

ALLOY_HELM_CHART_VERSION := $(shell yq '.dependencies[].version' charts/alloy-helm-chart/Chart.yaml)
ALLOY_BINARY_VERSION = $(shell helm show chart charts/alloy-helm-chart/charts/alloy-*.tgz | yq -r '.appVersion')
ALLOY_OPERATOR_IMAGE = ghcr.io/grafana/alloy-operator:$(ALLOY_HELM_CHART_VERSION)
ALLOY_OPERATOR_HELM_CHART_VERSION = $(shell yq '.version' charts/alloy-operator/Chart.yaml)

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk commands is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Dependencies

charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz:
	cd charts/alloy-helm-chart && helm dependency update

.PHONY: fetch-alloy-chart
fetch-alloy-chart: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz

##@ Build

.PHONY: build
build: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz README.md build-image build-charts build-test-chart update-tests

# The list of files in the upstream chart is generated into an included makefile, so that Make
# downloads the chart tarball first (via the rule above) instead of listing a tarball that may not exist yet.
ALLOY_HELM_CHART_FILES_MK = .temp/alloy-chart-files-$(ALLOY_HELM_CHART_VERSION).mk
$(ALLOY_HELM_CHART_FILES_MK): charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	@mkdir -p $(@D)
	@echo "UPSTREAM_ALLOY_HELM_CHART_FILES := $$(tar -tzf $< | tr '\n' ' ')" > $@
include $(ALLOY_HELM_CHART_FILES_MK)

UPSTREAM_ALLOY_HELM_CHART_CRDS_FILES = $(filter alloy/charts/%, $(UPSTREAM_ALLOY_HELM_CHART_FILES))
UNMODIFIED_UPSTREAM_ALLOY_HELM_CHART_FILES = $(filter-out alloy/values.yaml alloy/Chart.yaml alloy/Chart.lock $(UPSTREAM_ALLOY_HELM_CHART_CRDS_FILES), $(UPSTREAM_ALLOY_HELM_CHART_FILES))
UNMODIFIED_OPERATOR_ALLOY_HELM_CHART_FILES = $(patsubst %, operator/helm-charts/%, $(UNMODIFIED_UPSTREAM_ALLOY_HELM_CHART_FILES))
OPERATOR_ALLOY_HELM_CHART_FILES = $(UNMODIFIED_OPERATOR_ALLOY_HELM_CHART_FILES) operator/helm-charts/alloy/Chart.yaml operator/helm-charts/alloy/values.yaml
operator/helm-charts/%: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	@mkdir -p $(shell dirname $@)
	tar xzf $< -C operator/helm-charts $* && touch $@

operator/helm-charts/alloy/Chart.yaml: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	tar xzf $< -C operator/helm-charts alloy/Chart.yaml
	yq 'del(.dependencies[] | select(.name == "crds"))' -i operator/helm-charts/alloy/Chart.yaml

operator/helm-charts/alloy/values.yaml: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	tar xzf $< -C operator/helm-charts alloy/values.yaml
	yq 'del(.crds)' -i operator/helm-charts/alloy/values.yaml

operator/manifests/crd.yaml:
	kustomize build operator/config/crd > $@

operator/manifests/operator.yaml: charts/alloy-helm-chart/Chart.yaml
	cd operator/config/manager && kustomize edit set image controller=${ALLOY_OPERATOR_IMAGE}
	kustomize build operator/config/default > $@

# helm-operator is built from the operator-sdk git submodule, passed to the
# Dockerfile as a named build context.
OPERATOR_SDK_DIR := operator-sdk
OPERATOR_SDK_VERSION = $(shell git -C $(OPERATOR_SDK_DIR) describe --tags --exact-match 2>/dev/null || echo unknown)
OPERATOR_SDK_COMMIT = $(shell git -C $(OPERATOR_SDK_DIR) rev-parse HEAD 2>/dev/null || echo unknown)
OPERATOR_BUILD_ARGS = --build-context operator-sdk=$(OPERATOR_SDK_DIR) \
	--build-arg OPERATOR_SDK_VERSION=$(OPERATOR_SDK_VERSION) \
	--build-arg OPERATOR_SDK_COMMIT=$(OPERATOR_SDK_COMMIT)
OPERATOR_SDK_SUBMODULE_STAMP = $(OPERATOR_SDK_DIR)/go.mod

$(OPERATOR_SDK_SUBMODULE_STAMP):
	git submodule update --init --depth 1 $(OPERATOR_SDK_DIR)

.PHONY: check-upstream-dockerfile
check-upstream-dockerfile: $(OPERATOR_SDK_SUBMODULE_STAMP) ## Fail if upstream's helm-operator Dockerfile changed since we last mirrored it.
	@actual="$$(shasum -a 256 $(OPERATOR_SDK_DIR)/images/helm-operator/Dockerfile | cut -d' ' -f1)"; \
	expected="$$(cat operator/upstream-dockerfile.sha256)"; \
	if [ "$$actual" != "$$expected" ]; then \
		echo "Upstream images/helm-operator/Dockerfile changed ($$actual)."; \
		echo "Review the diff, update operator/Dockerfile to match, then store the new hash in operator/upstream-dockerfile.sha256."; \
		exit 1; \
	fi

# The Go builder image (with digest) from operator/Dockerfile. The overlay is
# generated with the same toolchain the image build uses.
GO_BUILDER_IMAGE = $(shell sed -n 's/^FROM --platform=$$BUILDPLATFORM \(golang[^ ]*\) AS builder/\1/p' operator/Dockerfile)
GO_OVERLAY_DIR := operator/go-overlay
# Everything the overlay is derived from. If any of it changes, the overlay must be regenerated.
go-overlay-inputs = cat $(OPERATOR_SDK_DIR)/go.mod $(OPERATOR_SDK_DIR)/go.sum operator/go-overrides.txt scripts/go-overrides.sh; grep ' AS builder$$' operator/Dockerfile

.PHONY: regen-go-overlay
regen-go-overlay: $(OPERATOR_SDK_SUBMODULE_STAMP) ## Regenerate operator/go-overlay (upstream go.mod/go.sum + operator/go-overrides.txt). Commit the result.
	mkdir -p $(GO_OVERLAY_DIR)
	docker run --rm --user $(shell id -u):$(shell id -g) \
		--env HOME=/tmp --env GOPATH=/tmp/go --env GOCACHE=/tmp/gocache --env GOFLAGS=-buildvcs=false \
		--volume $(shell pwd)/$(OPERATOR_SDK_DIR):/upstream:ro \
		--volume $(shell pwd)/scripts:/scripts:ro \
		--volume $(shell pwd)/operator/go-overrides.txt:/go-overrides.txt:ro \
		--volume $(shell pwd)/$(GO_OVERLAY_DIR):/out \
		$(GO_BUILDER_IMAGE) \
		bash -euc 'cp -r /upstream /tmp/workspace && cd /tmp/workspace && /scripts/go-overrides.sh apply /go-overrides.txt go.mod && cp go.mod go.sum /out/'
	($(go-overlay-inputs)) | shasum -a 256 | cut -d' ' -f1 > $(GO_OVERLAY_DIR)/inputs.sha256

.PHONY: check-go-overlay
check-go-overlay: $(OPERATOR_SDK_SUBMODULE_STAMP) ## Fail if operator/go-overlay is out of date with the submodule or go-overrides.txt.
	@actual="$$( ($(go-overlay-inputs)) | shasum -a 256 | cut -d' ' -f1)"; \
	if [ "$$actual" != "$$(cat $(GO_OVERLAY_DIR)/inputs.sha256)" ]; then \
		echo "operator/go-overlay is out of date. Run 'make regen-go-overlay' and commit the result."; \
		exit 1; \
	fi

.PHONY: check-go-overrides
check-go-overrides: $(OPERATOR_SDK_SUBMODULE_STAMP) ## Fail if go-overrides.txt has pins that the upstream go.mod already meets.
	scripts/go-overrides.sh check operator/go-overrides.txt $(OPERATOR_SDK_DIR)/go.mod

.PHONY: suggest-overrides
suggest-overrides: ## Build and scan the image, then print go-overrides.txt lines for fixable Go module CVEs.
	docker buildx build $(OPERATOR_BUILD_ARGS) --platform linux/amd64 --load --tag ${ALLOY_OPERATOR_IMAGE} operator
ifdef HAS_TRIVY
	@trivy image --quiet --format json --scanners vuln --severity HIGH,CRITICAL ${ALLOY_OPERATOR_IMAGE} | scripts/suggest-overrides.sh
else
	@docker run --volume /var/run/docker.sock:/var/run/docker.sock \
		aquasec/trivy:latest image --quiet --format json --scanners vuln --severity HIGH,CRITICAL ${ALLOY_OPERATOR_IMAGE} | scripts/suggest-overrides.sh
endif

.PHONY: build-image
PLATFORMS ?= linux/arm64,linux/amd64
build-image: .temp/image-built-${ALLOY_HELM_CHART_VERSION}
.temp/image-built-${ALLOY_HELM_CHART_VERSION}: operator/Dockerfile $(GO_OVERLAY_DIR)/go.mod $(GO_OVERLAY_DIR)/go.sum $(OPERATOR_SDK_SUBMODULE_STAMP) operator/watches.yaml $(OPERATOR_ALLOY_HELM_CHART_FILES) charts/alloy-helm-chart/Chart.yaml ## Build docker image with the manager.
	docker buildx build $(OPERATOR_BUILD_ARGS) --platform $(PLATFORMS) --tag ${ALLOY_OPERATOR_IMAGE} operator
	mkdir -p .temp && touch .temp/image-built-${ALLOY_HELM_CHART_VERSION}

.PHONY: push-image
push-image: .temp/image-built-${ALLOY_HELM_CHART_VERSION} charts/alloy-helm-chart/Chart.yaml ## Push docker image with the manager.
	docker push ${ALLOY_OPERATOR_IMAGE}

# Alloy Operator Helm chart files
charts/alloy-operator/Chart.yaml: charts/alloy-helm-chart/Chart.yaml
	yq ".appVersion = \"$(ALLOY_HELM_CHART_VERSION)\"" -i charts/alloy-operator/Chart.yaml

TABLE_START := $(shell grep --line-number "Version table start" README.md | sed -e "s/^\([0-9]*\):.*/\1/")
TABLE_END := $(shell grep --line-number "Version table end" README.md | sed -e "s/^\([0-9]*\):.*/\1/")
README_LENGTH := $(shell wc -l < README.md)
README.md: charts/alloy-operator/Chart.yaml charts/alloy-helm-chart/Chart.yaml charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	@head -n $(TABLE_START) $@ > $@.temp
	@echo "" >> $@.temp
	@echo "| Component        | Version |" >> $@.temp
	@echo "|------------------|---------|" >> $@.temp
	echo "| Alloy Operator   | $(ALLOY_OPERATOR_HELM_CHART_VERSION) |" >> $@.temp
	echo "| Alloy Helm chart | $(ALLOY_HELM_CHART_VERSION) |" >> $@.temp
	echo "| Alloy binary     | $(ALLOY_BINARY_VERSION) |" >> $@.temp
	@echo "" >> $@.temp
	@tail -n +$(TABLE_END) $@ >> $@.temp
	@mv $@.temp $@

charts/alloy-operator/README.md: charts/alloy-operator/values.yaml charts/alloy-operator/Chart.yaml
ifdef HAS_HELM_DOCS
	helm-docs --chart-search-root charts/alloy-operator
else
	docker run --rm --volume "$(shell pwd):/helm-docs" -u $(shell id -u) jnorwood/helm-docs:latest --chart-search-root charts/alloy-operator
endif

charts/alloy-operator/charts/podlogs-crd/crds/monitoring.grafana.com_podlogs.yaml: charts/alloy-helm-chart/charts/alloy-$(ALLOY_HELM_CHART_VERSION).tgz
	tar xvf $< --to-stdout alloy/charts/crds/crds/monitoring.grafana.com_podlogs.yaml > $@

charts/alloy-crd/crds/collectors.grafana.com_alloy.yaml:
	kustomize build operator/config/crd > $@

charts/alloy-operator/alloy-values.yaml: operator/helm-charts/alloy/values.yaml
	cp $< $@

.PHONY: build-chart-crds
build-chart-crds: charts/alloy-crd/crds/collectors.grafana.com_alloy.yaml charts/alloy-operator/charts/podlogs-crd/crds/monitoring.grafana.com_podlogs.yaml

.PHONY: build-charts
build-charts: charts/alloy-operator/README.md charts/alloy-operator/Chart.yaml charts/alloy-operator/alloy-values.yaml build-chart-crds  ## Build the Helm chart.
	make -C charts/alloy-operator build

charts/sample-parent-chart/Chart.yaml: charts/alloy-operator/Chart.yaml
	cd charts/sample-parent-chart && \
		yq eval '.dependencies[0].version = "$(ALLOY_OPERATOR_HELM_CHART_VERSION)"' Chart.yaml > Chart.new.yaml && mv Chart.new.yaml Chart.yaml && \
		helm dependency update

.PHONY: build-test-chart
build-test-chart: charts/sample-parent-chart/Chart.yaml   ## Build the test Helm chart.

.PHONY: update-tests
update-tests:   ## Update platform test manifests to the current Alloy version.
	make -C tests/platform/eks alloy-windows.yaml ALLOY_VERSION=$(ALLOY_BINARY_VERSION)

.PHONY: clean
clean: ## Clean up build artifacts.
	rm -rf .temp
	rm -f operator/manifests/crd.yaml
	rm -f operator/manifests/operator.yaml
	rm -rf charts/alloy-helm-chart/charts
	rm -f charts/alloy-helm-chart/Chart.lock

##@ Test

.PHONY: test
test: ## Run all tests.
	make -C charts/alloy-operator test

VEX_FILE := .vex/alloy-operator.openvex.json
.PHONY: scan
scan: ## Build the operator image and scan it for HIGH/CRITICAL CVEs (VEX-gated).
	docker buildx build $(OPERATOR_BUILD_ARGS) --platform linux/amd64 --load --tag ${ALLOY_OPERATOR_IMAGE} operator
ifdef HAS_TRIVY
	trivy image --scanners vuln --severity HIGH,CRITICAL --show-suppressed --vex $(VEX_FILE) ${ALLOY_OPERATOR_IMAGE}
else
	docker run --rm \
		--volume /var/run/docker.sock:/var/run/docker.sock \
		--volume $(shell pwd)/.vex:/.vex \
		aquasec/trivy:latest image --scanners vuln --severity HIGH,CRITICAL --show-suppressed --vex /$(VEX_FILE) ${ALLOY_OPERATOR_IMAGE}
endif

.PHONY: reachability
reachability: ## Extract the operator's Go binary and run govulncheck reachability analysis.
	docker buildx build $(OPERATOR_BUILD_ARGS) --platform linux/amd64 --load --tag ${ALLOY_OPERATOR_IMAGE} operator
	@mkdir -p .temp
	cid="$$(docker create ${ALLOY_OPERATOR_IMAGE})"; \
		docker cp "$$cid":/usr/local/bin/helm-operator .temp/helm-operator; \
		docker rm "$$cid"
# govulncheck exits 3 when it finds vulnerabilities; treat that as a successful
# report (the CI gate is Trivy + the VEX ledger), but still fail on real errors.
ifdef HAS_GOVULNCHECK
	govulncheck -mode=binary .temp/helm-operator || [ $$? -eq 3 ]
else
	go run golang.org/x/vuln/cmd/govulncheck@latest -mode=binary .temp/helm-operator || [ $$? -eq 3 ]
endif

.PHONY: lint
lint: lint-yaml lint-markdown lint-actionlint lint-zizmor ## Runs all linters.

GITHUB_ACTION_FILES ?= $(shell find .github/workflows -name "*.yaml" -or -name "*.yml")
.PHONY: lint-actionlint
lint-actionlint: ## Lint GitHub Action workflows.
ifdef HAS_ACTIONLINT
	actionlint $(GITHUB_ACTION_FILES)
else
	docker run --rm --volume $(shell pwd):/src --workdir /src rhysd/actionlint:latest -color $(GITHUB_ACTION_FILES)
endif

YAML_FILES ?= $(shell find . -name "*.yaml" -not -path "./operator/*" -not -path "./operator-sdk/*" -not -path "./charts/alloy-operator/docs/examples/*/output.yaml" -not -name "kubeconfig.yaml")
.PHONY: lint-yaml
lint-yaml: $(YAML_FILES) ## Lint yaml files.
	@yamllint $(YAML_FILES)

MARKDOWN_FILES ?= $(shell find . -name "*.md" -not -path "./operator/helm-charts/*" -not -path "./operator-sdk/*")
.PHONY: lint-markdown
lint-markdown: $(MARKDOWN_FILES)  ## Lint markdown files.
ifdef HAS_MARKDOWNLINT
	markdownlint-cli2 $(MARKDOWN_FILES)
else
	docker run --rm --volume $(shell pwd):/workdir davidanson/markdownlint-cli2 $(MARKDOWN_FILES)
endif

.PHONY: lint-zizmor
lint-zizmor: ## Statically analyze GitHub Action workflows
ifdef HAS_ZIZMOR
	zizmor .
else
	docker run --rm --volume $(shell pwd):/src ghcr.io/woodruffw/zizmor@sha256:3d53be4e0f48952112aa4ca00f45e724b70598082e7202c5c412a6779ca38134 /src  # v1.7.0
endif

##@ Release

release: ## Release the Alloy Operator Helm chart
	gh workflow run release.yaml

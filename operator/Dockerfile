# Alloy Operator image: helm-operator built from the operator-sdk submodule
# (operator-sdk) with a newer Go toolchain and patched Go modules.
#
# The submodule is supplied as a named build context, so build with:
#   docker buildx build --build-context operator-sdk=operator-sdk operator
#
# The builder and final stages mirror upstream's images/helm-operator/Dockerfile;
# `make check-upstream-dockerfile` fails when upstream changes it.

# Toolchain: bump this (not the submodule) to pick up Go standard library fixes.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS builder
ARG TARGETARCH
# Version metadata baked into the binary (upstream derives these from `git`,
# which is not available in the build context).
ARG OPERATOR_SDK_VERSION=v1.42.3  # overridden by the Makefile and CI from the submodule tag
ARG OPERATOR_SDK_COMMIT=unknown

WORKDIR /workspace
COPY --from=operator-sdk . .
# Upstream's go.mod / go.sum with our minimum versions applied. This is generated
# (`make regen-go-overlay`) and checked in so dependency changes show up in review.
COPY go-overlay/go.mod go-overlay/go.sum ./
RUN go mod download

RUN GOOS=linux GOARCH=$TARGETARCH make build/helm-operator \
      SIMPLE_VERSION=${OPERATOR_SDK_VERSION} \
      GIT_VERSION=${OPERATOR_SDK_VERSION} \
      GIT_COMMIT=${OPERATOR_SDK_COMMIT}

# Final image. helm-operator is a static binary (CGO_ENABLED=0), so it needs no
# OS packages; distroless avoids the CVEs that come with UBI's RPMs.
FROM gcr.io/distroless/static-debian13@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a

LABEL org.opencontainers.image.source=https://github.com/grafana/alloy-operator
LABEL org.opencontainers.image.description="Alloy Operator container image"
LABEL org.opencontainers.image.licenses=Apache-2.0

ENV HOME=/opt/helm
COPY --from=builder /workspace/build/helm-operator /usr/local/bin/helm-operator
COPY watches.yaml ${HOME}/watches.yaml
COPY helm-charts  ${HOME}/helm-charts
WORKDIR ${HOME}
USER 1001

ENTRYPOINT ["/usr/local/bin/helm-operator", "run", "--watches-file=./watches.yaml"]

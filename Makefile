# Setting SHELL to bash allows bash commands to be executed by recipes.
# This is a requirement for 'setup-envtest.sh' in the test target.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

#
# Datadog custom variables
#
BUILDINFOPKG=github.com/DataDog/datadog-operator/pkg/version
GIT_TAG?=$(shell git describe --tags --exact-match --match 'v[0-9]*' 2>/dev/null)
TAG_HASH=$(shell git rev-parse --short HEAD)
IMG_VERSION?=$(if $(VERSION),$(VERSION),latest)
VERSION?=$(if $(GIT_TAG),$(GIT_TAG),$(TAG_HASH))
GIT_COMMIT?=$(shell git rev-parse HEAD)
DATE=$(shell date +%Y-%m-%d/%H:%M:%S )
LDFLAGS=-w -s -X ${BUILDINFOPKG}.Commit=${GIT_COMMIT} -X ${BUILDINFOPKG}.Version=${VERSION} -X ${BUILDINFOPKG}.BuildTime=${DATE}
CHANNELS=stable
DEFAULT_CHANNEL=stable
GOARCH?=
PLATFORM=$(shell uname -s | tr '[:upper:]' '[:lower:]')-$(shell uname -m)
ROOT=$(dir $(abspath $(firstword $(MAKEFILE_LIST))))
KUSTOMIZE_CONFIG?=config/default
FIPS_ENABLED?=false
# Keep the embedded connector aligned with the default Agent version unless overridden.
SGC_VERSION?=$(or $(shell awk -F '"' '/^[[:space:]]*AgentLatestVersion =/ {print $$2}' pkg/images/images.go),$(error Cannot determine SGC_VERSION from AgentLatestVersion in pkg/images/images.go; update the extraction or set SGC_VERSION explicitly))
SGC_TAG_SUFFIX?=$(if $(filter true,$(FIPS_ENABLED)),-fips,)

# Default bundle image tag
BUNDLE_IMG ?= controller-bundle:$(VERSION)

# Options for 'bundle-build'
# CHANNELS define the bundle channels used in the bundle.
# Add a new line here if you would like to change its default config. (E.g CHANNELS = "candidate,fast,stable")
# To re-generate a bundle for other specific channels without changing the standard setup, you can:
# - use the CHANNELS as arg of the bundle target (e.g make bundle CHANNELS=candidate,fast,stable)
# - use environment variables to overwrite this value (e.g export CHANNELS="candidate,fast,stable")
ifneq ($(origin CHANNELS), undefined)
BUNDLE_CHANNELS := --channels=$(CHANNELS)
endif

# DEFAULT_CHANNEL defines the default channel used in the bundle.
# Add a new line here if you would like to change its default config. (E.g DEFAULT_CHANNEL = "stable")
# To re-generate a bundle for any other default channel without changing the default setup, you can:
# - use the DEFAULT_CHANNEL as arg of the bundle target (e.g make bundle DEFAULT_CHANNEL=stable)
# - use environment variables to overwrite this value (e.g export DEFAULT_CHANNEL="stable")
ifneq ($(origin DEFAULT_CHANNEL), undefined)
BUNDLE_DEFAULT_CHANNEL := --default-channel=$(DEFAULT_CHANNEL)
endif
BUNDLE_METADATA_OPTS ?= $(BUNDLE_CHANNELS) $(BUNDLE_DEFAULT_CHANNEL)

# Image URL to use all building/pushing image targets
IMG ?= gcr.io/datadoghq/operator:$(IMG_VERSION)
IMG_CHECK ?= gcr.io/datadoghq/operator-check:latest
GO_BUILDER_IMAGE_ARG = $(if $(GO_BUILDER_IMAGE),--build-arg GO_BUILDER_IMAGE="$(GO_BUILDER_IMAGE)")
GOPROXY_ARG = $(if $(GOPROXY),--build-arg GOPROXY="$(GOPROXY)")

# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by envtest binary.
ENVTEST_K8S_VERSION = 1.30
# Default timeout for `go test` when running E2E tests.
# (E2E provisioning can hang; having a finite timeout ensures we get goroutine dumps
# instead of the CI job timing out with no actionable logs.)
E2E_GO_TEST_TIMEOUT ?= 55m
E2E_AUTOSCALING_GO_TEST_TIMEOUT ?= 140m
E2E_GKE_AUTOPILOT_GO_TEST_TIMEOUT ?= 100m
E2E_UNTAINT_GO_TEST_TIMEOUT ?= 90m
E2E_COMPONENTHEALTH_GO_TEST_TIMEOUT ?= 60m
E2E_GO_TEST_OUTPUT ?= go run ./hack/e2e-test-output

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

##@ Development

.PHONY: all
all: build test ## Build test

.PHONY: build
build: manager kubectl-datadog build-renderer ## Builds manager + kubectl plugin + operator-render

.PHONY: ci-build
ci-build: managergobuild kubectl-datadog-gobuild build-renderer ## Build binaries only (no generation/lint)

.PHONY: fmt
fmt: ## Run gofmt against code (use lint-fix for import formatting and lint fixes)
	go fmt ./...
	cd api && go fmt ./...
	cd test/e2e && GOWORK=off go fmt ./...

.PHONY: vet
vet: ## Run go vet against code
	go vet ./...

.PHONY: echo-img
echo-img: ## Use `make -s echo-img` to get image string for other shell commands
	$(info $(IMG))

##@ Tools
CONTROLLER_GEN = bin/$(PLATFORM)/controller-gen
$(CONTROLLER_GEN): Makefile  ## Download controller-gen locally if necessary.
	$(call go-get-tool,$@,sigs.k8s.io/controller-tools/cmd/controller-gen@v0.17.3)

KUSTOMIZE = bin/$(PLATFORM)/kustomize
$(KUSTOMIZE): Makefile  ## Download kustomize locally if necessary.
	$(call go-get-tool,$@,sigs.k8s.io/kustomize/kustomize/v5@v5.6.0)

ENVTEST = bin/$(PLATFORM)/setup-envtest
$(ENVTEST): Makefile ## Download envtest-setup locally if necessary.
	$(call go-get-tool,$@,sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.22)

OPENAPI_GEN = bin/$(PLATFORM)/openapi-gen

# go-get-tool will 'go get' any package $2 and install it to $1.
PROJECT_DIR := $(shell dirname $(abspath $(lastword $(MAKEFILE_LIST))))
define go-get-tool
@[ -f $(1) ] || { \
set -e ;\
TMP_DIR=$$(mktemp -d) ;\
cd $$TMP_DIR ;\
go mod init tmp ;\
echo "Downloading $(2)" ;\
GOBIN=$(PROJECT_DIR)/bin/$(PLATFORM) go install $(2) ;\
rm -rf $$TMP_DIR ;\
}
endef

##@ Deploy

.PHONY: manager
manager: sync generate lint managergobuild ## Build manager binary

.PHONY: managergobuild
managergobuild: ## Build only manager go binary (no lint/generate)
	go build -ldflags '${LDFLAGS}' -o bin/$(PLATFORM)/manager cmd/main.go

.PHONY: build-renderer
build-renderer: ## Build operator-render binary
	go build -ldflags '${LDFLAGS}' -o bin/$(PLATFORM)/operator-render ./cmd/operator-render

.PHONY: run
run: generate lint manifests ## Run against the configured Kubernetes cluster in ~/.kube/config
	go run ./cmd/main.go

.PHONY: install
install: manifests $(KUSTOMIZE) ## Install CRDs into a cluster
	$(KUSTOMIZE) build config/crd | kubectl apply --force-conflicts --server-side -f -

.PHONY: uninstall
uninstall: manifests $(KUSTOMIZE) ## Uninstall CRDs from a cluster
	$(KUSTOMIZE) build config/crd | kubectl delete -f -

.PHONY: deploy
deploy: manifests $(KUSTOMIZE) ## Deploy controller in the configured Kubernetes cluster in ~/.kube/config
	cd config/manager && $(ROOT)/$(KUSTOMIZE) edit set image controller=$(subst operator:v,operator:,$(IMG))
	$(KUSTOMIZE) build $(KUSTOMIZE_CONFIG) | kubectl apply --force-conflicts --server-side -f -

.PHONY: undeploy
undeploy: $(KUSTOMIZE) ## Undeploy controller from the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build $(KUSTOMIZE_CONFIG) | kubectl delete -f -

.PHONY: manifests
manifests: generate-manifests patch-crds ## Generate manifests e.g. CRD, RBAC etc.

.PHONY: generate-manifests
generate-manifests: $(CONTROLLER_GEN)
	pkgs=$$(go list ./internal/controller/... | grep -v -e /internal/controller/datadogbyoccluster -e /internal/controller/datadogobservabilitypipelinesworker) || { echo "failed to list controller packages" >&2; exit 1; }; \
	$(CONTROLLER_GEN) crd:crdVersions=v1 rbac:roleName=manager-role paths="./api/..." $$(printf 'paths=%s ' $$pkgs) output:crd:artifacts:config=config/crd/bases/v1
	$(CONTROLLER_GEN) rbac:roleName=manager-byoc-role paths="./internal/controller/datadogbyoccluster/..." paths="./internal/controller/datadogobservabilitypipelinesworker/..." output:rbac:artifacts:config=config/rbac/byoc

.PHONY: generate
generate: $(CONTROLLER_GEN) generate-openapi generate-docs ## Generate code
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/..."

.PHONY: generate-docs
generate-docs: manifests
	go run ./hack/generate-docs/*.go

# Build the docker images, for local use
.PHONY: docker-build
docker-build: generate docker-build-ci docker-build-check-ci

# For local use
.PHONY: docker-build-ci
docker-build-ci:
	docker build . -t ${IMG} --build-arg FIPS_ENABLED="${FIPS_ENABLED}" --build-arg SGC_VERSION="${SGC_VERSION}" --build-arg SGC_TAG_SUFFIX="${SGC_TAG_SUFFIX}" --build-arg LDFLAGS="${LDFLAGS}" --build-arg GOARCH="${GOARCH}" $(GO_BUILDER_IMAGE_ARG) $(GOPROXY_ARG)

# For local use
.PHONY: docker-build-check-ci
docker-build-check-ci:
	docker build . -t ${IMG_CHECK} -f check-operator.Dockerfile --build-arg LDFLAGS="${LDFLAGS}" --build-arg GOARCH="${GOARCH}" $(GO_BUILDER_IMAGE_ARG) $(GOPROXY_ARG)


# For Gitlab use
.PHONY: docker-build-push-ci
docker-build-push-ci:
	docker buildx build . -t ${IMG} --build-arg FIPS_ENABLED="${FIPS_ENABLED}" --build-arg SGC_VERSION="${SGC_VERSION}" --build-arg SGC_TAG_SUFFIX="${SGC_TAG_SUFFIX}" --build-arg LDFLAGS="${LDFLAGS}" --build-arg GOARCH="${GOARCH}" $(GO_BUILDER_IMAGE_ARG) $(GOPROXY_ARG) --platform=linux/${GOARCH} --provenance=false --output=type=image,oci-mediatypes=true $(if $(METADATA_FILE),--metadata-file "$(METADATA_FILE)") --push

# For Gitlab use
.PHONY: docker-build-push-check-ci
docker-build-push-check-ci:
	docker buildx build . -t ${IMG_CHECK} -f check-operator.Dockerfile --build-arg LDFLAGS="${LDFLAGS}" --build-arg GOARCH="${GOARCH}" $(GO_BUILDER_IMAGE_ARG) $(GOPROXY_ARG) --platform=linux/${GOARCH} --push

# Push the docker images
.PHONY: docker-push
docker-push: docker-push-img docker-push-check-img

.PHONY: docker-push-img
docker-push-img:
	docker push ${IMG}

.PHONY: docker-push-check-img
docker-push-check-img:
	docker push ${IMG_CHECK}

##@ Test

.PHONY: test
test: build fmt verify-licenses gotest integration-tests ## Run unit tests and integration tests

.PHONY: ci-test
ci-test: gotest integration-tests ## Run tests only (without build/generation/lint)

.PHONY: gotest
gotest:
	go test ./... ./api/... -coverprofile cover.out

.PHONY: golden-test
golden-test: ## Verify operator-render golden files match the current reconciler output
	go test ./internal/controller/testutils/renderer/ -run TestRender_Golden -count=1

.PHONY: golden-update
golden-update: ## Regenerate operator-render golden files (review the diff before committing)
	go test ./internal/controller/testutils/renderer/ -run TestRender_Golden -update -count=1

.PHONY: integration-tests
integration-tests: $(ENVTEST) ## Run integration tests with reconciler
	assets="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(ROOT)/bin/$(PLATFORM) -p path)" || exit $$?; \
	KUBEBUILDER_ASSETS="$$assets" go test --tags=integration github.com/DataDog/datadog-operator/internal/controller -coverprofile cover_integration.out; \
	KUBEBUILDER_ASSETS="$$assets" go test --tags=integration github.com/DataDog/datadog-operator/pkg/fleet/... -coverprofile cover_integration_fleet.out

.PHONY: e2e-tests
e2e-tests: ## Run E2E tests and destroy environment stacks after tests complete. To run locally, complete pre-reqs (see docs/how-to-contribute.md) and prepend command with `aws-vault exec sso-agent-sandbox-account-admin --`. E.g. `aws-vault exec sso-agent-sandbox-account-admin -- make e2e-tests`.
	# By default only the k8s_suite package is built: TestAWSKindSuite lives there,
	# and building every suite binary only to report "no tests to run" took ~1 min.
	# With E2E_RUN_REGEX, ./... is globbed so the regex can target any suite; -p 2
	# then caps how many test binaries build/link in parallel, as each links the
	# full agent dependency tree and uncapped parallelism peaked over the 16Gi job
	# limit (OOMKilled).
	@if [ -z "$(E2E_RUN_REGEX)" ]; then \
		GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ ./tests/k8s_suite/ -count=1 --tags=e2e -json -run TestAWSKindSuite -timeout $(E2E_GO_TEST_TIMEOUT) -coverprofile cover_e2e.out | $(E2E_GO_TEST_OUTPUT); \
	else \
	    echo "Running e2e test: $(E2E_RUN_REGEX)"; \
		GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ -p 2 ./... -count=1 --tags=e2e -json -run $(E2E_RUN_REGEX) -timeout $(E2E_GO_TEST_TIMEOUT) -coverprofile cover_e2e.out | $(E2E_GO_TEST_OUTPUT); \
	fi

.PHONY: e2e-autoscaling-tests
e2e-autoscaling-tests: kubectl-datadog-gobuild ## Run autoscaling E2E tests on EKS (lint separately). To run locally, complete pre-reqs (see docs/how-to-contribute.md) and prepend command with `aws-vault exec sso-agent-sandbox-account-admin --`.
	GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ ./tests/autoscaling_suite/... -count=1 --tags=e2e -json -timeout $(E2E_AUTOSCALING_GO_TEST_TIMEOUT) -coverprofile cover_e2e_autoscaling.out | $(E2E_GO_TEST_OUTPUT)

.PHONY: e2e-gke-autopilot-tests
e2e-gke-autopilot-tests: ## Run GKE Autopilot E2E tests.
	GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ ./tests/k8s_suite/... -count=1 --tags=e2e -json -run TestGKEAutopilotSuite -timeout $(E2E_GKE_AUTOPILOT_GO_TEST_TIMEOUT) -coverprofile cover_e2e_gke_autopilot.out | $(E2E_GO_TEST_OUTPUT)

.PHONY: e2e-untaint-tests
e2e-untaint-tests: ## Run untaint controller E2E tests on kind (kind-on-VM). Requires IMG to point at the operator image. To run locally, complete pre-reqs (see docs/how-to-contribute.md) and prepend command with `aws-vault exec sso-agent-sandbox-account-admin --`.
	GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ ./tests/untaint_suite/... -count=1 --tags=e2e -json -run 'TestUntaint.*AWSKind' -timeout $(E2E_UNTAINT_GO_TEST_TIMEOUT) -coverprofile cover_e2e_untaint.out | $(E2E_GO_TEST_OUTPUT)

.PHONY: e2e-componenthealth-tests
e2e-componenthealth-tests: ## Run ComponentHealth controller E2E tests on kind (kind-on-VM). Requires IMG to point at the operator image. To run locally, complete pre-reqs (see docs/how-to-contribute.md) and prepend command with `aws-vault exec sso-agent-sandbox-account-admin --`.
	GOWORK=off KUBEBUILDER_ASSETS="$(ROOT)/bin/$(PLATFORM)/" go test -C test/e2e/ ./tests/componenthealth_suite/... -count=1 --tags=e2e -json -run 'TestComponentHealth.*AWSKind' -timeout $(E2E_COMPONENTHEALTH_GO_TEST_TIMEOUT) -coverprofile cover_e2e_componenthealth.out | $(E2E_GO_TEST_OUTPUT)

.PHONY: yaml-mapper-tests
yaml-mapper-tests: fmt lint yaml-mapper-unit-tests
# Run yaml-mapper tests

.PHONY: yaml-mapper-unit-tests
yaml-mapper-unit-tests: # Run yaml-mapper unit tests
	go test -C cmd/yaml-mapper/mapper -count=1 -v

.PHONY: bundle
bundle: bin/$(PLATFORM)/operator-sdk bin/$(PLATFORM)/yq $(KUSTOMIZE) manifests ## Generate bundle manifests and metadata, then validate generated files.
	bin/$(PLATFORM)/operator-sdk generate kustomize manifests --apis-dir ./api -q
	cd config/manager && $(ROOT)/$(KUSTOMIZE) edit set image controller=$(IMG)
	$(KUSTOMIZE) build config/manifests | bin/$(PLATFORM)/operator-sdk generate bundle -q --overwrite --version $(VERSION) $(BUNDLE_METADATA_OPTS)
	hack/patch-bundle.sh
	bin/$(PLATFORM)/operator-sdk bundle validate ./bundle

.PHONY: render-golden-tests-update
render-golden-tests-update:
	go test ./internal/controller/testutils/renderer/ -update

# Require Skopeo installed
# And to download token from https://console.redhat.com/openshift/downloads#tool-pull-secret saved to ~/.redhat/auths.json
.PHONY: bundle-redhat
bundle-redhat: bin/$(PLATFORM)/operator-manifest-tools
	hack/redhat-bundle.sh

# Build and push the multiarch bundle image.
.PHONY: bundle-build-push
bundle-build-push:
	docker buildx build --platform linux/amd64,linux/arm64 --push -f bundle.Dockerfile -t $(BUNDLE_IMG) .

.PHONY: bundle-push
bundle-push:
	docker push $(BUNDLE_IMG)

.PHONY: opm
OPM = ./bin/opm
opm: ## Download opm locally if necessary.
ifeq (,$(wildcard $(OPM)))
ifeq (,$(shell which opm 2>/dev/null))
	@{ \
	set -e ;\
	mkdir -p $(dir $(OPM)) ;\
	OS=$(shell go env GOOS) && ARCH=$(shell go env GOARCH) && \
	curl -sSLo $(OPM) https://github.com/operator-framework/operator-registry/releases/download/v1.15.1/$${OS}-$${ARCH}-opm ;\
	chmod +x $(OPM) ;\
	}
else
OPM = $(shell which opm)
endif
endif

# A comma-separated list of bundle images (e.g. make catalog-build BUNDLE_IMGS=example.com/operator-bundle:v0.1.0,example.com/operator-bundle:v0.2.0).
# These images MUST exist in a registry and be pull-able.
BUNDLE_IMGS ?= $(BUNDLE_IMG)

# The image tag given to the resulting catalog image (e.g. make catalog-build CATALOG_IMG=example.com/operator-catalog:v0.2.0).
CATALOG_IMG ?= $(IMAGE_TAG_BASE)-catalog:v$(VERSION)

# Set CATALOG_BASE_IMG to an existing catalog image tag to add $BUNDLE_IMGS to that image.
ifneq ($(origin CATALOG_BASE_IMG), undefined)
FROM_INDEX_OPT := --from-index $(CATALOG_BASE_IMG)
endif

# Build a catalog image by adding bundle images to an empty catalog using the operator package manager tool, 'opm'.
# This recipe invokes 'opm' in 'semver-skippatch' bundle add mode. For more information on add modes, see:
# https://github.com/operator-framework/community-operators/blob/7f1438c/docs/packaging-operator.md#updating-your-existing-operator
.PHONY: catalog-build
catalog-build: opm ## Build a catalog image.
	$(OPM) index add --container-tool docker --mode semver-skippatch --tag $(CATALOG_IMG) --bundles $(BUNDLE_IMGS) $(FROM_INDEX_OPT)

# Push the catalog image.
.PHONY: catalog-push
catalog-push: ## Push a catalog image.
	$(MAKE) docker-push IMG=$(CATALOG_IMG)

##@ Datadog Custom part

.PHONY: ensure-gsed
ensure-gsed: ## Install GNU sed on macOS if not present (no-op on Linux)
	@if [ "$$(uname -s)" = "Darwin" ]; then \
		command -v gsed >/dev/null 2>&1 || brew install gnu-sed; \
	fi

.PHONY: install-tools
install-tools: bin/$(PLATFORM)/golangci-lint bin/$(PLATFORM)/operator-sdk bin/$(PLATFORM)/yq bin/$(PLATFORM)/jq bin/$(PLATFORM)/kubebuilder bin/$(PLATFORM)/controller-tools bin/$(PLATFORM)/go-licenses bin/$(PLATFORM)/openapi-gen ensure-gsed

.PHONY: generate-openapi
generate-openapi: $(OPENAPI_GEN)
	@log=$$(mktemp); trap 'rm -f "$$log"' EXIT; \
	for version in v1alpha1 v2alpha1; do \
		if ! $(OPENAPI_GEN) --logtostderr --output-dir api/datadoghq/$$version --output-file zz_generated.openapi.go --output-pkg api/datadoghq/$$version --go-header-file ./hack/boilerplate.go.txt ./api/datadoghq/$$version 2>&1 | tee "$$log"; then exit 1; fi; \
		if grep -q "violation" "$$log"; then echo "Error: OpenAPI violations detected" >&2; exit 1; fi; \
	done

.PHONY: preflight-redhat-container
preflight-redhat-container: bin/$(PLATFORM)/preflight
	bin/$(PLATFORM)/preflight check container ${IMG} -d ~/.docker/config.json --loglevel debug

# Runs only on Linux and requires `docker login` to scan.connect.redhat.com
.PHONY: preflight-redhat-container-submit
preflight-redhat-container-submit: bin/$(PLATFORM)/preflight
	bin/$(PLATFORM)/preflight check container ${IMG} --submit --pyxis-api-token=${RH_PARTNER_API_TOKEN} --certification-component-id=${RH_PARTNER_PROJECT_ID} -d ~/.docker/config.json

.PHONY: patch-crds
patch-crds: bin/$(PLATFORM)/yq ## Patch-crds
	hack/patch-crds.sh

.PHONY: lint
lint: bin/$(PLATFORM)/golangci-lint vet ## Lint
	bin/$(PLATFORM)/golangci-lint run ./... ./api/...

.PHONY: lint-fix
lint-fix: bin/$(PLATFORM)/golangci-lint ## Apply supported linter fixes and formatting
	bin/$(PLATFORM)/golangci-lint run ./... ./api/... --fix

.PHONY: lint-e2e
lint-e2e: bin/$(PLATFORM)/golangci-lint ## Lint e2e tests (slow, run separately from main lint)
	cd test/e2e && GOWORK=off ../../bin/$(PLATFORM)/golangci-lint run ./...

.PHONY: licenses
licenses: bin/$(PLATFORM)/go-licenses
	# Match shipped OS, architecture, and cgo settings independently of the host.
	@reports=$$(mktemp -d); trap 'rm -rf -- "$$reports"' EXIT; \
	for target in {linux,darwin}/{amd64,arm64}/{0,1} windows/{amd64,arm64}/0; do \
		IFS=/ read -r goos goarch cgo <<< "$$target"; \
		printf 'Generating licenses for %s/%s (CGO_ENABLED=%s)\n' "$$goos" "$$goarch" "$$cgo"; \
		if ! GOOS="$$goos" GOARCH="$$goarch" CGO_ENABLED="$$cgo" \
			./bin/$(PLATFORM)/go-licenses report ./cmd ./cmd/kubectl-datadog ./cmd/check-operator ./cmd/yaml-mapper \
			--template ./hack/licenses.tpl > "$$reports/$$goos-$$goarch-$$cgo.csv" 2> "$$reports/errors"; then \
			cat "$$reports/errors" >&2; \
			exit 1; \
		fi; \
	done; \
	head -n 1 "$$reports/linux-amd64-0.csv" > "$$reports/merged"; \
	awk 'FNR > 1 && NF' "$$reports"/*.csv | LC_ALL=C sort -u >> "$$reports/merged"; \
	cat "$$reports/merged" > LICENSE-3rdparty.csv

.PHONY: verify-licenses
verify-licenses: bin/$(PLATFORM)/go-licenses ## Verify licenses
	hack/verify-licenses.sh

# Update the golang version across the repo.
# Pass GOVERSION=x.y.z to also update go.work first.
# Usage: make update-golang GOVERSION=1.25.12
.PHONY: update-golang
update-golang: bin/$(PLATFORM)/jq bin/$(PLATFORM)/yq ensure-gsed
	hack/update-golang.sh $(GOVERSION)

.PHONY: sync
sync: ## Run go work sync
	hack/sync-go-work.sh

.PHONY: kubectl-datadog
kubectl-datadog: lint kubectl-datadog-gobuild

.PHONY: kubectl-datadog-gobuild
kubectl-datadog-gobuild: ## Build only kubectl plugin (no lint)
	go build -ldflags '${LDFLAGS}' -o bin/kubectl-datadog ./cmd/kubectl-datadog/main.go

.PHONY: yaml-mapper
yaml-mapper: fmt lint
	go build -ldflags '${LDFLAGS}' -o bin/yaml-mapper ./cmd/yaml-mapper/main.go

.PHONY: check-operator
check-operator: fmt lint
	go build -ldflags '${LDFLAGS}' -o bin/check-operator ./cmd/check-operator/main.go

CREATE_PR ?= false

.PHONY: publish-community-bundles
publish-community-bundles: ## Publish bundles to community repositories (set CREATE_PR=true to also open PRs upstream)
	CREATE_PR=$(CREATE_PR) hack/publish-community-bundles.sh

.PHONY: annotate-gcp-manifest
annotate-gcp-manifest: ## Annotate manifest for GCP marketplace
	go build -o bin/$(PLATFORM)/annotate-manifest ./marketplaces/charts/google-marketplace/cmd/annotate-manifest/main.go

bin/$(PLATFORM)/yq: Makefile
	hack/install-yq.sh v4.31.2

bin/$(PLATFORM)/jq: Makefile
	hack/install-jq.sh 1.7.1

bin/$(PLATFORM)/golangci-lint: Makefile
	hack/golangci-lint.sh -b "bin/$(PLATFORM)" v2.15.0

bin/$(PLATFORM)/operator-sdk: Makefile
	hack/install-operator-sdk.sh v1.34.1

bin/$(PLATFORM)/go-licenses:
	mkdir -p $(ROOT)/bin/$(PLATFORM)
	GOBIN=$(ROOT)/bin/$(PLATFORM) go install github.com/google/go-licenses/v2@v2.0.1

bin/$(PLATFORM)/operator-manifest-tools: Makefile
	hack/install-operator-manifest-tools.sh 0.6.0

bin/$(PLATFORM)/preflight: Makefile
	hack/install-openshift-preflight.sh latest

$(OPENAPI_GEN):
	mkdir -p $(ROOT)/bin/$(PLATFORM)
	GOBIN=$(ROOT)/bin/$(PLATFORM) go install k8s.io/kube-openapi/cmd/openapi-gen@v0.0.0-20250902184714-7fc278399c7f

bin/$(PLATFORM)/kubebuilder:
	./hack/install-kubebuilder.sh 4.1.1 ./bin/$(PLATFORM)

bin/$(PLATFORM)/controller-tools:
	./hack/install-controller-tools.sh 1.28.3 ./bin/$(PLATFORM)

.DEFAULT_GOAL := help
.PHONY: help
help: ## Show this help screen.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z0-9_-]+:.*?##/ { printf "  \033[36m%-25s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

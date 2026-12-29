# wecert-k8s build and test targets.
#
# IMAGE    image reference built by `make docker-build`
# VERSION  version string compiled into the binary (default: git describe)

IMAGE   ?= ghcr.io/jerryz529/wecert-k8s
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
CHART    := deploy/helm/wecert-k8s
CRD_SRC  := config/crd/bases/wecert.io_domaincertificates.yaml
CRD_DST  := $(CHART)/crds/wecert.io_domaincertificates.yaml
GO       ?= go

# cert-manager is installed on its own. The cert-manager project asks that it
# is never embedded as a sub-chart in another chart.
CERT_MANAGER_VERSION   ?= v1.21.4
CERT_MANAGER_NAMESPACE ?= cert-manager
# Set ENABLE_ARI=1 to turn on cert-manager's experimental ARI support.
ENABLE_ARI ?=
# VALUES_FILE is an optional values file for `make install`.
VALUES_FILE ?=

export CGO_ENABLED := 0

.PHONY: help build test test-envtest vet fmt manifests manifests-check helm-lint alerts alerts-check install-cert-manager install uninstall docker-build clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-22s %s\n", $$1, $$2}'

build: ## Build the controller into bin/manager
	$(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/manager ./cmd

test: ## Run the unit tests
	$(GO) test ./...

test-envtest: ## Run the integration test against a local API server (needs KUBEBUILDER_ASSETS)
	$(GO) test -tags envtest ./internal/controller/...

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format all Go sources
	gofmt -w ./cmd ./api ./hack ./internal

manifests: ## Generate the CRD and deepcopy code, and copy the CRD into the chart
	$(GO) run sigs.k8s.io/controller-tools/cmd/controller-gen crd paths="./api/..." output:crd:artifacts:config=config/crd/bases
	$(GO) run sigs.k8s.io/controller-tools/cmd/controller-gen object:headerFile="hack/boilerplate.go.txt" paths="./api/..."
	@mkdir -p $(dir $(CRD_DST))
	cp $(CRD_SRC) $(CRD_DST)

manifests-check: manifests ## Fail when generated files are out of date
	git diff --exit-code -- config api $(CRD_DST)

helm-lint: ## Lint the chart and render it with example values
	helm lint $(CHART) --set acme.email=ops@example.com
	helm template wecert-k8s $(CHART) --namespace wecert-system --set acme.email=ops@example.com > /dev/null
	helm template wecert-k8s $(CHART) --namespace wecert-system --set acme.enabled=false > /dev/null
	helm template wecert-k8s $(CHART) --namespace wecert-system --set acme.email=ops@example.com \
		--set console.enabled=true --set console.token=0123456789abcdef0123456789abcdef > /dev/null
	# The console cannot be enabled without a token of 16 characters.
	! helm template wecert-k8s $(CHART) --namespace wecert-system --set acme.email=ops@example.com \
		--set console.enabled=true > /dev/null 2>&1

ALERTS := deploy/prometheus/wecert-k8s-alerts.yaml

alerts: ## Render the alert rules of the chart into a plain Prometheus rules file
	@mkdir -p $(dir $(ALERTS))
	helm template wecert-k8s $(CHART) --namespace wecert-system --api-versions monitoring.coreos.com/v1 \
		--set acme.enabled=false --show-only templates/prometheusrule.yaml \
		| $(GO) run ./hack/extract-alerts > $(ALERTS)

alerts-check: alerts ## Fail when the rendered alert rules are out of date
	git diff --exit-code -- $(ALERTS)

install-cert-manager: ## Install or upgrade cert-manager with its CRDs
	helm upgrade --install cert-manager oci://quay.io/jetstack/charts/cert-manager \
		--namespace $(CERT_MANAGER_NAMESPACE) --create-namespace \
		--version $(CERT_MANAGER_VERSION) --set crds.enabled=true \
		$(if $(ENABLE_ARI),--set config.featureGates.ACMEUseARI=true,)

install: manifests ## Install or upgrade this chart into the wecert-system namespace
	helm upgrade --install wecert-k8s $(CHART) --namespace wecert-system --create-namespace \
		$(if $(VALUES_FILE),-f $(VALUES_FILE),)

uninstall: ## Uninstall this chart. The CRD and the DomainCertificates are kept.
	helm uninstall wecert-k8s --namespace wecert-system

docker-build: ## Build the controller image
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

clean: ## Remove build output
	rm -rf bin dist

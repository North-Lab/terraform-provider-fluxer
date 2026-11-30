default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

# The API client from the pinned admin spec, then the docs.
generate:
	go generate ./internal/...
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

# Provider tests run real `tofu` plans against an in-memory fake of the API.
TOFU_ENV = TF_ACC_TERRAFORM_PATH=$$(command -v tofu) TF_ACC_PROVIDER_NAMESPACE=north-lab TF_ACC_PROVIDER_HOST=registry.opentofu.org

test:
	$(TOFU_ENV) go test -v -cover -timeout=120s ./...

# Also against a real instance: set FLUXER_ENDPOINT and FLUXER_ADMIN_API_KEY. Creates and
# deletes a hidden, inactive region and server named tfacc.
testacc:
	$(TOFU_ENV) TF_ACC=1 go test -v -cover -timeout 10m ./...

.PHONY: fmt lint test testacc build install generate

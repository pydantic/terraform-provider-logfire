default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run
	cd tools && golangci-lint run ./...

generate:
	cd tools; go generate ./...

generate-openapi:
	cd tools && go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen -config ../internal/client/openapi/oapi-codegen.yaml ../openapi/api.json

generate-resources:
	cd tools && go run ./tfgen -spec ../openapi/api.json -config ../openapi/resources.yaml -repo-root ..

update-schema-lock:
	UPDATE_SCHEMA_LOCK_ADDITIVE=1 go test ./internal/provider -run '^TestProviderSchemaCompatibility$$'

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=5m -parallel=10 ./...
	cd tools && go test -v ./...

test-e2e:
	TF_ACC= go test -v -count=1 -timeout=5m -run '^TestLifecycle' ./internal/provider/

testacc:
	TF_ACC=1 go test -v -cover -timeout 120m ./...

.PHONY: fmt lint test test-e2e testacc build install generate generate-openapi generate-resources update-schema-lock

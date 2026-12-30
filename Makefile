.PHONY: build-api build-agent build-scheduler build-all run-api run-agent run-scheduler test migrate lint seed clean proto

# Service binaries (split-service-configs: no development monolith; each
# service runs bare with its own config file):
#   blowball-api      (api role pinned)    services/apiserver/config.example.yaml
#   blowball-agent    (agent role pinned)  services/agent/config.example.yaml
#   blowball-scheduler                     services/scheduler/config.yaml
build-api:
	go build -o bin/blowball-api ./services/apiserver/cmd/blowball-api/

build-agent:
	go build -o bin/blowball-agent ./services/agent/cmd/blowball-agent/

build-scheduler:
	go build -o bin/blowball-scheduler ./services/scheduler/cmd/blowball-scheduler/

build-officevers:
	go build -o bin/blowball-officevers ./services/officevers/cmd/server/

build-all: build-api build-agent build-scheduler build-officevers

run-scheduler: build-scheduler
	./bin/blowball-scheduler -f services/scheduler/config.yaml -d .

# Regenerate the versioned internal gRPC/protobuf bindings (api/gen/go).
# protoc must be installed; the plugins are locked in go.mod tool directives.
proto:
	./scripts/gen-proto.sh

# Split process roles. Run both against the SAME -d root so they share the data
# plane (MySQL/Redis/local FS); external routing directs the streaming route and
# /mcp/tools to the agent port and everything else to the api port.
run-api: build-api
	./bin/blowball-api -f services/apiserver/config.yaml

run-agent: build-agent
	./bin/blowball-agent -f services/agent/config.yaml

test:
	go test -race ./...
	go test -race github.com/nacos-group/nacos-sdk-go/v2/common/remote/rpc

migrate:
	@echo "Apply migrations manually: mysql -u root -p blowball < migrations/mysql/001_users.sql"
	@echo "Or use a migration tool like goose/golang-migrate"

seed:
	@echo "Usage: ./bin/blowball-api seed --username <name>   (seed reads the api service's config)"
	@echo "  ./bin/blowball-api seed --username alice                      # prompt for password"
	@echo "  ./bin/blowball-api seed --username alice --password 'pw'      # non-interactive"
	@echo "  ./bin/blowball-api seed --username alice --dry-run            # preview hash only"

lint:
	go vet ./...
	go vet github.com/nacos-group/nacos-sdk-go/v2/common/remote/rpc github.com/nacos-group/nacos-sdk-go/v2/clients/config_client

clean:
	rm -rf bin/

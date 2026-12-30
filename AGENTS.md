# Repository Guidelines

This is the shared contributor guide for Blowball. `CLAUDE.md` only imports this file; do not maintain a second set of repository instructions there.

## Documentation Responsibilities

- `AGENTS.md`: project architecture, code placement, development workflow, commands, testing, review, and general security guidance.
- `openspec/specs/<capability>/spec.md`: authoritative feature behavior, contracts, invariants, and acceptance scenarios.
- `openspec/changes/<change>/`: in-flight proposals, implementation decisions in `design.md`, delta specs, and task lists. Read the relevant main spec and any active change together; keep change artifacts synchronized with implementation.
- `api/openapi.yaml`: the HTTP contract. Internal gRPC contracts live in `api/proto/`.
- `docs/`: operational instructions, deployment, migration, and rollback runbooks.

Do not turn this guide into a feature changelog or duplicate detailed feature designs here. State machines, payload fields, cache keys, persistence semantics, and feature-specific retry rules belong in the corresponding spec; implementation choices belong in its design document. If a constraint is missing, add it to the appropriate spec rather than appending it to this file. Link to those documents instead of copying their contents.

## Project Architecture and Code Placement

Blowball is a Go backend for a multi-agent chat workspace, organized as a single-module monorepo.

| Directory | Responsibility |
| --- | --- |
| `services/apiserver/` | API service (`blowball-api`): HTTP CRUD, authentication, and API assembly; also provides the `seed` subcommand. |
| `services/agent/` | Agent service (`blowball-agent`): streaming and agent/turn execution. |
| `services/scheduler/` | Standalone scheduling service (`blowball-scheduler`). |
| `services/officevers/` | Office file version service (`blowball-officevers`). |
| `pkg/` | Reusable cross-service code; `pkg/boot` holds shared bootstrap. |
| `api/` | HTTP and internal gRPC contracts; generated Go bindings are in `api/gen/go/`. |
| `migrations/` | Backend-separated SQL: numbered MySQL increments in `migrations/mysql/`, PostgreSQL track in `migrations/postgres/`, and full-schema snapshots in `migrations/bootstrap/`. |
| `test/integration/` | Cross-layer integration scenarios. |
| `deploy/`, `scripts/` | Deployment material and development/operations tooling. |

Keep service `cmd/` entries thin and service-private wiring in each service's `internal/`. Shared logic belongs in focused `pkg/` packages, not in a new monolith. Keep HTTP parsing in `pkg/handler`, business logic in `pkg/service`, and persistence in `pkg/store` with shared data types in `pkg/model`. Turn execution and orchestration belong in `pkg/turn` and `pkg/agent`; tools, events, and run management have their own packages.

Services use separate configuration files. Follow the per-service examples and the relevant specs/runbooks for shared data roots and configuration compatibility; do not duplicate field-level configuration rules here.

## Development Workflow

1. Read the relevant spec, active change, and affected module before editing. State assumptions, clarify material ambiguity, and define a brief plan with verifiable success criteria.
2. Make the smallest coherent change. Add focused tests for new behavior or bug fixes, match existing patterns, and avoid unrelated refactoring or cleanup.
3. Keep documentation and contracts aligned. Update the relevant spec/change artifacts when behavior changes. For HTTP changes, update `api/openapi.yaml`. For gRPC changes, edit `api/proto/` and regenerate with `make proto`; do not hand-edit generated bindings.
4. Once all implementation code and test code for the task is complete, run the tests and repository gates below, review the diff, and create a scoped commit.

For repositories with a root `.codegraph/` index, use `codegraph_explore` (or `codegraph explore` / `codegraph node`) before grep/find or file reads to locate and understand code. Skip CodeGraph when no index exists.

## Build, Test, and Development Commands

Requires Go 1.26.2+, MySQL 8.0, PostgreSQL 17 (the repository-pinned image in
`deploy/postgres/`), and Redis 7. `protoc` is needed only for `make proto`.

```bash
docker compose -f deploy/compose/mysql-redis.yaml up -d   # Local MySQL and Redis
# One-time PostgreSQL container for migration-period work (pg_search image):
docker build -f deploy/postgres/Dockerfile.pg_search -t blowball-postgres:pg17-pg-search-0.26.5 .
docker run -d --name blowball-pg -e POSTGRES_PASSWORD=test -p 5432:5432 \
  blowball-postgres:pg17-pg-search-0.26.5
cp services/apiserver/config.example.yaml services/apiserver/config.yaml
cp services/agent/config.example.yaml services/agent/config.yaml
cp services/scheduler/config.example.yaml services/scheduler/config.yaml
make build-all             # Build all four service binaries into bin/
make run-api               # Use services/apiserver/config.yaml
make run-agent             # Use services/agent/config.yaml
make run-scheduler         # Use services/scheduler/config.yaml
make test                  # Race-enabled Go suite and patched dependency regressions
make lint                  # go vet for the repository and patched dependency packages
make proto                 # Regenerate internal gRPC bindings
go test ./pkg/agent/ -run TestName
go test ./test/integration/...
./bin/blowball-api seed -f services/apiserver/config.yaml --username alice
```

Real-database store tests are opt-in via environment variables and must be run
against both backends during the migration:

```bash
# MySQL 8.0 test database (multiStatements is required by test fixtures)
MYSQL_TEST_DSN='root:root@tcp(127.0.0.1:3306)/blowball_test?parseTime=true&loc=UTC&charset=utf8mb4&multiStatements=true' \
  go test ./pkg/store/mysql ./services/scheduler/internal/store ./services/scheduler ./pkg/boot ./services/apiserver
# PostgreSQL 17 disposable database (tests create/drop their own databases and apply migrations/postgres)
PG_TEST_DSN='postgres://postgres:test@127.0.0.1:5432/postgres?sslmode=disable' \
  go test ./pkg/store/mysql ./services/scheduler/internal/store ./services/scheduler ./pkg/boot ./services/apiserver
```

During the migration-period dual-backend coexistence, any change to the store
layers (`pkg/store/mysql`, `services/scheduler/internal/store`, dialect/search
SQL, `migrations/mysql/`, or `migrations/postgres/`) MUST run the real-database tests on both MySQL
and PostgreSQL (both `MYSQL_TEST_DSN` and `PG_TEST_DSN` suites) before
committing. See `docs/postgres-backend.md` and
`docs/mysql-to-postgres-migration.md` for deployment and migration runbooks.

For a full container stack instead of local binaries, use `docker compose -f deploy/compose/all-in-one.yaml up -d --build`.

Apply new SQL migrations manually to existing databases; the Docker initdb mount of `migrations/mysql/` runs only on a fresh volume. Consult the relevant runbook for migration ordering, real-database performance gates, and rollback.

## Coding Style and Conventions

- Use Go 1.26 idioms and `gofmt` formatting. Name source files `lower_snake.go`, tests `*_test.go`, and migrations `NNN_description.sql`.
- Prefer small, layer-appropriate interfaces. Document public identifiers when their purpose is not obvious.
- Preserve existing store contracts: relational and filesystem stores return `(nil, nil)` for missing records.
- Store SQL stays in a single source; backend differences belong only in `pkg/store/dialect` (`mysql` default; `postgres` uses pgx).
- Use `logger.FromContext(ctx)` for request/turn-path logging so contextual fields are retained.
- Check Gin static/wildcard route conflicts when extending routes.
- When retiring configuration keys, retain explicit rejection with migration guidance rather than silently accepting them.

## Testing Guidelines

Tests use Go's `testing` package, with Testify and lightweight fakes available. Keep unit tests beside the package; use `test/integration/` when handlers, services, orchestration, and persistence must be exercised together. The integration harness uses fake MySQL/Redis/LLM clients with real handlers and orchestration. Keep feature-specific fake setup and assertions with the relevant tests or change design, not in this guide.

Finish all implementation code and test code for the current task before running the tests together. Do not alternate between writing individual code fragments and testing them.

`make test` and `make lint` must pass before submitting. When changing a locally patched/replaced dependency, read its patch notes and preserve its regression coverage. Linux-only executor and sandbox coverage requires Linux; follow the feature spec/runbook for any additional platform or real-service gates.

For spec/documentation changes, also run `openspec validate --all --strict --no-interactive` and `git diff --check`, and verify local references and documented commands.

## Commit and Review Guidelines

Use Conventional Commits with imperative, lowercase subjects, such as `feat(agent): ...`, `fix(handler): ...`, or `docs: ...`. Commit each completed feature or self-contained piece immediately after its checks pass; do not leave finished work uncommitted. Keep each commit scoped to one concern.

Pull requests should explain the change and rationale, list verification performed, call out API/schema/config migrations, and link related issues. Include logs or screenshots when runtime behavior changes.

## Code Review Rules

### 1. Track Issues Independently

- Give each independent issue a stable identifier; track its status and rounds per implementation approach.
- Identify the same issue by its specific defect, root cause, and remediation objective—not wording, location, names, or symptoms.
- Issues sharing a category are not necessarily the same issue and must retain independent counters.

### 2. Count Rounds Consistently

- First discovery and report counts as round 1. Each subsequent formal review of a new developer version that evaluates the issue and reaches a conclusion adds one round.
- Confirming and reporting an issue as unresolved counts even if the developer changed only other code.
- Supplemental explanations, discussions, or reminders within the same version and review pass add no rounds. Count per issue, not by overall reviews, replies, or commits.

### 3. Stop After Three Rounds per Approach

- Allow at most three rounds per issue under the same implementation approach.
- If unresolved at the end of round 3, or recurring afterward, report its status and explicitly require the developer to reconsider the approach. Stop further patch-and-re-review iterations for that issue; do not relabel it to restart counting.
- Continue reviewing other issues under their own counters.

### 4. Reset Only After a Genuine Redesign

- A substantive change in implementation strategy or core mechanism addressing the root cause may start a new cycle. Its first formal review counts as round 1.
- Preserve the issue identifier and history, explicitly record the new cycle, and reset only genuinely affected issues.
- Judge redesign by the changed approach, not diff size. Ordinary patches, cosmetic changes, moving or renaming code, rewording findings, resubmissions, or new PRs do not by themselves justify a reset.

### 5. Review Incrementally, with Minimal Necessary Context

- Initially review the complete proposed diff against its base. Subsequently review the complete increment since the last version whose review was completed, including additions, modifications, and deletions from all intervening commits—not just the latest commit.
- Do not rescan the project or re-review unchanged, previously reviewed portions of a cumulative diff.
- Inspect only the necessary unchanged context, call relationships, logic, and tests to understand new changes or verify known issues; this does not authorize unrelated old-code review.
- Do not assume an issue is resolved because the diff does not directly address it. Use review history and localized checks to determine its status.

### 6. Report Completely Without Duplication

- Re-report unresolved issues in formal follow-up reviews using their existing identifiers and counters, subject to the three-round limit. Omit confirmed-resolved issues unless they recur under the same approach, in which case retain their records and counts.
- List each issue once per pass, combining related locations or manifestations.
- Whenever possible, report all already-discovered issues of the same category together within the current scope. Do not deliberately spread them across rounds or expand the scope to search unrelated old code.

## Security and Configuration Hygiene

Never commit local `config.yaml` files, credentials, runtime data, logs, or build artifacts such as `bin/`. Keep configuration examples in `services/*/config.example.yaml` and use `${ENV_VAR}` placeholders for secrets.

Preserve authentication, per-user workspace isolation, and secret redaction when changing handlers, tools, storage, or logging. Read the corresponding capability spec for feature-specific security rules instead of duplicating them here.

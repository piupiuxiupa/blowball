# Tasks

## 1. One-shot database initialization

- [x] 1.1 Add the next same-numbered MySQL/PostgreSQL migration for per-model effort defaults and supported effort values; verify migration tests and schema parity on both backends.
- [x] 1.2 Create one complete bootstrap SQL file per backend from the current migration state; verify each file initializes an empty database and matches its ordered incremental migration track.
- [x] 1.3 Document fresh-install versus existing-database upgrade commands; verify the documented command initializes each backend with one SQL file and does not replace the incremental upgrade path.

## 2. Per-model reasoning effort configuration

- [x] 2.1 Extend model-catalog loading and snapshot validation for supported effort sets and model defaults; verify valid, invalid, non-thinking, and unsupported-default cases with focused tests.
- [x] 2.2 Resolve explicit, model-default, and deployment-default efforts against the selected model for interactive and scheduled-task validation; verify unsupported explicit values fail and all turn agents receive one resolved value.
- [x] 2.3 Expose per-model effort choices and effective defaults from `GET /api/v1/models`; verify response and authentication tests, then update the OpenAPI contract and model-catalog operations documentation.

## 3. Scheduled-session list and search filters

- [x] 3.1 Add tri-state `result_viewed` filtering to scheduled-session list queries on both backends; verify owner scoping, all three states, date-filter combinations, and exact count.
- [x] 3.2 Add date and `result_viewed` filters plus exact distinct-session count to scheduled-session title/content search; verify multi-message deduplication and count independence from cursor pages on both backends.
- [x] 3.3 Bind every new search filter into cursor validation and return `result_viewed` per search result; verify changed-filter cursors are rejected before storage access.
- [x] 3.4 Update `api/openapi.yaml` and scheduled-task documentation for the list/search parameters and response fields; verify documented examples match handler validation and response shapes.

## 4. Integration verification

- [x] 4.1 Run `make test` and `make lint`; verify both complete successfully.
- [x] 4.2 Run the required real-database suites with `MYSQL_TEST_DSN` and `PG_TEST_DSN`; verify schema bootstrap parity, model catalog behavior, and scheduled-session filters/counts on both backends.
- [x] 4.3 Run `openspec validate --all --strict --no-interactive` and `git diff --check`; verify both pass and inspect the complete change diff for scope and contract consistency.

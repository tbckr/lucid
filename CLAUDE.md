# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

Lucid is a self-hostable CalDAV web client. It is a single Go binary that embeds a React SPA and acts as a *smart proxy*: the browser speaks JSON to Lucid, and Lucid speaks CalDAV (WebDAV/XML/iCalendar) to the user's server. There is no database. The CalDAV server is the source of truth, and Lucid only keeps in-memory sessions and an in-memory object cache.

## Commands

All tasks go through `just` (run `just` to list them). The frontend lives in `web/` and uses pnpm only.

```sh
just dev            # mockdav (127.0.0.1:5232, demo/demo) + backend (:8080) + Vite (:5173, proxies /api)
just test           # go test -race -shuffle=on ./... + vitest
just RACE= test     # without the race detector (needed when cgo / a C compiler is unavailable)
just lint           # golangci-lint + eslint --max-warnings=0 + tsc
just fmt            # gofumpt + goimports via golangci-lint
just cover          # Go coverage + scripts/coverage-gate.sh (>= 80 % over internal/...)
just mutation       # gremlins mutation testing of internal/..., >= 85 % test efficacy (scripts/mutation.sh, .gremlins.yaml; ~1 h, ~9 GB in TMPDIR; MUTATION_SHARD=caldav-a-o|caldav-p-z|rest runs a third)
just mutation origin/main  # only the lines changed since the merge base: lists surviving and uncovered mutants, no floor
just e2e            # Playwright
just screenshots    # README screenshots -> docs/screenshots (own mockdav :5233 + backend :8081, fixed date)
just build          # web/dist + bin/lucid with embedded SPA
just release-plan   # the next version, the release notes file it needs (.github/release-notes/vX.Y.Z.md) and the commits since the last release
just release        # tag + push the next version from the Conventional Commits since the last release, from a clean, pushed main; refuses without release notes in HEAD unless the generated changelog is confirmed; release.yml publishes and then moves the `stable` branch (scripts/release.sh)
just release 1.2.0  # same with an explicit version
just prerelease     # same for a pre-release, vX.Y.Z-rc.N (or `just prerelease 1.2.0-rc.1`): no latest/MAJOR/MINOR image tags, `stable` stays
just outdated       # direct deps with newer versions + platform versions (scripts/deps.sh)
just upgrade        # upgrade direct deps only, then `just nix-hashes` (needs nix build)
```

Before a PR, run `just lint test cover`. CI also runs the Go tests on macOS and Windows (without race detector and coverage, NFR-35), `go mod tidy -diff`, `govulncheck` (once per released OS, `scripts/govulncheck.sh`), CodeQL, E2E, a GoReleaser snapshot that install-tests the deb, rpm and Arch packages built from `packaging/` (`packaging/test-scripts.sh` tests their maintainer scripts), a dependency review on PRs and pushes to main that only lets OSI-approved licenses through (`.github/dependency-review-config.yml`), and a check that fails the build if `web/dist` contains source maps. On a schedule, `vuln.yml` runs govulncheck, `pnpm audit --prod` and a malware check (CWE-506) over all frontend packages daily on main, plus Grype on the base image the `Dockerfile` references (daily run only), `vuln-release.yml` scans the latest release daily (govulncheck on every binary, `pnpm audit --prod` on the lockfile its frontend was built from, Grype on the base image packages of its image, `.github/grype-config.yml`), and `latest-deps.yml` tests the newest direct dependencies weekly in a gVisor sandbox. `mutation.yml` mutation-tests `internal/...` in the gVisor sandbox on every change in `internal/` or to the module, split into three parallel jobs (`MUTATION_SHARD`) because a full run no longer fits one job's time limit, and, like the coverage gate, each fails below a floor (test efficacy, `scripts/mutation.sh`); the frontend is not mutation-tested yet, because Stryker does not work with Vitest 5 (see the header of `scripts/mutation.sh`). Actions are pinned to commit SHAs; Dependabot only bumps those. `release.yml` calls the full `ci.yml` and `nix.yml` (`workflow_call`) on the tagged commit and builds the frontend in a read-only job; everything that runs dependency code stays out of the signing job, which starts only once all three pass. It runs `goreleaser release --skip=before` (an exact `GORELEASER_VERSION`, kept in sync with `ci.yml`) on the uploaded `web/dist`, with `--release-notes` where `.github/release-notes/` holds notes for the tag (`vX.Y.Z-rc.N.md`, else its version's `vX.Y.Z.md`). GoReleaser only creates a draft; the job publishes it as its last step, after the attestations, because immutable releases cannot change once published. Afterwards, for a release that is no pre-release, the `stable` job fast-forwards the `stable` branch to the tag (never backwards, created by the first release); Nix users follow it with `github:tbckr/lucid/stable` (while `github:tbckr/lucid` is main), and the README downloads `compose.yaml` from it.

Nix (`flake.nix`, `nix/`): `nix develop`, or direnv via `.envrc`, provides every tool above. `services.lucid` exists twice with one set of typed options: `nix/options.nix` declares them, `nix/lib.nix` turns them into `LUCID_*` variables and assertions, and `nix/nixos.nix` (system service, `nixosModules.default`) and `nix/home-manager.nix` (systemd user service / launchd agent, `homeModules.default`) import both. `nix flake check -L` builds the package, the dev shell and a nixfmt check, and on Linux runs the module's eval tests (`nix/tests/nixos-eval.nix`) and boots it in a VM test (`nix/tests/nixos-vm.nix`). The Home Manager module is tested by a flake of its own, so Home Manager is no input of the main flake: `nix flake check -L ./nix/tests/home-manager` (its own `flake.lock` pins lucid's inputs too; `just upgrade` updates it with `nix flake update --flake ./nix/tests/home-manager`, and its eval check fails while its nixpkgs differs from the main `flake.lock`). Without a binary cache, `nix flake check --no-build` still runs all eval tests. `nix fmt` formats the Nix files. The `Nix` workflow runs both flakes on Linux and macOS.

Single tests:

```sh
go test -run 'TestLRU$' ./internal/cache/                  # one Go test (add -race if cgo works)
go test -run 'TestName/subtest' ./internal/caldav/
pnpm --dir web test src/lib/dates.test.ts                  # one Vitest file
pnpm --dir web test -t 'test name'                         # Vitest by name
pnpm --dir web e2e e2e/login.spec.ts                       # one Playwright spec
```

Playwright (`web/playwright.config.ts`) starts its own servers: `go run ./cmd/lucid-mockdav`, plus `pnpm run build && go run ./cmd/lucid` on :8080. Outside CI it reuses servers that are already running. Specs run serially because the mock keeps state. On NixOS, set `PLAYWRIGHT_CHROMIUM_EXECUTABLE` to a system Chromium (the Nix dev shell does this).

Vitest sets `TZ=Europe/Berlin`, a zone with DST, so date tests are deterministic. `src/lib/**` has its own 80 % coverage threshold (`pnpm --dir web test:coverage`).

## Architecture

### Backend request path

`cmd/lucid/main.go` wires everything: `config.Load(getenv)` → `safehttp` client → `caldav.Provider` → `session.Store` → `httpapi.Server`. The middleware chain is built in `internal/httpapi/server.go`:

RequestContext (must stay outermost) → Observe (logs/metrics) → SecurityHeaders → LoopbackHost (local mode only) → Recover → BodyLimit → RateLimit (API only) → CSRF → withDiagnostics (innermost: attaches the session's diagnostics buffer and the request ID as a `diag.Scope`, FR-36) → `http.ServeMux` (Go 1.22 method+path patterns).

Without `LUCID_ADDR` Lucid runs in local mode (FR-35): loopback only, plain HTTP, no `Secure` cookie, text logs, browser opened on start. `just dev` and E2E use it; `LUCID_ADDR` selects server mode.

- **`internal/domain`** holds the shared types, the `Provider` and `CalendarService` interfaces, and the sentinel errors (`ErrNotFound`, `ErrConflict`, `ErrForbiddenTarget`, ...). It depends on neither side, so `httpapi` and `caldav` are tested independently of each other. `httpapi` tests use hand-written fakes (`harness_test.go`), and `caldav` tests use `caldavtest`.
- **`internal/httpapi/errors.go`** (`writeError`) is the single place that maps domain errors to HTTP status codes and API error codes. Implementations should return wrapped sentinels (`fmt.Errorf("%w: ...", domain.ErrX)`) and never write status codes themselves.
- **Per-request service:** a handler resolves the session cookie → `sessions.Account(id)`, which decrypts the stored credentials → `provider.Service(acct)`. Creating a service is cheap because shared state (HTTP client, LRU cache, metrics) lives on the `Provider`. If a request hits `ErrUnauthorized` upstream, `fail` demotes the session: `session.Demote` swaps it for an anonymous one with a new ID that keeps the pseudonymised diagnostics buffer, so the problem report survives the forced logout (FR-36); a request that loses the race to demote sets no cookie at all.
- **`internal/caldav`** has its own small WebDAV client on `net/http` + `encoding/xml`; it does *not* use go-webdav's client. Parsing uses `go-ical`, and recurrence uses `rrule-go`. `time/tzdata` is embedded.
  - **IDs** (`ids.go`) are the resource paths, encrypted deterministically (SIV-style: HMAC-SHA256 as IV of AES-256-CTR, base64url) under keys derived from `Options.Key`, which is random per start, so IDs are valid until a restart and logs carry no paths (NFR-36). Only IDs the provider issued decode, and the decoded path is then validated to be a direct child of the account's calendar home, which is what blocks path traversal through crafted IDs. `Calendar.StableID` (a hash of account and path) stays across restarts; the frontend persists it instead of the ID.
  - **Cache** (`service.go`): the LRU is keyed by origin + username + calendar path + component. Within `CacheFreshness` it serves entries without checking upstream. After that it revalidates via `getctag`, falling back to `sync-token`. Every write invalidates the calendar's entries.
  - **Recurring events** are expanded server-side for the requested window. Expansion is capped per series (`events.go`), and the API window is capped at 366 days. Each occurrence shares `id`/`etag` with its series and is identified by `key`. A `PUT` with `instanceStart` edits the *whole series*, shifted by `start - instanceStart`.
  - **VTODO checklists** are stored as Markdown task lines (`- [ ] ...`) appended to `DESCRIPTION`, so other clients can still read them.
- **`internal/safehttp`** implements SSRF protection at dial time (`net.Dialer.Control`), checking the already-resolved IP. That covers DNS rebinding, SRV targets and redirects. The transport deliberately ignores HTTP proxies. All outgoing CalDAV traffic, including discovery, must go through this client.
- **`internal/session`** keeps sessions in memory only. Credentials are encrypted with AES-GCM, with the session ID as AAD, and the map is keyed by SHA-256(ID). `GET /api/v1/session` creates an anonymous session so the login request can carry a CSRF token. Login rotates the session ID.
- **`internal/caldav/caldavtest`** is an in-memory CalDAV server built on go-webdav's `caldav.Handler`. It supports ctag, sync-token, ETags/preconditions and read-only calendars, and counts requests per method so tests can assert cache behavior. `cmd/lucid-mockdav` seeds it with demo data for `just dev` and E2E. It is excluded from the coverage gate.
- **`web/embed.go`** embeds `web/dist` via `//go:embed all:dist`. `web/dist/.gitkeep` is committed, and a Vite plugin recreates it after each build, so `go build ./...` works without a frontend build and then serves a placeholder page. `httpapi/spa.go` falls back to `index.html` for unknown non-asset paths.

### Frontend (`web/src`)

- The server/client state split is strict. TanStack Query (`hooks/queries.ts`, `queryKeys`) holds server state, and Zustand holds UI state: `stores/ui.ts` is ephemeral, and `stores/settings.ts` is persisted user preferences such as hidden calendars, theme and language.
- `lib/api/client.ts` implements the API conventions. It keeps the CSRF token in memory, sends `If-Match` from the item's `etag`, parses the error envelope, retries once after `csrf_invalid`, and emits an `onUnauthenticated` hook that `App.tsx` uses to redirect to `/login`.
- `lib/api/schemas.ts` validates list responses **item by item** with Zod. Items that fail become `CorruptedItem` placeholders that the UI renders, instead of failing the whole calendar.
- Routing is a tiny `useSyncExternalStore` router (`lib/router.ts`) with only two screens, login and calendar, both lazy-loaded. There is no router library.
- Most logic lives as pure, tested functions in `lib/` (dates, rrule, forms, dnd, layout). Components in `components/ui/` are shadcn/ui (new-york, Radix). Use the `@/` import alias for `src/`.
- Every user-facing string goes through i18next. Add new keys to both `i18n/locales/en.json` and `de.json`.
- Only `LUCID_PUBLIC_*` env vars can reach the bundle, and production builds have no source maps.

## Changes that span several files

- **REST API change:** update `internal/domain/domain.go` (the JSON types), `internal/httpapi`, `docs/API.md` (the contract), and `web/src/lib/api/schemas.ts` + `endpoints.ts`. For a new error code, also update the `ApiErrorCode` union / `KNOWN_CODES` in `client.ts`.
- **New `LUCID_*` setting:** update `internal/config/config.go`, assigning it to a mode (the `serverOnly` / `localOnly` lists that `config.validate` checks; in neither list it applies to both modes), the configuration tables in both `README.md` and `docs/API.md`, and the Nix modules: an option in `nix/options.nix`, its variable in `nix/lib.nix` (`environment`, plus `assertions` for a server-only setting) and a case in `nix/tests/nixos-eval.nix`.
- **Dependency change (`go.mod`/`go.sum`, `web/pnpm-lock.yaml`):** update `vendorHash` / `pnpmDeps.hash` in `nix/package.nix` with `just nix-hashes`, or the Nix build fails. Upgrade direct dependencies only (`just upgrade`); never `go get -u`, `pnpm update` without `--depth 0` or `pnpm dedupe`, which rewrite transitive versions. The one exception, a targeted fix for a vulnerability, is described in `CONTRIBUTING.md` ("Updating dependencies").

## Conventions

- Stdlib first (`net/http`, `ServeMux`, `log/slog`). New Go dependencies need a good reason. Use dependency injection through small interfaces, with no global state. Pass `context.Context` as the first parameter on every I/O path.
- **Go tests** use only the standard library `testing` package. `depguard` rejects testify, go-cmp, gomock and similar. Use hand-rolled fakes and `net/http/httptest`. Every test and subtest calls `t.Parallel()` (enforced by `paralleltest`/`tparallel`), helpers call `t.Helper()`, and tests never touch external services.
- `//nolint` must name a specific linter and give an explanation (`nolintlint`). Use `slog` with snake_case keys, and never log credentials, tokens or session keys. `math/rand` and `io/ioutil` are banned.
- Code comments cite requirement IDs from `docs/PRD.md` (`FR-xx`, `NFR-xx`). Keep them when touching the related code.
- Every release has hand-written notes in `.github/release-notes/`: write them before each release with the `writing-release-notes` skill (`.claude/skills/writing-release-notes/`), and commit them only once the user approved them. Text GitHub renders like a comment (release notes, issue and discussion forms) keeps each paragraph on one line.
- Everything is written in English. Commits follow Conventional Commits; see `CONTRIBUTING.md` for the allowed types, which include `security` and `deps`. The release changelog is generated from them.

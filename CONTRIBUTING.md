# Contributing to Lucid

Thanks for your interest in Lucid! Bug reports, feature ideas and pull
requests are welcome. Bugs go through the
[issue forms](https://github.com/tbckr/lucid/issues/new/choose), one for
Lucid itself and one for problems with a CalDAV server; ideas and questions go
to [GitHub Discussions](https://github.com/tbckr/lucid/discussions), and an
idea becomes an issue once it is planned.

## Language

**English first.** Code, comments, commit messages, issues, pull requests and
documentation are written in English so everybody can take part. UI strings
are translated through the i18n JSON files in `web/`.

## Getting started

Requirements: Go (version from [`go.mod`](go.mod)), Node.js 22+ and
[pnpm](https://pnpm.io/) (version pinned in `web/package.json`,
`corepack enable` picks it up), [just](https://just.systems/) 1.42+, optionally
[golangci-lint v2](https://golangci-lint.run/) and
[GoReleaser v2](https://goreleaser.com/).

With [Nix](https://nixos.org/), `nix develop` provides all of these (plus
Chromium for Playwright on Linux). With [direnv](https://direnv.net/) (ideally
[nix-direnv](https://github.com/nix-community/nix-direnv)), `direnv allow`
loads the dev shell whenever you enter the repository.

```sh
just dev
```

starts three processes:

1. `cmd/lucid-mockdav` — an in-memory CalDAV server with demo data on
   `http://127.0.0.1:5232` (username `demo`, password `demo`; below
   `/revoked/` a second account, `revoked`/`revoked`, whose server refuses to
   read objects, for the E2E test of a forced logout),
2. the Lucid backend on `127.0.0.1:8080` in local mode (`LUCID_LOCAL_PORT=8080`;
   no browser is opened),
3. the Vite dev server with hot reload on `http://localhost:5173`, proxying
   `/api` to the backend.

Open <http://localhost:5173> and log in with server URL
`http://127.0.0.1:5232`, user `demo` and password `demo`. The recipes can also be run separately:
`just mockdav`, `just dev-backend`, `just dev-web`.

Other useful recipes (`just` lists all):

| Recipe | Description |
|--------|-------------|
| `just build` | Frontend + single binary with embedded frontend in `bin/lucid` |
| `just build-go` | Go binary only (embeds whatever is in `web/dist`) |
| `just test` | Go tests (race detector) and Vitest unit tests |
| `just cover` | Go coverage with the 80 % business-logic gate |
| `just mutation [ref]` | Mutation testing of the Go business logic with the 85 % test-efficacy floor, about an hour; with `ref`, only the lines changed since it, without a floor (see [Tests](#tests)) |
| `just lint` | golangci-lint, ESLint and TypeScript type check |
| `just vuln` | `govulncheck`, `pnpm audit` of the shipped packages, malware check of all packages |
| `just outdated` | Direct dependencies with newer versions, platform versions to review |
| `just upgrade` | Upgrade direct dependencies (see [Updating dependencies](#updating-dependencies)) |
| `just e2e` | Playwright end-to-end tests against the mock server |
| `just screenshots` | Regenerate the README screenshots in `docs/screenshots`; commit them when the UI changed |
| `just snapshot` | Local GoReleaser build of all binaries and images |
| `just clean` | Remove build output |
| `just clean-cache` | Clear the Go build and module caches, prune unreferenced packages from the pnpm store |

`web/dist/.gitkeep` is committed so that `go build ./...` works without a
frontend build; the binary then serves a placeholder page.

Please run `just lint test cover` before opening a pull request; CI runs the
same checks plus the Go tests on macOS and Windows, `govulncheck`, CodeQL,
the E2E suite and mutation testing (`just mutation`). Dependency scans run
separately, see
[Updating dependencies](#updating-dependencies).

## Commit messages

We use [Conventional Commits](https://www.conventionalcommits.org/). The
next version is computed from them, and they are the material of the
release notes ([Releases](#releases)): a breaking change bumps MAJOR (MINOR
while MAJOR is 0), `feat` bumps MINOR, and every other type PATCH.

```
<type>(<optional scope>): <summary in imperative mood>

<optional body: what and why>

<optional footer, e.g. "Fixes #42" or "BREAKING CHANGE: ...">
```

Types: `feat`, `fix`, `perf`, `refactor`, `security`, `docs`, `test`,
`build`, `ci`, `chore`, `deps`, `style`. Mark breaking changes with `!`
(`feat(api)!: ...`) and a `BREAKING CHANGE:` footer.

## Code guidelines

### Backend (Go)

- Standard library first (`net/http`, `http.ServeMux`, `log/slog`, ...). New
  dependencies need a good reason and should be discussed in an issue first.
- Dependency injection via small interfaces; no global state.
- Wrap errors with `%w`, compare with `errors.Is`/`errors.As`.
- Pass `context.Context` as the first parameter through every I/O path.
- Structured logging with `log/slog`, snake_case keys: JSON in server mode,
  text in local mode (NFR-23). Never log credentials, session keys or tokens.
  No log line at any level may hold calendar contents (NFR-36): log a CalDAV
  path only through `diag.Pseudonymizer`, a parser error only through
  `diag.Reason`, and a document Lucid cannot read as a `diag` skeleton.
  `TestNoContentsInLogsOrReport` (`internal/httpapi/privacy_test.go`) fails
  when a marker string from the account or the calendar reaches a log or the
  problem report.
- Code must pass `golangci-lint run` with the repository configuration
  (`.golangci.yml`) and be formatted with `gofumpt`/`goimports`
  (`just fmt`). `//nolint` requires a specific linter and an explanation.

### Frontend (TypeScript/React)

- `pnpm` only; commit `web/pnpm-lock.yaml`, CI installs with
  `--frozen-lockfile`.
- Server state via TanStack Query, UI state via Zustand.
- No `dangerouslySetInnerHTML` without DOMPurify; no secrets or environment
  values in the bundle; no source maps in production builds.
- Every user-facing string goes through i18next.

## Tests

- **Go:** only the standard library `testing` package — no testify, gomega,
  go-cmp or mock generators (enforced by `depguard`). Write small hand-rolled
  fakes behind interfaces.
- Tests call `t.Parallel()` (enforced by `paralleltest`/`tparallel`) and must
  not depend on external services, databases or a real CalDAV server; use
  `internal/caldav/caldavtest` and `net/http/httptest`.
- Helpers call `t.Helper()`.
- Business-logic packages (`internal/...`, excluding test helpers) must keep
  **at least 80 % statement coverage** (`just cover`); CI enforces this with
  [`scripts/coverage-gate.sh`](scripts/coverage-gate.sh). New code should come
  with tests; bug fixes with a regression test.
- Tests must also catch changes to the code they run. On every change in
  `internal/` or to the module, CI mutation-tests the same packages
  ([gremlins](https://gremlins.dev), [`scripts/mutation.sh`](scripts/mutation.sh),
  [`.gremlins.yaml`](.gremlins.yaml)) in three parallel jobs and fails if
  **test efficacy**, the share of the mutants that tests run which they also
  kill, drops below 85 % in any of them. To see what your change leaves
  uncaught, `just mutation origin/main` mutates only the lines changed since
  the merge base and lists the mutants there that no test kills or runs,
  without a floor. The frontend is not mutation-tested yet, as Stryker does
  not work with Vitest 5; the script's header has the details.
- **Frontend:** Vitest for logic and components, Playwright for critical user
  flows (`web/e2e`), run against `cmd/lucid-mockdav`.

## Pull requests

- Keep pull requests focused; one logical change per PR.
- Describe what changed and why, and how you tested it.
- Update `docs/API.md` when the REST API changes and the README when
  configuration changes.
- When `go.mod`/`go.sum` or `web/pnpm-lock.yaml` change, update `vendorHash`
  and `pnpmDeps.hash` in `nix/package.nix` with `just nix-hashes` (needs a
  machine that can run `nix build`).
- CI must be green before merge.

## Updating dependencies

There is no update bot for Go and npm dependencies. They are upgraded on the
project's own schedule, typically at the start of a release cycle:

```sh
just outdated     # direct dependencies with newer versions, platform versions
just upgrade      # upgrade direct dependencies and both flake locks
just nix-hashes   # recompute the hashes in nix/package.nix (needs nix build)
just lint test vuln
```

Commit the result as a single `deps:` commit.

**Only direct dependencies are upgraded.** A transitive dependency changes
only where an upgraded direct dependency requires it; keeping its own
dependencies current is that dependency's job. `just upgrade`
(`scripts/deps.sh`) runs `go get <module>@latest` for each direct module and
`pnpm update --depth 0`. Do not use `go get -u`, `pnpm update` without
`--depth 0`, `pnpm dedupe` or lockfile maintenance: they rewrite transitive
versions on their own.

**Major versions** are a manual step: a new module path in Go,
`pnpm --dir web update --latest <package>` in the frontend. They are not
urgent in themselves, but nothing may stay on a line that no longer gets
security fixes. `just outdated` lists what to review on every upgrade:

- the Go release in `go.mod`: only the two newest Go releases get fixes, and
  `latest-deps.yml` fails once ours drops out,
- the nixpkgs branch in `flake.nix` (supported for about seven months), and
  with it the Home Manager branch in `nix/tests/home-manager/flake.nix`,
- Node.js in CI and `web/package.json`,
- the distroless base image in the `Dockerfile`,
- golangci-lint in `ci.yml` (pinned by hand),
- gremlins in `scripts/mutation.sh` (pinned by hand),
- GoReleaser in `release.yml` and `ci.yml` (pinned by hand to an exact
  version, because it runs in the job that publishes and signs).

**Automation:**

- `vuln.yml`, daily and whenever the frontend dependency manifests change:
  `pnpm audit --prod` on the packages shipped in the bundle, and a check for
  known malware (CWE-506) in every frontend package, devDependencies
  included. Only in the daily run: `govulncheck` on `main` (`ci.yml` runs it
  on every change), and Grype on the distroless base image the `Dockerfile`
  references, as the next release would ship it.
- `vuln-release.yml`, daily: the latest release, which users keep running
  after `main` has a fix. `govulncheck` on the binary, `pnpm audit --prod` on
  the lockfile its frontend was built from (with the audit settings of
  `main`), and Grype on the distroless base image packages of the container
  image (`.github/grype-config.yml`).
- The dependency review in `ci.yml`, on every pull request and every push to
  `main`: vulnerabilities and licenses of the Go modules, npm packages and
  GitHub Actions the change adds or updates. Only OSI-approved licenses pass,
  devDependencies included (`.github/dependency-review-config.yml`). On a
  push the check runs after the fact, so a failure there needs a follow-up
  commit.
- `release.yml` runs the full CI (`ci.yml`) and the Nix checks (`nix.yml`)
  on the tagged commit and the frontend build, the only steps that execute
  dependency code, in jobs without write access; the job that signs and
  publishes starts only once all three pass and only consumes the frontend
  build. After a release (not a pre-release) is published, a job that runs no
  dependency code fast-forwards the `stable` branch, which Nix users and the
  `compose.yaml` download in the README follow. Hand-written notes replace
  the changelog generated from the commits: `.github/release-notes/` holds
  them by tag, and a pre-release without a file of its own
  (`vX.Y.Z-rc.N.md`) takes its version's (`vX.Y.Z.md`).
- `latest-deps.yml`, weekly: tests against the newest direct dependencies,
  upgraded exactly like `just upgrade` does, inside a gVisor sandbox. It
  commits nothing; a failure means the next upgrade needs work.
- Dependabot only bumps the SHA-pinned GitHub Actions, monthly in one pull
  request.
- pnpm refuses versions younger than seven days and versions whose publish
  provenance got weaker (`web/pnpm-workspace.yaml`).

**When a vulnerability scan fails**, treat the finding like a reported
vulnerability:

1. Assess the impact. `govulncheck` only reports code that is reachable. A
   finding in `vuln-release.yml` concerns what users run; if `vuln.yml` no
   longer reports it, the fix is already on `main` and only needs a release.
   The same goes for a standard library finding in a release binary, since
   a new release picks up the latest Go patch release, and for a Grype
   finding in the release image: it is in a package of the distroless base
   image, and a new release picks up the current base image. If the base
   image scan in `vuln.yml` still reports it, distroless has not shipped the
   fix yet, and a new release would not help.
2. Fix it by upgrading the direct dependency. If the vulnerable package is
   transitive and no fixed version of the direct dependency exists yet, raise
   only that package, to the fixed version and not to the latest
   (`go get example.org/mod@vX.Y.Z`, or an `overrides` entry in
   `web/pnpm-workspace.yaml`), and report it upstream. This is the only
   exception to the rule above; drop an override once the direct dependency
   ships the fix. If an npm fix is younger than seven days, exempt exactly
   that version from the age gate (`minimumReleaseAgeExclude:
   ["pkg@x.y.z"]`) and drop the entry once it is older.
3. If users are affected, cut a patch release and publish a GitHub Security
   Advisory (see [SECURITY.md](SECURITY.md)).
4. Only if the finding does not apply to Lucid: list it under `audit.ignore`
   in `web/pnpm-workspace.yaml`, with a comment explaining why.

**Malware** (the malware check in `vuln.yml` or `just vuln`) is an incident,
not an upgrade. Build and test tools run on developer machines and in CI, so
find out where the package ran before removing it:

1. Find out since when the version is in the lockfile
   (`git log -S '<package>@<version>' -- web/pnpm-lock.yaml`) and which
   machines installed it since. A version that only reached
   `latest-deps.yml` stayed inside its sandbox.
2. Rotate every credential those machines could reach: npm and GitHub
   tokens, SSH keys, cloud credentials.
3. Check the releases built since then. If one may be affected, publish a
   GitHub Security Advisory and cut a clean release.
4. Remove the version: upgrade or downgrade the direct dependency, or pin
   the transitive one to a clean version (the exception above).

**When the license check fails**, the dependency brings in a license that
is not on the list in `.github/dependency-review-config.yml`:

- If it is OSI-approved (the [SPDX license list](https://spdx.org/licenses/)
  marks these), add it to `allow-licenses` in the same change.
- If it is not, prefer another dependency. Exempt the package under
  `allow-dependencies-licenses` only for data or disclaimers that do not
  restrict use, with a comment naming the license and why it is fine.

## From a problem report to a fixture

Problems with a CalDAV server reach us as an issue from the
[CalDAV server form](.github/ISSUE_TEMPLATE/caldav-server.yml), usually with
the file from Lucid's "Report a problem" dialog (FR-36,
[README](README.md#reporting-problems)), sometimes with log lines. The
report holds no calendar contents unless the reporter added an object's
content; the aim is to reproduce the problem from its shape alone:

1. **Read the report.** `lucid` and `server` say which Lucid and which server
   product (`Server` and `DAV` headers) are involved, `calendars` what each
   calendar supports, `exchanges` the CalDAV calls in the order they happened
   (method, path shape, status, selected response headers, an `error` class
   for a transport failure), and `problems` what Lucid could not use, each
   with a `reason` and a `skeleton`. `client` is added by the browser: its
   time zone, locale, user agent and window size, the display `settings`
   (each with the value `auto` resolved to, as `used`), the field names that
   failed in the items it could not read (`corrupted`) and the events and
   tasks the reporter added (`objects`, each with a skeleton). A wrong time
   is reproduced in the reporter's `timeZone`.
   `requestId` ties an exchange or problem to the log lines of the request.
2. **Build the server side.** Reproduce the sequence of `exchanges` with a
   `caldavtest` server: `SetHook` answers a method and a path shape with the
   status and the headers of the report, and `PutObject` stores objects it
   can parse. It parses and re-encodes what it stores and refuses the rest, so
   an `unparsable_object` problem needs a `SetHook` that answers the `REPORT`
   of the calendar with the raw body (`answerReport` in
   `internal/caldav/problems_test.go` is an example). Paths are placeholders
   (`{home}`, `{principal}`, `{user}`, `cal-<h>/`, `obj-<h>.ics`): choose any
   names, they only have to keep their shape. A larger body can live in a file
   under `internal/caldav/testdata` that the test reads with `os.ReadFile`, as
   `seriesshift_test.go` does with `series-shift.json`.
3. **Build the data from the skeletons.** A skeleton keeps the structure,
   the names of properties and parameters, `TZID`, `RRULE` and `VTIMEZONE`
   rules, `PRODID` (if it is printable ASCII of at most 200 bytes) and the
   enumerated values, and masks the rest: `…` stands for a value, and a date
   or time keeps its format with its digits zeroed (`00000000T000000`). Fill
   the `…` with neutral values (`Test`, an address at `example.com`) and the
   dates with ones that reproduce the problem. `truncated` means the skeleton
   stops at 4096 bytes, so ask the reporter for the rest or for the object's
   content.
4. **Write the failing test, then fix it.** The test goes into
   `internal/caldav` (or `internal/httpapi` for a problem in the API) like any
   other, and the fixed bug keeps it as its regression test. A report that
   ends in a `client.corrupted` placeholder (an item the browser's Zod schema
   rejected) may need a test in the frontend instead or as well, under
   `web/src/lib`, for example `web/src/lib/api/schemas.test.ts`.

Even when a report holds an object's content, do not commit it as it is: it
is the reporter's data and may name other people. Reduce it to the smallest
fixture that still fails, with neutral values.

A crash in the browser comes as the error details of the crash screen
(FR-19), whose frames point into that release's minified bundle. To read
them, check out the release's tag and build the frontend with source maps
that the bundle does not reference: `pnpm --dir web exec vite build
--sourcemap hidden`. The build is deterministic, so the same commit gives
the same files as the release, plus a `.map` beside each, in which a frame's
file, line and column can be looked up. If the files differ, the build tools
differ from the release's. Build again without them afterwards (`pnpm --dir
web build`), as a binary built from `web/dist` must not contain source maps.

## Releases

Releases are tagged from a clean `main` that is pushed:

1. `just release-plan` shows the next version, computed from the
   Conventional Commits since the last release, the notes file it needs and
   those commits.
2. Write the notes to `.github/release-notes/vX.Y.Z.md` and commit them as
   `docs: write the release notes for vX.Y.Z`. They are for users, not a list
   of commits: what is new, what to do when upgrading (required when a commit
   is marked breaking, such as a removed `LUCID_*` variable or Nix option),
   fixes worth knowing, and what is known to be broken or untested.
   `.github/release-notes/v0.1.0.md` is an example. Write each paragraph and
   each list item on one line: a release page, like an issue comment, shows
   every line break. A pre-release takes its
   version's notes unless it has its own (`vX.Y.Z-rc.N.md`), for example to
   say what to test.
3. Push, then run `just prerelease` for a release candidate or
   `just release`. Both refuse a version without notes in `HEAD` unless you
   confirm that the changelog generated from the commits takes their place,
   an exception for, say, a patch release whose commits say enough.

## Security issues

Please do **not** open public issues for vulnerabilities — see
[SECURITY.md](SECURITY.md).

## License

By contributing you agree that your contributions are licensed under the
[GPL-3.0](LICENSE).

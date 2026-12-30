#!/usr/bin/env bash
# Mutation testing (gremlins) of the business-logic packages, with the
# settings in .gremlins.yaml.
#
# Usage: scripts/mutation.sh [ref]
#   without ref  mutate everything and fail if test efficacy, the share of the
#                mutants that tests run which they also kill, drops below the
#                floor, like scripts/coverage-gate.sh for statement coverage
#                MUTATION_EFFICACY_MIN  minimum percentage (default: 85)
#   with ref     for local development: mutate only the lines changed since
#                the merge base with ref (uncommitted changes count, untracked
#                files only after `git add -N`) and list the mutants there
#                that no test kills (LIVED) or runs (NOT COVERED); no floor
#   MUTATION_SHARD  mutate only a part, as CI does, because a full run no
#                longer fits one job's time limit
#                (.github/workflows/mutation.yml):
#                caldav-a-o  the files of internal/caldav whose names start
#                            with a to o
#                caldav-p-z  its other files
#                rest        everything outside internal/caldav
#                The three split the full run without overlap, and the floor
#                applies to each.
#
# The floor leaves room below the first full run (October 2026: 90.7 %), also
# for equivalent mutants, which no test can kill and which cannot be marked
# yet (go-gremlins/gremlins#279). Mutant coverage has no floor: a NOT COVERED
# mutant sits on a line no test runs, which the coverage gate already checks.
#
# Only Go is mutation-tested. For the frontend, Stryker is the tool, but its
# Vitest runner (@stryker-mutator/vitest-runner 10.0.0) does not work with
# Vitest 5: mutants run no tests and count as survivors. src/lib/dates.ts
# scored 20.6 % on Vitest 5 and 97.9 % on Vitest 4.1 with the same tests
# (stryker-mutator/stryker-js#6210, #6213; the fixes #6214 and #6220 were
# unmerged in October 2026). Stryker's generic command runner is correct, but
# starts Vitest for every mutant, about 20 s each: ~11 h for src/lib.
#
# Caveats of gremlins, measured here:
#   - It counts every failing `go test` as KILLED, a mutant that does not
#     compile included.
#   - In a diff hunk with several changes, it skips all but the first
#     (go-gremlins/gremlins#301). So the diff it parses has no context lines
#     and ignores the user's Git configuration (diff.noprefix and the like).
#   - It ignores its --threshold-* flags, and a threshold in .gremlins.yaml
#     would also apply to diff runs. So the floor is checked here, against
#     the test efficacy in gremlins' report.
#   - Each mutant leaves about 5 MB in the Go build cache, so the run uses a
#     throwaway one; it copies the module root, web/node_modules included,
#     once per worker. A full run needed ~5 GB in TMPDIR for 1000 mutants
#     (October 2026), so about 9 GB for the about 1800 of December 2026.
#   - An --exclude-files flag replaces the list in its configuration instead
#     of adding to it, so the files it mutates are chosen here alone.
#   - It bounds a mutant's time (timeout-coefficient), not its memory. A
#     mutant that makes a loop allocate without end, or lifts a cap that a
#     test with a large input relies on, fills the memory in seconds. If the
#     kill takes more than the test binary, the run dies long before the
#     timeout: in CI the rest shard died about 5 minutes in (exit 137), where
#     two such mutants run, on every run from 2026-12-29, though it had
#     passed with them the day before. Run alone, each took over 2 GB within
#     3 seconds, the shard's other 600 at most 401 MB: one in
#     splitOutsideQuotes (internal/diag/skeleton_ical.go), one in capped.add
#     (skeleton.go) under TestXMLSkeletonDeepNesting. Both are changed so
#     that they end.
set -euo pipefail

CDPATH='' cd -- "$(dirname -- "$0")/.."

gremlins_version=v0.6.0
ref="${1:-}"
min="${MUTATION_EFFICACY_MIN:-85}"

# A regexp for the paths that do not start with $1, since Go's regexps have
# no lookahead: ^([^i]|i[^n]|in[^t]|...).
not_under() {
  local prefix="$1" i alternatives=()
  for ((i = 0; i < ${#prefix}; i++)); do
    alternatives+=("${prefix:0:i}[^${prefix:i:1}]")
  done
  local IFS='|'
  echo "^(${alternatives[*]})"
}

# The scope of the coverage gate (scripts/coverage-gate.sh): internal/...
# without the CalDAV test server. web/ also keeps gremlins from mutating Go
# files in web/node_modules. gremlins matches these against paths relative to
# the path it mutates, so the script always mutates the module root.
excludes=('^web/' '^cmd/' '^internal/caldav/caldavtest/')
case "${MUTATION_SHARD:-}" in
  '') ;;
  caldav-a-o) excludes+=("$(not_under internal/caldav/)" '^internal/caldav/[^a-o]') ;;
  caldav-p-z) excludes+=("$(not_under internal/caldav/)" '^internal/caldav/[a-o]') ;;
  rest) excludes+=('^internal/caldav/') ;;
  *)
    echo "mutation: unknown MUTATION_SHARD '$MUTATION_SHARD' (caldav-a-o, caldav-p-z or rest)" >&2
    exit 2
    ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

args=(--config .gremlins.yaml --output "$tmp/report.json")
for exclude in "${excludes[@]}"; do
  args+=(--exclude-files "$exclude")
done
if [[ -n "$ref" ]]; then
  if git diff --quiet --merge-base "$ref" -- 'internal/*.go' ':(exclude)*_test.go' \
    ':(exclude)internal/caldav/caldavtest'; then
    # gremlins would mutate everything on an empty diff.
    echo "mutation: no business-logic Go changes since $ref"
    exit 0
  fi
  args+=(--diff "$ref" --output-statuses lc)
fi

# A gremlins already on PATH saves the install, but only in the pinned
# version, which the caveats above were measured with.
gremlins=gremlins
if [[ "$(gremlins --version 2>/dev/null)" != "gremlins version ${gremlins_version#v} "* ]]; then
  if command -v gremlins >/dev/null; then
    echo "mutation: the gremlins on PATH is not $gremlins_version, installing that"
  fi
  gremlins="$tmp/bin/gremlins"
  GOBIN="$tmp/bin" go install "github.com/go-gremlins/gremlins/cmd/gremlins@$gremlins_version"
fi
GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=diff.context GIT_CONFIG_VALUE_0=0 \
  GOCACHE="$tmp/gocache" TMPDIR="$tmp" "$gremlins" unleash "${args[@]}" .
if [[ -n "$ref" ]]; then
  exit 0
fi

efficacy="$(jq -r '.test_efficacy' "$tmp/report.json")"
echo "Test efficacy (business logic${MUTATION_SHARD:+, $MUTATION_SHARD}): $(printf '%.1f' "$efficacy")% (minimum ${min}%)"
if awk -v e="$efficacy" -v m="$min" 'BEGIN { exit !(e + 0 < m + 0) }'; then
  echo "mutation: FAIL - test efficacy is below ${min}%" >&2
  exit 1
fi
echo "mutation: OK"

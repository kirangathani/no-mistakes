#!/usr/bin/env bash
# Verify a firstmate CI testing waiver (fork-only). Decides whether ci.yml's
# check, test and e2e jobs run. A port of firstmate's bin/fm-ci-waiver-verify.sh
# and the waiver half of bin/fm-ci-waiver-lib.sh, which own the scheme; keep the
# payload and line grammar byte-identical to them or every real waiver breaks.
#
# Inputs, all from the environment so untrusted text is never interpolated
# into a shell command:
#   FM_CI_WAIVER_SECRET    the Actions secret (this repository's derived key)
#   FM_CI_WAIVER_CLAIM     text to scan for waiver lines (the PR body)
#   FM_CI_WAIVER_HEAD_SHA  the PR's full head commit SHA
#
# Prints waived=true|false (also appended to $GITHUB_OUTPUT when set) and exits
# 0 whatever the verdict: failing would skip the dependent jobs, a fail-open.
#
# waived=true ONLY when a line
#   fm-ci-waiver: v1 <task-id> <40-hex-sha> <64-hex-sig>
# names the current head SHA and its sig is HMAC-SHA256(secret,
# "fm-ci-waiver.v1\n<task-id>\n<sha>"), compared in constant time. Anything
# else (no line, no secret, another commit, bad signature, no node) runs
# everything.
set -eu

CLAIM=${FM_CI_WAIVER_CLAIM-}
HEAD_SHA=${FM_CI_WAIVER_HEAD_SHA-}
SECRET=${FM_CI_WAIVER_SECRET-}

verdict() {
  printf 'waived=%s\n' "$1"
  if [ -n "${GITHUB_OUTPUT-}" ]; then
    printf 'waived=%s\n' "$1" >> "$GITHUB_OUTPUT"
  fi
  exit 0
}

warn() { printf '::warning::%s Running the full suite.\n' "$1"; }

# No waiver line is the normal case and stays quiet.
CANDIDATES=$(printf '%s\n' "$CLAIM" | tr -d '\r' | grep -E '^[[:space:]]*fm-ci-waiver:' || true)
[ -n "$CANDIDATES" ] || verdict false

if ! [[ "$HEAD_SHA" =~ ^[0-9a-f]{40}$ ]]; then
  warn "A CI waiver line is present but the event carries no full head SHA to bind it to."
  verdict false
fi
if [ -z "$SECRET" ]; then
  warn "A CI waiver line is present but this repository has no FM_CI_WAIVER_SECRET (always the case for a fork PR)."
  verdict false
fi
if ! command -v node >/dev/null 2>&1; then
  warn "A CI waiver line is present but node is unavailable to verify it."
  verdict false
fi

# shellcheck disable=SC2016  # a node program, not shell
VERIFY='
const crypto = require("crypto");
const [candidate, id, sha] = process.argv.slice(1);
const chunks = [];
process.stdin.on("data", (d) => chunks.push(d));
process.stdin.on("end", () => {
  const key = Buffer.concat(chunks);
  if (key.length === 0) { process.exitCode = 3; return; }
  const mac = crypto.createHmac("sha256", key).update(["fm-ci-waiver.v1", id, sha].join("\n"), "utf8").digest();
  const given = Buffer.from(candidate, "hex");
  process.exitCode = given.length === mac.length && crypto.timingSafeEqual(mac, given) ? 0 : 1;
});
'

# Several lines are normal after a re-push; any one that verifies against the
# current head is a waiver, and a stale one never can be.
LINE_RE='^[[:space:]]*fm-ci-waiver:[[:space:]]+v1[[:space:]]+([A-Za-z0-9._-]+)[[:space:]]+([0-9a-f]{40})[[:space:]]+([0-9a-f]{64})[[:space:]]*$'
problem="A line beginning 'fm-ci-waiver:' does not match 'fm-ci-waiver: v1 <task-id> <40-hex-sha> <64-hex-signature>'."
while IFS= read -r line; do
  [[ "$line" =~ $LINE_RE ]] || continue
  id=${BASH_REMATCH[1]} sha=${BASH_REMATCH[2]} sig=${BASH_REMATCH[3]}
  if [ "$sha" != "$HEAD_SHA" ]; then
    problem="A CI waiver line is bound to commit $sha, not this PR's head $HEAD_SHA; every push needs a fresh waiver."
    continue
  fi
  if printf '%s' "$SECRET" | node -e "$VERIFY" "$sig" "$id" "$sha"; then
    printf '::notice::CI testing waived for task %s at commit %s by a verified firstmate waiver. check, test and e2e will not run; this PR carries NO test evidence.\n' "$id" "$sha"
    verdict true
  fi
  problem="The CI waiver line for task $id names this head commit but its signature does not verify."
done <<EOF_CANDIDATES
$CANDIDATES
EOF_CANDIDATES

warn "$problem"
verdict false

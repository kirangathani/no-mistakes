#!/bin/sh
# commands.test_main for this repository (docs/src/content/docs/concepts/main-tests.md):
# run the top-level tests one Go test file declares, and write `go test -json`
# events to $NO_MISTAKES_TEST_REPORT. A file with no top-level test, or one
# behind a build tag (the e2e suite), reports nothing and is recorded as not run.
set -u
f=$1
: > "$NO_MISTAKES_TEST_REPORT"
case "$f" in *_test.go) ;; *) exit 0 ;; esac
head -n 5 "$f" | grep -q '^//go:build' && exit 0
names=$(sed -n 's/^func \(Test[A-Za-z0-9_]*\)(t \*testing\.T).*/\1/p' "$f" | grep -vx TestMain | paste -sd'|' -)
[ -n "$names" ] || exit 0
exec go test -json -count=1 -run "^($names)\$" "./$(dirname "$f")" > "$NO_MISTAKES_TEST_REPORT"

# w-the-contract-test-run-ends-in-a-drain-of-2-5-to-6-261213-0117 — The contract test run ends in a drain of 2.5 to 6.5 s

## Why

<what the work is for, seen from the project's domain>

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From BACKLOG.md:

- The contract run ends in a drain of 2.5 to 6.5 s with fewer than 8
  tests running: parallel subtests, which go test queues after every
  top-level test (`TestHandoffLog`'s "moved" cases twice, as subtests of
  a subtest), and `TestPromptNotSubmitted`'s two cases of 11 s each,
  which wait out send's receipt. Starting the tests that wait out a
  product timeout first, as top-level tests, would cut part of it.
  Measured 2026-12-04 with `scripts/test-gaps.sh` over the whole run.

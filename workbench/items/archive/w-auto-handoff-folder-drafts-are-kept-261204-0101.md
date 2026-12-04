# w-auto-handoff-folder-drafts-are-kept-261204-0101 — auto-handoff: folder drafts are kept

## Why

A handoff names the drafts the old session left in its scratchpad, and
the move copies them to the handoff folder, as the scratchpad can go.
It copies regular files only: a folder (`deck`, 76 KB, loop-waits
2026-12-03 23:59; `ab-tw-template`, ts-go 19:00) stays in the scratchpad
and goes under "Not kept", while the handoff's own Drafts line still
points at a copy in the handoff folder. loop-waits' new session looked
there first and found nothing. With folders copied, every Drafts line
points at a copy that exists. The backlog's "A handoff points at a draft
copy that was never made" becomes this item.
User: "what new items you suggest?" then "go on with all 3" (2026-12-04)
User: approved the Why and the entry with its checks; a folder is kept all or nothing (2026-12-04)

## Entries

### bug: a folder draft is not kept

What was wrong: a draft that is a folder in the session's own scratchpad
was not copied. "Not kept" listed it as "not a regular file", while the
handoff's Drafts line named its copy in the handoff folder, which did not
exist (deck, loop-waits 2026-12-03; ab-tw-template, ts-go 2026-12-03).

Root cause: a folder draft is not kept because `saveHandoff` copied each
draft with `copyRegular`, which refuses all but a regular file.

Checks:

1. `go test ./tmux-agent/internal/contract -run TestHandoffFolderDraft`
   prints `ok`. The test names a folder `deck` in Drafts, with
   `project/slides/a.html`, `project/deck.css` and an empty folder in it.
   After the move the handoff folder holds `deck` with the same tree and
   contents, files 0600 and folders 0700, the new session's text names the
   kept `deck`, and it has no "Not kept" section.
2. The same test: a folder that holds a symlink, one that holds a file over
   1 MiB, and one past the 8 MiB total are not kept, whole: "Not kept"
   names each folder with its reason, the path inside it included, and
   nothing of it is left in the handoff folder.
   pass 2026-12-04 b4e0bf0 (checks 1 and 2, one test)
   pass 2026-12-04 412b28c (after the review)

Failed before: `handoff_test.go:635: the handoff does not name the kept deck`;
`handoff_test.go:661: links is not listed as not kept with ["b.md" "too many levels of symbolic links"]`
(the log: `not copied: …/scratchpad/deck: not a regular file`)

Decision: a folder is kept all or nothing, so a kept folder is always
whole.

Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffNotKept
expected an empty folder `deck` under "Not kept"; a folder is now kept, so
the case is gone from that test.

### bug: a draft named as another's temp file is lost

User: "approve merge" (2026-12-04)

What was wrong: with drafts `a.md` and `a.md.tmp`, the handoff named
`a.md.tmp` as kept, but its copy was gone: the copy of `a.md` was written
to `a.md.tmp` first, then renamed.

Root cause: the copy of `a.md.tmp` is lost because `writeFile` wrote every
file through the fixed name `<path>.tmp`, a name a draft's copy can have.

Checks:

1. `go test ./tmux-agent/internal/contract -run TestHandoffTempName`
   prints `ok`. The test names drafts `a.md` and `a.md.tmp`; after the
   move both copies are in the handoff folder, each with its own content.
   pass 2026-12-04 b4e0bf0
   pass 2026-12-04 412b28c (after the review)

Failed before: `handoff_test.go:689: kept a.md.tmp = "", open …/a.md.tmp: no such file or directory; want "a.md.tmp\n"`

## Review

Review 1 (c754307): no bugs found. The old test change in TestHandoffNotKept
is right, as the entry asks for folders to be kept. 412b28c, after it,
only turns copyTree's `%v` into `%w` for the gate (errorlint).



## Notes

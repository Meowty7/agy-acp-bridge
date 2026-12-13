# Feature specification: OpenCode turn handling

**Feature:** `001-opencode-turns` · **Created:** 2026-12-12

## User scenarios

### US1 — A failed turn must look failed (P1)

When agy rejects a request, an opted-in OpenCode client should report a
failure without saving an error string as assistant output. A denied request
must not be replayed. A temporary failure followed by an answer should still
produce one successful answer.

### US2 — Keep the conversation intact (P1)

When OpenCode asks for a title, transient generation or summary in the middle
of a task, it must not take over a pending tool call. A user quoting summary
instructions in a normal turn must not trigger summary handling.

### US3 — Understand the cost of a turn (P2)

An operator needs to distinguish current context size from usage reported by
agy and see how many API failures occurred even if the turn recovered.

## Requirements

- **FR-01** Enable the behavior explicitly for one provider, including a
  manually configured one. Existing clients retain the legacy wire format.
- **FR-02** Return a numeric code and a safe message for terminal failures.
  Do not expose upstream error detail in structured errors or log it.
- **FR-03** Stop on a recognized 401 or 403. Keep agy's three-attempt cap
  for 429. Prevent OpenCode from replaying a terminal bridge error without
  changing its handling of unrelated network errors.
- **FR-04** Honor an explicit, unambiguous request kind. Fall back to the
  previous detector otherwise. A summary may wait for the main turn; it
  must not commit a replacement history. Keep transient requests separate.
- **FR-05** Record numeric usage, context and error counts without storing
  prompts, responses, tool arguments or provider diagnostics.

## Acceptance

1. A simulated authorization failure produces one failed OpenCode step,
   no successful finish and no repeated ACP prompt.
2. A simulated persistent 429 stops after three reported attempts. A
   recovered 429 yields a successful step and one counted failure.
3. A pending tool completes once despite auxiliary traffic. With no new
   options, current regression fixtures continue to pass.
4. Plugin tests, Go race tests and an isolated synthetic integration run pass.

This feature uses the current local HTTP and official ACP interfaces. A
different model adapter, account authorization and release publication are
outside this change.

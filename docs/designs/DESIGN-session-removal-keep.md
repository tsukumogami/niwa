---
schema: design/v1
status: Draft
problem: |
  The removal rule in internal/removal judges a unit from its instance tree
  and a liveness verdict the caller read; it has no session id, no clock and
  no way to see the mode, wait record or activity niwa#697 records in the
  launch store. Those facts are read only by helpers in package cli, which
  the removal package may not import, and a keeping check carries no date.
upstream: docs/prds/PRD-session-removal-keep.md
---

# DESIGN: session-removal-keep

## Status

Draft

## Context and Problem Statement

Not written yet: a later /design phase replaces this line.

## Decision Drivers

Not written yet: a later /design phase replaces this line.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.

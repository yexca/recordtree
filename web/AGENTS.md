# WebUI Agent Guide

The WebUI uses React, Mantine, and Vite. The invariants of the root
[`AGENTS.md`](../AGENTS.md) apply here.

## Rules

- Every request goes through `src/api/client.ts`. Only `useJobStream` opens an
  event stream, for the live output of a job.
- `src/api/types.ts` is written by hand. Change it together with the answer of
  the API that it describes.
- Use the theme of `src/theme.ts` and the `--rt-*` variables of
  `src/styles.css` instead of literal colors, so that both color schemes work.
  Status color communicates download state, never the source.
- A failed request never discards the rest of the page: show `ErrorBlock` in
  its place, or `notifyError` for an action. `PageErrorBoundary` contains a
  page that fails to render.
- An effect that loads data for changing input ignores the answer to an
  earlier request, as `listRequest` does in `src/pages/Actors.tsx`.

## Reuse Before You Write

| Need | Use |
| --- | --- |
| Bytes, numbers, dates, error text | `src/lib/format.ts` |
| Loading, empty, and error states | `src/components/feedback.tsx` |
| Page header and panels | `src/components/layout.tsx` |
| Status and download labels | `src/components/StatusBadge.tsx` |
| Statistics, key-value lists, progress | `src/components/data.tsx` |
| State that survives leaving a page | `useCachedState` in `src/state/pageState.ts` |

## Validation

`make web-build` checks the types and is the only automated check of the
WebUI. Look at a visible change in the browser too, with the
[demo library](../docs/development/local.md#demo-library), in both color
schemes.

When the behavior of a page changes, update the
[WebUI guide](../docs/user-guide/webui.md).

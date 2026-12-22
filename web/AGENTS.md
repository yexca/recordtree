# WebUI Agent Guide

The WebUI uses React, Mantine, and Vite. The invariants of the root
[`AGENTS.md`](../AGENTS.md) apply here.

## Rules

- `make web-lint` checks the React hooks rules, that every request goes through
  `src/api/client.ts`, that only `useJobStream` opens an event stream, and that
  colors come from `src/theme.ts` or the `--rt-*` variables of
  `src/styles.css`. `oxlint.config.ts` and `oxlint-plugin.js` hold the rules.
- When an effect reads a value that must not run it again, read it in a
  `useEffectEvent`.
- Disable a rule only where it does not apply, and say why:
  `oxlint-disable-next-line <rule> -- <reason>`. Never disable every rule of a
  file; that also silences the check for a missing reason.
- `src/api/types.ts` is written by hand. Change it together with the answer of
  the API that it describes.
- Status color communicates download state, never the source.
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

Run `make web-lint web-build`; the build also checks the types. The WebUI has
no tests, so look at a visible change in the browser too, with the
[demo library](../docs/development/local.md#demo-library), in both color
schemes.

When the behavior of a page changes, update the
[WebUI guide](../docs/user-guide/webui.md).

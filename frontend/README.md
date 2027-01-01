# Zephyr frontend pipeline (Phase A)

Single source of truth for generated front-end assets consumed by BOTH
distribution paths:

- `internal/web/assets/` — embedded console, shipped inside the Go binary via
  `//go:embed`, served with content-hash ETags;
- `docs/` — the static zephyr.hk landing pages, deployed as-is by GitHub Pages.

Generated files stay committed to git (decision 2026-12-28). The build must
therefore be boring and provable:

1. **Idempotent.** Same input bytes in → same output bytes out. No
   timestamps, stable key order, no machine paths in output. Enforced by
   `npm run build:idempotent`.
2. **Drift-gated.** CI reruns the build and fails on `git diff --exit-code
   internal/web/assets docs frontend` so "edited a source, forgot to rebuild"
   cannot go green. Scope is explicit: never diff `release/`, which keeps
   full-package snapshots of older front-ends (they would false-positive).
3. **Sentinel-bounded.** Generators may only rewrite content between their own
   paired markers (`/* @tokens:start */ … /* @tokens:end */`). A missing marker
   is a hard build error — never a silent whole-file rewrite.
4. **Transitional equivalence.** When a file family first moves under the
   pipeline, the generated output must equal the previous hand-written bytes
   exactly (diff empty). That gate proves generator equivalence and keeps the
   existing tests trusted; once it passes, the generated form becomes the
   single source and the hand-written values are deleted.

## Layout

- `tools/build.mjs` — runner; `--idempotent` double-run check.
- `tools/steps.mjs` — step registry (contracts documented in-file). Execution
  order is contractual: `vite` must run before `i18n` (the settings split scans
  `dist/islands.js` as corpus, so one build must classify against the current
  bundle, not the previously committed one) and `sw` must run last; pinned by
  `test/steps-order.test.cjs`.
- `packages/tokens/` — design token single source (step "tokens", A3+).
- `packages/i18n/` — dictionary JSON sources (step "i18n", A6).
- `packages/core/` — trunk engines published verbatim into `assets/` (step "core", C).
- `packages/ui|control|library/`, `shells/web/*.js` — Svelte 5 islands (Phase D):
  `ui` the theme toggle, `control` the phone bottom bar + dictation field (阶段 D3/D2c),
  `library` the whole browse screen (阶段 D2c: `browse.js` engine + `LibraryBrowser.svelte`
  shell). `shells/web` is a multi-entry build (阶段 island-player 切块 + favorites/library
  推广轮): `islands.js` → `assets/dist/islands.js|css` (the boot synchronous surface),
  while `player.js` → `island-player.js`, `favorites.js` → `island-favorites.js` and
  `library.js` → `island-library.js` hold the shell-less engines islands.js pulls at
  runtime — player/favorites via a boot-kick, library lazily on the first library-view
  wait (its engine is not on screen at boot). Those sources are served from the bundles,
  never as extra classic assets.

## Node policy

Phase A is intentionally pure Node (`engines.node >= 22`, zero dependencies,
`package-lock.json` exists to satisfy `npm ci`). Vite/Svelte bundling is added
only when the first component actually needs it — until then the extra tool
chain would be weight without a consumer, against the project's
lightweight constraint. `frontend/README.md` stays the contract regardless.

## Local workflow

```sh
cd frontend
npm ci        # nothing to fetch today; keeps parity with CI
npm run build
npm run build:idempotent
```

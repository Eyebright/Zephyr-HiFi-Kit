// Step registry for the generated-asset pipeline. Each step owns the exact
// set of repo files it writes; build.mjs runs them in order and hashes their
// declared outputs so --idempotent can prove a second run is byte-identical.
//
// Contract every step must honour (see frontend/README.md):
//   - Pure function of its sources: same input bytes in, same output bytes out.
//   - No timestamps, no map iteration leaks, no path leakage of machine state.
//   - Writes only inside declared sentinel blocks / declared files.
//   - Fails loudly (throws) when its sentinel markers are missing, instead of
//     silently rewriting a whole hand-written file.
//
// Steps are added as the pipeline takes ownership of each file family:
//   A3 tokens   -> console style.css :root/[data-theme] sentinel blocks
//   A6 i18n    -> internal/web/assets/i18n*.js generated from JSON sources
//   B  core    -> internal/web/assets/realtime.js verbatim from packages/core

import { runTokensStep } from "./steps-tokens.mjs";
import { runI18nStep } from "./steps-i18n.mjs";
import { runCoreStep } from "./steps-core.mjs";
import { runViteStep } from "./steps-vite.mjs";
import { runSwStep } from "./steps-sw.mjs";

/** @type {Array<{name: string, run(root: string): string[] | Promise<string[]>, check?(root: string): void}>} */
export const steps = [
  { name: "tokens", run: runTokensStep },
  { name: "core", run: runCoreStep },
  // vite runs before sw so the dist bundle is on disk when the precache hash
  // is derived, and STATIC_PATHS can enumerate its two fixed names (阶段 D).
  { name: "vite", run: runViteStep },
  // i18n runs AFTER vite (2027-01-01): its settings boot/admin partition scans
  // internal/web/assets as corpus, and dist/islands.js is part of that corpus.
  // With the old i18n→vite order a single build classified island-carried keys
  // against the PREVIOUS committed bundle, so the split only reached its fixed
  // point on the second run — --idempotent hid the coupling instead of proving
  // it absent. One build must now be correct from a clean checkout.
  { name: "i18n", run: runI18nStep },
  { name: "sw", run: runSwStep },
];

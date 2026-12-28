// Sentinel block helper shared by all generator steps.
//
// A sentinel is a paired comment marker; the generator may rewrite ONLY the
// text between them. Anything else in the file is hand-written and untouched.
// Missing, duplicated or inverted markers are hard errors — a silent
// whole-file rewrite of a hand-maintained asset is the failure mode we must
// never allow.
export function replaceBetween(text, startMarker, endMarker, replacement) {
  const s = text.indexOf(startMarker);
  if (s < 0) throw new Error(`sentinel start marker missing: ${startMarker}`);
  if (text.indexOf(startMarker, s + 1) >= 0) throw new Error(`duplicate sentinel start marker: ${startMarker}`);
  const e = text.indexOf(endMarker, s);
  if (e < 0) throw new Error(`sentinel end marker missing after start: ${endMarker}`);
  if (text.indexOf(endMarker, e + 1) >= 0) throw new Error(`duplicate sentinel end marker: ${endMarker}`);
  const headEnd = s + startMarker.length;
  // Keep exactly one newline after the start marker and one before the end.
  const head = text.slice(0, headEnd);
  const tail = text.slice(e);
  return head + "\n" + replacement.replace(/^\n+|\n+$/g, "") + "\n" + tail;
}

export const TOKENS_START_RE = /^\/\* @tokens:start .* \*\/$/;
export const TOKENS_END = "/* @tokens:end */";

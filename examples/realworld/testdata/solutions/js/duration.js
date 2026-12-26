const UNITS = { ms: 1, s: 1000, m: 60000, h: 3600000, d: 86400000 };

// parseDuration("1h 30m") -> 5400000 milliseconds. Throws RangeError on
// anything that is not a sequence of <number><unit> parts.
function parseDuration(text) {
  const s = String(text).trim();
  if (s === "") throw new RangeError("empty duration");
  const part = /(\d+(?:\.\d+)?)(ms|s|m|h|d)\s*/y;
  let total = 0;
  while (part.lastIndex < s.length) {
    const m = part.exec(s);
    if (!m) throw new RangeError(`invalid duration: ${text}`);
    total += Number(m[1]) * UNITS[m[2]];
  }
  return total;
}

module.exports = { parseDuration };

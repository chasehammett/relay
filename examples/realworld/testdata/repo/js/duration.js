const UNITS = { ms: 1, s: 1000, m: 60000, h: 3600000 };

// parseDuration("90s") -> 90000 milliseconds.
function parseDuration(text) {
  const m = /^(\d+)(ms|s|m|h)$/.exec(text);
  if (!m) return NaN;
  return Number(m[1]) * UNITS[m[2]];
}

module.exports = { parseDuration };

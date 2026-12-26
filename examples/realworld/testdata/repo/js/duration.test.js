const test = require("node:test");
const assert = require("node:assert");
const { parseDuration } = require("./duration");

test("single units", () => {
  assert.strictEqual(parseDuration("90s"), 90000);
  assert.strictEqual(parseDuration("250ms"), 250);
});

test("compound durations", () => {
  assert.strictEqual(parseDuration("1h30m"), 5400000);
  assert.strictEqual(parseDuration("2m30s500ms"), 150500);
});

test("decimals", () => {
  assert.strictEqual(parseDuration("1.5h"), 5400000);
});

test("invalid input throws a RangeError", () => {
  assert.throws(() => parseDuration("abc"), RangeError);
  assert.throws(() => parseDuration(""), RangeError);
});

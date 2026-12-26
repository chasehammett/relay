const test = require("node:test");
const assert = require("node:assert");
const { parseDuration } = require("./duration");

test("days and spaces between parts", () => {
  assert.strictEqual(parseDuration("1d 2h"), 93600000);
});

test("ms is not m followed by s", () => {
  assert.strictEqual(parseDuration("5ms"), 5);
  assert.strictEqual(parseDuration("5m1s"), 301000);
});

test("garbage anywhere throws", () => {
  for (const bad of ["1x", "h", "1h junk", "1..5h", "-1h", " "]) {
    assert.throws(() => parseDuration(bad), RangeError, bad);
  }
});

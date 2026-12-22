import { test } from "node:test";
import assert from "node:assert/strict";
import { splitOffer } from "../../internal/app/webapp/static/fields.js";

const kohyo = [{ price: 1200 }, { price: 538 }, { price: 200 }];

test("lines within the total can be split", () => {
  assert.deepEqual(splitOffer(kohyo, 2093), { lines: 3, note: "" });
});

test("a total lowered under the lines takes 拆開記 away and says why", () => {
  const offer = splitOffer(kohyo, 1000);
  assert.equal(offer.lines, 0);
  assert.match(offer.note, /比合計多/);
});

test("no total or no lines offers nothing and says nothing", () => {
  assert.deepEqual(splitOffer(kohyo, 0), { lines: 0, note: "" });
  assert.deepEqual(splitOffer(null, 2093), { lines: 0, note: "" });
  assert.deepEqual(splitOffer([{ price: 0 }], 2093), { lines: 0, note: "" });
});

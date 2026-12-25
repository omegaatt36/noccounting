import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { assignOffer, assignTotals, tooMuch } from "../../internal/app/webapp/static/assign.js";

// Receipts and what the server makes of them, written by
// TestPreviewFixture_IsWhatTheServerDoes in internal/service/expense.
const receipts = JSON.parse(readFileSync(new URL("testdata/assigned-lines.json", import.meta.url), "utf8"));
const everyone = ["3", "8", "9"];

test("a receipt can be given out by line exactly when the server takes it", () => {
  for (const { lines, total, refused } of receipts) {
    const receipt = `${JSON.stringify(lines)} of ${total}`;
    assert.equal(assignOffer(lines, total) === 0, refused, receipt);
    assert.equal(tooMuch(lines, total) !== "", refused, receipt);
  }
});

// The preview rounds each person once and the server each line, so they may
// part by a unit or two and no more.
test("what each person comes to is what the server files", () => {
  for (const { lines, total, refused, owes } of receipts) {
    if (refused) continue;
    const totals = assignTotals(lines, lines.map((line) => line.owner ?? null), everyone, total);
    for (const person of everyone) {
      const [shown, filed] = [totals.get(person) ?? 0, owes[person] ?? 0];
      assert.ok(Math.abs(shown - filed) <= 2, `${person} is shown ${shown} and owes ${filed} of ${total} for ${JSON.stringify(lines)}`);
    }
  }
});

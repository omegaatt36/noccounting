import { test } from "node:test";
import assert from "node:assert/strict";
import { assignOffer, assignTotals, gapNote, initials, nextOwner, tooMuch, typedPrice, withOwners } from "../../internal/app/webapp/static/assign.js";

const drugstore = [
  { name: "化粧水", price: 1000 },
  { name: "目薬", price: 500 },
  { name: "マスク", price: 300 },
];

test("two priced lines can be split by line", () => {
  assert.equal(assignOffer(drugstore, 1980), 3);
  assert.equal(assignOffer([{ price: 500 }, { price: 0 }], 500), 0);
  assert.equal(assignOffer(drugstore, 0), 0);
  assert.equal(assignOffer(null, 1980), 0);
});

test("a discount within a fifth of the lines still splits, a larger gap does not", () => {
  assert.equal(assignOffer(drugstore, 1500), 3);
  assert.equal(assignOffer(drugstore, 1400), 0);
});

test("each person comes to their own lines, a part of the shared ones and the tax", () => {
  const totals = assignTotals(drugstore, ["3", "8", null], ["3", "8"], 1980);
  assert.equal(totals.get("3"), 1265);
  assert.equal(totals.get("8"), 715);
});

test("a line given to someone names them, a shared one names nobody", () => {
  const posted = withOwners([...drugstore, { name: "袋", price: 5, participants: ["3"] }], ["3", null, "8", null]);
  assert.deepEqual(posted.map((line) => line.participants ?? null), [["3"], null, ["8"], null]);
  assert.equal(drugstore[0].participants, undefined);
});

test("lines well short of the total leave the rest to everyone, not to each line's owner", () => {
  const totals = assignTotals(drugstore, ["3", "3", "3"], ["3", "8"], 2800);
  assert.equal(totals.get("3"), 2300);
  assert.equal(totals.get("8"), 500);
});

test("the note under the lines says where the gap to the total goes", () => {
  assert.equal(gapNote(drugstore, 1800, "JPY", false), "");
  assert.equal(gapNote(drugstore, 1980, "JPY", false), "稅金等 ¥180 會按比例攤進各項");
  assert.equal(gapNote(drugstore, 1700, "JPY", false), "折扣 ¥100 會按比例攤進各項");
  assert.match(gapNote(drugstore, 2800, "JPY", false), /少 ¥1,000，這部分由大家平分/);
  assert.match(gapNote(drugstore, 2800, "JPY", true), /會另外記一筆/);
});

test("pressing a person gives them the line, and pressing them again shares it", () => {
  assert.equal(nextOwner(null, "8"), "8");
  assert.equal(nextOwner("3", "8"), "8");
  assert.equal(nextOwner("8", "8"), null);
});

test("people whose names start alike get two letters", () => {
  assert.deepEqual(initials(["R", "M"]), ["R", "M"]);
  assert.deepEqual(initials(["amy", "Andy", "小美"]), ["AM", "AN", "小"]);
});

test("a price is read however it is typed, and a half-typed one is not a price", () => {
  assert.equal(typedPrice("1200"), 1200);
  assert.equal(typedPrice("¥1,200"), 1200);
  assert.equal(typedPrice("１２００"), 1200);
  assert.equal(typedPrice(""), null);
  assert.equal(typedPrice("0"), null);
});

test("lines far over the total point at a misread price, a discount does not", () => {
  assert.match(tooMuch(drugstore, 1400), /點品項就能改/);
  assert.equal(tooMuch(drugstore, 1500), "");
  assert.equal(tooMuch(drugstore, 1980), "");
  assert.equal(tooMuch(drugstore, 0), "");
});

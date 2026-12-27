import { test } from "node:test";
import assert from "node:assert/strict";
import { detailsSummary } from "../../internal/app/webapp/static/overview.js";

const base = { category: "", method: "💵 現金", payer: "R", date: "今天", people: ["R", "M"] };

test("the folded details read as one line", () => {
  assert.equal(detailsSummary(base), "💵 現金・R 付・今天・R、M 平分");
  assert.equal(detailsSummary({ ...base, people: ["M"] }), "💵 現金・R 付・今天・只算 M");
  assert.equal(detailsSummary({ ...base, people: ["A", "B", "C", "D"] }), "💵 現金・R 付・今天・4 人平分");
});

test("people who owe amounts of their own do not read as sharing equally", () => {
  assert.equal(detailsSummary({ ...base, ownAmounts: true }), "💵 現金・R 付・今天・R、M 各自金額");
});

test("nobody ticked is said only of an expense stored that way", () => {
  assert.equal(detailsSummary({ ...base, people: [], unshared: true }), "💵 現金・R 付・今天・沒有人分攤");
  assert.equal(detailsSummary({ ...base, unshared: true }), "💵 現金・R 付・今天・R、M 平分");
  assert.equal(detailsSummary({ ...base, people: [] }), "💵 現金・R 付・今天");
});

test("a receipt given out by line names its category and leaves the shares to the lines", () => {
  assert.equal(detailsSummary({ ...base, category: "🛍️ 購物", people: null }), "🛍️ 購物・💵 現金・R 付・今天");
});

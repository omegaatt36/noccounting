import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import vm from "node:vm";

async function forMembers() {
  const module = new vm.SourceTextModule(await readFile("internal/app/webapp/static/trip-switch.js", "utf8"), { context: vm.createContext({}) });
  const names = ["apiUrl", "tripId", "restore", "unsaved", "formatDate", "isEditing", "setDate", "noteScannedDay"];
  await module.link(() => new vm.SyntheticModule(names, function () {
    for (const name of names) this.setExport(name, () => {});
  }, { context: module.context }));
  await module.evaluate();
  // Objects made in the other context have another Object; a copy compares by value.
  return (...args) => JSON.parse(JSON.stringify(module.namespace.forMembers(...args)));
}

const draft = {
  plain: {
    "request-id": "used", "receipt-token": "tok",
    "receipt-items": JSON.stringify([{ name: "a", price: 1, participants: ["8"] }, { name: "b", price: 2, participants: ["9"] }, { name: "c", price: 3 }]),
  },
  people: ["8", "9"], rate: "0.21",
};

test("someone not on the new trip loses their lines, and the rest stay as they were", async () => {
  const kept = (await forMembers())(draft, ["8", "10"], false);
  assert.deepEqual(JSON.parse(kept.plain["receipt-items"]), [{ name: "a", price: 1, participants: ["8"] }, { name: "b", price: 2 }, { name: "c", price: 3 }]);
  assert.deepEqual(kept.people, ["8"]);
  assert.equal(kept.plain["receipt-token"], "tok");
});

test("an expense for everyone is for everyone on the new trip", async () => {
  assert.deepEqual((await forMembers())(draft, ["8", "10"], true).people, ["8", "10"]);
  assert.deepEqual((await forMembers())(draft, ["11"], false).people, ["11"], "nobody left is everyone, not nobody");
});

test("the request id and the rate belong to the trip that was left", async () => {
  const kept = (await forMembers())(draft, ["8", "9"], true);
  assert.equal("request-id" in kept.plain, false);
  assert.equal(kept.rate, "");
});

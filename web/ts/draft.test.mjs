import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import vm from "node:vm";

// draft.js with a page that has none of its elements, and nothing else loaded.
async function waitingRoom() {
  const context = vm.createContext({ document: { getElementById: () => null, querySelectorAll: () => [] } });
  const module = new vm.SourceTextModule(await readFile("internal/app/webapp/static/draft.js", "utf8"), { context });
  await module.link((specifier) => {
    const names = {
      "./api.js": ["tripCurrency"],
      "./assign.js": ["resetLines"],
      "./exchange-rate.js": ["fetchExchangeRate", "updateExchangeRateVisibility"],
      "./fields.js": ["clearFields", "isEditing", "refreshSplitOffer", "resetDayAndPeople", "selectTab", "setDate"],
      "./overview.js": ["refreshOverview", "scanPhoto", "setDetailsOpen", "showScanPhoto"],
    }[specifier];
    assert.ok(names, `draft.js imports ${specifier}, which this test does not know`);
    return new vm.SyntheticModule(names, function () {
      for (const name of names) this.setExport(name, () => null);
    }, { context });
  });
  await module.evaluate();
  return module.namespace;
}

test("a scan that finishes while an expense is being filed waits until it is filed", async () => {
  const { startFiling, doneFiling, whenFormIsFree, scanWaiting } = await waitingRoom();
  let filled = 0;

  startFiling();
  assert.equal(whenFormIsFree(() => filled++, () => false), false);
  assert.equal(filled, 0, "the form was filled and would be cleared with the expense being filed");
  assert.equal(scanWaiting(), true);

  doneFiling();
  assert.equal(filled, 1);
  assert.equal(scanWaiting(), false);
});

test("a scan waits while a filed expense is edited, and goes in when the form is back", async () => {
  const { lendForm, returnForm, whenFormIsFree } = await waitingRoom();
  let filled = 0;

  lendForm();
  whenFormIsFree(() => filled++, () => false);
  assert.equal(filled, 0);

  returnForm({});
  assert.equal(filled, 1);
});

test("a scan waits for what is typed, and only the latest one goes in", async () => {
  const { startFiling, doneFiling, whenFormIsFree } = await waitingRoom();
  const filled = [];
  let typed = true;

  assert.equal(whenFormIsFree(() => filled.push("first"), () => typed), false);
  whenFormIsFree(() => filled.push("second"), () => typed);
  typed = false;
  startFiling();
  doneFiling();

  assert.deepEqual(filled, ["second"]);
});

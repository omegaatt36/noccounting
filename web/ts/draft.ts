// The new expense someone was filling in when they opened a filed one. Both use
// the same form, so what was in it is set aside while the other is edited and
// put back afterwards. A scan that finishes in the meantime, or while an expense is
// typed or being filed, waits here until it can have the form.
import { tripCurrency } from "./api.js";
import { resetLines } from "./assign.js";
import { fetchExchangeRate, updateExchangeRateVisibility } from "./exchange-rate.js";
import { clearFields, isEditing, refreshSplitOffer, resetDayAndPeople, selectTab, setDate } from "./fields.js";
import { refreshOverview, scanPhoto, setDetailsOpen, showScanPhoto } from "./overview.js";
import type { TelegramContext } from "./telegram.js";

const $ = (id: string) => document.getElementById(id);
const field = (id: string) => $(id) as HTMLInputElement | HTMLSelectElement | null;

// What is copied back as it stands; the tabs, the date and the people are set the way a press would.
const PLAIN_FIELDS = ["name", "price", "receipt-token", "receipt-items", "receipt-day", "request-id", "paid-by-select"] as const;

export interface Draft {
  plain: Record<string, string>;
  currency: string;
  rate: string;
  category: string;
  method: string;
  date: string;
  people: string[];
  split: boolean;
  photo: Blob | null;
  detailsOpen: boolean;
}

let draft: Draft | null = null;
// The form is not the new expense's from the moment a filed one opens until the draft is back in it.
let lent = false;
// filing is while a new expense is on its way to the server, whose success clears the form.
let filing = false;

interface Waiting {
  fill: () => void;
  // blocked says the form holds something typed that fill would replace.
  blocked: () => boolean;
}
let waiting: Waiting | null = null;

const peopleBoxes = () =>
  Array.from(document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]'));

function capture(): Draft | null {
  const value = (id: string) => field(id)?.value ?? "";
  if (!value("name").trim() && !value("price") && !value("receipt-token")) return null;
  return {
    plain: Object.fromEntries(PLAIN_FIELDS.map((id) => [id, value(id)])),
    currency: value("currency-input"),
    rate: value("exchange-rate-input"),
    category: value("category-input"),
    method: value("method-input"),
    date: value("date-input"),
    people: peopleBoxes()
      .filter((box) => box.checked)
      .map((box) => box.value),
    split: ($("split-toggle") as HTMLInputElement | null)?.checked ?? false,
    photo: scanPhoto(),
    detailsOpen: $("details")?.classList.contains("hidden") === false,
  };
}

export function restore(ctx: TelegramContext, d: Draft): void {
  for (const [id, value] of Object.entries(d.plain)) {
    const el = field(id);
    if (el) el.value = value;
  }
  const display = $("numpad-display");
  if (display) display.textContent = d.plain["price"] || "0";

  selectTab("currency-tabs", d.currency);
  selectTab("category-tabs", d.category);
  selectTab("method-tabs", d.method);
  if (d.rate && d.currency !== tripCurrency()) {
    // Choosing the currency asks for today's rate; the one that was in the form wins.
    void fetchExchangeRate(ctx).then(() => {
      const rate = field("exchange-rate-input");
      if (!rate || isEditing() || field("currency-input")?.value !== d.currency) return;
      rate.value = d.rate;
      refreshOverview();
    });
  }
  updateExchangeRateVisibility();

  const people = new Set(d.people);
  for (const box of peopleBoxes()) box.checked = people.has(box.value);
  setDate(d.date);

  resetLines();
  refreshSplitOffer();
  const split = $("split-toggle") as HTMLInputElement | null;
  if (split && d.split) {
    split.checked = true;
    split.dispatchEvent(new Event("change", { bubbles: true }));
  }
  void showScanPhoto(d.photo);
  setDetailsOpen(d.detailsOpen);
  refreshOverview();
}

// unsaved is the new expense not filed yet, wherever it is; null when there is none.
export function unsaved(): Draft | null {
  return lent ? draft : capture();
}

// lendForm sets the new expense aside before a filed one is put in the form.
// Going from one filed expense to another leaves the draft from before the first.
export function lendForm(): void {
  if (lent) return;
  draft = capture();
  lent = true;
  showWaiting();
}

// returnForm puts the draft back, and then a scan that was waiting for the form.
export function returnForm(ctx: TelegramContext): void {
  const kept = draft;
  draft = null;
  lent = false;
  if (kept) restore(ctx, kept);
  fillIfFree();
}

// startFiling and doneFiling are around a new expense's request: a scan put in
// the form in between would be cleared with the expense that was filed.
export function startFiling(): void {
  filing = true;
}

export function doneFiling(): void {
  filing = false;
  fillIfFree();
}

// whenFormIsFree runs fill now, or once the form is no longer editing a filed
// expense, filing a new one, or holding something typed; it says whether it ran
// now. Only the latest one waits.
export function whenFormIsFree(fill: () => void, blocked: () => boolean): boolean {
  waiting = { fill, blocked };
  return fillIfFree();
}

function fillIfFree(): boolean {
  if (!waiting || lent || filing || waiting.blocked()) {
    showWaiting();
    return false;
  }
  fillNow();
  return true;
}

function fillNow(): void {
  const run = waiting?.fill;
  waiting = null;
  showWaiting();
  run?.();
}

export function scanWaiting(): boolean {
  return waiting !== null;
}

// showWaiting offers the scan that waits for what is typed, which only the
// person can say is not wanted any more.
function showWaiting(): void {
  $("scan-waiting")?.classList.toggle("hidden", !waiting || lent || filing);
}

export function setupWaitingScan(): void {
  $("scan-waiting")?.addEventListener("click", () => {
    // What the receipt does not say is not left over from the expense given up.
    clearFields();
    resetDayAndPeople();
    fillNow();
  });
}

// dropDraft forgets the draft with this request id: it was being filed when
// the other expense was opened, and has gone through since.
export function dropDraft(requestId: string): void {
  if (draft && draft.plain["request-id"] === requestId) draft = null;
}

import { refreshLines, resetLines } from "./assign.js";
import { refreshOverview, showScanPhoto } from "./overview.js";

const $ = (id: string) => document.getElementById(id);

export function formatDate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export function setMoreCategoriesExpanded(expanded: boolean): void {
  const box = $("more-categories");
  const btn = $("more-categories-btn");
  if (!box || !btn) return;
  box.classList.toggle("hidden", !expanded);
  btn.setAttribute("aria-expanded", String(expanded));
  btn.textContent = expanded ? "收起 ▴" : "更多 ▾";
}

// Clicks the tab for a value and says whether there was one: a value saved by
// an older version names no tab, and restoring it into the hidden input anyway
// would post something the server refuses.
export function selectTab(tabsId: string, value: string): boolean {
  const trigger = document.querySelector(
    `#${tabsId} [data-slot=tabs-trigger][data-templ-value="${value}"]`,
  ) as HTMLElement | null;
  if (!trigger) return false;
  if (trigger.closest("#more-categories")) {
    setMoreCategoriesExpanded(true);
  }
  trigger.click();
  return true;
}

const CHIP_ON = ["bg-primary", "text-primary-foreground"];
const CHIP_OFF = ["bg-muted", "text-muted-foreground"];

function markChip(chip: HTMLElement | null, pressed: boolean): void {
  if (!chip) return;
  chip.setAttribute("aria-pressed", String(pressed));
  chip.classList.remove(...(pressed ? CHIP_OFF : CHIP_ON));
  chip.classList.add(...(pressed ? CHIP_ON : CHIP_OFF));
}

export function setDate(value: string): void {
  const input = $("date-input") as HTMLInputElement | null;
  if (input) input.value = value;

  const yesterday = new Date();
  yesterday.setDate(yesterday.getDate() - 1);
  markChip($("date-today-btn"), value === formatDate(new Date()));
  markChip($("date-yesterday-btn"), value === formatDate(yesterday));
  refreshOverview();
}

// resetDayAndPeople goes back to today, shared by everyone: the last expense's
// day and people are not the next one's.
export function resetDayAndPeople(): void {
  for (const box of document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]')) {
    box.checked = true;
  }
  setDate(formatDate(new Date()));
}

export function editingId(): string {
  return ($("expense-id") as HTMLInputElement | null)?.value ?? "";
}

export function isEditing(): boolean {
  return editingId() !== "";
}

// Names the next expense the form files. A form sent again with the same id, as
// after an answer lost on a bad connection, is not filed twice; the id changes
// only once an expense has gone through.
export function renewRequestId(): void {
  const field = $("request-id") as HTMLInputElement | null;
  if (!field) return;
  field.value =
    globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

export function clearFields(): void {
  const name = $("name") as HTMLInputElement | null;
  const price = $("price") as HTMLInputElement | null;
  const receiptToken = $("receipt-token") as HTMLInputElement | null;
  const receiptItems = $("receipt-items") as HTMLInputElement | null;
  if (name) name.value = "";
  if (price) price.value = "";
  if (receiptToken) receiptToken.value = "";
  if (receiptItems) receiptItems.value = "";
  const receiptDay = $("receipt-day") as HTMLInputElement | null;
  if (receiptDay) receiptDay.value = "";
  offerSplit(0);
  void showScanPhoto(null);
  resetLines();
  renewRequestId();

  const display = $("numpad-display");
  if (display) display.textContent = "0";
  const convert = $("numpad-convert");
  if (convert) convert.textContent = "";

  for (const field of [name, price]) {
    field?.classList.remove("border-destructive");
    field?.setAttribute("aria-invalid", "false");
  }
  $("name-error")?.classList.add("hidden");
  $("price-error")?.classList.add("hidden");
}

// offerSplit shows 拆開記 for a scanned receipt with at least two lines, and
// hides and unticks it otherwise; 0 lines is how a cleared form says so. A note
// says why it is gone when the reason is not plain.
export function offerSplit(lines: number, note = ""): void {
  const row = $("split-row");
  const toggle = $("split-toggle") as HTMLInputElement | null;
  const label = $("split-label");
  const noteEl = $("split-note");
  const show = lines >= 2;
  row?.classList.toggle("hidden", !show);
  if (toggle && !show) toggle.checked = false;
  if (label && show) label.textContent = `拆成 ${lines} 筆分開記`;
  if (toggle) toggle.dataset.lines = String(lines);
  if (noteEl) {
    noteEl.textContent = show ? "" : note;
    noteEl.classList.toggle("hidden", show || note === "");
  }
}

// splitOffer reads the scanned lines against a total: they split only when they
// add up to no more than it, since a larger sum is a discount the model missed.
export function splitOffer(items: unknown, total: unknown): { lines: number; note: string } {
  if (!Array.isArray(items) || typeof total !== "number" || !(total > 0)) return { lines: 0, note: "" };
  const prices = items
    .map((item) => (typeof item?.price === "number" ? item.price : 0))
    .filter((price) => price > 0);
  const sum = prices.reduce((a, b) => a + b, 0);
  if (sum > total) {
    return { lines: 0, note: `品項加總 ${sum.toLocaleString()} 比合計多，可能有折扣沒算進去，所以不能拆成多筆記` };
  }
  return { lines: sum > 0 ? prices.length : 0, note: "" };
}

// refreshSplitOffer checks the scanned lines against the total in the form now,
// so a total changed after the scan shows or hides 拆開記 and the lines to match.
export function refreshSplitOffer(): void {
  const raw = ($("receipt-items") as HTMLInputElement | null)?.value ?? "";
  let items: unknown = null;
  try {
    items = raw ? JSON.parse(raw) : null;
  } catch {
    items = null;
  }
  const total = Number(($("price") as HTMLInputElement | null)?.value || "0");
  const offer = splitOffer(items, total);
  offerSplit(offer.lines, offer.note);
  refreshLines();
}

// What the 記帳 page shows above its fields: the amount in large type, one line
// for the details that are folded away, and the submit button's words. After a
// scan the receipt's lines are the page, so more is folded into the details.
import { symbol, tripCurrency } from "./api.js";
import { haptic, setMainButtonText } from "./telegram.js";
import type { TelegramContext } from "./telegram.js";

const $ = (id: string) => document.getElementById(id);
const value = (id: string) => ($(id) as HTMLInputElement | null)?.value ?? "";

let ctx: TelegramContext = { tg: null, currentUserId: null, initData: "" };

export interface DetailParts {
  category: string;
  method: string;
  payer: string;
  date: string;
  // people are the names ticked; null leaves who shares it out of the line.
  people: string[] | null;
  // ownAmounts says each person owes an amount of their own instead of an equal part.
  ownAmounts?: boolean;
  // unshared says that nobody ticked is how the expense is stored.
  unshared?: boolean;
}

// detailsSummary is the folded details in one line, such as
// 💵 現金・小明 付・今天・小明、小美 平分.
export function detailsSummary({ category, method, payer, date, people, ownAmounts = false, unshared = false }: DetailParts): string {
  const share = ownAmounts ? "各自金額" : "平分";
  const parts = [category, method, payer && `${payer} 付`, date];
  if (people?.length === 0 && unshared) parts.push("沒有人分攤");
  else if (people?.length === 1) parts.push(`只算 ${people[0]}`);
  else if (people && people.length > 3) parts.push(`${people.length} 人${share}`);
  else if (people && people.length > 1) parts.push(`${people.join("、")} ${share}`);
  return parts.filter(Boolean).join("・");
}

function choiceLabel(tabsId: string, inputId: string): string {
  const trigger = document.querySelector<HTMLElement>(
    `#${tabsId} [data-slot=tabs-trigger][data-templ-value="${value(inputId)}"]`,
  );
  return trigger?.dataset.choiceLabel ?? "";
}

export function payerName(): string {
  const select = $("paid-by-select") as HTMLSelectElement | null;
  return select?.selectedOptions[0]?.textContent?.replace(" (本人)", "").trim() ?? "";
}

function dateLabel(): string {
  if ($("date-today-btn")?.getAttribute("aria-pressed") === "true") return "今天";
  if ($("date-yesterday-btn")?.getAttribute("aria-pressed") === "true") return "昨天";
  const [, month, day] = value("date-input").split("-");
  return month && day ? `${Number(month)}/${Number(day)}` : "";
}

function tickedNames(): string[] {
  return Array.from(
    document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]:checked'),
  ).map((box) => box.nextElementSibling?.textContent?.trim() || box.value);
}

// editsUnshared is whether the form holds a filed expense that nobody shares.
export function editsUnshared(): boolean {
  return $("unshared-note")?.classList.contains("hidden") === false;
}

export function linesShown(): boolean {
  return $("receipt-lines")?.classList.contains("hidden") === false;
}

function submitLabel(price: number, currency: string): string {
  if (value("expense-id") !== "") return "儲存變更";
  const split = $("split-toggle") as HTMLInputElement | null;
  if (split?.checked) return `新增 ${split.dataset.lines} 筆消費`;
  return price > 0 ? `記一筆 ${symbol(currency)}${price.toLocaleString()}` : "新增消費";
}

const followers: (() => void)[] = [];

// onOverview runs fn after every redraw, which follows every change to the fields.
export function onOverview(fn: () => void): void {
  followers.push(fn);
}

// refreshOverview redraws all of it from the fields. Fields set from script fire
// no event, so whoever sets them calls this.
export function refreshOverview(): void {
  const digits = $("price-digits");
  if (!digits) return;

  const price = Number(value("price")) || 0;
  const currency = value("currency-input");
  digits.textContent = price.toLocaleString();
  digits.classList.toggle("text-muted-foreground", price === 0);
  const sign = $("price-symbol");
  if (sign) sign.textContent = symbol(currency);

  const convert = $("price-convert");
  if (convert) {
    const base = tripCurrency();
    const rate = parseFloat(value("exchange-rate-input"));
    const shown = base !== "" && currency !== base && price > 0 && rate > 0;
    convert.classList.toggle("hidden", !shown);
    convert.textContent = shown ? `約 ${symbol(base)}${Math.round(price * rate).toLocaleString()}` : "";
  }

  const byLine = linesShown();
  const summary = $("details-summary");
  if (summary) {
    summary.textContent = detailsSummary({
      category: byLine ? choiceLabel("category-tabs", "category-input") : "",
      method: choiceLabel("method-tabs", "method-input"),
      payer: payerName(),
      date: dateLabel(),
      people: byLine ? null : tickedNames(),
      ownAmounts: $("split-lock-note")?.classList.contains("hidden") === false,
      unshared: editsUnshared(),
    });
  }

  const label = submitLabel(price, currency);
  const submit = $("submit-label");
  if (submit && submit.textContent !== label) {
    submit.textContent = label;
    setMainButtonText(ctx, label);
  }
  for (const follow of followers) follow();
}

export function setDetailsOpen(open: boolean): void {
  $("details")?.classList.toggle("hidden", !open);
  $("details-toggle")?.setAttribute("aria-expanded", String(open));
  const action = $("details-action");
  if (action) action.textContent = open ? "收起 ▴" : "更改 ▾";
}

// arrange puts the scan buttons beside a scanned receipt's photo and folds the
// currency into the details, and the category too once the lines are showing.
export function arrange(scanned: boolean, lines: boolean): void {
  const form = $("expense-form");
  const head = $("form-head");
  const details = $("details");
  const scanRow = $("receipt-row");
  const currency = $("currency-block");
  const rate = $("exchange-rate-section");
  const category = $("category-block");
  if (!form || !head || !details || !scanRow || !currency || !rate || !category) return;

  // Moving a node drops its focus and restarts its transitions, so only a real change moves one.
  if (form.hasAttribute("data-receipt") !== scanned) {
    form.toggleAttribute("data-receipt", scanned);
    if (scanned) {
      head.append(scanRow);
      details.prepend(currency, rate);
    } else {
      head.before(scanRow);
      $("amount-row")?.append(currency);
      head.after(rate);
    }
  }
  if (lines !== details.contains(category)) {
    if (lines) details.prepend(category);
    else $("details-toggle")?.before(category);
  }
}

let shownPhoto: Blob | null = null;

export function scanPhoto(): Blob | null {
  return shownPhoto;
}

// showScanPhoto puts the photo just scanned beside the amount; null takes it
// away. One the browser cannot draw is left out.
export async function showScanPhoto(photo: Blob | null): Promise<void> {
  const canvas = $("scan-photo") as HTMLCanvasElement | null;
  if (!canvas) return;
  shownPhoto = photo;
  canvas.classList.add("hidden");
  if (!photo) return;
  const bitmap = await createImageBitmap(photo).catch(() => null);
  if (!bitmap) return;
  // The form may have been cleared or scanned again while this one was read.
  if (shownPhoto === photo) {
    canvas.width = 192;
    canvas.height = Math.max(1, Math.round((192 * bitmap.height) / bitmap.width));
    canvas.getContext("2d")?.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
    canvas.classList.remove("hidden");
  }
  bitmap.close();
}

export function tapFeedback(): void {
  haptic(ctx, "impact", "light");
}

export function setupOverview(context: TelegramContext): void {
  ctx = context;
  const form = $("expense-form");
  for (const event of ["click", "input", "change"]) form?.addEventListener(event, refreshOverview);
  $("details-toggle")?.addEventListener("click", () => {
    setDetailsOpen($("details")?.classList.contains("hidden") ?? false);
    tapFeedback();
  });
  refreshOverview();
}

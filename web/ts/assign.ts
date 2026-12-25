// The scanned receipt as the page: a row for each line and a column for each
// person. A line is shared by everyone ticked until someone is pressed on it
// (A's lotion, B's eye drops). It is filed as one expense; once a line is
// someone's, the server spreads tax and discounts over the lines and writes the
// split to TREK as a receipt split, each person's amount worked out as TREK does.
import { symbol } from "./api.js";
import { refreshSplitOffer } from "./fields.js";
import { arrange, payerName, refreshOverview, tapFeedback } from "./overview.js";

const $ = (id: string) => document.getElementById(id);

export interface AssignLine {
  name: string;
  name_zh?: string;
  price: number;
  category?: string;
  participants?: string[];
}

interface Member {
  id: string;
  name: string;
}

// maxSpreadPercent mirrors the server: a gap between the lines and the total
// of up to this share of the lines is spread over them, either way.
const maxSpreadPercent = 20;

// assignOffer is how many lines a receipt can be split by, 0 when none: it
// takes two priced lines, and lines that add up to more than the total by more
// than the server spreads more likely hold a misread price.
export function assignOffer(items: unknown, total: unknown): number {
  if (!Array.isArray(items) || typeof total !== "number" || !(total > 0)) return 0;
  const prices = items
    .map((item) => (typeof item?.price === "number" ? item.price : 0))
    .filter((price) => price > 0);
  if (prices.length < 2) return 0;
  const sum = prices.reduce((a, b) => a + b, 0);
  if (sum > total && (sum - total) * 100 > sum * maxSpreadPercent) return 0;
  return prices.length;
}

// gapIsSpread says how the server closes the gap between the lines and the total:
// spread over the lines in proportion, or, when the lines fall further short,
// as one more line shared by everyone.
function gapIsSpread(sum: number, total: number): boolean {
  return Math.abs(total - sum) * 100 <= sum * maxSpreadPercent;
}

// assignTotals is about what each person comes to: their own lines, an equal
// part of the shared ones, and their part of the gap to the total. The server
// works the exact amounts; this is the preview under the lines.
export function assignTotals(
  lines: AssignLine[],
  owners: (string | null)[],
  shared: string[],
  total: number,
): Map<string, number> {
  const raw = new Map<string, number>();
  const give = (people: string[], amount: number) => {
    for (const id of people) raw.set(id, (raw.get(id) ?? 0) + amount / people.length);
  };
  let sum = 0;
  lines.forEach((line, i) => {
    if (!(line.price > 0)) return;
    sum += line.price;
    const owner = owners[i] ?? null;
    give(owner ? [owner] : shared, line.price);
  });
  const spread = sum > 0 && total > 0 && gapIsSpread(sum, total);
  if (sum > 0 && total > sum && !spread) give(shared, total - sum);
  const scale = spread ? total / sum : 1;
  return new Map([...raw].map(([id, amount]) => [id, Math.round(amount * scale)]));
}

// gapNote says where the difference between the lines and the total goes.
export function gapNote(lines: AssignLine[], total: number, currency: string, split: boolean): string {
  const sum = lines.reduce((acc, line) => acc + Math.max(0, line.price), 0);
  const gap = total - sum;
  if (gap === 0 || sum === 0) return "";
  const amount = symbol(currency) + Math.abs(gap).toLocaleString();
  if (gapIsSpread(sum, total)) return `${gap > 0 ? "稅金等" : "折扣"} ${amount} 會按比例攤進各項`;
  return split ? `品項加總比合計少 ${amount}，會另外記一筆` : `品項加總比合計少 ${amount}，這部分由大家平分`;
}

// tooMuch says why the lines cannot be given out: they come to so much more than
// the total that one was probably misread.
export function tooMuch(lines: AssignLine[], total: number): string {
  const sum = lines.reduce((acc, line) => acc + Math.max(0, line.price), 0);
  if (!(total > 0) || sum <= total || gapIsSpread(sum, total)) return "";
  return "可能有價格讀錯了，點品項就能改；改對後才能分給每個人";
}

// typedPrice reads a line's price as typed, "¥1,200" included, or null when it is not one yet.
export function typedPrice(text: string): number | null {
  const price = parseInt(text.normalize("NFKC").replace(/[^\d]/g, ""), 10);
  return price > 0 && price <= 1e12 ? price : null;
}

// nextOwner is whose a line is after a press on person: theirs, or everyone's
// again when it already was theirs.
export function nextOwner(owner: string | null, person: string): string | null {
  return owner === person ? null : person;
}

// initials are what stands for each person in the narrow columns: the first
// letter, or two where people share it.
export function initials(names: string[]): string[] {
  const first = (name: string, n: number) => Array.from(name).slice(0, n).join("").toUpperCase();
  return names.map((name) =>
    names.filter((other) => first(other, 1) === first(name, 1)).length > 1 ? first(name, 2) : first(name, 1),
  );
}

// withOwners is the scanned lines as the form posts them: a line given to
// someone names them, a shared line names nobody.
export function withOwners(lines: AssignLine[], owners: (string | null)[]): AssignLine[] {
  return lines.map((line, i) => {
    const { participants: _drop, ...rest } = line;
    const owner = owners[i] ?? null;
    return owner ? { ...rest, participants: [owner] } : rest;
  });
}

let lines: AssignLine[] = [];
let owners: (string | null)[] = [];
// The line whose name and price are open to be corrected, and what was typed as
// its price: a line drawn again while it is typed keeps a half-typed one.
let editing: { index: number; price: string } | null = null;
// corrected says a line was changed by hand, which makes the gap to the total worth showing.
let corrected = false;

function members(): Member[] {
  return Array.from(
    document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]'),
  ).map((box) => ({ id: box.value, name: box.nextElementSibling?.textContent?.trim() || box.value }));
}

function sharedIds(): string[] {
  return Array.from(
    document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]'),
  )
    .filter((box) => box.checked)
    .map((box) => box.value);
}

function formTotal(): number {
  return Number(($("price") as HTMLInputElement | null)?.value || "0");
}

function splitting(): boolean {
  return ($("split-toggle") as HTMLInputElement | null)?.checked ?? false;
}

// The lines go up with their owners, and assign says whether any has one: a
// receipt everyone shares is an ordinary expense, which can still be edited here.
function writeItems(offered = assignOffer(lines, formTotal()) > 0): void {
  const assigned = offered && !splitting() && owners.some((owner) => owner !== null);
  const flag = $("assign-input") as HTMLInputElement | null;
  if (flag) flag.value = assigned ? "1" : "";
  const field = $("receipt-items") as HTMLInputElement | null;
  const priced = withOwners(lines, owners).filter((line) => line.price > 0);
  if (field && (lines.length > 0 || corrected)) {
    field.value = priced.length > 0 ? JSON.stringify(priced) : "";
  }
}

// More people than this have no room for a column each on a phone, and get a menu on each line.
const maxColumns = 4;

const PERSON_COLORS = [
  "bg-primary border-primary text-primary-foreground",
  "bg-flexoki-orange border-flexoki-orange text-flexoki-black",
  "bg-flexoki-purple border-flexoki-purple text-flexoki-black",
  "bg-flexoki-yellow border-flexoki-yellow text-flexoki-black",
];

function element<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  className: string,
  text = "",
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  el.className = className;
  if (text) el.textContent = text;
  return el;
}

function pressable(className: string, key: string, label: string, onPress: () => void): HTMLButtonElement {
  const button = element("button", className);
  button.type = "button";
  button.dataset.assign = key;
  button.setAttribute("aria-label", label);
  button.addEventListener("click", () => {
    onPress();
    tapFeedback();
    // Drawing the lines again replaced the button that was pressed.
    document.querySelector<HTMLElement>(`[data-assign="${key}"]`)?.focus({ preventScroll: true });
  });
  return button;
}

function ownerMenu(label: string, first: string, people: Member[], current: string, onPick: (id: string) => void): HTMLSelectElement {
  const select = element("select", "h-11 w-28 shrink-0 rounded-md border border-input bg-card px-2 text-sm");
  select.setAttribute("aria-label", label);
  select.append(new Option(first, ""), ...people.map((m) => new Option(m.name, m.id)));
  select.value = current;
  select.addEventListener("change", () => onPick(select.value));
  return select;
}

// lineEditor stands in for a line's row while its name and price are corrected.
// What is typed counts at once, so the form can be filed with it still open.
function lineEditor(index: number, draft: { price: string }): HTMLLIElement {
  const line = lines[index]!;
  const row = element("li", "space-y-2 border-b border-border py-2 text-sm text-foreground");
  const inputClass = "h-11 min-w-0 rounded-md border border-input bg-card px-3 text-base outline-none focus-visible:border-ring";

  const name = element("input", `${inputClass} flex-1`);
  name.id = "line-name";
  name.type = "text";
  name.placeholder = "品項名稱";
  name.setAttribute("aria-label", "品項名稱");
  name.value = line.name_zh || line.name;
  name.addEventListener("input", () => {
    line.name = name.value.trim() || "品項";
    delete line.name_zh;
    corrected = true;
    writeItems();
  });

  const price = element("input", `${inputClass} w-28 text-right tabular-nums`);
  price.id = "line-price";
  price.type = "text";
  price.inputMode = "numeric";
  price.placeholder = "金額";
  price.setAttribute("aria-label", "品項金額");
  price.value = draft.price;
  price.addEventListener("input", () => {
    draft.price = price.value;
    const typed = typedPrice(price.value);
    if (typed === null) return;
    line.price = typed;
    corrected = true;
    writeItems();
    renderSums();
  });

  for (const input of [name, price]) {
    input.autocomplete = "off";
    input.addEventListener("keydown", (e) => {
      if (e.key !== "Enter") return;
      // Enter would file the form.
      e.preventDefault();
      closeEditor();
    });
  }

  const fields = element("div", "flex gap-2");
  fields.append(name, price);
  const buttons = element("div", "flex justify-between");
  buttons.append(
    pressable("min-h-11 px-2 text-destructive", "remove", "刪除這個品項", () => removeLine(index)),
    pressable("min-h-11 px-3 font-medium text-primary", "done", "改好了", closeEditor),
  );
  buttons.children[0]!.textContent = "刪除";
  buttons.children[1]!.textContent = "完成";
  row.append(fields, buttons);
  return row;
}

function openEditor(index: number): void {
  closeEditor();
  // A line left empty was dropped by closing it, which moves the ones after it.
  const at = Math.min(index, lines.length - 1);
  editing = { index: at, price: lines[at]!.price > 0 ? String(lines[at]!.price) : "" };
  render();
  const field = $(lines[at]!.price > 0 ? "line-price" : "line-name") as HTMLInputElement | null;
  field?.focus();
  field?.select();
}

// closeEditor ends a correction. A new line that never got a price is dropped.
function closeEditor(): void {
  if (!editing) return;
  const { index } = editing;
  editing = null;
  if (!(lines[index]!.price > 0)) {
    lines.splice(index, 1);
    owners.splice(index, 1);
  }
  writeItems();
  refreshSplitOffer();
}

function removeLine(index: number): void {
  editing = null;
  corrected = true;
  lines.splice(index, 1);
  owners.splice(index, 1);
  writeItems();
  refreshSplitOffer();
}

function addLine(): void {
  closeEditor();
  lines.push({ name: "品項", price: 0 });
  owners.push(null);
  openEditor(lines.length - 1);
}

function render(): void {
  const people = members();
  const marks = initials(people.map((m) => m.name));
  const shared = new Set(sharedIds());
  const split = splitting();
  const choosing = !split && people.length > 1 && assignOffer(lines, formTotal()) > 0;
  const columns = choosing && people.length <= maxColumns;
  const count = lines.filter((line) => line.price > 0).length;

  const head = $("assign-head");
  if (head) {
    const hint = split ? `${count} 項各記一筆` : columns ? `${count} 項，點人頭改給誰` : `${count} 項`;
    head.replaceChildren(element("span", "min-w-0 flex-1 py-3 text-sm text-muted-foreground", hint));
    if (columns) {
      for (const m of people) {
        const button = pressable("flex h-13 w-11 shrink-0 flex-col items-center justify-center", `all:${m.id}`, `全部給 ${m.name}`, () => setAll(m.id));
        button.append(
          element("span", "w-full truncate text-center text-sm font-bold text-foreground", m.name),
          element("span", "text-xs text-muted-foreground", "全給"),
        );
        head.append(button);
      }
    } else if (choosing) {
      head.append(ownerMenu("全部給誰", "全部平分", people, "", (id) => setAll(id || null)));
    }
  }

  const list = $("assign-lines");
  list?.replaceChildren(
    ...lines.flatMap((line, i) => {
      if (editing?.index === i) return [lineEditor(i, editing)];
      if (!(line.price > 0)) return [];
      const owner = owners[i] ?? null;
      const name = line.name_zh || line.name;
      const row = element("li", "flex min-h-11 items-center border-b border-border text-sm text-foreground");
      const edit = pressable("flex min-h-11 min-w-0 flex-1 items-center text-left", `${i}:edit`, `修改 ${name} ${line.price.toLocaleString()}`, () => openEditor(i));
      const nameEl = element("span", "line-clamp-2 min-w-0 flex-1 leading-tight break-words", name);
      nameEl.title = line.name;
      edit.append(nameEl, element("span", "shrink-0 px-2 text-right tabular-nums", line.price.toLocaleString()));
      row.append(edit);
      if (columns) {
        people.forEach((m, column) => {
          const theirs = owner === m.id || (owner === null && shared.has(m.id));
          const button = pressable("grid h-11 w-11 shrink-0 place-items-center", `${i}:${m.id}`, `${name} 算 ${m.name}`, () => setOwner(i, nextOwner(owner, m.id)));
          button.setAttribute("aria-pressed", String(theirs));
          button.append(
            element(
              "span",
              `grid size-8 place-items-center rounded-full border text-xs font-bold ${theirs ? PERSON_COLORS[column] : "border-border text-muted-foreground"}`,
              marks[column],
            ),
          );
          row.append(button);
        });
      } else if (choosing) {
        row.append(ownerMenu(`${name} 給誰`, "平分", people, owner ?? "", (id) => setOwner(i, id || null)));
      }
      return [row];
    }),
  );

  renderSums();
}

// renderSums draws what follows from the lines under them: where the gap to the
// total goes and what each person comes to.
function renderSums(): void {
  const people = members();
  const split = splitting();
  const offered = assignOffer(lines, formTotal()) > 0;
  const choosing = !split && people.length > 1 && offered;
  const currency = ($("currency-input") as HTMLInputElement | null)?.value ?? "";
  const note = $("assign-note");
  if (note) {
    const says = split || corrected || owners.some((owner) => owner !== null);
    const text = tooMuch(lines, formTotal()) || (offered && says ? gapNote(lines, formTotal(), currency, split) : "");
    note.textContent = text;
    note.classList.toggle("hidden", text === "");
  }

  const totalsEl = $("assign-totals");
  if (totalsEl) {
    totalsEl.classList.toggle("hidden", !choosing);
    const totals = assignTotals(lines, owners, sharedIds(), formTotal());
    const sums = element("span", "flex flex-wrap gap-x-4");
    for (const m of people) {
      const sum = element("span", "");
      sum.append(element("b", "", m.name), ` ${(totals.get(m.id) ?? 0).toLocaleString()}`);
      sums.append(sum);
    }
    totalsEl.replaceChildren(sums, element("b", "", oweNote(people, totals, currency)));
  }
}

// oweNote is what one other person owes the payer; with more than one the
// amounts beside it say as much.
function oweNote(people: Member[], totals: Map<string, number>, currency: string): string {
  const payer = ($("paid-by-select") as HTMLSelectElement | null)?.selectedOptions[0]?.dataset.member;
  if (!payer) return "";
  const owing = people.filter((m) => m.id !== payer && (totals.get(m.id) ?? 0) > 0);
  const [one, ...others] = owing;
  if (!one) return "不用還錢";
  if (others.length > 0) return "";
  return `${one.name} 還 ${payerName()} 約 ${symbol(currency)}${(totals.get(one.id) ?? 0).toLocaleString()}`;
}

function setOwner(index: number, owner: string | null): void {
  owners[index] = owner;
  writeItems(true);
  render();
}

function setAll(owner: string | null): void {
  owners = lines.map(() => owner);
  writeItems(true);
  render();
}

// refreshLines shows the lines for the receipt in the form now. When they do not
// fit the total they can still be corrected, but not given out to people.
export function refreshLines(): void {
  const offered = assignOffer(lines, formTotal()) > 0;
  const scanned = lines.length > 0 || (($("receipt-token") as HTMLInputElement | null)?.value ?? "") !== "";
  const shown = lines.length > 1 || (lines.length > 0 && corrected);
  $("receipt-lines")?.classList.toggle("hidden", !shown);
  arrange(scanned, shown);
  writeItems(offered);
  if (shown) render();
  refreshOverview();
}

// resetLines starts over from the lines in the form: a new scan, whose lines are
// all shared, a cleared form, which has none, or a draft put back with its owners.
export function resetLines(): void {
  const raw = ($("receipt-items") as HTMLInputElement | null)?.value ?? "";
  let parsed: unknown = null;
  try {
    parsed = raw ? JSON.parse(raw) : null;
  } catch {
    parsed = null;
  }
  lines = Array.isArray(parsed) ? (parsed as AssignLine[]) : [];
  owners = lines.map((line) => line.participants?.[0] ?? null);
  editing = null;
  corrected = false;
  refreshLines();
}

export function setupLines(): void {
  // Splitting changes what the rows offer, who is ticked decides who shares a
  // line, and the payer and the currency are named under them.
  for (const id of ["split-toggle", "participants", "paid-by-select"]) {
    $(id)?.addEventListener("change", refreshLines);
  }
  $("currency-tabs")?.addEventListener("click", refreshLines);
  $("add-line-btn")?.addEventListener("click", () => {
    addLine();
    tapFeedback();
  });
}

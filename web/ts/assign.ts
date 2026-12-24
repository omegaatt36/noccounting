// The scanned receipt as the page: a row for each line and a column for each
// person. A line is shared by everyone ticked until someone is pressed on it
// (A's lotion, B's eye drops). It is filed as one expense; once a line is
// someone's, the server spreads tax and discounts over the lines and writes the
// split to TREK as a receipt split, each person's amount worked out as TREK does.
import { symbol } from "./api.js";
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
function writeItems(offered: boolean): void {
  const assigned = offered && !splitting() && owners.some((owner) => owner !== null);
  const flag = $("assign-input") as HTMLInputElement | null;
  if (flag) flag.value = assigned ? "1" : "";
  const field = $("receipt-items") as HTMLInputElement | null;
  if (field && lines.length > 0) field.value = JSON.stringify(withOwners(lines, owners));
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

function render(): void {
  const people = members();
  const marks = initials(people.map((m) => m.name));
  const shared = new Set(sharedIds());
  const split = splitting();
  const choosing = !split && people.length > 1;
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
      if (!(line.price > 0)) return [];
      const owner = owners[i] ?? null;
      const name = line.name_zh || line.name;
      const row = element("li", "flex min-h-11 items-center border-b border-border text-sm text-foreground");
      const nameEl = element("span", "line-clamp-2 min-w-0 flex-1 leading-tight break-words", name);
      nameEl.title = line.name;
      row.append(nameEl, element("span", "shrink-0 px-2 text-right tabular-nums", line.price.toLocaleString()));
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

  const currency = ($("currency-input") as HTMLInputElement | null)?.value ?? "";
  const note = $("assign-note");
  if (note) {
    const text = split || owners.some((owner) => owner !== null) ? gapNote(lines, formTotal(), currency, split) : "";
    note.textContent = text;
    note.classList.toggle("hidden", text === "");
  }

  const totalsEl = $("assign-totals");
  if (totalsEl) {
    totalsEl.classList.toggle("hidden", !choosing);
    const totals = assignTotals(lines, owners, [...shared], formTotal());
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
  if (owing.length === 0) return "不用還錢";
  if (owing.length > 1) return "";
  return `${owing[0].name} 還 ${payerName()} 約 ${symbol(currency)}${(totals.get(owing[0].id) ?? 0).toLocaleString()}`;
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

// refreshLines shows the lines for the receipt in the form now, and goes back to
// the plain form when the lines or the total do not allow giving them out.
export function refreshLines(): void {
  const offered = assignOffer(lines, formTotal()) > 0;
  const scanned = lines.length > 0 || (($("receipt-token") as HTMLInputElement | null)?.value ?? "") !== "";
  $("receipt-lines")?.classList.toggle("hidden", !offered);
  arrange(scanned, offered);
  writeItems(offered);
  if (offered) render();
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
  refreshLines();
}

export function setupLines(): void {
  // Splitting changes what the rows offer, who is ticked decides who shares a
  // line, and the payer and the currency are named under them.
  for (const id of ["split-toggle", "participants", "paid-by-select"]) {
    $(id)?.addEventListener("change", refreshLines);
  }
  $("currency-tabs")?.addEventListener("click", refreshLines);
}

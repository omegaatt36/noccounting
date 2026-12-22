// 逐項分攤: a scanned receipt filed as one expense, each line for the person it
// was bought for (A's lotion, B's eye drops) or shared by everyone ticked. The
// server spreads tax and discounts over the lines and writes the split to TREK
// as a receipt split, each person's amount worked out as TREK does.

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

// assignTotals is about what each person comes to: their own lines, an equal
// part of the shared ones, and the gap to the total in proportion. The server
// works the exact amounts; this is the preview beside the lines.
export function assignTotals(
  lines: AssignLine[],
  owners: (string | null)[],
  shared: string[],
  total: number,
): Map<string, number> {
  const raw = new Map<string, number>();
  let sum = 0;
  lines.forEach((line, i) => {
    if (!(line.price > 0)) return;
    sum += line.price;
    const owner = owners[i] ?? null;
    const people = owner ? [owner] : shared;
    for (const id of people) {
      raw.set(id, (raw.get(id) ?? 0) + line.price / people.length);
    }
  });
  const scale = sum > 0 && total > 0 ? total / sum : 1;
  const out = new Map<string, number>();
  for (const [id, amount] of raw) out.set(id, Math.round(amount * scale));
  return out;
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

function toggle(): HTMLInputElement | null {
  return $("assign-toggle") as HTMLInputElement | null;
}

function writeItems(): void {
  const field = $("receipt-items") as HTMLInputElement | null;
  if (field && lines.length > 0) field.value = JSON.stringify(withOwners(lines, owners));
}

const PRESSED = ["bg-primary", "text-primary-foreground", "border-primary"];
const UNPRESSED = ["bg-muted", "text-muted-foreground", "border-input"];

function chip(label: string, pressed: boolean, onPress: () => void): HTMLButtonElement {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = label;
  button.setAttribute("aria-pressed", String(pressed));
  button.className = "px-2.5 py-0.5 rounded-full text-xs border transition-colors";
  button.classList.add(...(pressed ? PRESSED : UNPRESSED));
  button.addEventListener("click", onPress);
  return button;
}

function render(): void {
  const people = members();
  const names = new Map(people.map((m) => [m.id, m.name]));

  const bulk = $("assign-bulk");
  if (bulk) {
    bulk.textContent = "";
    const label = document.createElement("span");
    label.className = "text-xs text-muted-foreground";
    label.textContent = "全部給：";
    bulk.appendChild(label);
    bulk.appendChild(chip("共同", false, () => setAll(null)));
    for (const m of people) bulk.appendChild(chip(m.name, false, () => setAll(m.id)));
  }

  const list = $("assign-lines");
  if (list) {
    list.textContent = "";
    lines.forEach((line, i) => {
      if (!(line.price > 0)) return;
      const item = document.createElement("li");
      item.className = "rounded-lg border border-border p-2 space-y-1.5";

      const head = document.createElement("div");
      head.className = "flex items-center justify-between gap-2 text-sm text-foreground";
      const name = document.createElement("span");
      name.className = "min-w-0 truncate";
      name.textContent = line.name_zh || line.name;
      if (line.name_zh && line.name_zh !== line.name) name.title = line.name;
      const price = document.createElement("span");
      price.className = "shrink-0 tabular-nums";
      price.textContent = line.price.toLocaleString();
      head.append(name, price);

      const choices = document.createElement("div");
      choices.className = "flex flex-wrap gap-1";
      choices.setAttribute("role", "group");
      choices.setAttribute("aria-label", `${name.textContent} 給誰`);
      const owner = owners[i] ?? null;
      choices.appendChild(chip("共同", owner === null, () => setOwner(i, null)));
      for (const m of people) choices.appendChild(chip(m.name, owner === m.id, () => setOwner(i, m.id)));

      item.append(head, choices);
      list.appendChild(item);
    });
  }

  const totalsEl = $("assign-totals");
  if (totalsEl) {
    const totals = assignTotals(lines, owners, sharedIds(), formTotal());
    const parts = people
      .filter((m) => totals.has(m.id))
      .map((m) => `${names.get(m.id)} 約 ${(totals.get(m.id) ?? 0).toLocaleString()}`);
    totalsEl.textContent = parts.length
      ? `預估：${parts.join("・")}（稅金和折扣按比例攤進各項）`
      : "";
  }
}

function setOwner(index: number, owner: string | null): void {
  owners[index] = owner;
  writeItems();
  render();
}

function setAll(owner: string | null): void {
  owners = lines.map(() => owner);
  writeItems();
  render();
}

function showPanel(show: boolean): void {
  $("assign-panel")?.classList.toggle("hidden", !show);
  if (show) {
    writeItems();
    render();
  }
}

// refreshAssignOffer shows 逐項分攤 for the receipt in the form now, and hides
// and unticks it when the lines or the total no longer allow one.
export function refreshAssignOffer(): void {
  const count = assignOffer(lines, formTotal());
  const row = $("assign-row");
  row?.classList.toggle("hidden", count === 0);
  const box = toggle();
  if (box && count === 0) box.checked = false;
  showPanel(count > 0 && !!box?.checked);
}

// resetAssign starts over from the lines in the form, every line shared: a new
// scan, or a cleared form, which has none.
export function resetAssign(): void {
  const raw = ($("receipt-items") as HTMLInputElement | null)?.value ?? "";
  let parsed: unknown = null;
  try {
    parsed = raw ? JSON.parse(raw) : null;
  } catch {
    parsed = null;
  }
  lines = Array.isArray(parsed) ? (parsed as AssignLine[]) : [];
  owners = lines.map(() => null);
  const box = toggle();
  if (box) box.checked = false;
  refreshAssignOffer();
}

export function setupAssign(): void {
  const box = toggle();
  const split = $("split-toggle") as HTMLInputElement | null;
  box?.addEventListener("change", () => {
    if (box.checked && split) split.checked = false;
    showPanel(box.checked);
  });
  split?.addEventListener("change", () => {
    if (split.checked && box?.checked) {
      box.checked = false;
      showPanel(false);
    }
  });
  // Who is ticked decides who shares the 共同 lines.
  $("participants")?.addEventListener("change", () => {
    if (box?.checked) render();
  });
}

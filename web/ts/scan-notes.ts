// What a person should know about a scanned receipt before filing it: that its
// day could not be used, and that the day already has an expense of the same
// amount. The second is asked again whenever the day, the total or the currency
// in the form changes, and both go with the receipt.
import { apiUrl, tripId } from "./api.js";
import { isEditing } from "./fields.js";
import { onOverview } from "./overview.js";
import type { TelegramContext } from "./telegram.js";

const $ = (id: string) => document.getElementById(id);
const value = (id: string) => ($(id) as HTMLInputElement | null)?.value ?? "";

function show(id: string, text: string): void {
  const note = $(id);
  if (!note) return;
  note.textContent = text;
  note.classList.toggle("hidden", text === "");
}

// The note about the day holds for one receipt at the day it was given.
let dayNote = { token: "", day: "", text: "" };

export function noteScannedDay(text: string): void {
  dayNote = { token: value("receipt-token"), day: value("date-input"), text };
  refresh();
}

const CHECK_DELAY_MS = 400;

let ctx: TelegramContext = { tg: null, currentUserId: null, initData: "" };
let asked = "";
let timer: ReturnType<typeof setTimeout> | undefined;

function refresh(): void {
  const token = isEditing() ? "" : value("receipt-token");
  const day = value("date-input");
  show("day-note", token !== "" && token === dayNote.token && day === dayNote.day ? dayNote.text : "");

  const total = value("price");
  const receipt =
    token !== "" && day !== "" && Number(total) > 0
      ? new URLSearchParams({ day, total, currency: value("currency-input") }).toString()
      : "";
  // Another receipt with the same numbers is asked about again: the first may have been filed since.
  const key = receipt && `${token}?${receipt}`;
  if (key === asked) return;
  asked = key;
  show("duplicate-note", "");
  clearTimeout(timer);
  if (key) timer = setTimeout(() => void check(key, receipt), CHECK_DELAY_MS);
}

async function check(key: string, receipt: string): Promise<void> {
  try {
    const params = { ...Object.fromEntries(new URLSearchParams(receipt)), trip_id: tripId() };
    const res = await fetch(apiUrl("/api/receipt/duplicate", ctx, params));
    if (!res.ok) throw new Error(`Duplicate check failed: ${res.status}`);
    const { note } = (await res.json()) as { note: string };
    if (key === asked) show("duplicate-note", note);
  } catch (e) {
    // The warning is a help, not a gate: without it the receipt can still be filed.
    console.warn("Could not look for an earlier filing:", e);
  }
}

export function setupScanNotes(context: TelegramContext): void {
  ctx = context;
  onOverview(refresh);
}

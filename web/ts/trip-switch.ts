// Switching the trip loads the page again. An expense not filed yet, a scanned
// receipt above all, is kept over that: finding the receipt under the wrong trip
// is a common reason to switch.
import type { AssignLine } from "./assign.js";
import { apiUrl, tripId } from "./api.js";
import { restore, unsaved } from "./draft.js";
import type { Draft } from "./draft.js";
import { formatDate, isEditing, setDate } from "./fields.js";
import { noteScannedDay } from "./scan-notes.js";
import type { TelegramContext } from "./telegram.js";

const KEY = "noccounting_unsaved";

interface Kept {
  trip: string;
  draft: Draft;
  // photo is the small picture beside the amount; the receipt's own is on the server under its token.
  photo: string;
  // dayUnpicked says the day follows from the receipt, so the new trip decides it again.
  dayUnpicked: boolean;
  everyone: boolean;
}

const $ = (id: string) => document.getElementById(id);

export function keepForm(trip: string): void {
  const draft = unsaved();
  if (!draft) return;
  const canvas = $("scan-photo") as HTMLCanvasElement | null;
  const shown = canvas?.classList.contains("hidden") === false;
  const members = document.querySelectorAll('#participants input[name="participants"]').length;
  const kept: Kept = {
    trip,
    everyone: draft.people.length === members,
    draft: { ...draft, photo: null },
    photo: shown ? canvas!.toDataURL("image/jpeg", 0.8) : "",
    dayUnpicked:
      Boolean(draft.plain["receipt-token"]) &&
      (draft.date === draft.plain["receipt-day"] || $("day-note")?.classList.contains("hidden") === false),
  };
  try {
    sessionStorage.setItem(KEY, JSON.stringify(kept));
  } catch (e) {
    console.warn("Could not keep the form over the trip switch:", e);
  }
}

function take(): Kept | null {
  try {
    const raw = sessionStorage.getItem(KEY);
    sessionStorage.removeItem(KEY);
    const kept = raw ? (JSON.parse(raw) as Kept) : null;
    return kept?.trip === tripId() ? kept : null;
  } catch {
    return null;
  }
}

// forMembers takes the people who are not on this trip off the lines and the
// split; with nobody left, or everyone before, it is shared by everyone.
export function forMembers(draft: Draft, members: string[], wasEveryone: boolean): Draft {
  const people = wasEveryone ? [] : draft.people.filter((id) => members.includes(id));
  const plain = { ...draft.plain };
  // A new trip is a new expense to TREK, which would answer a used id with the old one.
  delete plain["request-id"];
  if (plain["receipt-items"]) {
    const lines = (JSON.parse(plain["receipt-items"]) as AssignLine[]).map(({ participants, ...line }) =>
      participants?.every((id) => members.includes(id)) ? { ...line, participants } : line,
    );
    plain["receipt-items"] = JSON.stringify(lines);
  }
  return { ...draft, plain, people: people.length > 0 ? people : members, rate: "" };
}

function photoBlob(dataUrl: string): Blob | null {
  const encoded = dataUrl.split(",")[1];
  if (!encoded) return null;
  return new Blob([Uint8Array.from(atob(encoded), (c) => c.charCodeAt(0))], { type: "image/jpeg" });
}

export function putBackForm(ctx: TelegramContext): void {
  const kept = take();
  if (!kept) return;
  try {
    putBack(ctx, kept);
  } catch (e) {
    // The page opens with an empty form rather than not at all.
    console.warn("Could not put the form back after the trip switch:", e);
  }
}

function putBack(ctx: TelegramContext, kept: Kept): void {
  const boxes = document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]');
  const members = Array.from(boxes).map((box) => box.value);
  restore(ctx, { ...forMembers(kept.draft, members, kept.everyone), photo: photoBlob(kept.photo) });
  if (kept.dayUnpicked) void decideDay(ctx);
}

async function decideDay(ctx: TelegramContext): Promise<void> {
  const value = (id: string) => ($(id) as HTMLInputElement | null)?.value ?? "";
  const [token, before] = [value("receipt-token"), value("date-input")];
  try {
    const res = await fetch(apiUrl("/api/receipt/day", ctx, { printed: value("receipt-day"), trip_id: tripId() }));
    if (!res.ok) throw new Error(`Receipt day failed: ${res.status}`);
    const { shopped_at, day_note } = (await res.json()) as { shopped_at: string; day_note: string };
    if (isEditing() || value("receipt-token") !== token || value("date-input") !== before) return;
    setDate(shopped_at || formatDate(new Date()));
    noteScannedDay(day_note);
  } catch (e) {
    console.warn("Could not work out the receipt's day on this trip:", e);
  }
}

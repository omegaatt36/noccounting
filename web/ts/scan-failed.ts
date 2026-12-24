// A photo that could not be read is not taken again: it can be sent once more, or
// go with an expense typed by hand. One taken in the page is nowhere else, not even
// in the phone's gallery.
import { resetLines } from "./assign.js";
import { isEditing, refreshSplitOffer } from "./fields.js";
import { onOverview, showScanPhoto } from "./overview.js";
import { showToast } from "./toast.js";

const $ = (id: string) => document.getElementById(id);

export interface FailedScan {
  why: string;
  // again sends the photo once more; null when the answer would be the same.
  again: (() => void) | null;
  // token is the photo's on the server, empty when it never got there.
  token: string;
  photo: Blob;
}

let failed: FailedScan | null = null;

// failedText is what the notice says, after what can still be done.
export function failedText({ why, again, token }: Pick<FailedScan, "why" | "again" | "token">): string {
  if (!again && !token) return why;
  return `${why}，照片還留著`;
}

function render(): void {
  // While a filed expense is edited the form is not this receipt's.
  $("scan-failed")?.classList.toggle("hidden", !failed || isEditing());
  if (!failed) return;
  const text = $("scan-failed-text");
  if (text) text.textContent = failedText(failed);
  $("scan-retry-btn")?.classList.toggle("hidden", !failed.again);
  $("scan-by-hand-btn")?.classList.toggle("hidden", !failed.token);
}

export function offerFailedScan(scan: FailedScan): void {
  failed = scan;
  render();
  // The notice is on the 記帳 page, which may not be the one showing.
  if (isEditing() || $("view-form")?.classList.contains("hidden")) showToast(scan.why, "回到記帳頁可以再試一次");
}

export function hideFailedScan(): void {
  failed = null;
  render();
}

// fillByHand puts the photo with whatever is in the form, without the lines of a
// receipt it may be replacing.
function fillByHand({ token, photo }: FailedScan): void {
  const set = (id: string, value: string) => {
    const field = $(id) as HTMLInputElement | null;
    if (field) field.value = value;
  };
  set("receipt-token", token);
  set("receipt-items", "");
  void showScanPhoto(photo);
  resetLines();
  refreshSplitOffer();
  $("name")?.focus();
}

export function setupFailedScan(): void {
  $("scan-retry-btn")?.addEventListener("click", () => failed?.again?.());
  $("scan-by-hand-btn")?.addEventListener("click", () => {
    if (failed) fillByHand(failed);
    hideFailedScan();
  });
  $("scan-drop-btn")?.addEventListener("click", hideFailedScan);
  onOverview(render);
}

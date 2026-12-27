import type { TelegramContext } from "./telegram.js";
import { haptic, setupMainButton, setMainButtonLoading } from "./telegram.js";
import { saveDefaults } from "./storage.js";
import {
  updateExchangeRateVisibility,
  fetchExchangeRate,
} from "./exchange-rate.js";
import { tripCurrency, tripId, appReady } from "./api.js";
import { showToast } from "./toast.js";
import { setupChoiceGroups } from "./a11y.js";
import { doneFiling, dropDraft, scanWaiting, setupWaitingScan, startFiling, whenFormIsFree } from "./draft.js";
import {
  clearFields,
  formatDate,
  isEditing,
  refreshSplitOffer,
  renewRequestId,
  resetDayAndPeople,
  selectTab,
  setDate,
  setMoreCategoriesExpanded,
} from "./fields.js";
import { resetLines, setupLines } from "./assign.js";
import { editsUnshared, setDetailsOpen, setupOverview, showScanPhoto } from "./overview.js";
import { setupCameraButton } from "./camera.js";
import { noteScannedDay, setupScanNotes } from "./scan-notes.js";
import { hideFailedScan, offerFailedScan, setupFailedScan } from "./scan-failed.js";

const $ = (id: string) => document.getElementById(id);

function activeCategoryLabel(): string {
  const categoryInput = $("category-input") as HTMLInputElement | null;
  const val = categoryInput?.value || "food";
  const trigger = document.querySelector?.(
    `#category-tabs [data-slot=tabs-trigger][data-templ-value="${val}"]`,
  ) as HTMLElement | null;
  if (trigger?.dataset?.categoryLabel) {
    return trigger.dataset.categoryLabel;
  }
  const text = trigger?.textContent?.trim() ?? "";
  const parts = text.split(/\s+/);
  return parts[parts.length - 1] || "餐飲";
}

function validateField(
  fieldId: string,
  errorId: string,
  check: (value: string) => boolean,
): boolean {
  const field = document.getElementById(fieldId) as HTMLInputElement | null;
  const errorEl = document.getElementById(errorId);
  if (!field) return true;

  const isValid = check(field.value);
  field.classList.toggle("border-destructive", !isValid);
  field.setAttribute("aria-invalid", String(!isValid));
  errorEl?.classList.toggle("hidden", isValid);
  return isValid;
}

function validateName(): boolean {
  return validateField("name", "name-error", (v) => v.trim().length > 0);
}

function validatePrice(): boolean {
  return validateField("price", "price-error", (v) => {
    const n = parseInt(v, 10);
    return !isNaN(n) && n > 0;
  });
}

// An expense is shared between the people ticked, so with nobody ticked there is
// nobody to owe anything. One stored that way may stay so.
function validateParticipants(): boolean {
  const boxes = document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]');
  const ok = boxes.length === 0 || editsUnshared() || Array.from(boxes).some((box) => box.checked);
  document.getElementById("participants-error")?.classList.toggle("hidden", ok);
  if (!ok) setDetailsOpen(true);
  return ok;
}

function ensureDefaultName(): void {
  const nameField = document.getElementById("name") as HTMLInputElement | null;
  if (nameField && nameField.value.trim().length === 0 && !isEditing()) {
    nameField.value = activeCategoryLabel();
  }
}

function validateForm(): boolean {
  ensureDefaultName();
  const nameOk = validateName();
  const priceOk = validatePrice();
  const participantsOk = validateParticipants();
  return nameOk && priceOk && participantsOk;
}

function failureMessage(status: number): string {
  switch (status) {
    case 0:
      return "網路連線有問題，內容已保留，請稍後再試";
    case 403:
      return "驗證失敗，請關閉後重新開啟";
    case 429:
      return "操作太頻繁，請稍候一分鐘再試";
    default:
      return "伺服器暫時有問題，內容已保留，請稍後再試";
  }
}

// A phone photo is several megabytes, far more than the receipt needs, and its
// orientation may sit in metadata the server does not read. Drawing it onto a
// canvas applies that orientation and shrinks it, by its shorter side so a long
// receipt keeps its width.
const RECEIPT_SHORT_EDGE = 1600;
const RECEIPT_LONG_EDGE = 4096;
const RECEIPT_QUALITY = 0.85;

// Formats the server and the model read as they are, so a file the browser
// cannot draw may still go up untouched when it is one of these.
const READABLE_RECEIPT_TYPES = ["image/jpeg", "image/png", "image/webp", "image/gif"];

// UNREADABLE_RECEIPT is what a person is told when the browser cannot open
// their photo, as with an iPhone's HEIC in a desktop browser.
export const UNREADABLE_RECEIPT = "這個瀏覽器打不開這種照片格式（例如 iPhone 的 HEIC），請改選 JPEG 或 PNG 的照片";

// shrinkReceipt answers null for a photo the browser cannot decode and that
// nothing downstream could read either: stored as it is, it would show as a
// broken picture and the model could not scan it.
export async function shrinkReceipt(file: File): Promise<Blob | null> {
  const asIs = READABLE_RECEIPT_TYPES.includes(file.type) ? file : null;
  try {
    const bitmap = await createImageBitmap(file, { imageOrientation: "from-image" });
    const scale = Math.min(
      1,
      RECEIPT_SHORT_EDGE / Math.min(bitmap.width, bitmap.height),
      RECEIPT_LONG_EDGE / Math.max(bitmap.width, bitmap.height),
    );
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(bitmap.width * scale));
    canvas.height = Math.max(1, Math.round(bitmap.height * scale));
    canvas.getContext("2d")?.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
    bitmap.close();

    const blob = await new Promise<Blob | null>((resolve) =>
      canvas.toBlob(resolve, "image/jpeg", RECEIPT_QUALITY),
    );
    return blob ?? asIs;
  } catch {
    return asIs;
  }
}

interface Scan {
  success?: boolean;
  error?: string;
  summary?: string;
  total?: number;
  currency?: string;
  category?: string;
  method?: string;
  shopped_at?: string;
  receipt_day?: string;
  day_note?: string;
  receipt_token?: string;
  receipt_items?: unknown[];
}

// showScan fills the form with a scanned receipt. What this receipt does not say
// is not left over from the one it replaces.
function showScan(data: Scan, photo: Blob): void {
  const field = (id: string) => $(id) as HTMLInputElement | null;
  const token = field("receipt-token");
  const replaces = (token?.value ?? "") !== "";

  const name = field("name");
  if (name && (data.summary || replaces)) name.value = data.summary ?? "";
  const price = field("price");
  if (price && (data.total || replaces)) {
    price.value = data.total ? String(data.total) : "";
    const display = $("numpad-display");
    if (display) display.textContent = price.value || "0";
  }

  if (token) token.value = data.receipt_token || "";
  const items = field("receipt-items");
  if (items) items.value = data.receipt_items?.length ? JSON.stringify(data.receipt_items) : "";
  void showScanPhoto(photo);
  setDetailsOpen(false);
  resetLines();
  refreshSplitOffer();

  if (data.currency) selectTab("currency-tabs", data.currency);
  if (data.category) selectTab("category-tabs", data.category);
  if (data.method) selectTab("method-tabs", data.method);

  // A day the last scan set was not picked by hand, so it goes with that receipt.
  const printed = field("receipt-day");
  const day = data.shopped_at || (field("date-input")?.value === printed?.value ? formatDate(new Date()) : "");
  if (day) setDate(day);
  if (printed) printed.value = data.receipt_day ?? "";
  // The note says the form is at today, which a day picked by hand before the scan is not.
  noteScannedDay(field("date-input")?.value === formatDate(new Date()) ? (data.day_note ?? "") : "");

  validateName();
  validatePrice();
}

// Two photos can be read at once, and the later one is the one that counts.
let latestScan = 0;
let scanRunning = false;

// Switching the trip loads the page again, and with it goes a receipt that is
// still being read or waits for the form. It is caught before the picker's own handler.
function keepTripWhileScanning(evt: Event): void {
  const select = evt.target as HTMLSelectElement;
  if (select.id !== "trip-select" || !(scanRunning || scanWaiting())) return;
  evt.stopPropagation();
  select.value = tripId();
  showToast("先不換旅行", "還有收據沒放進表單，放進去之後再換");
}

// typedSince remembers what is typed as a scan starts and answers whether an
// expense has been typed since, or stands there with its name and its price. A photo taken in place of the receipt in the form
// was asked for, whatever was changed on that one.
function typedSince(): () => boolean {
  const read = () => ["name", "price"].map((id) => ($(id) as HTMLInputElement | null)?.value.trim() ?? "");
  const token = () => ($("receipt-token") as HTMLInputElement | null)?.value ?? "";
  const [before, replaced] = [read(), token()];
  return () => {
    if (replaced !== "" && token() === replaced) return false;
    const now = read();
    return now.every((value) => value !== "") || now.some((value, i) => value !== "" && value !== before[i]);
  };
}

function setupReceiptUpload(ctx: TelegramContext): void {
  const receiptFileInput = document.getElementById(
    "receipt-file-input",
  ) as HTMLInputElement | null;
  const scanStatus = document.getElementById("scan-status");

  if (!receiptFileInput) return;

  // The numpad says when it changes the total, and a new total can make a
  // scanned receipt splittable or not.
  document.getElementById("price")?.addEventListener("input", refreshSplitOffer);

  const scan = async (file: File): Promise<void> => {
    const mine = ++latestScan;
    const blocked = typedSince();
    scanRunning = true;
    scanStatus?.classList.replace("hidden", "flex");
    haptic(ctx, "impact", "medium");

    try {
      hideFailedScan();
      const receipt = await shrinkReceipt(file);
      if (!receipt) {
        showToast("無法讀取照片", UNREADABLE_RECEIPT);
        haptic(ctx, "notification", "error");
        return;
      }
      const formData = new FormData();
      formData.append("receipt", receipt, "receipt.jpg");
      if (ctx.initData) {
        formData.append("init_data", ctx.initData);
      }
      const currentTrip = tripId();
      if (currentTrip) {
        formData.append("trip_id", currentTrip);
      }

      const res = await fetch("/api/receipt/analyze", {
        method: "POST",
        body: formData,
      });

      const data = (await res.json()) as Scan;
      if (mine !== latestScan) return;
      if (!res.ok || !data.success) {
        const again = res.status >= 500 || res.status === 429 ? () => void scan(file) : null;
        offerFailedScan({ why: data.error || "收據辨識失敗", again, token: data.receipt_token ?? "", photo: receipt });
        haptic(ctx, "notification", "error");
        return;
      }

      if (!whenFormIsFree(() => showScan(data, receipt), blocked) && isEditing()) {
        showToast("收據辨識好了", "改完這筆後，回到記帳頁就會看到", "success");
      }
      haptic(ctx, "notification", "success");
    } catch (err) {
      console.error("Receipt upload error:", err);
      if (mine !== latestScan) return;
      offerFailedScan({ why: "上傳收據失敗", again: () => void scan(file), token: "", photo: file });
      haptic(ctx, "notification", "error");
    } finally {
      if (mine === latestScan) {
        scanRunning = false;
        scanStatus?.classList.replace("flex", "hidden");
        receiptFileInput.value = "";
      }
    }
  };

  receiptFileInput.addEventListener("change", () => {
    const file = receiptFileInput.files?.[0];
    if (file) void scan(file);
  });
  setupCameraButton(ctx, "receipt-camera-btn", "receipt-file-input", (photo) => void scan(photo));
}

export function setupEventListeners(ctx: TelegramContext): void {
  setupReceiptUpload(ctx);
  setupWaitingScan();
  document.addEventListener("change", keepTripWhileScanning, true);
  setupLines();
  setupChoiceGroups();

  const todayBtn = document.getElementById("date-today-btn");
  const yesterdayBtn = document.getElementById("date-yesterday-btn");
  const dateInput = document.getElementById(
    "date-input",
  ) as HTMLInputElement | null;

  todayBtn?.addEventListener("click", () => {
    setDate(formatDate(new Date()));
    haptic(ctx, "impact", "light");
  });
  yesterdayBtn?.addEventListener("click", () => {
    const yesterday = new Date();
    yesterday.setDate(yesterday.getDate() - 1);
    setDate(formatDate(yesterday));
    haptic(ctx, "impact", "light");
  });

  dateInput?.addEventListener("change", () => setDate(dateInput.value));

  if (dateInput && !dateInput.value) {
    setDate(formatDate(new Date()));
  }
  renewRequestId();

  // A Mini App left open overnight still shows yesterday as today. A date nobody
  // touched moves on when the app comes back; one that was picked stays.
  let autoDate = formatDate(new Date());
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible" || isEditing()) return;
    const today = formatDate(new Date());
    if (today !== autoDate && dateInput?.value === autoDate) setDate(today);
    autoDate = today;
  });

  const moreCategoriesBtn = document.getElementById("more-categories-btn");
  moreCategoriesBtn?.addEventListener("click", () => {
    const expanded = moreCategoriesBtn.getAttribute("aria-expanded") === "true";
    setMoreCategoriesExpanded(!expanded);
    haptic(ctx, "impact", "light");
  });

  document
    .querySelectorAll("#category-tabs [data-slot=tabs-trigger]")
    .forEach((trigger) => {
      trigger.addEventListener("click", () => {
        const value = (trigger as HTMLElement).dataset.templValue || "";
        const input = $("category-input") as HTMLInputElement | null;
        if (input) input.value = value;
        haptic(ctx, "impact", "light");
      });
    });

  document
    .querySelectorAll("#method-tabs [data-slot=tabs-trigger]")
    .forEach((trigger) => {
      trigger.addEventListener("click", () => {
        const value = (trigger as HTMLElement).dataset.templValue || "";
        const input = $("method-input") as HTMLInputElement | null;
        if (input) input.value = value;
        haptic(ctx, "impact", "light");
      });
    });

  document
    .querySelectorAll("#currency-tabs [data-slot=tabs-trigger]")
    .forEach((trigger) => {
      trigger.addEventListener("click", () => {
        const value = (trigger as HTMLElement).dataset.templValue || "";
        const input = $("currency-input") as HTMLInputElement | null;
        if (input) input.value = value;
        haptic(ctx, "impact", "light");
        updateExchangeRateVisibility();
        // The rate shown belongs to one direction of the pair; the new currency
        // needs its own. An expense being edited keeps the rate it was filed with.
        if (value !== tripCurrency() && !isEditing()) fetchExchangeRate(ctx);
      });
    });

  const nameInput = document.getElementById("name");
  if (nameInput) {
    nameInput.addEventListener("blur", () => {
      if (isEditing() || (nameInput as HTMLInputElement).value.trim().length > 0) {
        validateName();
      }
    });
  }

  const fetchRateBtn = $("fetch-rate-btn");
  if (fetchRateBtn) {
    fetchRateBtn.addEventListener("click", () => {
      haptic(ctx, "impact", "medium");
      fetchExchangeRate(ctx);
    });
  }

  const form = $("expense-form");
  const submitBtn = $("submit-btn");

  setupMainButton(ctx, () => {
    if (!appReady() || !validateForm()) return;
    setMainButtonLoading(ctx, true);
    (
      document.getElementById("expense-form") as HTMLFormElement
    )?.requestSubmit();
  });

  if (form && submitBtn) {
    // A filed expense can be opened while the answer is on its way, so what was
    // sent is remembered instead of read from the form when the answer comes.
    let sentEdit = false;
    let sentId = "";
    form.addEventListener("submit", () => {
      ensureDefaultName();
    }, true);

    form.addEventListener("htmx:before:request", (e: Event) => {
      if (!appReady() || !validateForm()) {
        e.preventDefault();
        (submitBtn as HTMLButtonElement).disabled = !appReady();
        submitBtn.querySelector(".btn-text")?.classList.remove("hidden");
        submitBtn.querySelector(".btn-loading")?.classList.add("hidden");
        return;
      }
      sentEdit = isEditing();
      if (!sentEdit) startFiling();
      sentId = ($("request-id") as HTMLInputElement | null)?.value ?? "";
      (submitBtn as HTMLButtonElement).disabled = true;
      submitBtn.querySelector(".btn-text")?.classList.add("hidden");
      submitBtn.querySelector(".btn-loading")?.classList.remove("hidden");
      setMainButtonLoading(ctx, true);
    });

    form.addEventListener("htmx:finally:request", ((e: Event) => {
      const detail = (e as CustomEvent<{ ctx: { response?: { status: number } } }>).detail;
      (submitBtn as HTMLButtonElement).disabled = !appReady();
      submitBtn.querySelector(".btn-text")?.classList.remove("hidden");
      submitBtn.querySelector(".btn-loading")?.classList.add("hidden");
      setMainButtonLoading(ctx, false);

      const toastTrigger = $("toast-trigger");
      const success = toastTrigger?.dataset.success === "true";

      const status = detail.ctx.response?.status ?? 0;
      if (status >= 200 && status < 300 && success) {
        haptic(ctx, "notification", "success");
        document.dispatchEvent(new CustomEvent("expense-saved"));
        if (sentEdit) {
          document.dispatchEvent(new CustomEvent("expense-edited"));
        } else if (isEditing()) {
          dropDraft(sentId);
        } else {
          saveDefaults();
          clearFields();
          resetDayAndPeople();
          $("name")?.focus();
        }
      } else {
        haptic(ctx, "notification", "error");
        // A 2xx answer carries its own error toast. Anything else was never
        // swapped in, so without this the form would just sit there.
        if (status < 200 || status >= 300) {
          showToast(sentEdit ? "儲存失敗" : "新增失敗", failureMessage(status));
        }
      }
      if (!sentEdit) doneFiling();
    }) as EventListener);
  }
  setupScanNotes(ctx);
  setupFailedScan();
  setupOverview(ctx);
}

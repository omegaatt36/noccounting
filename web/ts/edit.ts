import { apiUrl, tripId } from "./api.js";
import { setupCameraButton } from "./camera.js";
import { updateExchangeRateVisibility } from "./exchange-rate.js";
import { lendForm, returnForm } from "./draft.js";
import { clearFields, editingId, resetDayAndPeople, selectTab, setDate } from "./fields.js";
import { restoreDefaults } from "./storage.js";
import { refreshOverview } from "./overview.js";
import { confirmAction, haptic } from "./telegram.js";
import type { TelegramContext } from "./telegram.js";
import { showToast } from "./toast.js";
import { switchView } from "./navigation.js";
import { shrinkReceipt, UNREADABLE_RECEIPT } from "./form.js";

const $ = (id: string) => document.getElementById(id);

interface EditData {
  id: string;
  name: string;
  price: number;
  currency: string;
  exchange_rate: string;
  category: string;
  method: string;
  paid_by: string;
  several_payers: boolean;
  participants: string[];
  split_locked: boolean;
  shopped_at: string;
  has_receipt: boolean;
}

// A payer outside the user mapping has no entry in the picker, and neither have
// several at once. This one stands for them, and posts nothing, which keeps them
// as they are.
const ORIGINAL_PAYER = "original-payer";

function dropOriginalPayer(): void {
  document.querySelector(`#paid-by-select option[data-role="${ORIGINAL_PAYER}"]`)?.remove();
}

function setEditMode(editing: boolean): void {
  const title = editing ? "編輯消費" : "新增消費";
  const heading = $("form-title");
  if (heading) heading.textContent = title;
  $("edit-bar")?.classList.toggle("hidden", !editing);
  $("receipt-row")?.classList.toggle("hidden", editing);
  $("receipt-edit-row")?.classList.toggle("hidden", !editing);
  refreshOverview();
}

// lockFields keeps the fields from being changed that each person's own amount
// hangs on: what they owe when split is set, what they paid when payers is. The
// rate, the payer and the people are not posted either while they are locked: a
// payer or a person with no entry on this page would otherwise read as taken off.
function lockFields(split: boolean, payers: boolean): void {
  // An expense that is both says only what the split keeps from being changed,
  // which includes all that the payers do.
  $("split-lock-note")?.classList.toggle("hidden", !split);
  $("payers-lock-note")?.classList.toggle("hidden", split || !payers);
  for (const block of document.querySelectorAll<HTMLElement>("#expense-form [data-split-lock]")) {
    block.inert = split || (payers && block.hasAttribute("data-payers-lock"));
  }
  const payer = $("paid-by-select") as HTMLSelectElement | null;
  if (payer) payer.disabled = split || payers;
  for (const field of document.querySelectorAll<HTMLInputElement>(
    '#exchange-rate-input, #participants input[name="participants"]',
  )) {
    field.disabled = split;
  }
  const label = $("participants-label");
  if (label) label.textContent = split ? "分攤的人" : "平分給";
}

// showReceipt loads the expense's receipt photo through the server, which
// fetches it from TREK; with none it hides the picture and leaves the button.
function showReceipt(ctx: TelegramContext, id: string, hasReceipt: boolean): void {
  const preview = $("receipt-preview") as HTMLImageElement | null;
  if (!preview) return;
  const note = $("receipt-preview-note");
  note?.classList.add("hidden");
  // A photo this browser cannot draw (an iPhone's HEIC outside Safari) says so
  // instead of showing as a broken picture.
  preview.onerror = () => {
    preview.classList.add("hidden");
    note?.classList.remove("hidden");
  };
  if (!hasReceipt || !id) {
    preview.classList.add("hidden");
    preview.removeAttribute("src");
    return;
  }
  // The query changes after an upload, so the new photo is not served from cache.
  preview.src = apiUrl("/api/expense/receipt", ctx, { id, trip_id: tripId(), v: String(Date.now()) });
  preview.classList.remove("hidden");
}

async function attachReceipt(ctx: TelegramContext, file: File): Promise<void> {
  const id = editingId();
  if (!id) return;
  const indicator = $("receipt-attach-indicator");
  indicator?.classList.remove("hidden");
  try {
    const receipt = await shrinkReceipt(file);
    if (!receipt) {
      haptic(ctx, "notification", "error");
      showToast("無法讀取照片", UNREADABLE_RECEIPT);
      return;
    }
    const form = new FormData();
    form.append("receipt", receipt, "receipt.jpg");
    form.append("id", id);
    if (ctx.initData) form.append("init_data", ctx.initData);
    form.append("trip_id", tripId());
    const res = await fetch("/api/expense/receipt", { method: "POST", body: form });
    const data = (await res.json()) as { success?: boolean; error?: string };
    if (!res.ok || !data.success) {
      haptic(ctx, "notification", "error");
      showToast("附上失敗", data.error || "附上收據失敗，請稍後再試");
      return;
    }
  } catch (e) {
    console.error("Failed to attach the receipt:", e);
    haptic(ctx, "notification", "error");
    showToast("附上失敗", "附上收據失敗，請稍後再試");
    return;
  } finally {
    indicator?.classList.add("hidden");
  }
  haptic(ctx, "notification", "success");
  showToast("已附上收據", "", "success");
  showReceipt(ctx, id, true);
  // The list redraws so the row shows that it now has a receipt.
  document.dispatchEvent(new CustomEvent("expense-saved"));
}

function fill(data: EditData): void {
  const set = (id: string, value: string) => {
    const field = $(id) as HTMLInputElement | null;
    if (field) field.value = value;
  };

  // The id comes first: while it is set the currency tab leaves the rate alone.
  set("expense-id", data.id);
  clearFields();
  set("name", data.name);
  set("price", String(data.price));
  const display = $("numpad-display");
  if (display) display.textContent = String(data.price);

  selectTab("currency-tabs", data.currency);
  selectTab("category-tabs", data.category);
  selectTab("method-tabs", data.method);

  set("exchange-rate-input", data.exchange_rate);
  const status = $("rate-status");
  if (status) status.textContent = data.exchange_rate ? "(原值)" : "";
  updateExchangeRateVisibility();

  const payer = $("paid-by-select") as HTMLSelectElement | null;
  dropOriginalPayer();
  if (payer) {
    const known = Array.from(payer.options).some((opt) => opt.value === data.paid_by);
    if (data.paid_by !== "" && known && !data.several_payers) {
      payer.value = data.paid_by;
    } else {
      const original = new Option(data.several_payers ? "多人" : "原付款人", "");
      original.dataset.role = ORIGINAL_PAYER;
      payer.add(original, 0);
      payer.value = "";
    }
  }

  const chosen = new Set(data.participants);
  $("unshared-note")?.classList.toggle("hidden", chosen.size > 0);
  for (const box of document.querySelectorAll<HTMLInputElement>('#participants input[name="participants"]')) {
    box.checked = chosen.has(box.value);
  }
  setDate(data.shopped_at);
}

function enterEdit(ctx: TelegramContext, data: EditData): void {
  lendForm();
  fill(data);
  lockFields(data.split_locked, data.several_payers);
  setEditMode(true);
  showReceipt(ctx, data.id, data.has_receipt);
  switchView("form");
}

async function leaveEdit(ctx: TelegramContext): Promise<void> {
  const id = $("expense-id") as HTMLInputElement | null;
  if (id) id.value = "";
  clearFields();
  lockFields(false, false);
  $("unshared-note")?.classList.add("hidden");
  setEditMode(false);
  showReceipt(ctx, "", false);

  const rate = $("exchange-rate-input") as HTMLInputElement | null;
  if (rate) rate.value = "";
  dropOriginalPayer();
  resetDayAndPeople();
  await restoreDefaults(updateExchangeRateVisibility);
  // Unless another expense was opened while the defaults were read.
  if (!editingId()) returnForm(ctx);
}

async function deleteExpense(ctx: TelegramContext): Promise<void> {
  const id = editingId();
  if (!id || !(await confirmAction(ctx, "確定要刪除這筆消費嗎？"))) return;

  const name = ($("name") as HTMLInputElement | null)?.value ?? "";
  try {
    const res = await fetch(apiUrl("/api/expense", ctx, { id, trip_id: tripId() }), {
      method: "DELETE",
    });
    if (!res.ok) throw new Error(`Delete failed: ${res.status}`);
  } catch (e) {
    console.error("Failed to delete the expense:", e);
    haptic(ctx, "notification", "error");
    showToast("刪除失敗", "刪除消費失敗，請稍後再試");
    return;
  }

  haptic(ctx, "notification", "success");
  showToast("已刪除", name, "success");
  document.dispatchEvent(new CustomEvent("expense-saved"));
  await leaveEdit(ctx);
  switchView("list");
}

export function setupEdit(ctx: TelegramContext): void {
  document.addEventListener("click", (evt) => {
    const target = evt.target instanceof Element ? evt.target : null;

    const row = target?.closest<HTMLElement>("[data-edit]");
    if (row?.dataset.edit) {
      enterEdit(ctx, JSON.parse(row.dataset.edit) as EditData);
    } else if (target?.closest('[data-action="cancel-edit"]')) {
      void leaveEdit(ctx).then(() => switchView("list"));
    } else if (target?.closest('[data-action="delete-expense"]')) {
      void deleteExpense(ctx);
    }
  });

  const attachInput = $("receipt-attach-input") as HTMLInputElement | null;
  attachInput?.addEventListener("change", () => {
    const file = attachInput.files?.[0];
    attachInput.value = "";
    if (file) void attachReceipt(ctx, file);
  });
  setupCameraButton(ctx, "receipt-attach-camera-btn", "receipt-attach-input", (photo) => void attachReceipt(ctx, photo));

  document.addEventListener("expense-edited", () => {
    void leaveEdit(ctx).then(() => switchView("list"));
  });
}

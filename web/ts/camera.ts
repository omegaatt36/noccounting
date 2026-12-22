import type { TelegramContext } from "./telegram.js";
import { haptic } from "./telegram.js";
import { appReady } from "./api.js";
import { showToast } from "./toast.js";

const $ = (id: string) => document.getElementById(id);

const PHOTO_QUALITY = 0.92;

// Telegram for Android answers every file input with the system picker and never
// reads `capture`, and on current Android that picker offers only the gallery.
// Its WebView does grant getUserMedia, so the camera is run inside the page.
// Other clients keep the file input, which already offers the camera on iOS.
export function needsInPageCamera(ctx: TelegramContext): boolean {
  return Boolean(ctx.tg?.platform?.startsWith("android") && navigator.mediaDevices?.getUserMedia);
}

// takePhoto shows the camera until a picture is taken, and answers null when the
// person backs out or the camera cannot be opened.
export function takePhoto(ctx: TelegramContext): Promise<File | null> {
  const sheet = $("camera-sheet");
  const video = $("camera-video") as HTMLVideoElement | null;
  const shutter = $("camera-shutter") as HTMLButtonElement | null;
  const cancel = $("camera-cancel") as HTMLButtonElement | null;
  if (!sheet || !video || !shutter || !cancel || !sheet.classList.contains("hidden")) {
    return Promise.resolve(null);
  }

  return new Promise((resolve) => {
    let stream: MediaStream | null = null;
    let closed = false;
    const opener = document.activeElement as HTMLElement | null;
    const backButton = ctx.tg?.BackButton;

    function close(photo: File | null): void {
      if (closed) return;
      closed = true;
      stream?.getTracks().forEach((track) => track.stop());
      video!.srcObject = null;
      shutter!.disabled = true;
      sheet!.classList.add("hidden");
      sheet!.classList.remove("flex");
      shutter!.removeEventListener("click", shoot);
      cancel!.removeEventListener("click", back);
      video!.removeEventListener("playing", ready);
      document.removeEventListener("visibilitychange", leave);
      document.removeEventListener("keydown", escape);
      backButton?.offClick(back);
      backButton?.hide();
      if (appReady()) ctx.tg?.MainButton.show();
      opener?.focus();
      resolve(photo);
    }

    function back(): void {
      close(null);
    }

    function escape(e: KeyboardEvent): void {
      if (e.key === "Escape") back();
    }

    // Leaving the app must let go of the camera. Only once it is running: the
    // permission prompt may itself hide the page.
    function leave(): void {
      if (document.visibilityState === "hidden" && stream) back();
    }

    function ready(): void {
      shutter!.disabled = false;
    }

    function shoot(): void {
      const canvas = document.createElement("canvas");
      canvas.width = video!.videoWidth;
      canvas.height = video!.videoHeight;
      if (canvas.width === 0 || canvas.height === 0) return;
      shutter!.disabled = true;
      canvas.getContext("2d")?.drawImage(video!, 0, 0);
      haptic(ctx, "impact", "medium");
      canvas.toBlob(
        (blob) => close(blob ? new File([blob], "receipt.jpg", { type: "image/jpeg" }) : null),
        "image/jpeg",
        PHOTO_QUALITY,
      );
    }

    function fail(err: unknown): void {
      if (closed) return;
      console.warn("Camera unavailable:", err);
      showToast("無法開啟相機", "請允許 Telegram 使用相機，或改從相簿選照片");
      haptic(ctx, "notification", "error");
      close(null);
    }

    shutter.addEventListener("click", shoot);
    cancel.addEventListener("click", back);
    video.addEventListener("playing", ready);
    document.addEventListener("visibilitychange", leave);
    document.addEventListener("keydown", escape);
    // The MainButton is Telegram's, outside the page, and would file the form
    // from under the camera.
    ctx.tg?.MainButton.hide();
    backButton?.onClick(back);
    backButton?.show();
    sheet.classList.remove("hidden");
    sheet.classList.add("flex");
    cancel.focus();

    // The largest frame the camera has: a long receipt needs the pixels, and
    // shrinkReceipt scales it down afterwards.
    navigator.mediaDevices
      .getUserMedia({
        audio: false,
        video: { facingMode: { ideal: "environment" }, width: { ideal: 4096 }, height: { ideal: 2160 } },
      })
      .then((opened) => {
        if (closed) {
          opened.getTracks().forEach((track) => track.stop());
          return;
        }
        stream = opened;
        video.srcObject = opened;
        return video.play();
      })
      .catch(fail);
  });
}

// setupCameraButton reveals the button where the file input cannot open the
// camera, renames the input's label to what it still does there, and hands each
// picture taken to onPhoto.
export function setupCameraButton(
  ctx: TelegramContext,
  buttonId: string,
  inputId: string,
  onPhoto: (photo: File) => void,
): void {
  const button = $(buttonId);
  if (!button || !needsInPageCamera(ctx)) return;

  button.classList.remove("hidden");
  button.classList.add("inline-flex");
  const label = document.querySelector<HTMLElement>(`label[for="${inputId}"] [data-gallery-label]`);
  if (label) label.textContent = label.dataset.galleryLabel ?? label.textContent;

  button.addEventListener("click", () => {
    void takePhoto(ctx).then((photo) => {
      if (photo) onPhoto(photo);
    });
  });
}

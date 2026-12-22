import { test } from "node:test";
import assert from "node:assert/strict";

function element() {
  const classes = new Set(["hidden"]);
  return Object.assign(new EventTarget(), {
    disabled: true,
    focus() {},
    classList: {
      add: (...names) => names.forEach((name) => classes.add(name)),
      remove: (...names) => names.forEach((name) => classes.delete(name)),
      contains: (name) => classes.has(name),
    },
  });
}

const elements = {};
for (const id of ["camera-sheet", "camera-shutter", "camera-cancel"]) elements[id] = element();
elements["camera-video"] = Object.assign(element(), { srcObject: null, videoWidth: 1080, videoHeight: 1920, play: async () => {} });

globalThis.document = Object.assign(new EventTarget(), {
  activeElement: null,
  visibilityState: "visible",
  body: { dataset: {} },
  getElementById: (id) => elements[id] ?? null,
  querySelector: () => null,
  querySelectorAll: () => [],
  createElement: () => ({
    getContext: () => ({ drawImage() {} }),
    toBlob: (done, type) => done(new Blob(["jpeg"], { type })),
  }),
});

let open = async () => {
  throw new Error("not set");
};
Object.defineProperty(globalThis, "navigator", { value: { mediaDevices: { getUserMedia: (c) => open(c) } } });

const { needsInPageCamera, takePhoto } = await import("../../internal/app/webapp/static/camera.js");

const ctx = { tg: null, currentUserId: null, initData: "" };

function camera() {
  const track = { stopped: false, stop() { this.stopped = true; } };
  return { track, stream: { getTracks: () => [track] } };
}

const settle = () => new Promise((resolve) => setImmediate(resolve));

test("only Telegram for Android needs the in-page camera", () => {
  const on = (platform) => needsInPageCamera({ tg: { platform } });
  assert.equal(on("android"), true);
  assert.equal(on("android_x"), true);
  assert.equal(on("ios"), false);
  assert.equal(on("weba"), false);
  assert.equal(needsInPageCamera(ctx), false);
});

test("a picture is returned as a JPEG and the camera is let go", async () => {
  const { track, stream } = camera();
  open = async () => stream;
  const taken = takePhoto(ctx);
  await settle();
  elements["camera-video"].dispatchEvent(new Event("playing"));
  assert.equal(elements["camera-shutter"].disabled, false);
  elements["camera-shutter"].dispatchEvent(new Event("click"));
  const photo = await taken;
  assert.equal(photo.type, "image/jpeg");
  assert.equal(track.stopped, true);
  assert.equal(elements["camera-sheet"].classList.contains("hidden"), true);
});

test("backing out before the camera opens still stops it", async () => {
  const { track, stream } = camera();
  let grant;
  open = () => new Promise((resolve) => (grant = resolve));
  const taken = takePhoto(ctx);
  elements["camera-cancel"].dispatchEvent(new Event("click"));
  assert.equal(await taken, null);
  grant(stream);
  await settle();
  assert.equal(track.stopped, true);
});

test("a refused camera closes the sheet", async () => {
  open = async () => {
    throw new Error("NotAllowedError");
  };
  assert.equal(await takePhoto(ctx), null);
  assert.equal(elements["camera-sheet"].classList.contains("hidden"), true);
});

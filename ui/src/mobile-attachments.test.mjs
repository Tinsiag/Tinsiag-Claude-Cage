import test from "node:test";
import assert from "node:assert/strict";
import { splitAttachments, withAttachments } from "./mobile-cli/attachments.mjs";

globalThis.location = { pathname: "/" };
const { encodeCanvas } = await import("./mobile-cli/desktop-photo-upload.mjs");
const { preparePhoto } = await import("./mobile-cli/session-photos.mjs");

const path = "/home/u/.local/share/workbench/cli-attachments/11111111-1111-4111-8111-111111111111/" + "a".repeat(32) + ".jpg";

test("an outgoing message shows its pictures instead of their paths", () => {
  const sent = withAttachments("看这个", [path, path]);
  assert.equal(sent.match(/<attached_image path="[^"]+" \/>/g).length, 2);
  assert.deepEqual(splitAttachments(sent), { text: "看这个", count: 2 });
  assert.deepEqual(splitAttachments(withAttachments("", [path])), { text: "", count: 1 });
});

test("other text stays as written", () => {
  for (const text of ["", undefined, "plain", '<attached_image path="/etc/passwd" />', "  indented"])
    assert.deepEqual(splitAttachments(text), { text: text ?? "", count: 0 });
});

test("a chosen picture is read once, and a lost one says so", async () => {
  let reads = 0;
  const png = Uint8Array.of(0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1);
  const file = { type: "image/png", arrayBuffer: async () => { reads++; return png.buffer; } };
  assert.deepEqual(await preparePhoto(file), png);
  assert.equal(reads, 1);
  const gone = { type: "image/jpeg", arrayBuffer: async () => { throw new DOMException("changed", "NotReadableError"); } };
  await assert.rejects(preparePhoto(gone), { message: "无法读取选中的图片。" });
});

test("a picture is encoded without waiting for idle time", t => {
  t.after(() => { delete globalThis.document; });
  let url = "data:image/jpeg;base64,/9j/AA==";
  globalThis.document = { createElement: () => ({ getContext: () => ({ drawImage() {} }), toDataURL: () => url }) };
  assert.deepEqual(encodeCanvas({}, 4, 3, "image/jpeg", 0.86), Uint8Array.of(0xff, 0xd8, 0xff, 0));
  url = "data:,";
  assert.throws(() => encodeCanvas({}, 0, 0, "image/jpeg", 0.86), { message: "图片转换失败。" });
});

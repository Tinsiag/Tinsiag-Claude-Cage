import test from "node:test";
import assert from "node:assert/strict";
import { cleanPNG, splitAttachments, withAttachments } from "./mobile-cli/attachments.mjs";

globalThis.location = { pathname: "/" };
const { encodeCanvas } = await import("./mobile-cli/desktop-photo-upload.mjs");
const { prepareAttachment, preparePhoto, uploadToChat, uploadToSession } = await import("./mobile-cli/session-photos.mjs");

const path = "/home/u/.local/share/workbench/cli-attachments/11111111-1111-4111-8111-111111111111/" + "a".repeat(32) + ".jpg";

const picture = { kind: "image", path }, report = { kind: "file", path: path.slice(0, -4) + "/报告 1.pdf" };

function png(...chunks) {
  const parts = [[0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]];
  for (const [kind, text] of chunks) {
    const data = [...new TextEncoder().encode(text)];
    parts.push([0, 0, 0, data.length], [...kind].map(c => c.charCodeAt(0)), data, [1, 2, 3, 4]);
  }
  return Uint8Array.from(parts.flat());
}

test("an outgoing message shows its pictures and files instead of their paths", () => {
  const sent = withAttachments("看这个", [picture, picture, report]);
  assert.equal(sent.match(/<attached_image path="[^"]+" \/>/g).length, 2);
  assert.deepEqual(splitAttachments(sent), { text: "看这个", count: 2, files: ["报告 1.pdf"] });
  assert.deepEqual(splitAttachments(withAttachments("", [picture])), { text: "", count: 1, files: [] });
});

test("a screenshot leaves the phone without what describes it", async () => {
  const described = png(["IHDR", "size"], ["tEXt", "Author\0me"], ["eXIf", "place"], ["tIME", "now"], ["iTXt", "xmp"], ["IDAT", "pixels"], ["IEND", ""], ["tEXt", "after the end"]);
  const plain = png(["IHDR", "size"], ["IDAT", "pixels"], ["IEND", ""]);
  assert.deepEqual(cleanPNG(described), plain);
  assert.deepEqual(cleanPNG(plain), plain);
  assert.equal(cleanPNG(described.subarray(0, 60)), null);
  const file = { type: "image/png", size: described.length, arrayBuffer: async () => described.slice().buffer };
  assert.deepEqual(await prepareAttachment(file), { kind: "image", bytes: plain });
});

test("a file keeps its name and content, and a picture this phone cannot read is sent as one", async () => {
  const bytes = Uint8Array.of(1, 2, 3), arrayBuffer = async () => bytes.slice().buffer;
  assert.deepEqual(await prepareAttachment({ type: "application/pdf", name: "a.pdf", size: 3, arrayBuffer }), { kind: "file", name: "a.pdf", bytes });
  assert.deepEqual(await prepareAttachment({ type: "image/heic", name: "b.heic", size: 3, arrayBuffer }), { kind: "file", name: "b.heic", bytes });
  await assert.rejects(prepareAttachment({ type: "video/mp4", name: "c.mp4", size: 21 * 1024 * 1024, arrayBuffer: () => assert.fail("read a file that is too large") }), { message: "单个文件不能超过 20 MB。" });
  await assert.rejects(prepareAttachment({ type: "", name: "d", size: 0, arrayBuffer: async () => new ArrayBuffer(0) }), { message: "所选文件为空。" });
});

test("uploads name a file, to a session and to the chat", async t => {
  const bodies = [], before = globalThis.fetch;
  t.after(() => { globalThis.fetch = before; });
  globalThis.fetch = async (url, { body }) => {
    const sent = JSON.parse(body), piece = sent.upload || sent;
    bodies.push([url, sent.op, piece.op, piece.name]);
    const reply = { start: { upload_id: "u", chunk_size: 45056 }, chunk: { received: 3 }, finish: { path: "/stored" } }[piece.op];
    return new Response(JSON.stringify(reply), { headers: { "Content-Type": "application/json" } });
  };
  const bytes = Uint8Array.of(1, 2, 3);
  assert.equal(await uploadToSession("s", { bytes, name: "a.pdf" }), "/stored");
  assert.equal(await uploadToChat({ bytes }), "/stored");
  assert.deepEqual(bodies, [
    ["/api/mobile/cli/sessions/s/attachments", "start", "start", "a.pdf"], ["/api/mobile/cli/sessions/s/attachments", "chunk", "chunk", undefined], ["/api/mobile/cli/sessions/s/attachments", "finish", "finish", undefined],
    ["/api/mobile/desktop/chat", "attach", "start", undefined], ["/api/mobile/desktop/chat", "attach", "chunk", undefined], ["/api/mobile/desktop/chat", "attach", "finish", undefined]]);
});

test("pieces go several at a time, and the first failure ends the rest", async () => {
  const bytes = Uint8Array.from({ length: 45056 * 5 + 7 }, (_, i) => i % 251), seen = [];
  let under = 0, most = 0, fail = false;
  const request = async (_, { body, signal }) => {
    if (body.op === "start") return { upload_id: "u", chunk_size: 45056, parallel: 4 };
    if (body.op !== "chunk") { seen.push(body.op); return { ok: true, path: "/stored" }; }
    most = Math.max(most, ++under);
    await new Promise(resolve => setTimeout(resolve, 5 + (body.offset / 45056) % 3 * 5));
    under--;
    if (signal.aborted) throw new DOMException("Aborted", "AbortError");
    if (fail && body.offset === 45056) throw Object.assign(new Error("no room"), { status: 503 });
    seen.push([body.offset, atob(body.data).length]);
    return { received: 1 };
  };
  const { uploadDesktopPhoto } = await import("./mobile-cli/desktop-photo-upload.mjs"), progress = [];
  await uploadDesktopPhoto({ endpoint: "", bytes, request, onProgress: value => progress.push(value) });
  assert.equal(most, 4);
  assert.deepEqual(seen.slice(0, -1).sort((a, b) => a[0] - b[0]), [0, 1, 2, 3, 4, 5].map(n => [n * 45056, n < 5 ? 45056 : 7]));
  assert.equal(seen.at(-1), "finish");
  assert.equal(progress.at(-1), 1);
  assert.ok(progress.every((value, index) => !index || value >= progress[index - 1]));
  fail = true; seen.length = 0;
  await assert.rejects(uploadDesktopPhoto({ endpoint: "", bytes, request }), { message: "no room" });
  assert.equal(seen.at(-1), "cancel");
  assert.ok(!seen.includes("finish"));
});

test("other text stays as written", () => {
  for (const text of ["", undefined, "plain", '<attached_image path="/etc/passwd" />', "  indented"])
    assert.deepEqual(splitAttachments(text), { text: text ?? "", count: 0, files: [] });
});

test("a chosen picture is read once, and a lost one says so", async () => {
  let reads = 0;
  const shot = png(["IHDR", "size"], ["IDAT", "pixels"], ["IEND", ""]);
  const file = { type: "image/png", arrayBuffer: async () => { reads++; return shot.slice().buffer; } };
  assert.deepEqual(await preparePhoto(file), shot);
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

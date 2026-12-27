import { mobileText } from "./language.mjs";
import { cleanPNG } from "./attachments.mjs";
import { desktopRequest } from "./transport.mjs";

const DEFAULT_CHUNK_SIZE = 44 * 1024;
const MAX_PNG_BYTES = 20 * 1024 * 1024;
const PASSTHROUGH_PNG_BYTES = 8 * 1024 * 1024;
const MAX_LONG_EDGE = 2048;

export function encodeBase64(bytes) {
  let binary = "";
  const step = 0x4000;
  for (let i = 0; i < bytes.length; i += step) {
    const slice = bytes.subarray(i, Math.min(i + step, bytes.length));
    binary += String.fromCharCode(...slice);
  }
  return btoa(binary);
}

export function isPNGHeader(bytes) {
  return bytes.length >= 8 &&
    bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47 &&
    bytes[4] === 0x0d && bytes[5] === 0x0a && bytes[6] === 0x1a && bytes[7] === 0x0a;
}

export async function decodeImageSource(file) {
  if (typeof createImageBitmap === "function") {
    try {
      const bitmap = await createImageBitmap(file);
      return {
        source: bitmap,
        width: bitmap.width,
        height: bitmap.height,
        close: () => bitmap.close?.(),
      };
    } catch {
      // Fall back to HTMLImageElement when a WebView rejects createImageBitmap on HEIC/etc.
    }
  }
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = url;
    await img.decode();
    return {
      source: img,
      width: img.naturalWidth || img.width,
      height: img.naturalHeight || img.height,
      close: () => {},
    };
  } finally {
    URL.revokeObjectURL(url);
  }
}

export function encodeCanvas(source, width, height, type, quality) {
  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error(mobileText("当前浏览器无法转换图片格式。"));
  ctx.drawImage(source, 0, 0, width, height);
  // Not toBlob: Chromium leaves that to idle time and Android's WebView has
  // none to give, so each picture waited for its four second limit.
  const encoded = canvas.toDataURL(type, quality).split(";base64,")[1];
  if (!encoded) throw new Error(mobileText("图片转换失败。"));
  return Uint8Array.from(atob(encoded), character => character.charCodeAt(0));
}
const renderCanvasPNG = (source, width, height) => encodeCanvas(source, width, height, "image/png");

export async function preparePhotoPNG(file) {
  if (!file || typeof file.arrayBuffer !== "function") {
    throw new Error(mobileText("无法读取选中的图片。"));
  }
  const raw = new Uint8Array(await file.arrayBuffer());
  if (!raw.length) throw new Error(mobileText("所选图片为空。"));
  // Small ones stay as they are, except for what describes them.
  const clean = isPNGHeader(raw) && raw.length <= PASSTHROUGH_PNG_BYTES && cleanPNG(raw);
  if (clean) return clean;
  const decoded = await decodeImageSource(file);
  try {
    if (!decoded.width || !decoded.height) throw new Error(mobileText("图片尺寸无效。"));
    let scale = Math.min(1, MAX_LONG_EDGE / Math.max(decoded.width, decoded.height));
    for (let attempt = 0; attempt < 4; attempt++) {
      const width = Math.max(1, Math.round(decoded.width * scale));
      const height = Math.max(1, Math.round(decoded.height * scale));
      const png = renderCanvasPNG(decoded.source, width, height);
      if (png.length <= MAX_PNG_BYTES) return png;
      scale *= 0.72;
    }
    throw new Error(mobileText("图片过大，超出 20 MB 上限。"));
  } finally {
    decoded.close();
  }
}

export async function uploadDesktopPhoto({
  sessionId,
  endpoint = "/" + sessionId + "/upload",
  bytes,
  name, // of a file; a picture has none
  request = desktopRequest,
  signal,
  onProgress,
}) {
  if (!(bytes instanceof Uint8Array) || bytes.length === 0) {
    throw new Error(mobileText("图片数据无效。"));
  }
  if (bytes.length > MAX_PNG_BYTES) {
    throw new Error(mobileText("单张图片不能超过 20 MB。"));
  }
  const started = await request(endpoint, {
    body: { op: "start", size: bytes.length, ...(name ? { name } : {}) },
    signal,
  });
  const uploadId = started?.upload_id;
  if (!uploadId) throw new Error(mobileText("主机未确认图片上传。"));
  const chunkSize = Number.isInteger(started.chunk_size) && started.chunk_size >= 4096 && started.chunk_size <= 48 * 1024
    ? started.chunk_size
    : DEFAULT_CHUNK_SIZE;
  // Each piece waits for its answer, which takes a second over a relay. A
  // computer that takes them in any order gets several at a time.
  const lanes = Number.isInteger(started.parallel) ? Math.min(Math.max(started.parallel, 1), 6) : 1;
  const failed = new AbortController();
  const stop = () => failed.abort();
  signal?.addEventListener("abort", stop, { once: true });
  let finished = false;
  try {
    let next = 0, received = 0;
    const lane = async () => {
      while (next < bytes.length) {
        if (signal?.aborted || failed.signal.aborted) throw new DOMException("Aborted", "AbortError");
        const offset = next, end = next = Math.min(offset + chunkSize, bytes.length);
        await request(endpoint, {
          body: { op: "chunk", upload_id: uploadId, offset, data: encodeBase64(bytes.subarray(offset, end)) },
          signal: failed.signal,
        });
        received += end - offset;
        onProgress?.(received / bytes.length);
      }
    };
    // The first failure ends the others and is the one reported.
    let reason;
    await Promise.allSettled(Array.from({ length: lanes }, () => lane().catch(error => { reason ??= error; stop(); })));
    if (reason) throw reason;
    if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
    const reply = await request(endpoint, {
      body: { op: "finish", upload_id: uploadId },
      signal,
    });
    finished = true;
    onProgress?.(1);
    return reply;
  } catch (error) {
    if (!finished) {
      void request(endpoint, { body: { op: "cancel", upload_id: uploadId } }).catch(() => {});
    }
    throw error;
  } finally { signal?.removeEventListener("abort", stop); }
}

export async function uploadDesktopPhotoBatch({
  sessionId,
  items,
  prepare = preparePhotoPNG,
  request = desktopRequest,
  signal,
  onUpdate,
  settleMs = 180,
}) {
  const total = items.length;
  let completed = 0;
  for (let index = 0; index < total; index++) {
    if (signal?.aborted) {
      return { completed, remaining: items.slice(index), aborted: true, error: "" };
    }
    const item = items[index];
    onUpdate?.({ active: true, total, current: index + 1, completed, percent: 0, error: "", remaining: items.slice(index) });
    try {
      const bytes = item.bytes ?? await prepare(item.file);
      item.bytes = bytes;
      await uploadDesktopPhoto({
        sessionId,
        bytes,
        request,
        signal,
        onProgress: ratio => {
          onUpdate?.({
            active: true,
            total,
            current: index + 1,
            completed,
            percent: Math.round(ratio * 100),
            error: "",
            remaining: items.slice(index),
          });
        },
      });
      completed++;
      if (index + 1 < total && settleMs > 0) {
        await new Promise(resolve => setTimeout(resolve, settleMs));
      }
    } catch (error) {
      if (signal?.aborted || error?.name === "AbortError") {
        return { completed, remaining: items.slice(index), aborted: true, error: "" };
      }
      const message = error?.status === 404
        ? mobileText("这台电脑尚不支持手机相册传图，请更新电脑端 Cage。")
        : (error?.message || mobileText("图片添加失败，请重试。"));
      const remaining = items.slice(index);
      onUpdate?.({ active: false, total, current: index + 1, completed, percent: 0, error: message, remaining });
      return { completed, remaining, aborted: false, error: message };
    }
  }
  onUpdate?.({ active: false, total, current: total, completed, percent: 100, error: "", remaining: [] });
  return { completed, remaining: [], aborted: false, error: "" };
}

import { mobileText } from "./language.mjs";
import { decodeImageSource, encodeCanvas, isPNGHeader, uploadDesktopPhoto } from "./desktop-photo-upload.mjs";
import { request, sessionPath } from "./transport.mjs";

const longEdge = 2048, keepPNG = 2 * 1024 * 1024;

// Screenshots stay sharp as PNG while small; photos become a JPEG that the
// link carries in a second or two. Encoding again also drops their location.
// Android refuses a chosen file once its album entry changes, so read it only
// here, as soon as it is chosen.
export async function preparePhoto(file) {
  const raw = new Uint8Array(await file.arrayBuffer().catch(() => { throw new Error(mobileText("无法读取选中的图片。")); }));
  if (!raw.length) throw new Error(mobileText("所选图片为空。"));
  const png = isPNGHeader(raw);
  if (png && raw.length <= keepPNG) return raw;
  const image = await decodeImageSource(new Blob([raw], { type: file.type }));
  try {
    if (!image.width || !image.height) throw new Error(mobileText("图片尺寸无效。"));
    const scale = Math.min(1, longEdge / Math.max(image.width, image.height));
    const size = [Math.max(1, Math.round(image.width * scale)), Math.max(1, Math.round(image.height * scale))];
    return encodeCanvas(image.source, ...size, "image/jpeg", 0.86);
  } finally { image.close(); }
}

export async function uploadPhoto(sessionID, bytes, { signal, onProgress } = {}) {
  const reply = await uploadDesktopPhoto({
    endpoint: sessionPath(sessionID) + "/attachments", bytes, request, signal, onProgress,
  });
  if (!reply?.path) throw new Error(mobileText("主机未确认图片上传。"));
  return reply.path;
}

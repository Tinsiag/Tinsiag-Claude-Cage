import { mobileText } from "./language.mjs";
import { cleanPNG, fileSizeLimit } from "./attachments.mjs";
import { decodeImageSource, encodeCanvas, isPNGHeader, uploadDesktopPhoto } from "./desktop-photo-upload.mjs";
import { chatRequest, request, sessionPath } from "./transport.mjs";

const longEdge = 2048, keepPNG = 2 * 1024 * 1024;

// Android refuses a chosen file once its album entry changes, so read it only
// here, as soon as it is chosen.
const read = async (file, message) => new Uint8Array(await file.arrayBuffer().catch(() => { throw new Error(message); }));

// Screenshots stay sharp as PNG while small; photos become a JPEG that the
// link carries in a second or two. Either way only the pixels leave the phone:
// not the place, the time or the camera.
async function redraw(raw, type) {
  if (!raw.length) throw new Error(mobileText("所选图片为空。"));
  const png = isPNGHeader(raw);
  const small = png && raw.length <= keepPNG && cleanPNG(raw);
  if (small) return small;
  const image = await decodeImageSource(new Blob([raw], { type }));
  try {
    if (!image.width || !image.height) throw new Error(mobileText("图片尺寸无效。"));
    const scale = Math.min(1, longEdge / Math.max(image.width, image.height));
    const size = [Math.max(1, Math.round(image.width * scale)), Math.max(1, Math.round(image.height * scale))];
    return encodeCanvas(image.source, ...size, "image/jpeg", 0.86);
  } finally { image.close(); }
}

export const preparePhoto = async file => redraw(await read(file, mobileText("无法读取选中的图片。")), file.type);

// A picture is sent as one if this phone can read its format. Anything else
// goes to the computer over the encrypted link and is cleaned there.
export async function prepareAttachment(file) {
  if (file.size > fileSizeLimit && !file.type.startsWith("image/")) throw new Error(mobileText("单个文件不能超过 20 MB。"));
  const raw = await read(file, mobileText("无法读取选中的文件。"));
  if (file.type.startsWith("image/")) {
    try { return { kind: "image", bytes: await redraw(raw, file.type) }; } catch { /* sent as a file */ }
  }
  if (!raw.length) throw new Error(mobileText("所选文件为空。"));
  if (raw.length > fileSizeLimit) throw new Error(mobileText("单个文件不能超过 20 MB。"));
  return { kind: "file", bytes: raw, name: file.name || "file" };
}

async function upload({ bytes, name }, endpoint, send, { signal, onProgress }) {
  const reply = await uploadDesktopPhoto({ endpoint, bytes, name, request: send, signal, onProgress });
  if (!reply?.path) throw new Error(mobileText("主机未确认上传。"));
  return reply.path;
}

export const uploadToSession = (sessionID, prepared, options = {}) => upload(prepared, sessionPath(sessionID) + "/attachments", request, options);

// The chat of Claude Desktop has one address for everything.
export const uploadToChat = (prepared, options = {}) => upload(prepared, "",
  (_, { body, signal }) => chatRequest("", { body: { id: crypto.randomUUID(), op: "attach", upload: body }, signal }), options);

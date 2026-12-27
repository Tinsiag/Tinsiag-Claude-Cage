// What a phone adds to a message is stored as a file outside the project; the
// message names it for Claude, and the host turns that name back into a
// picture or the name of a file for the phone.
const tag = /\s*<attached_(image|file) path="[^"\n]*\/cli-attachments\/([^"\n]+)" \/>/g;
export const attachmentLimit = 6;
export const fileSizeLimit = 20 * 1024 * 1024;

export function withAttachments(text, sent) {
  return [text, ...sent.map(({ kind, path }) => `<attached_${kind} path="${path}" />`)].filter(Boolean).join("\n\n");
}

export function splitAttachments(text = "") {
  const files = [];
  let count = 0;
  const rest = text.replace(tag, (_, kind, path) => {
    if (kind === "image") count++; else files.push(path.slice(path.lastIndexOf("/") + 1));
    return "";
  });
  return count || files.length ? { text: rest.trim(), count, files } : { text, count, files };
}

export function sizeLabel(bytes) {
  return bytes >= 1024 * 1024 ? (bytes / 1024 / 1024).toFixed(1) + " MB" : Math.max(1, Math.round(bytes / 1024)) + " KB";
}

// The parts of a PNG that draw it. All others describe it: the program and
// device it was made with, its author, the time and the place.
const drawn = new Set(["IHDR", "PLTE", "IDAT", "IEND", "cHRM", "gAMA", "iCCP", "sRGB", "pHYs", "sBIT", "bKGD", "tRNS", "hIST", "acTL", "fcTL", "fdAT", "cICP", "mDCV", "cLLI"]);

// Returns the picture without its description, or null if it is not intact.
export function cleanPNG(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const parts = [bytes.subarray(0, 8)];
  for (let at = 8; at + 12 <= bytes.length;) {
    const end = at + 12 + view.getUint32(at);
    if (end > bytes.length) return null;
    const kind = String.fromCharCode(...bytes.subarray(at + 4, at + 8));
    if (drawn.has(kind)) parts.push(bytes.subarray(at, end));
    at = end;
    if (kind !== "IEND") continue;
    const clean = new Uint8Array(parts.reduce((sum, part) => sum + part.length, 0));
    let offset = 0;
    for (const part of parts) { clean.set(part, offset); offset += part.length; }
    return clean;
  }
  return null;
}

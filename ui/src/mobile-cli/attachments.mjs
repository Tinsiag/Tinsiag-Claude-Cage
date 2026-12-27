// A picture travels as a file of the session; the message names it for Claude
// and the host turns that name back into a picture for the phone.
const tag = /\s*<attached_image path="[^"\n]*\/cli-attachments\/[^"\n]+" \/>/g;
export const attachmentLimit = 6;

export function withAttachments(text, paths) {
  return [text, ...paths.map(path => `<attached_image path="${path}" />`)].filter(Boolean).join("\n\n");
}

export function splitAttachments(text = "") {
  const count = text.match(tag)?.length || 0;
  return count ? { text: text.replace(tag, "").trim(), count } : { text, count };
}

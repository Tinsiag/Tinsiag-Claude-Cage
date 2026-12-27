import { mergeLive } from "./live-session.mjs";
import { retryableSessionError, sessionRetryDelay, sessionRetryLimit } from "./session-recovery.mjs";

export const chatTextLimit = 32 << 10;

// The list of chats arrives only when it changed. A new connection keeps the
// known one until then.
export function mergeChat(current, reply) {
  const next = mergeLive(current, reply);
  return next && { ...next, chats: reply.chats || current?.chats || null };
}

export function chatQuery(known, failures) {
  if (!known) return "?live=1";
  return (failures ? "?live=now" : "?live=1") + "&after=" + known.seq + "&epoch=" + known.epoch;
}

// A repeated request keeps its identity, so the computer carries it out once.
export async function runChatCommand({ command, epoch, send, wait }) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await send(attempt === 1 || !epoch ? command : { ...command, again: epoch });
    } catch (error) {
      if (!retryableSessionError(error) || attempt > sessionRetryLimit) throw error;
      await wait(sessionRetryDelay(attempt));
    }
  }
}

const letters = text => String(text || "").replace(/[^\p{L}\p{N}]+/gu, "");

// A message on its way is shown until the computer's own copy arrives.
export function pendingShown(pending, last) {
  if (!pending) return false;
  if (!last || last.id === pending.after) return true;
  return !pending.sent && letters(last.prompt) !== letters(pending.text);
}

// closed: Desktop is not running; opening: it starts; retry: ask again after
// `delay`; otherwise the user has to act first.
export function chatProblem(error, failures) {
  if (error.status === 412) return { kind: "closed", message: error.message, delay: 5000 };
  if (error.status === 425) return { kind: "opening", message: "", delay: 1000 };
  if (retryableSessionError(error) && failures <= sessionRetryLimit) return { kind: "retry", message: "", delay: sessionRetryDelay(failures) };
  return { kind: "failed", message: error.message, delay: null };
}

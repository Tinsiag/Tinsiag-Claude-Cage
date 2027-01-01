import { mobileText } from "./language.mjs";
import { splitAttachments } from "./attachments.mjs";
export const activeTurn = (status) => status === "running" || status === "stopping" || status === "queued";
export const abnormalTurn = (status) => status === "stopped" || status === "failed" || status === "interrupted";

export function activeTurnIdForQueue(snapshot, pendingSubmission) {
  const last = snapshot?.turns?.at(-1);
  if (activeTurn(last?.status) && last?.id) return last.id;
  if (pendingSubmission?.request_id) return pendingSubmission.request_id;
  return null;
}

export function canSendImmediately({
  running,
  busy,
  confirming,
  uncertain,
  readProgress,
  readError,
  waitingSync,
  queueLength,
  queuePaused,
}) {
  return Boolean(
    !running &&
    !busy &&
    !confirming &&
    !uncertain &&
    !readProgress &&
    !readError &&
    !waitingSync &&
    queueLength === 0 &&
    !queuePaused
  );
}

// Messages of a session that belongs to Claude Desktop go through its window:
// one it runs now, and one it ran last that nothing else has continued.
export function inDesktop(session) {
  return Boolean(session?.claude_desktop || session?.origin === "desktop" && !session.running && session.can_send === false);
}

// Desktop's transcript assigns its own IDs. Count matching notes from before
// the POST, so an older copy of the same text cannot stand in for this one.
function echoCount(turn, receipt) {
  return (turn?.items || []).filter(item => {
    if (item.type !== "user") return false;
    // Queue entries for pictures have no text until Claude reads them.
    if (item.images?.length || item.files?.length || (item.waiting && !item.text)) return receipt.attached;
    return item.text === receipt.prompt;
  }).length;
}

export function desktopReceipt(message, turn, receipts) {
  const { text, count, files } = splitAttachments(message.text);
  const receipt = { request_id: message.request_id, text: message.text, turn: turn.id, prompt: text, attached: Boolean(count || files.length) };
  const prior = receipts.findLast(entry => entry.turn === turn.id &&
    (receipt.attached ? entry.attached : !entry.attached && entry.prompt === text));
  return { ...receipt, occurrence: Math.max(echoCount(turn, receipt), prior?.occurrence || 0) + 1 };
}

export function desktopEchoed(receipt, turn) {
  return receipt.turn === turn?.id && echoCount(turn, receipt) >= receipt.occurrence;
}

// Only an acknowledged, held message needs a temporary copy. A live update
// can arrive either side of the HTTP receipt. Never add a turn to the feed.
export function reconcileDesktopReceipts(receipts, turn, acknowledged, held) {
  const next = [];
  for (let receipt of receipts) {
    if (receipt.request_id === acknowledged) {
      if (!held) continue;
      receipt = { ...receipt, delivered: true };
    }
    if (!receipt.delivered || (activeTurn(turn?.status) && turn.id === receipt.turn && !desktopEchoed(receipt, turn))) next.push(receipt);
  }
  return next.length === receipts.length && !acknowledged ? receipts : next;
}

export function canDrainQueue({
  visible,
  ready,
  session,
  desktop = false,
  note = false,
  running,
  busy,
  confirming,
  uncertain,
  readProgress,
  readError,
  waitingSync,
  queueLength,
  queuePaused,
}) {
  return Boolean(
    visible &&
    ready &&
    session &&
    !session.single_turn &&
    !session.paused &&
    (desktop || session.can_send !== false) &&
    (!running || (desktop && note)) &&
    !busy &&
    !confirming &&
    !uncertain &&
    !readProgress &&
    !readError &&
    !waitingSync &&
    !queuePaused &&
    queueLength > 0
  );
}

// Draft editing is separate from sending: while a terminal-backed session is
// still connecting (can_send === false), the draft stays editable; sending
// remains gated by can_send. Paused, single-turn, missing sessions, hosts that
// are not ready and sessions without a terminal stay read-only.
export function canEditDraft({ ready, session }) {
  if (!ready || !session || session.single_turn || session.paused) return false;
  return session.can_send !== false || Boolean(session.terminal_available);
}

export function shouldRetryOnQueueAction({
  readError,
  connectionError,
  uncertain,
  confirming,
  queuePaused = false,
}) {
  if (queuePaused || confirming) return false;
  return Boolean(readError || connectionError || uncertain);
}

export function enqueueMessage(queue, item, desktop = false) {
  if (!item?.request_id || queue.some((entry) => entry.request_id === item.request_id)) return queue;
  // A supplement that waited for an in-flight POST still belongs to this
  // turn, ahead of messages explicitly scheduled for the next one.
  if (desktop && item.note) {
    const later = queue.findIndex(entry => !entry.note);
    if (later >= 0) return [...queue.slice(0, later), item, ...queue.slice(later)];
  }
  return [...queue, item];
}

export function requeueAtFront(queue, item) {
  if (!item?.request_id) return queue;
  return [item, ...queue.filter((entry) => entry.request_id !== item.request_id)];
}

export function dequeueMessage(queue) {
  if (!queue.length) return { head: null, rest: queue };
  const [head, ...rest] = queue;
  return { head, rest };
}

export function removeQueuedMessage(queue, requestId) {
  return queue.filter((entry) => entry.request_id !== requestId);
}

export function shouldPauseQueueAfterTurn(prevTurn, nextTurn, queueLength, hurried = "") {
  if (!queueLength || !prevTurn || !nextTurn || nextTurn.id && nextTurn.id === hurried) return false;
  if (!activeTurn(prevTurn.status)) return false;
  return abnormalTurn(nextTurn.status);
}

export function reconcileQueueWithSnapshot({
  prevTurn,
  snapshot,
  queueLength,
  paused,
  waitingTurnId,
  pendingRequestId,
  hurried = "", // the turn that a message sent at once interrupted
}) {
  const failed = (turn) => abnormalTurn(turn?.status) && turn.id !== hurried;
  if (!queueLength) {
    return { paused: false, waitingTurnId: null };
  }
  if (paused) {
    return { paused: true, waitingTurnId: null };
  }
  const turns = snapshot?.turns || [];
  const last = turns.at(-1) || null;
  if (shouldPauseQueueAfterTurn(prevTurn, last, queueLength, hurried)) {
    return { paused: true, waitingTurnId: null };
  }
  if (waitingTurnId) {
    const awaited = turns.find((turn) => turn.id === waitingTurnId);
    if (awaited) {
      if (failed(awaited)) {
        return { paused: true, waitingTurnId: null };
      }
      if (activeTurn(awaited.status)) {
        return { paused: false, waitingTurnId };
      }
      return {
        paused: false,
        waitingTurnId: activeTurn(last?.status) && last?.id ? last.id : (pendingRequestId || null),
      };
    }
    if (pendingRequestId && waitingTurnId === pendingRequestId) {
      return { paused: false, waitingTurnId };
    }
    if (failed(last)) {
      return { paused: true, waitingTurnId: null };
    }
    if (activeTurn(last?.status) && last?.id) {
      return { paused: false, waitingTurnId: last.id };
    }
    return { paused: false, waitingTurnId: null };
  }
  if (activeTurn(last?.status) && last?.id) {
    return { paused: false, waitingTurnId: last.id };
  }
  if (pendingRequestId) {
    return { paused: false, waitingTurnId: pendingRequestId };
  }
  return { paused: false, waitingTurnId: null };
}

// Claude Desktop did not take the message, so it is certain not to have gone
// out. The next try gets a number of its own: the computer remembers the
// outcome of this one. 409 says that Desktop does not have the session.
export function refusedByDesktop(error, item) {
  return Boolean(item?.desktop && (error?.status === 409 || error?.status === 422));
}

export function reconcileDispatchError({ error, item, draft, queue, previousConflictId, desktopLost = false, id = () => crypto.randomUUID() }) {
  if (refusedByDesktop(error, item)) {
    const again = error.status === 409 && !desktopLost;
    return {
      queue: requeueAtFront(queue, { request_id: id(), text: item.text }),
      draft,
      keepPending: false,
      uncertain: false,
      paused: !again,
      waitingSync: again,
      conflictId: null,
      actionError: again ? "" : error.message || "",
      refused: !again,
      reload: true,
    };
  }
  if (error?.status === 409) {
    const nextQueue = requeueAtFront(queue, item);
    const repeated = previousConflictId === item.request_id;
    return {
      queue: nextQueue,
      draft,
      keepPending: false,
      uncertain: false,
      paused: repeated,
      waitingSync: !repeated,
      conflictId: repeated ? null : item.request_id,
      actionError: repeated ? error.message || mobileText("当前会话暂无法发送排队消息，已暂停发送。") : "",
      reload: true,
    };
  }
  const unknown = !error?.status || error.status >= 500;
  if (unknown) {
    return {
      queue,
      draft,
      keepPending: true,
      uncertain: true,
      paused: false,
      waitingSync: false,
      conflictId: null,
      actionError: "",
      reload: true,
    };
  }
  if (queue.length > 0 || draft) {
    return {
      queue: requeueAtFront(queue, item),
      draft,
      keepPending: false,
      uncertain: false,
      paused: true,
      waitingSync: false,
      conflictId: null,
      actionError: error.message || "",
      reload: false,
    };
  }
  return {
    queue,
    draft: item.text,
    keepPending: false,
    uncertain: false,
    paused: false,
    waitingSync: false,
    conflictId: null,
    actionError: error.message || "",
    reload: false,
  };
}

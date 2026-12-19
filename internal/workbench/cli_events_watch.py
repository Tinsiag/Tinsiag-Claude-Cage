# Guest-side watcher for terminal turn completions and approval requests.
# The host prepends cli_channel.py's ROOT definition, so the state directory
# has a single source. Only the connections named by the host are read.
import ctypes
import json
import os
import select
import struct
import sys
import time

IN_MOVED_TO, IN_CREATE, IN_Q_OVERFLOW, IN_IGNORED, IN_ONLYDIR = 0x80, 0x100, 0x4000, 0x8000, 0x1000000


def read_json(path):
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def emit(payload):
    sys.stdout.write(json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n")
    sys.stdout.flush()


class Inotify:
    """Directory change wakeups through libc; callers fall back to polling."""

    def __init__(self):
        self.libc = ctypes.CDLL(None, use_errno=True)
        self.fd = self.libc.inotify_init1(os.O_NONBLOCK | os.O_CLOEXEC)
        if self.fd < 0:
            raise OSError(ctypes.get_errno(), "inotify unavailable")
        self.watches = {}

    def add(self, path, mask):
        if path in self.watches.values():
            return True
        wd = self.libc.inotify_add_watch(self.fd, os.fsencode(str(path)), mask | IN_ONLYDIR)
        if wd >= 0:
            self.watches[wd] = path
        return wd >= 0

    def wait(self, timeout, relevant):
        if not select.select([self.fd], [], [], timeout)[0]:
            return False
        try:
            data = os.read(self.fd, 65536)
        except BlockingIOError:
            return False
        found, offset = False, 0
        while offset + 16 <= len(data):
            wd, mask, _, size = struct.unpack_from("iIII", data, offset)
            name = data[offset + 16:offset + 16 + size].rstrip(b"\0").decode("utf-8", "ignore")
            offset += 16 + size
            if mask & IN_IGNORED:
                self.watches.pop(wd, None)
            found = found or bool(mask & IN_Q_OVERFLOW) or relevant(self.watches.get(wd), name)
        return found


ACTIVITY_INTERVAL = 0.25  # streamed reply text is coalesced to four updates a second


def activity_snapshot(state):
    """The desktop companion's view of one session: no prompt text, no tool
    arguments beyond what cli_channel.py already reduced to a short detail."""
    display = state.get("display") if isinstance(state.get("display"), dict) else {}
    tool = state.get("tool") if isinstance(state.get("tool"), dict) else None
    approvals = [item for item in state.get("approvals") or () if isinstance(item, dict)] if isinstance(state.get("approvals"), list) else []
    text = display.get("text") if isinstance(display.get("text"), str) else ""
    number = lambda key: state.get(key) if isinstance(state.get(key), int) else 0
    return {
        "seq": number("activity_seq"),
        "busy": bool(state.get("busy")),
        "tool": {key: tool.get(key) for key in ("name", "id", "phase", "detail")} if tool else None,
        "display_id": str(display.get("id") or ""),
        # The tail is what is being written now; the companion shows a few lines.
        "display": text[-600:],
        "approvals": len(approvals),
        "approval_tool": str(approvals[0].get("tool") or "")[:120] if approvals else "",
        "turn_done": number("turn_done"),
        "prompt_seq": number("prompt_seq"),
        "stopped": bool(state.get("stopped")),
        "failure": str(state.get("account_failure") or "")[:80],
        "closed": bool(state.get("closed")),
        "pending_send": str(state.get("pending_send") or ""),
        "delivered_request": str(state.get("delivered_request") or ""),
        # Messages taken while Claude works, waiting for its next step, and those it has taken.
        "held_requests": [str(item.get("id")) for key in ("handed", "notes") for item in state.get(key) or () if isinstance(item, dict)][:24],
        "delivered_requests": [str(item) for item in state.get("delivered_requests") or ()][-12:],
        "delivery_ms": number("delivery_ms"),
        "title": str(state.get("title") or "")[:80],
        "workspace": str(state.get("workspace") or "")[:80],
    }


# Claude Desktop sessions have no Cage hooks: the companion reads their
# transcripts instead. Only tool names, a short detail and the reply's tail
# leave this function; prompts and tool arguments do not.
TRANSCRIPTS = Path.home() / ".local/share/workbench/claude-accounts"
TRANSCRIPT_RECENT = 600.0
TRANSCRIPT_TAIL = 256 << 10


def transcript_detail(name, data):
    data = data if isinstance(data, dict) else {}
    if name in ("Read", "Edit", "Write", "MultiEdit", "NotebookEdit"):
        path = data.get("file_path") or data.get("notebook_path")
        return os.path.basename(path)[:80] if isinstance(path, str) else ""
    if name == "Bash":
        text = data.get("description")
        return text[:80] if isinstance(text, str) else ""
    if name == "WebFetch":
        url = data.get("url")
        if isinstance(url, str) and "://" in url:
            return url.split("://", 1)[1].split("/", 1)[0][:80]
    return ""


class DesktopTranscripts:
    def __init__(self):
        self.files, self.states, self.listed = {}, {}, 0.0

    def poll(self):
        """Yield (connection, state) for sessions whose transcript grew."""
        now = time.time()
        if now - self.listed > 3.0:
            self.listed = now
            try:
                paths = TRANSCRIPTS.glob("*/config/projects/*/*.jsonl")
                for path in paths:
                    try:
                        st = path.stat()
                    except OSError:
                        continue
                    if path not in self.files and now - st.st_mtime <= TRANSCRIPT_RECENT:
                        # Start near the end: the current state, not the history.
                        self.files[path] = [max(0, st.st_size - TRANSCRIPT_TAIL), b"", st.st_size > TRANSCRIPT_TAIL]
            except OSError:
                pass
        for path, entry in list(self.files.items()):
            try:
                size = path.stat().st_size
                if size < entry[0]:
                    entry[0], entry[1] = 0, b""
                if size == entry[0]:
                    continue
                with open(path, "rb") as handle:
                    handle.seek(entry[0])
                    data = handle.read(size - entry[0])
            except OSError:
                self.files.pop(path, None)
                continue
            entry[0] += len(data)
            lines = (entry[1] + data).split(b"\n")
            entry[1] = lines.pop()
            if entry[2]:
                lines, entry[2] = lines[1:], False  # the first line was cut
            conn = "desktop-" + path.stem
            state = self.states.setdefault(conn, {"cli_id": path.stem, "activity_seq": 0, "turn_done": 0, "prompt_seq": 0,
                                                   "busy": False, "tool": None, "display": {"id": "", "text": ""},
                                                   "title": "", "workspace": ""})
            changed = False
            for line in lines:
                try:
                    record = json.loads(line)
                except ValueError:
                    continue
                if isinstance(record, dict) and self.apply(state, record):
                    changed = True
            if changed:
                state["activity_seq"] += 1
                yield conn, state

    @staticmethod
    def apply(state, record):
        kind = record.get("type")
        if kind == "custom-title" and isinstance(record.get("customTitle"), str):
            state["title"] = record["customTitle"][:80]
            return True
        if kind not in ("user", "assistant") or record.get("isSidechain"):
            return False
        cwd = record.get("cwd")
        if isinstance(cwd, str) and cwd:
            state["workspace"] = os.path.basename(cwd.rstrip("/"))
        message = record.get("message") if isinstance(record.get("message"), dict) else {}
        content = message.get("content")
        items = content if isinstance(content, list) else [{"type": "text", "text": content}] if isinstance(content, str) else []
        changed = False
        for item in items:
            if not isinstance(item, dict):
                continue
            part = item.get("type")
            if kind == "user" and part == "tool_result":
                tool = state.get("tool")
                if tool and tool.get("id") == item.get("tool_use_id"):
                    state["tool"] = None
                changed = True
            elif kind == "user" and part == "text" and str(item.get("text", "")).startswith("[Request interrupted by user"):
                state.update(busy=False, tool=None, stopped=True)
                changed = True
            elif kind == "user" and part == "text" and not record.get("isMeta") and not str(item.get("text", "")).startswith("<"):
                state.update(busy=True, tool=None, stopped=False, prompt_seq=state["prompt_seq"] + 1)
                state["display"] = {"id": str(record.get("uuid") or ""), "text": ""}
                changed = True
            elif kind == "assistant" and part == "tool_use":
                name = str(item.get("name") or "")[:80]
                state["busy"] = True
                state["tool"] = {"name": name, "id": str(item.get("id") or ""), "phase": "running",
                                 "detail": transcript_detail(name, item.get("input"))}
                changed = True
            elif kind == "assistant" and part == "text" and isinstance(item.get("text"), str) and item["text"].strip():
                state["busy"] = True
                state["display"] = {"id": str(message.get("id") or record.get("uuid") or ""), "text": item["text"][-600:]}
                changed = True
        if kind == "assistant" and message.get("stop_reason") == "end_turn":
            state.update(busy=False, tool=None, turn_done=state["turn_done"] + 1)
            changed = True
        return changed


def watch(request):
    active = [conn for conn in dict.fromkeys(request.get("connections") or ()) if isinstance(conn, str) and conn and "/" not in conn and not conn.startswith(".")]
    heartbeat = max(1.0, float(request.get("heartbeat", 15.0)))
    # Events older than this are a backlog from before the app or stream
    # started; forwarding them would replay stale banners at once.
    max_age = max(1.0, float(request.get("max_age", 60.0)))
    fast, slow = 0.2, 1.5
    file_stats, last_done, seen_approvals = {}, {}, set()
    # Opt-in: the companion's live view of each session.
    activity = bool(request.get("activity"))
    last_activity, activity_at, held, working = {}, {}, {}, {}
    desktop = DesktopTranscripts() if activity else None
    try:
        notifier = Inotify() if request.get("inotify", True) else None
    except (OSError, AttributeError):
        notifier = None

    def ensure_watches():
        if notifier is None or not ROOT.is_dir():
            return False
        notifier.add(ROOT, IN_CREATE | IN_MOVED_TO)
        for conn in active:
            if (ROOT / conn).is_dir():
                notifier.add(ROOT / conn, IN_MOVED_TO)
        return True

    def relevant(directory, name):
        if directory is None:
            return False
        if directory == ROOT:
            return name in active
        return name == "state.json"

    def emit_activity(conn, state, force=False):
        snapshot = activity_snapshot(state)
        previous = last_activity.get(conn)
        if previous == snapshot:
            held.pop(conn, None)
            return
        # Only streamed text changed: hold it back briefly, keep the newest.
        text_only = previous is not None and {**previous, "display": snapshot["display"]} == snapshot
        if text_only and not force and time.monotonic() - activity_at.get(conn, 0) < ACTIVITY_INTERVAL:
            held[conn] = (state, snapshot)
            return
        held.pop(conn, None)
        last_activity[conn] = snapshot
        activity_at[conn] = time.monotonic()
        emit({"id": f"{conn}:activity:{snapshot['seq']}:{len(snapshot['display'])}:{int(snapshot['busy'])}:{snapshot['approvals']}",
              "event": "activity", "connection": conn, "cli_id": state.get("cli_id", ""), "activity": snapshot})

    def flush_held():
        for conn, (state, _) in list(held.items()):
            if time.monotonic() - activity_at.get(conn, 0) >= ACTIVITY_INTERVAL:
                emit_activity(conn, state, force=True)

    def interrupted(conn, state):
        # Interrupted turns run no hook; see at_prompt in cli_channel.py.
        working.pop(conn, None)
        state.update(busy=False, stopped=True, tool=None)

    def check_working():
        for conn, state in list(working.items()):
            if at_prompt(state):
                interrupted(conn, state)
                emit_activity(conn, state)

    def scan():
        changed = False
        for conn in active:
            path = ROOT / conn / "state.json"
            try:
                st = path.stat()
            except OSError:
                continue
            sig = (st.st_ino, st.st_size, st.st_mtime_ns)
            if file_stats.get(conn) == sig:
                continue
            file_stats[conn] = sig
            changed = True
            state = read_json(path)
            if activity:
                working.pop(conn, None)
                if state.get("busy"):
                    working[conn] = state
                    if at_prompt(state):
                        interrupted(conn, state)
                emit_activity(conn, state)
            updated = state.get("updated_at")
            fresh = isinstance(updated, (int, float)) and time.time() - updated <= max_age and not state.get("closed")
            done = state.get("turn_done")
            done = done if isinstance(done, int) and done > 0 else 0
            if done > last_done.get(conn, 0):
                last_done[conn] = done
                if fresh:
                    emit({"id": f"{conn}:turn:{done}", "event": "turn_completed", "connection": conn,
                          "cli_id": state.get("cli_id", ""), "seq": done})
            approvals = state.get("approvals") if isinstance(state.get("approvals"), list) else []
            for item in approvals:
                aid = item.get("id") if isinstance(item, dict) else None
                if isinstance(aid, str) and aid and aid not in seen_approvals:
                    seen_approvals.add(aid)
                    if fresh:
                        emit({"id": f"{conn}:approval:{aid}", "event": "approval_requested", "connection": conn,
                              "cli_id": state.get("cli_id", "")})
        return changed

    watching = ensure_watches()
    scan()
    last_ping = time.monotonic()
    interval = fast
    while True:
        remaining = max(0.0, heartbeat - (time.monotonic() - last_ping))
        if held:
            remaining = min(remaining, ACTIVITY_INTERVAL)
        if desktop is not None:
            remaining = min(remaining, 0.5)
        if watching:
            # Sleep until a watched state file is replaced or the heartbeat is due.
            if notifier.wait(remaining, relevant):
                ensure_watches()
            watching = ROOT in notifier.watches.values()
        else:
            # No inotify (or no state directory yet): poll only the active
            # connections, quickly after activity and backing off when idle.
            time.sleep(min(interval, remaining) if remaining else 0)
            watching = ensure_watches()
        changed = scan()
        check_working()
        if desktop is not None:
            for conn, state in desktop.poll():
                emit_activity(conn, state)
                changed = True
        flush_held()
        interval = fast if changed else min(slow, interval * 1.5)
        if time.monotonic() - last_ping >= heartbeat:
            emit({"event": "ping"})
            last_ping = time.monotonic()


if __name__ == "__main__":
    try:
        watch(json.loads(sys.argv[1]) if len(sys.argv) > 1 else {})
    except BrokenPipeError:
        pass

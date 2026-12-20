"""Observe a Code callback without connecting to it or reading credentials."""
from pathlib import Path
import select
import sys
import time

profile, port = sys.argv[1:]
config = (Path.home() / ".claude" if profile == "default" else
          Path.home() / ".local/share/workbench/claude-accounts" / profile / "config")


def version():
    try:
        st = (config / ".credentials.json").stat()
        return st.st_ino, st.st_mtime_ns, st.st_size
    except FileNotFoundError:
        return None


def callback_state():
    # A cancelled listener can also disappear. Require a new TCP connection
    # on this specific callback port, even for two shells sharing one profile.
    suffix = f":{int(port):04X}"
    listening = False
    connections = set()
    for table in ("tcp", "tcp6"):
        try:
            with (Path("/proc/net") / table).open() as rows:
                next(rows)
                for row in rows:
                    _, local, peer, state, *_ = row.split()
                    if local.endswith(suffix) and state == "0A":
                        listening = True
                    elif local.endswith(suffix) or peer.endswith(suffix):
                        connections.add((local, peer))
        except FileNotFoundError:
            continue
    return listening, connections


previous = version()
waiting, existing = callback_state()
# SSH owns stdin. EOF also reaps this observer on disconnect or PTY close.
while waiting and not select.select([sys.stdin], [], [], 0.5)[0]:
    current = version()
    if current == previous:
        continue
    previous = current
    if current is None:
        continue
    # Code may flush credentials just before closing the callback socket.
    # Only inspect TCP state after a write, never poll unrelated connections.
    deadline = time.monotonic() + 3
    while True:
        waiting, connections = callback_state()
        if not waiting:
            if connections - existing:
                print("changed")
            break
        if time.monotonic() >= deadline:
            break
        if select.select([sys.stdin], [], [], 0.2)[0]:
            sys.exit(0)

"""Signal verified-default-login refreshes without forwarding files, names or tokens."""
import ctypes
import json
import os
import select
import socket
import struct
import sys
from pathlib import Path

home = Path.home()
config = home / ".claude"
lib = ctypes.CDLL(None, use_errno=True)
fd = lib.inotify_init1(os.O_CLOEXEC | os.O_NONBLOCK)
if fd < 0:
    raise OSError(ctypes.get_errno(), "inotify_init1")

# Watch directories because the CLI publishes new credentials by replacement.
events = 0x0008 | 0x0080 | 0x0040 | 0x0100 | 0x0200 | 0x0400 | 0x0800
home_wd = lib.inotify_add_watch(fd, os.fsencode(home), events)
if home_wd < 0:
    raise OSError(ctypes.get_errno(), "cannot watch home")


def watch_config():
    return lib.inotify_add_watch(fd, os.fsencode(config), events)


def signature():
    try:
        st = (config / ".credentials.json").stat()
        credential = (st.st_ino, st.st_size, st.st_mtime_ns)
    except FileNotFoundError:
        credential = None
    # Ordinary CLI activity can also rewrite .claude.json. Only its public
    # account identity is relevant; the official CLI confirms every change.
    try:
        with (home / ".claude.json").open() as file:
            account = json.load(file).get("oauthAccount") or {}
        subject = (account.get("accountUuid"), account.get("emailAddress"),
                   account.get("organizationUuid"))
    except (OSError, ValueError, AttributeError):
        subject = ()
    return credential, subject if any(subject) else ()


def refresh():
    global previous
    current = signature()
    if previous != current:
        previous = current
        print("changed", flush=True)


config_wd = watch_config()
previous = (None, ())
refresh()
wake = select.poll()
wake.register(fd, select.POLLIN)
wake.register(sys.stdin, select.POLLIN | select.POLLHUP)

# One private Linux socket shares the existing SSH watch. Only ordinary
# terminal processes registered by this controller can request an account.
server = socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET)
server.bind("\0" + str(home / ".cache/terminal-accounts.sock"))
server.listen()
wake.register(server, select.POLLIN)
clients = {}
running = {}
pending = b""


def accept_command():
    client, _ = server.accept()
    try:
        pid, uid, _ = struct.unpack("3i", client.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        if uid != os.getuid():
            return
        client.settimeout(1)
        args = json.loads(client.recv(256 * 1024))
        proc = Path("/proc") / str(pid)
        session = next(v.split(b"=", 1)[1] for v in (proc / "environ").read_bytes().split(b"\0")
                       if v.startswith(b"TERM_SESSION_ID="))
        if len(session) != 32:
            return
        request = {"session": session.decode(), "args": args, "cwd": os.readlink(proc / "cwd")}
        ident = os.pidfd_open(pid)
        clients[ident] = client
        print(json.dumps(dict(request, id=ident)), flush=True)
        client = None
    except (OSError, StopIteration, ValueError):
        pass
    finally:
        if client is not None:
            client.close()


def respond(line):
    response = json.loads(line)
    ident = response.pop("id")
    client = clients.pop(ident)
    try:
        client.sendall(json.dumps(response).encode())
    except OSError:
        pass
    finally:
        client.close()
    if "start" in response:
        # A pidfd follows exec and closes on process exit, including SIGKILL.
        # No control socket or extra descriptor is inherited by Claude.
        running[ident] = True
        wake.register(ident, select.POLLIN)
    else:
        os.close(ident)


while True:
    ready = dict(wake.poll())
    if sys.stdin.fileno() in ready:
        data = os.read(sys.stdin.fileno(), 65536)
        if not data:
            refresh()
            break
        pending += data
        while b"\n" in pending:
            line, pending = pending.split(b"\n", 1)
            respond(line)
    for ident in ready.keys() & running.keys():
        wake.unregister(ident)
        os.close(ident)
        del running[ident]
        print(json.dumps({"id": ident, "done": True}), flush=True)
    if server.fileno() in ready:
        accept_command()
    if fd not in ready:
        continue
    data = os.read(fd, 65536)
    offset = 0
    relevant = False
    while offset < len(data):
        wd, mask, _, length = struct.unpack_from("iIII", data, offset)
        name = os.fsdecode(data[offset + 16:offset + 16 + length].split(b"\0", 1)[0])
        offset += 16 + length
        if wd < 0 or (wd == home_wd and name == ".claude") or (wd == config_wd and not name):
            config_wd = watch_config()
            relevant = True
        elif wd == config_wd and name == ".credentials.json" or wd == home_wd and name == ".claude.json":
            relevant = True
    if relevant:
        refresh()

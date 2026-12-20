#!/usr/bin/python3 -I
"""Resolve an ordinary terminal invocation and exec the CLI in place."""
import json
import os
from pathlib import Path
import socket
import sys
import time


def request(args):
    address = "\0" + str(Path.home() / ".cache/terminal-accounts.sock")
    payload = json.dumps(args, ensure_ascii=False).encode()
    with socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET) as client:
        # A command pasted into a new shell can precede SSH watcher startup.
        deadline = time.monotonic() + 5
        while True:
            try:
                client.connect(address)
                break
            except ConnectionRefusedError:
                if time.monotonic() >= deadline:
                    raise
                time.sleep(.05)
        client.settimeout(60)
        client.sendall(payload)
        return json.loads(client.recv(1 << 20))


def main():
    command = sys.argv[1:]
    if Path(sys.argv[0]).name == "claude":
        command.insert(0, "claude")
    reply = request(command)
    if reply.get("error"):
        print(reply["error"], file=sys.stderr)
        return 1
    if "output" in reply:
        sys.stdout.write(reply["output"])
        return 0
    # Neither the dispatcher nor its arguments belong in the client environment.
    root = Path(sys.argv[0]).absolute().parent
    env = os.environ.copy()
    env["PATH"] = os.pathsep.join(p for p in env["PATH"].split(os.pathsep)
                                 if Path(p).absolute() != root)
    for key in ("WORKBENCH_TERMINAL", "LOGIN_OWNER", "ACCOUNT_BROWSER", "ACCOUNT_SUBJECT"):
        env.pop(key, None)
    args = ["auth", "login", "--claudeai"] if reply.get("login") else command[reply["start"] - 1:]
    if not reply.get("profile"):
        os.execvpe("claude", ["claude", *args], env)
    env["ACCOUNT_SUBJECT"] = reply["subject"]
    if reply.get("display"):
        env["LOGIN_OWNER"] = reply["display"]
        env["ACCOUNT_BROWSER"] = "/usr/local/lib/desktop-auth-browser.py"
    helper = "/usr/local/libexec/claude-account"
    os.execve(helper, [helper, "native", reply["profile"], *args], env)


try:
    sys.exit(main())
except FileNotFoundError:
    sys.exit("请先安装 Claude Code 并同步环境组件。")
except (OSError, ValueError):
    sys.exit("无法连接账号管理，请确认工作台已解锁并重新打开普通终端。")
except KeyboardInterrupt:
    sys.exit(130)

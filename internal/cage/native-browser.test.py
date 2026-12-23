"""Run on a disposable Linux display with xvfb-run -a dbus-run-session -- python3 native-browser.test.py."""
import http.server
import json
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest

opener = Path(__file__).with_name("desktop-auth-browser.py")
api = runpy.run_path(str(opener))


class Pages(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        title = self.path.strip("/") + " " + self.headers.get("Cookie", "anonymous")
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Cache-Control", "no-store")
        if self.path.startswith("/login-"):
            self.send_header("Set-Cookie", "login=" + self.path[7:] + "; Max-Age=3600; Path=/")
        self.end_headers()
        self.wfile.write(f"<title>{title}</title>".encode())


@unittest.skipUnless(sys.platform == "linux" and os.getenv("DISPLAY") and shutil.which("firefox-esr"),
                     "Requires an isolated X display with Firefox ESR")
class NativeBrowser(unittest.TestCase):
    def wait_for(self, predicate, process):
        deadline = time.monotonic() + 25
        while not predicate():
            self.assertIsNone(process.poll(), "opener exited before the browser was ready")
            self.assertLess(time.monotonic(), deadline, "expected native page was not displayed")
            time.sleep(.1)

    def visit(self, root, first, expected):
        home = root / "home"
        runtime = root / "run"
        home.mkdir(parents=True, exist_ok=True)
        runtime.mkdir(mode=0o700, exist_ok=True)
        (root / "browser.json").write_text(json.dumps({"engine": self.engine, "home": self.url + first}))
        env = dict(os.environ, HOME=str(home), XDG_RUNTIME_DIR=str(runtime))
        service = subprocess.Popen([sys.executable, "-I", str(self.script), "--serve", "browser"], env=env)
        try:
            def visible(title):
                return subprocess.call(["xdotool", "search", "--onlyvisible", "--name", "^" + title],
                                       stdout=subprocess.DEVNULL) == 0
            self.wait_for(lambda: (runtime / "account-browser.sock").exists() and visible(first), service)
            self.assertTrue((home / (".config/google-chrome/Default" if self.engine == "chrome"
                                     else ".mozilla/firefox/default")).is_dir())
            self.assertEqual(api["send_account_address"](runtime / "account-browser.sock", self.url + "read"), 0)
            self.wait_for(lambda: visible("read " + expected), service)
            # The browser itself owns the tabs and must retain the first page.
            subprocess.run(["xdotool", "key", "ctrl+w"], check=True)
            self.wait_for(lambda: (runtime / "account-browser.sock").exists() and visible(first), service)
        finally:
            service.terminate()
            self.assertEqual(service.wait(timeout=10), 0)
        self.assertFalse((runtime / "account-browser.sock").exists())

    def exercise(self, engine):
        self.engine = engine
        with tempfile.TemporaryDirectory() as tmp, http.server.ThreadingHTTPServer(("127.0.0.1", 0), Pages) as server:
            self.url = f"http://127.0.0.1:{server.server_port}/"
            if engine == "chrome":
                # Only the disposable automation fixture skips first-run UI.
                # The application must present Chrome's own terms to the user.
                wrapper = Path(tmp) / "chrome"
                wrapper.write_text(f'#!/bin/sh\nexec {api["CHROME"]} --no-first-run --password-store=basic "$@"\n')
                wrapper.chmod(0o700)
                self.script = Path(tmp) / opener.name
                self.script.write_text(opener.read_text().replace(api["CHROME"], str(wrapper)))
            else:
                self.script = opener
            wm = subprocess.Popen(["openbox"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            try:
                a, b = Path(tmp) / "a", Path(tmp) / "b"
                self.visit(a, "login-alice", "login=alice")
                self.visit(b, "home", "anonymous")
                self.visit(a, "restored", "login=alice")
            finally:
                server.shutdown()
                wm.terminate()
                wm.wait(timeout=5)

    def test_native_firefox(self):
        self.exercise("firefox")

    def test_activation_waits_for_window_manager_to_publish_focus(self):
        from concurrent.futures import ThreadPoolExecutor
        from Xlib import X, Xatom, display

        # Act as the window manager on an otherwise empty Xvfb display.
        # Openbox briefly clears _NET_ACTIVE_WINDOW during a handoff.
        conn = display.Display()
        self.addCleanup(conn.close)
        root = conn.screen().root
        active = conn.intern_atom("_NET_ACTIVE_WINDOW")
        if root.get_full_property(conn.intern_atom("_NET_SUPPORTING_WM_CHECK"), X.AnyPropertyType):
            self.skipTest("Needs Xvfb without another window manager")
        root.change_attributes(event_mask=X.SubstructureNotifyMask)
        target = root.create_window(0, 0, 400, 300, 0, X.CopyFromParent)
        target.change_property(conn.intern_atom("_NET_WM_PID"), Xatom.CARDINAL, 32, [os.getpid()])
        target.map()
        for name, kind, value in (("_NET_SUPPORTED", Xatom.ATOM, active),
                                  ("_NET_CLIENT_LIST", Xatom.WINDOW, target.id),
                                  ("_NET_CLIENT_LIST_STACKING", Xatom.WINDOW, target.id)):
            atom = conn.intern_atom(name)
            root.change_property(atom, kind, 32, [value])
            self.addCleanup(root.delete_property, atom)
        self.addCleanup(root.delete_property, active)
        conn.sync()
        with ThreadPoolExecutor(1) as worker:
            switch = worker.submit(api["activate"], os.getpid())
            deadline = time.monotonic() + 3
            while time.monotonic() < deadline:
                if not conn.pending_events():
                    time.sleep(.01)
                    continue
                event = conn.next_event()
                if event.type == X.ClientMessage and event.client_type == active:
                    self.assertEqual(event.window.id, target.id)
                    break
            else:
                self.fail("activation request did not reach the window manager")
            time.sleep(.15)
            self.assertFalse(switch.done(), "switch returned before the window became active")
            root.change_property(active, Xatom.WINDOW, 32, [target.id])
            conn.sync()
            switch.result(timeout=3)

    def test_switch_shared_display(self):
        from Xlib import X, Xatom, display

        # Stand in for the Desktop process with a real managed window.
        # The opener must switch both ways without launching another Firefox.
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            runtime = root / "run"
            runtime.mkdir(mode=0o700)
            (runtime / "app-pid").write_text(str(os.getpid()))
            home = root / "home"
            home.mkdir()
            env = dict(os.environ, HOME=str(home), XDG_RUNTIME_DIR=str(runtime))
            wm = subprocess.Popen(["openbox"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            self.addCleanup(wm.wait, timeout=5)
            self.addCleanup(wm.terminate)
            conn = display.Display()
            self.addCleanup(conn.close)
            screen = conn.screen()
            active = conn.intern_atom("_NET_ACTIVE_WINDOW")

            def foreground():
                prop = screen.root.get_full_property(active, X.AnyPropertyType)
                return prop.value[0] if prop and len(prop.value) else 0

            self.wait_for(lambda: screen.root.get_full_property(
                conn.intern_atom("_NET_SUPPORTING_WM_CHECK"), X.AnyPropertyType), wm)
            window = screen.root.create_window(0, 0, 400, 300, 0, X.CopyFromParent)
            window.change_property(conn.intern_atom("_NET_WM_PID"), Xatom.CARDINAL, 32, [os.getpid()])
            window.map()
            conn.sync()

            def managed():
                clients = screen.root.get_full_property(conn.intern_atom("_NET_CLIENT_LIST"), X.AnyPropertyType)
                return clients and window.id in clients.value

            self.wait_for(managed, wm)
            server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Pages)
            self.addCleanup(server.server_close)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            self.addCleanup(server.shutdown)
            service = subprocess.Popen([sys.executable, "-I", str(opener), "--serve", "start"], env=env)
            path = runtime / "account-browser.sock"
            send = api["send_account_address"]
            try:
                self.wait_for(path.exists, service)
                self.assertEqual(send(path, f"http://127.0.0.1:{server.server_port}/switch"), 0)
                self.wait_for(lambda: subprocess.call(
                    ["xdotool", "search", "--onlyvisible", "--name", "^switch anonymous"],
                    stdout=subprocess.DEVNULL) == 0, service)
                self.wait_for(lambda: foreground() not in (0, window.id), service)
                browser = foreground()
                for _ in range(3):
                    self.assertEqual(send(path, "", "0" * 24, "--show-desktop"), 0)
                    self.assertEqual(foreground(), window.id)
                    self.assertEqual(send(path, ""), 0)
                    self.assertEqual(foreground(), browser)
                window.destroy()
                conn.sync()
                self.assertNotEqual(send(path, "", "0" * 24, "--show-desktop"), 0)
            finally:
                service.terminate()
                service.wait(timeout=10)

    @unittest.skipUnless(os.access(api["CHROME"], os.X_OK), "Chrome plugin is optional")
    def test_native_chrome(self):
        self.exercise("chrome")


if __name__ == "__main__":
    unittest.main()

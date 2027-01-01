import hashlib
import json
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent
session = types.ModuleType("desktop_session")  # both files share their names, as in production
for part in ("desktop_chat", "desktop_session"):
    session.__dict__["__name__"] = part
    exec(compile((HERE / (part + ".py")).read_text(encoding="utf-8"), part, "exec"), session.__dict__)

ONE, TWO, THREE = ("%d1111111-1111-4111-8111-111111111111" % n for n in (1, 2, 3))


class Node:
    def __init__(self, tag="", *kids, live=None, role="", name="", press=None, states=("SHOWING",), **attrs):
        self.attrs = {"tag": tag, **{key.replace("_", "-"): value for key, value in attrs.items()}}
        self.kids, self.live, self.press, self.states = list(kids), live, press, set(states)
        self.role, self.name = role or {"button": "button"}.get(tag, "section"), name

    def now(self):
        found = self.live() if self.live else self.kids
        for kid in found:
            if isinstance(kid, Node):
                kid.parent = self
        return found


class FakeWindow:
    """Claude Desktop's Code page with a sidebar, one session and its box."""

    def __init__(self):
        self.sessions = {ONE: self.talk("Fix the bug", "please repair the login page"), TWO: self.talk("Write docs", "describe the installer in detail"),
                         THREE: self.talk("Write docs", "translate the manual to French")}
        self.open, self.page, self.aside, self.split = ONE, "Code", True, False
        self.focused, self.lose, self.eat, self.log, self.closed = False, 0, False, [], False

    @staticmethod
    def talk(title, prompt):
        return {"title": title, "said": [prompt], "draft": "", "chips": [], "queue": [], "busy": False, "asks": False}

    @property
    def at(self):
        return self.sessions[self.open]

    def show(self, ident):
        self.log.append(("open", ident))
        self.open, self.page = ident, "Code"

    def tab(self, name):
        self.log.append(("tab", name))
        self.page = name

    def submit(self):
        at = self.at
        self.log.append(("send", self.open, at["draft"], [name for name in at["chips"]]))
        if self.eat:
            return
        at["queue" if at["busy"] else "said"].append(at["draft"])
        at["draft"], at["chips"] = "", []

    def hurry(self, text):
        self.log.append(("now", self.open, text))
        self.at["queue"].remove(text)
        self.at["said"].append(text)

    def halt(self):
        self.log.append(("stop", self.open))
        self.at["busy"] = False

    def application(self):
        if self.closed:
            return None
        rows = [Node("button", role="link", name=talk["title"] + (" Running" if talk["busy"] else ""), press=lambda ident=ident: self.show(ident)) for ident, talk in self.sessions.items()]
        labels = {"Claude": "Claude", "Code": "Code" if self.page == "Code" else "Code, awaiting your input"}
        tabs = [Node("a", role="radio button", name=label, press=lambda name=name: self.tab(name), states=("SHOWING", "CHECKED") if self.page == name else ("SHOWING",)) for name, label in labels.items()]
        top = [Node("button", name="Hide sidebar" if self.aside else "Show sidebar", press=self.toggle), *tabs]
        aside = [Node("aside", *rows, states=("SHOWING",) if self.aside else ())]
        if self.page != "Code":
            # A chat has a heading of the same form, here even the same title.
            form = Node("form", Node("div", role="entry", states=("SHOWING", "EDITABLE")), Node("button", name="Add files, connectors, and more"))
            return self.tree(*top, Node("aside", states=("SHOWING",)), Node("h2", Node("button", name=self.sessions[ONE]["title"] + ", rename session")),
                             Node("main", Node("div", Node("article", "a long reply", xml_roles="article"), xml_roles="feed"), form))
        at = self.at
        panes = [part for _ in range(2 if self.split else 1) for part in self.pane(at)]
        return self.tree(*top, *aside, *panes)

    def tree(self, *parts):
        root = Node("", Node("", *parts, role="document web"), role="application")
        root.now()
        return root

    def toggle(self):
        self.aside = not self.aside

    def pane(self, at):
        article = lambda text, *extra: Node("article", text, *extra, xml_roles="article")
        entry = Node("div", live=lambda: [at["draft"] or "\n"], role="entry", states=("SHOWING", "EDITABLE"), xml_roles="textbox")
        buttons = lambda: [Node("button", name="Add"), *([Node("button", name="Send", press=self.submit)] if at["draft"] or at["chips"] else [Node("button", name="Stop", press=self.halt)] if at["busy"] else [])]
        box = Node("div", entry, Node("div", live=buttons))
        frame = Node("div", Node("div", live=lambda: [Node("button", name="Remove " + name, press=lambda name=name: at["chips"].remove(name)) for name in at["chips"]]), box)
        feed = Node("div", live=lambda: [article(text) for text in at["said"]] + [article(text, Node("div", Node("button", name="Cancel and edit message"), Node("button", name="Send now", press=lambda text=text: self.hurry(text)))) for text in at["queue"]], xml_roles="feed")
        if at["asks"]:
            frame = Node("div", Node("button", name="Allow once"), Node("button", name="Deny"))
        return [Node("h2", Node("button", name=at["title"] + ", rename session")), Node("main", feed, frame)]

    # The interface of Desktop.
    def attrs(self, node): return node.attrs
    def role(self, node): return node.role
    def name(self, node): return node.name
    def kids(self, node): return [kid for kid in node.now() if isinstance(kid, Node)]
    def text(self, node): return "".join(kid if isinstance(kid, str) else session.OBJECT for kid in node.now())
    def embedded(self, node, offset): return [kid for part in node.now() for kid in (part if isinstance(part, str) else [part])][offset]
    def parent(self, node): return getattr(node, "parent", None)
    def place(self, node): return (100, 900, 200, 40)
    def screen(self): return (1000, 1000)
    def state(self, node, name): return name in node.states or name == "ENABLED" or name == "FOCUSED" and node.role == "entry" and self.focused

    def press(self, node):
        if not node.press:
            return False
        node.press()
        return True

    def focus(self, node):
        self.focused = True
        return True

    def type(self, value):
        self.at["draft"] += value[:len(value) - self.lose] if self.lose else value
        return True

    def erase(self):
        self.at["draft"] = ""
        return True


class FakeFiles:
    def __init__(self, window, works=True):
        self.window, self.works, self.places = window, works, []

    def drop(self, x, y, files):
        self.places.append((x, y))
        if self.works:
            self.window.at["chips"].extend(file["name"] for file in files)
        return self.works


class DesktopSessionTests(unittest.TestCase):
    def setUp(self):
        self.clock = 0.0
        fake = patch.multiple(session.time, monotonic=lambda: self.clock, sleep=self.sleep)
        fake.start()
        self.addCleanup(fake.stop)
        running = patch.object(session, "alive", lambda pid: pid == os.getpid())
        running.start()
        self.addCleanup(running.stop)
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.home, self.config = Path(folder.name) / "home", Path(folder.name) / "config"
        (self.config / "sessions").mkdir(parents=True)
        self.index = self.home / ".config/Claude/claude-code-sessions/a/b"
        self.index.mkdir(parents=True)
        self.window = FakeWindow()
        self.files = FakeFiles(self.window)
        for number, (ident, talk) in enumerate(self.window.sessions.items()):
            self.save(self.config / "sessions" / ("%d.json" % number), pid=os.getpid(), sessionId=ident, hostSessionId="local_" + ident)
            self.save(self.index / ("local_%s.json" % ident), sessionId="local_" + ident, cliSessionId=ident, title=talk["title"], isArchived=False)
            log = self.config / "projects/p" / (ident + ".jsonl")
            log.parent.mkdir(parents=True, exist_ok=True)
            log.write_text(json.dumps({"type": "user", "message": {"content": talk["said"][0]}}) + "\nnot json\n")

    def sleep(self, seconds):
        self.clock += seconds

    @staticmethod
    def save(path, **value):
        path.write_text(json.dumps(value))

    def run_op(self, op, ident, **values):
        self.answers = []
        write = lambda value: (self.answers.append(value), self.window.log.append("answer"))
        session.once({"op": op, "config": str(self.config), "cli_id": ident, **values}, write, self.window, files=self.files, home=self.home)
        self.assertEqual(len(self.answers), 1)
        self.queued = self.answers[0].pop("queued", None)
        return self.answers[0]

    def test_the_shown_session_takes_the_message(self):
        self.assertEqual(self.run_op("send", ONE, text="and the logout"), {"done": True})
        self.assertEqual(self.window.log, [("send", ONE, "and the logout", []), "answer"])
        self.assertFalse(self.queued)
        self.window.at["busy"] = True
        self.assertEqual(self.run_op("send", ONE, text="第一行\n👍"), {"done": True})
        self.assertEqual((self.window.at["queue"], self.queued), (["第一行\n👍"], True))

    def test_another_session_is_shown_and_put_back_after_the_answer(self):
        self.window.sessions[ONE]["busy"] = True
        self.window.open = TWO
        self.assertEqual(self.run_op("send", ONE, text="hurry up"), {"done": True})
        self.assertEqual(self.window.log, [("open", ONE), ("send", ONE, "hurry up", []), "answer", ("open", TWO)])

    def test_the_chat_page_and_a_hidden_sidebar(self):
        self.window.page, self.window.aside, self.window.open = "Claude", False, TWO
        self.assertEqual(self.run_op("send", ONE, text="hello"), {"done": True})
        self.assertEqual(self.window.sessions[ONE]["said"][-1], "hello")
        self.assertEqual(self.window.page, "Claude")

    def test_messages_are_not_searched_for_buttons(self):
        for page in ("Claude", "Code"):
            self.window.page, read = page, []
            role = self.window.role
            with patch.object(self.window, "role", lambda node: (read.append(node.attrs.get("xml-roles")), role(node))[1]):
                session.Session(self.window, self.config, ONE, files=self.files, home=self.home)
            self.assertNotIn("article", read, page)

    def test_a_draft_on_the_computer_is_never_touched(self):
        for ident, shown in ((ONE, ONE), (TWO, ONE)):
            for part in ("text", "file"):
                self.setUp()
                self.window.open = ident
                self.window.at.update({"draft": "half a thought"} if part == "text" else {"chips": ["photo.png"]})
                before = json.dumps(self.window.sessions)
                self.window.open = shown
                self.assertEqual(self.run_op("send", ONE if ident == ONE else TWO, text="x y z"), {"error": "draft"}, (ident, part))
                self.assertEqual(json.dumps(self.window.sessions), before)
                self.assertEqual(self.window.open, shown)
        self.setUp()
        self.window.at["draft"] = "half a thought"
        self.assertEqual(self.run_op("send", TWO, text="x y z"), {"error": "draft"})
        self.assertEqual(self.window.log, ["answer"])

    def test_sessions_with_the_same_title_are_told_apart_by_what_was_said(self):
        for ident in (TWO, THREE):
            self.setUp()
            self.assertEqual(self.run_op("send", ident, text="next step"), {"done": True})
            self.assertEqual(self.window.sessions[ident]["said"][-1], "next step")
            self.assertEqual(self.window.open, ONE)
        self.setUp()
        for ident in (TWO, THREE):
            (self.config / "projects/p" / (ident + ".jsonl")).write_text("")
        self.assertEqual(self.run_op("send", TWO, text="next step"), {"error": "missing"})
        self.assertEqual([entry for entry in self.window.log if entry[0] == "send"], [])

    def test_a_question_of_desktop_takes_no_message(self):
        for ident in (ONE, TWO):
            self.window.sessions[ident]["asks"] = True
            self.assertEqual(self.run_op("send", ident, text="hello"), {"error": "question"})
            self.assertEqual(self.window.open, ONE)
        self.assertEqual([entry for entry in self.window.log if entry[0] in ("send", "stop")], [])

    def test_side_by_side_sessions_are_left_alone(self):
        self.window.split = True
        self.assertEqual(self.run_op("send", ONE, text="hello"), {"error": "split"})
        self.assertEqual(self.window.log, ["answer"])

    def test_files_are_dropped_on_the_box(self):
        files = [{"name": "plan.pdf", "path": "/x/plan.pdf"}, {"name": "photo.jpg", "path": "/x/photo.jpg"}]
        self.assertEqual(self.run_op("send", ONE, text="see these", files=files), {"done": True})
        self.assertEqual(self.files.places, [(0.2, 0.92)])
        self.assertEqual(self.window.log[0], ("send", ONE, "see these", ["plan.pdf", "photo.jpg"]))
        self.assertEqual(self.run_op("send", ONE, text="", files=files[:1]), {"done": True})
        # The stored copy is needed until the message is out.
        folder = self.home / "cli-attachments" / ONE / ("a" * 32)
        folder.mkdir(parents=True)
        (folder / "plan.pdf").write_text("x")
        stored = [{"name": "plan.pdf", "path": str(folder / "plan.pdf")}]
        self.files.works = False
        self.assertEqual(self.run_op("send", ONE, text="see these", files=stored), {"error": "files"})
        self.assertEqual((self.window.at["draft"], self.window.at["chips"]), ("", []))
        self.assertTrue((folder / "plan.pdf").exists())
        self.files.works = True
        self.assertEqual(self.run_op("send", ONE, text="see these", files=stored), {"done": True})
        self.assertFalse(folder.exists())

    def test_what_did_not_go_out_is_taken_back(self):
        self.window.lose = 3
        self.assertEqual(self.run_op("send", ONE, text="a longer message", files=[{"name": "a.txt", "path": "/x/a.txt"}]), {"error": "text"})
        self.assertEqual((self.window.at["draft"], self.window.at["chips"]), ("", []))
        self.window.lose, self.window.eat = 0, True
        self.assertEqual(self.run_op("send", ONE, text="hello"), {"error": "unsent"})
        self.assertEqual([entry[0] for entry in self.window.log if entry != "answer"], ["send"])

    def test_phone_picture_follows_only_its_successful_drop(self):
        folder = self.home / ".local/share/workbench/cli-attachments" / ONE
        folder.mkdir(parents=True)
        photo = folder / ("a" * 32 + ".png")
        photo.write_bytes(b"clean pixels")
        files = [{"name": "image-1.png", "path": str(photo)}]
        def broker(endpoint, body):
            if endpoint == "/start":
                return {"id": TWO}
            if endpoint.startswith("/upload?"):
                self.assertEqual(body, b"clean pixels")
                self.window.at["chips"].append("image-1.png")
            return {"ok": True}
        self.files = session.Files()
        self.files.call = broker
        alias = folder / (hashlib.sha256(f"{self.config}\0{TWO}\0image-1.png".encode()).hexdigest()[:32] + ".png")
        self.window.eat = True
        self.assertEqual(self.run_op("send", ONE, text="first", files=files), {"error": "unsent"})
        self.assertFalse(alias.exists())
        self.assertTrue(photo.exists())
        self.window.at.update(draft="", chips=[], busy=True)
        self.window.eat = False
        submit = self.window.submit
        def checked():
            self.assertEqual(alias.read_bytes(), b"clean pixels")
            submit()
        self.window.submit = checked
        self.assertEqual(self.run_op("send", ONE, text="again", files=files), {"done": True})
        self.assertTrue(self.queued)
        self.assertFalse(photo.exists())
        self.assertEqual(alias.read_bytes(), b"clean pixels")

    def test_sending_at_once(self):
        self.window.at.update(busy=True, queue=["an older one"])
        self.assertEqual(self.run_op("send", ONE, text="stop that, do this", now=True), {"done": True})
        self.assertEqual(self.window.at["queue"], ["an older one"])
        self.assertEqual(self.window.at["said"][-1], "stop that, do this")
        self.assertEqual(self.run_op("now", ONE, text="an older one"), {"done": True})
        self.assertEqual(self.window.at["queue"], [])
        # Claude has read it meanwhile.
        self.assertEqual(self.run_op("now", ONE, text="an older one"), {"done": True})

    def test_stopping(self):
        self.window.sessions[TWO]["busy"] = True
        self.assertEqual(self.run_op("stop", TWO), {"done": True})
        self.assertFalse(self.window.sessions[TWO]["busy"])
        self.assertEqual(self.window.open, ONE)

    def test_a_session_desktop_does_not_run(self):
        self.save(self.config / "sessions/0.json", pid=os.getpid(), sessionId=ONE)
        self.assertEqual(self.run_op("send", ONE, text="hello"), {"error": "gone"})
        # Desktop starts one again that it does not run now.
        self.save(self.config / "sessions/1.json", pid=2 ** 22 + 1, sessionId=TWO, hostSessionId="local_" + TWO)
        self.assertEqual(self.run_op("send", TWO, text="hello"), {"done": True})
        self.assertEqual(self.window.sessions[TWO]["said"][-1], "hello")
        del self.window.sessions[TWO]
        self.assertEqual(self.run_op("send", TWO, text="hello"), {"error": "gone"})
        self.window.closed = True
        self.assertEqual(self.run_op("send", TWO, text="hello"), {"error": "gone"})
        self.window.closed = False
        self.save(self.index / ("local_%s.json" % THREE), sessionId="local_" + THREE, cliSessionId=THREE, title="Write docs", isArchived=True)
        self.assertEqual(self.run_op("send", THREE, text="hello"), {"error": "gone"})
        self.window.closed = True
        self.save(self.config / "sessions/0.json", pid=os.getpid(), sessionId=ONE, hostSessionId="local_" + ONE)
        self.assertEqual(self.run_op("send", ONE, text="hello"), {"error": "closed"})


class LivenessTests(unittest.TestCase):
    def test_looking_at_a_process_sends_it_nothing(self):
        with patch.object(session.os, "kill", side_effect=AssertionError("a signal was sent")):
            self.assertEqual(session.alive(os.getpid()), sys.platform.startswith("linux"))
            self.assertFalse(session.alive(2 ** 22 + 1))


if __name__ == "__main__":
    unittest.main()

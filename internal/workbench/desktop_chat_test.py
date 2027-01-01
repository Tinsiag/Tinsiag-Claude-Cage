import importlib.util
import json
import shutil
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("desktop_chat", Path(__file__).with_name("desktop_chat.py").resolve())
chat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(chat)

ONE, TWO = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"


class Node:
    """An accessible element. Text and elements stay in order, as in Chromium."""

    def __init__(self, tag="", *kids, live=None, role="", name="", press=None, link="", states=("SHOWING",), **attrs):
        self.attrs = {"tag": tag, **{key.replace("_", "-"): value for key, value in attrs.items()}}
        self.kids, self.press, self.link, self.states = list(kids), press, link, set(states)
        self.role = role or {"a": "link", "button": "button", "form": "form"}.get(tag, "section")
        self.name, self.live = name, live

    def now(self):
        return self.live() if self.live else self.kids


def text(value):
    return Node("", value, role="static", name=value)


class FakeDesktop:
    """A window with a sidebar, chats and a composer."""

    def __init__(self):
        self.chats = {ONE: ["First", [("user", "hello"), ("claude", [Node("p", "hi")])]], TWO: ["Second", [("user", "other"), ("claude", [Node("p", "there")])]]}
        self.open, self.draft, self.focused, self.writing, self.wide = ONE, "", False, None, True
        self.overlay, self.shown, self.pressed, self.page, self.running, self.accessible = False, 4, [], "chat", True, True
        self.chips, self.sent_files = [], []

    def go(self, ident):
        self.open, self.page, self.overlay = ident, "chat" if ident else "new", False

    def toggle(self):
        self.overlay = not self.overlay

    def submit(self):
        if not self.open:
            self.open = TWO[:-1] + "3"
            self.chats[self.open] = ["Third", []]
        self.chats[self.open][1].append(("user", self.draft))
        self.sent_files.append(self.chips)
        self.draft, self.page, self.writing, self.chips = "", "chat", [Node("p", "wri")], []

    def more(self):
        self.shown += 4

    def halt(self):
        self.finish()

    def finish(self):
        self.chats[self.open][1].append(("claude", self.writing))
        self.writing = None

    def article(self, number, total, who, content):
        name = "Message %d of %d" % (number, total) if total else ""
        head = Node("h3", role="heading", name=("You said: " if who == "user" else "Claude responded: "), **{"class": "sr-only"})
        if who == "user":
            names = self.sent_files[-1] if self.sent_files and number == total else []
            files = [Node("div", Node("img", name="preview") if name.endswith(".pdf") else Node("p", "TXT"), name=name, **{"class": "cds-attachment group/tile"}) for name in names]
            body = Node("div", *files, Node("div", *[Node("p", part) for part in content.split("\n\n")], **{"class": "cds-message-bubble x"}))
        else:
            body = Node("div", *content, **{"class": "prose"})
        return Node("article", head, body, Node("div", Node("button", name="Copy"), xml_roles="toolbar"), name=name, xml_roles="article")

    def application(self):
        if not self.running:
            return None
        if not self.accessible:
            return Node(role="application", name="claude-desktop")
        sidebar = []
        if self.wide or self.overlay:
            links = [Node("a", name=title, link="https://claude.ai/chat/" + ident, press=lambda ident=ident: self.go(ident),
                          **({"current": "page"} if ident == self.open else {})) for ident, (title, _) in self.chats.items()]
            sidebar = [Node("a", name="Claude", role="radio button", press=lambda: self.go(self.open)),
                       Node("nav", Node("a", name="New", link="https://claude.ai/new", press=lambda: self.go("")), *links, xml_roles="navigation")]
        top = Node("button", name="Hide sidebar" if self.wide else "Show sidebar", press=self.toggle)
        if self.page == "other":
            return Node("", Node("", top, *sidebar, Node("main", Node("p", "code")), role="document web"), role="application")
        entry = Node("div", live=lambda: [Node("p", line) for line in self.draft.split("\n")], role="entry",
                     name="Write your prompt", states=("SHOWING", "EDITABLE"))
        button = lambda: Node("button", name="Stop response", press=self.halt) if self.writing is not None else \
            Node("button", name="Send message", press=self.submit) if self.draft or self.chips else Node("button", name="Dictate")
        chips = lambda: [Node("button", name="Remove " + name, press=lambda name=name: self.chips.remove(name)) for name in self.chips]
        form = Node("form", live=lambda: [*chips(), entry, button(), Node("button", name="Model: Opus 5.6 Medium")])
        if self.page == "new":
            return Node("", Node("", top, *sidebar, Node("main", Node("h2", name="New session"), form), role="document web"), role="application")
        title, messages = self.chats[self.open]
        rows = [self.article(i + 1, len(messages), who, content) for i, (who, content) in enumerate(messages)][-self.shown:]
        if self.writing is not None:
            rows.append(self.article(0, 0, "claude", self.writing))
        older = [Node("button", name="Load earlier messages", press=self.more)] if self.shown < len(messages) else []
        return Node("", Node("", top, *sidebar, Node("main", Node("h2", name=title), *older, Node("div", *rows, xml_roles="feed"), form), role="document web"), role="application")

    # The interface of chat.Desktop. A press or typing makes a new tree, so
    # every read starts from the application, as after a page change.
    def attrs(self, node): return node.attrs
    def role(self, node): return node.role
    def name(self, node): return node.name
    def kids(self, node): return [kid if isinstance(kid, Node) else text(kid) for kid in node.now()] if node.role != "static" else []
    def text(self, node): return "".join(kid if isinstance(kid, str) else chat.OBJECT for kid in node.now())
    def embedded(self, node, offset): return [kid for part in node.now() for kid in (part if isinstance(part, str) else [part])][offset]
    def link(self, node): return node.link
    def state(self, node, name): return name in node.states or name == "ENABLED" or name == "FOCUSED" and node.role == "entry" and self.focused
    def place(self, node): return (100, 900, 200, 40)
    def screen(self): return (1000, 1000)
    def erase(self): self.draft = ""

    def press(self, node):
        self.pressed.append(node.name)
        node.press()
        return True

    def focus(self, node):
        self.focused = self.wide or not self.overlay
        return True

    def type(self, value):
        self.draft += value
        return True


class ModelDesktop(FakeDesktop):
    def __init__(self):
        super().__init__()
        self.model, self.menu, self.stuck = "Example 7.1", False, False
        self.options = [self.model, "Other 6", "Settings"]
        self.locked, self.below = {"Settings"}, set()  # not selectable; outside the visible part of the menu
        # Submenus are empty until they are opened, and only one is open at a time.
        self.older, self.efforts, self.effort, self.inner, self.broken = [], [], "Medium", "", False

    def choose(self, model):
        self.menu, self.inner = False, ""
        if not self.stuck:
            self.model = model

    def application(self):
        app = super().application()
        form = app.kids[0].kids[-1].kids[-1]
        original = form.live
        form.live = lambda: [*original()[:-1], Node("button", name="Model: " + self.model + " " + self.effort,
                                                 press=self.toggle)]
        app.kids.append(Node(live=lambda: [Node("div", *self.items(self.options),
            *self.submenu("Effort", "Effort " + self.effort, self.efforts, self.set_effort),
            *self.submenu("More models", "More models", self.older, self.choose), xml_roles="menu")] if self.menu else []))
        return app

    def submenu(self, key, name, names, choose):
        if not names:
            return []
        inside = [Node("div", *self.items(names, choose), role="menu", name=name, xml_roles="menu")] if self.inner == key else []
        return [Node("div", role="menu item", xml_roles="menuitem", name=name, states=("SHOWING", "VISIBLE"),
                     press=lambda: setattr(self, "inner", "" if self.broken else key)), Node("div", *inside)]

    def set_effort(self, name):
        self.menu, self.inner = False, ""
        if not self.stuck:
            self.effort = name.split()[0]

    def toggle(self):
        self.menu, self.inner = not self.menu, ""

    def items(self, names, choose=None):
        return [Node("div", xml_roles="menuitem" if name in self.locked else "menuitemradio", name=name,
                     press=lambda name=name: (choose or self.choose)(name), states=("VISIBLE",) if name in self.below else ("SHOWING", "VISIBLE"))
                for name in names]


class DesktopChatTests(unittest.TestCase):
    def setUp(self):
        self.now = 0.0
        clock = patch.multiple(chat.time, monotonic=lambda: self.now, sleep=self.sleep)
        clock.start()
        self.addCleanup(clock.stop)
        self.ui = FakeDesktop()
        self.chat = chat.Chat(self.ui)

    def sleep(self, seconds):
        self.now += seconds

    def look(self):
        # Real elements change in place. The fake makes new ones, so look anew.
        self.chat.listed, self.chat.area = 0, {}
        self.now += 5
        return self.chat.look()

    def markdown(self, *nodes):
        parts = []
        chat.Page(self.ui).blocks(Node("div", *nodes), parts)
        return parts

    def run_op(self, op, **values):
        self.count = getattr(self, "count", 0) + 1
        with patch.object(self.chat, "look", self.fresh_look(self.chat.look)):
            return self.chat.run({"id": str(self.count), "op": op, **values}).get("error")

    def fresh_look(self, look):
        def again():
            self.chat.listed, self.chat.area = 0, {}
            return look()
        return again

    def test_text_for_screen_readers_stays_out_of_a_starting_reply(self):
        row = Node("div", Node("span", Node("span", text("Figuring"), **{"class": "cds-row-label max-w-full"})),
                   Node("span", text("running"), **{"class": "sr-only"}), **{"class": "cds-row-line flex"})
        status = Node("span", text("Claude is thinking"), xml_roles="status", **{"class": "sr-only"})
        self.assertEqual(self.markdown(Node("div", row, status)), [("thinking", "Figuring")])

    def test_model_radio_without_version(self):
        self.ui = ModelDesktop()
        self.ui.model = "Example"
        self.ui.options = ["Example", "Other", "Settings"]
        self.chat = chat.Chat(self.ui)
        self.assertEqual(self.chat.models(ONE), (["Example", "Other"], []))
        self.chat.set_model(ONE, "Other")
        self.assertEqual(self.look()["model"], "Other Medium")
        self.assertFalse(self.ui.menu)

    def test_model_menu_with_effort_and_scrolling(self):
        # The real menu: the effort choices are radio items too, and the last models need scrolling.
        self.ui = ModelDesktop()
        self.ui.options = ["Example 7.1 For everyday tasks", "Low", "Medium Recommended", "Max 4\u00d7 or more usage",
                           "Costly 5.2 Requires usage credits Buy credits", "Other 6", "Old 3"]
        self.ui.locked, self.ui.below = {self.ui.options[4]}, {"Old 3"}
        self.chat = chat.Chat(self.ui)
        self.assertEqual(self.chat.models(ONE), (["Example 7.1", "Other 6", "Old 3"], []))
        for name in ("Low", "Costly 5.2"):
            self.assertEqual(self.run_op("model", chat=ONE, model=name), "model_missing")
        self.assertIsNone(self.run_op("model", chat=ONE, model="Old 3"))
        self.assertEqual(self.look()["model"], "Old 3 Medium")
        self.assertFalse(self.ui.menu)

    def test_models_of_the_submenu(self):
        # In a chat the menu itself has only the current model.
        self.ui = ModelDesktop()
        costly = "Costly 5.2 Requires usage credits Buy credits"
        self.ui.options, self.ui.older, self.ui.locked = ["Example 7.1 For everyday tasks"], [costly, "Other 6", "Old 3"], {costly}
        self.chat = chat.Chat(self.ui)
        self.assertEqual(self.chat.models(ONE), (["Example 7.1", "Other 6", "Old 3"], []))
        self.assertFalse(self.ui.menu or self.ui.inner)
        self.assertEqual(self.run_op("model", chat=ONE, model="Costly 5.2"), "model_missing")
        self.assertIsNone(self.run_op("model", chat=ONE, model="Old 3"))
        self.assertEqual(self.look()["model"], "Old 3 Medium")
        # Now the older one is the current model, and the newer one in the submenu.
        self.ui.options, self.ui.older = ["Old 3"], ["Example 7.1", "Other 6"]
        self.assertEqual(self.run_op("model", chat=ONE, model="Example 7.1"), None)
        self.assertEqual(self.look()["model"], "Example 7.1 Medium")
        # Above it there can be several models, in a new chat.
        self.ui.options, self.ui.older = ["Example 7.1", "Other 6"], ["Old 3"]
        self.assertEqual(self.run_op("model", chat=ONE, model="Other 6"), None)
        self.assertEqual(self.look()["model"], "Other 6 Medium")
        self.ui.broken = True  # a short list must not pass for the whole one
        self.assertEqual(self.run_op("models", chat=ONE), "model_menu")
        self.assertFalse(self.ui.menu)

    def test_effort_of_the_model(self):
        self.ui = ModelDesktop()
        self.ui.options, self.ui.older = ["Example 7.1"], ["Old 3"]
        self.ui.efforts = ["Low", "Medium Recommended", "High", "Extra", "Max 3.5\u00d7 or more usage"]
        self.chat = chat.Chat(self.ui)
        answer = self.chat.run({"op": "models", "chat": ONE, "id": "read"})
        self.assertEqual((answer["models"], answer["efforts"]), (["Example 7.1", "Old 3"], ["Low", "Medium", "High", "Extra", "Max"]))
        self.assertFalse(self.ui.menu or self.ui.inner)
        for name in ("Max", "Medium", "Medium"):
            self.assertIsNone(self.run_op("effort", chat=ONE, effort=name))
            self.assertEqual(self.look()["model"], "Example 7.1 " + name)
            self.assertFalse(self.ui.menu)
        self.assertEqual(self.run_op("effort", chat=ONE, effort="Old"), "effort_missing")
        self.ui.stuck = True
        self.assertEqual(self.run_op("effort", chat=ONE, effort="Low"), "effort_unconfirmed")
        self.ui.efforts = []  # a model without the choice
        self.assertEqual(self.chat.models(ONE)[1], [])
        self.assertEqual(self.run_op("effort", chat=ONE, effort="Low"), "effort_missing")
        self.ui.writing = []
        self.assertEqual(self.run_op("effort", chat=ONE, effort="Low"), "model_busy")

    def test_model_menu(self):
        self.ui = ModelDesktop()
        self.chat = chat.Chat(self.ui)
        self.ui.draft = "preserve"
        self.assertEqual(self.chat.run({"op": "models", "chat": ONE, "id": "read"})["models"], self.ui.options[:2])
        self.assertFalse(self.ui.menu)
        self.assertEqual(self.run_op("model", chat=ONE, model="Settings"), "model_missing")
        self.assertFalse(self.ui.menu)
        self.assertIsNone(self.run_op("model", chat=ONE, model="Other 6"))
        self.assertEqual(self.look()["model"], "Other 6 Medium")
        self.assertEqual(self.ui.draft, "preserve")
        self.ui.stuck = True
        self.assertEqual(self.run_op("model", chat=ONE, model="Example 7.1"), "model_unconfirmed")
        self.ui.writing = []
        count = len(self.ui.pressed)
        self.assertEqual(self.run_op("model", chat=ONE, model="Example 7.1"), "model_busy")
        self.assertEqual(self.run_op("models", chat=TWO), "model_changed")
        self.assertEqual(len(self.ui.pressed), count)

    def test_a_reply_becomes_markdown(self):
        code = "if a:\n\techo `date` && $b"
        parts = self.markdown(
            Node("h3", "Claude responded", role="heading", **{"class": "sr-only"}),
            Node("div", Node("span", "Checking the  format"), **{"class": "cds-row-line x"}),
            Node("h2", "Title"),
            Node("p", "a ", Node("strong", "b"), " and ", Node("code", "c"), ", ", Node("a", "d", link="https://example.com/?a=1"), Node("a", "e", link="javascript:x"), "."),
            Node("div", Node("div", "python"), Node("button", name="Copy"), Node("pre", Node("code", code + "\n", **{"class": "language-python"})), **{"class": "x group/copy"}),
            Node("div", Node("div", "text"), Node("code", "line 1\nline 2", **{"class": "language-text"}), **{"class": "group/copy"}),
            Node("div", Node("code", "1\n2")),
            Node("ol", Node("li", Node("::marker", "3. "), "three", Node("ul", Node("li", Node("::marker", "• "), "inner")))),
            Node("table", Node("tr", Node("th", "x"), Node("th", "y")), Node("tr", Node("td", "a|b"), Node("td", Node("code", "z")))),
            Node("blockquote", Node("p", "one\ntwo")),
            Node("div", Node("button", name="Copy"), xml_roles="toolbar"))
        self.assertEqual([part for part in parts if part[1]], [
            ("thinking", "Checking the format"), ("text", "## Title"),
            ("text", "a **b** and `c`, [d](https://example.com/?a=1)e."),
            ("text", "```python\n" + code + "\n```"), ("text", "```text\nline 1\nline 2\n```"), ("text", "```\n1\n2\n```"),
            ("text", "3. three\n   - inner"), ("text", "| x | y |\n| --- | --- |\n| a\\|b | `z` |"), ("text", "> one\n> two")])
        self.assertEqual(self.markdown(Node("pre", "a ``` b")), [("text", "````\na ``` b\n````")])

    def test_a_reply_under_way_and_reports_of_changes_only(self):
        sent = []
        reports = chat.Reports(sent.append)
        header = self.look()
        self.assertEqual((header["page"], header["chat"], header["title"], header["busy"], header["model"]), ("chat", ONE, "First", False, "Opus 5.6 Medium"))
        self.assertTrue(reports.send(header, self.chat.turns(False), self.chat.chats))
        self.assertFalse(reports.send(self.look(), self.chat.turns(False), self.chat.chats))
        self.assertEqual([c["title"] for c in sent[0]["chats"]], ["First", "Second"])
        self.ui.chats[ONE][1].append(("user", "next"))
        self.ui.writing = [Node("p", "one"), Node("p", "tw")]
        header = self.look()
        self.assertTrue(header["busy"])
        reports.send(header, self.chat.turns(True), self.chat.chats)
        self.ui.writing = [Node("p", "one"), Node("p", "two"), Node("p", "three")]
        reports.send(self.look(), self.chat.turns(True), self.chat.chats)
        self.assertEqual([(t["id"], t["prompt"], t["status"], t["items_from"], [i["text"] for i in t["items"]]) for t in sent[1]["turns"]],
                         [(ONE + ".3", "next", "running", 0, ["one", "tw"])])
        self.assertEqual([(t["items_from"], [i["text"] for i in t["items"]]) for t in sent[2]["turns"]], [(1, ["two", "three"])])
        self.assertNotIn("chats", sent[2])
        self.ui.finish()
        reports.send(self.look(), self.chat.turns(False), self.chat.chats)
        self.assertEqual([(t["id"], t["status"], t["items"], t["items_from"]) for t in sent[3]["turns"]], [(ONE + ".3", "completed", [], 3)])

    def test_messages_that_left_the_page_stay_and_removed_ones_go(self):
        messages = self.ui.chats[ONE][1]
        for n in range(4):
            messages += [("user", "q%d" % n), ("claude", [Node("p", "a%d" % n)])]
        self.assertTrue(self.look()["earlier"])
        self.assertEqual([t["prompt"] for t in self.chat.turns(False)], ["q2", "q3"])
        self.assertIsNone(self.run_op("earlier"))
        self.assertEqual([t["prompt"] for t in self.chat.turns(False)], ["q0", "q1", "q2", "q3"])
        self.ui.shown = 4
        self.look()
        self.assertEqual(len(self.chat.turns(False)), 4)
        # Editing an older question removes what followed it.
        del messages[5:]
        messages[4:] = [("user", "edited"), ("claude", [Node("p", "new")])]
        self.look()
        self.assertEqual([t["prompt"] for t in self.chat.turns(False)][-1], "edited")
        self.assertNotIn("q3", [t["prompt"] for t in self.chat.turns(False)])
        self.ui.go(TWO)
        header = self.look()
        self.assertEqual((header["chat"], [t["prompt"] for t in self.chat.turns(False)]), (TWO, ["other"]))

    def test_sending(self):
        self.look()
        self.assertIsNone(self.run_op("send", chat=ONE, text="line **one**\nline two"))
        self.assertEqual(self.ui.chats[ONE][1][-1], ("user", "line **one**\nline two"))
        self.assertEqual(self.run_op("send", chat=ONE, text="again"), "busy")
        self.assertIsNone(self.run_op("stop"))
        self.assertIsNone(self.ui.writing)
        count = len(self.ui.chats[ONE][1])
        # The user opened another chat on the computer in the meantime.
        self.ui.go(TWO)
        self.assertEqual(self.run_op("send", chat=ONE, text="wrong place"), "changed")
        self.ui.draft = "typed on the computer"
        self.assertEqual(self.run_op("send", chat=TWO, text="x"), "draft")
        self.assertEqual(self.ui.draft, "typed on the computer")
        self.ui.draft = ""
        with patch.object(self.ui, "type", lambda value: setattr(self.ui, "draft", "gar") or True):
            self.assertEqual(self.run_op("send", chat=TWO, text="x"), "text")
        self.assertEqual((len(self.ui.chats[ONE][1]), len(self.ui.chats[TWO][1])), (count, 2))

    def test_files_go_with_the_message_or_not_at_all(self):
        places = []

        def drop(x, y, files):
            places.append((x, y))
            self.ui.chips.extend(file["name"] for file in files[:self.taken])
            return True
        self.chat.files = types.SimpleNamespace(drop=drop)
        self.taken = 2
        files = [{"name": "a.pdf", "path": "/x/a.pdf"}, {"name": "b.png", "path": "/x/b.png"}]
        self.assertIsNone(self.run_op("send", chat=ONE, text="see these", files=files))
        self.assertEqual((places, self.ui.sent_files), ([(0.2, 0.92)], [["a.pdf", "b.png"]]))
        self.ui.writing = None
        self.look()
        turn = self.chat.turns(False)[-1]
        self.assertEqual((turn["prompt"], turn["prompt_files"]), ("see these", ["a.pdf", "b.png"]))
        self.ui.writing = [Node("p", "wri")]
        self.ui.finish()
        self.assertIsNone(self.run_op("send", chat=ONE, files=files[:1]))
        self.ui.finish()
        self.taken = 1
        self.assertEqual(self.run_op("send", chat=ONE, text="see these", files=files), "files")
        self.assertEqual((self.ui.draft, self.ui.chips, len(self.ui.sent_files)), ("", [], 2))
        # What was attached on the computer is a draft too.
        self.ui.chips = ["mine.txt"]
        self.assertTrue(self.look()["draft"])
        self.assertEqual(self.run_op("send", chat=ONE, text="hello"), "draft")
        self.assertEqual(self.ui.chips, ["mine.txt"])

    def test_only_confirmed_chat_photos_survive_as_images(self):
        folder = Path(tempfile.gettempdir()) / chat.secrets.token_hex(16) / "cli-attachments" / chat.CHAT_ATTACHMENTS
        folder.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, folder.parent.parent)
        self.chat.folder = folder
        photo = folder / ("1" * 32 + ".png")
        photo.write_bytes(b"picture")
        document = folder / ("2" * 32) / "notes.txt"
        document.parent.mkdir()
        document.write_bytes(b"notes")
        files = [{"name": "image-1.png", "path": str(photo)}, {"name": "notes.txt", "path": str(document)}]
        def drop(x, y, files):
            self.ui.chips.extend(file["name"] for file in files)
            return True
        self.chat.files = types.SimpleNamespace(drop=drop)
        self.assertEqual(self.run_op("send", chat=TWO, text="test", files=files), "changed")
        self.assertEqual(list(folder.glob("*.json")), [])
        self.assertIsNone(self.run_op("send", chat=ONE, text="test", files=files))
        self.assertTrue(photo.exists())
        self.assertFalse(document.exists())
        self.look()
        turn = self.chat.turns(True)[-1]
        expected = ["a." + chat.CHAT_ATTACHMENTS + "." + photo.name]
        self.assertEqual(turn["prompt_images"], expected)
        self.assertEqual(turn["prompt_files"], ["notes.txt"])
        self.chat = chat.Chat(self.ui)
        self.chat.folder = folder
        self.look()
        self.assertEqual(self.chat.turns(True)[-1]["prompt_images"], expected)
        self.ui.chats[TWO][1].append(("user", "test"))
        self.ui.go(TWO)
        self.look()
        self.assertNotIn("prompt_images", self.chat.turns(True)[-1])
        self.ui.go(ONE)
        self.ui.chats[ONE][1][-1] = ("user", "edited")
        self.look()
        self.assertNotIn("prompt_images", self.chat.turns(True)[-1])
        self.ui.chats[ONE][1][-1] = ("user", "test")
        photo.unlink()
        self.look()
        self.assertNotIn("prompt_images", self.chat.turns(True)[-1])

    def test_a_message_can_stop_the_reply_first(self):
        self.assertIsNone(self.run_op("send", chat=ONE, text="one"))
        self.assertEqual(self.run_op("send", chat=ONE, text="two"), "busy")
        self.assertIsNone(self.run_op("send", chat=ONE, text="two", now=True))
        self.assertEqual([content for who, content in self.ui.chats[ONE][1] if who == "user"], ["hello", "one", "two"])
        self.assertIn("Stop response", self.ui.pressed)

    def test_a_repeated_request_is_not_sent_twice(self):
        self.look()
        command = {"id": "same", "op": "send", "chat": ONE, "text": "once"}
        with patch.object(self.chat, "look", self.fresh_look(self.chat.look)):
            first = self.chat.run(command)
            self.assertEqual(first, {"done": "same"})
            self.assertEqual(self.chat.run(command), first)
        self.assertEqual([m for m in self.ui.chats[ONE][1] if m == ("user", "once")], [("user", "once")])

    def test_opening_chats_in_a_narrow_window_puts_the_sidebar_away(self):
        self.ui.wide = False
        self.assertEqual(self.look()["title"], "First")
        self.assertIsNone(self.chat.chats)
        self.assertTrue(self.chat.key.startswith("t"))
        self.assertIsNone(self.run_op("list"))
        self.assertEqual(len(self.chat.chats), 2)
        self.assertFalse(self.ui.overlay)
        self.assertIsNone(self.run_op("open", chat=TWO))
        self.assertEqual((self.ui.open, self.ui.overlay, self.chat.key), (TWO, False, TWO))
        self.assertEqual(self.run_op("open", chat=TWO[:-1] + "9"), "missing")
        self.assertFalse(self.ui.overlay)
        self.assertIsNone(self.run_op("new"))
        self.assertEqual(self.look()["page"], "new")
        self.assertIsNone(self.run_op("send", chat="", text="hello"))
        self.assertEqual(self.look()["title"], "Third")

    def test_the_code_page_is_not_a_chat(self):
        self.ui.page = "other"
        self.assertEqual(self.look(), {"page": "other", "chat": "", "title": "", "busy": False, "can_send": False})
        self.assertEqual(self.run_op("send", chat="", text="x"), "changed")
        self.assertIsNone(self.run_op("open", chat=TWO))
        self.assertEqual(self.ui.open, TWO)

    def test_the_list_is_read_from_the_code_page_too(self):
        self.ui.page = "other"
        self.assertEqual(self.look()["page"], "other")
        self.assertIsNone(self.run_op("list"))
        self.assertEqual((self.ui.page, [chat["title"] for chat in self.chat.chats]), ("chat", ["First", "Second"]))

    def test_a_closed_window_and_one_without_accessibility(self):
        for change, reason, limit in (("running", "closed", 3), ("accessible", "component", 12)):
            ui, begin = FakeDesktop(), self.now
            setattr(ui, change, False)
            with self.assertRaises(chat.Refused) as refused:
                chat.follow(lambda seconds: self.sleep(seconds) or "", lambda value: None, ui)
            self.assertEqual(str(refused.exception), reason)
            self.assertLess(self.now - begin, limit)

    def test_follow_answers_commands_and_ends_with_its_input(self):
        sent, commands = [], iter([json.dumps({"id": "a", "op": "open", "chat": TWO}), "", None])
        look = chat.Chat.look

        def again(this):
            this.listed, this.area = 0, {}
            return look(this)
        with patch.object(chat.Chat, "look", again):
            chat.follow(lambda seconds: next(commands), sent.append, self.ui)
        self.assertIn({"done": "a"}, sent)
        self.assertEqual([r["chat"] for r in sent if "chat" in r], [ONE, TWO])

    def test_long_text_is_split_between_characters(self):
        value = "字a" * 5000
        parts = list(chat.pieces(value, 6000))
        self.assertEqual("".join(parts), value)
        self.assertLessEqual(max(len(part.encode()) for part in parts), 6000)
        self.assertEqual(list(chat.pieces("", 5)), [])


if __name__ == "__main__":
    unittest.main()

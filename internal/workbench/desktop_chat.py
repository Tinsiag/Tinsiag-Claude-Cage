"""Follow the chat shown in Claude Desktop for a paired phone.

Claude Desktop keeps its chats on claude.ai, not on this computer. This reads
only what its window shows, through the accessibility interface that screen
readers use, and works its own buttons. It calls no private service, reads no
credentials and does not touch the application's debugging protection.

Input and output are JSON lines. Every report has the form of the session
follower in cli_channel.py: complete header, changed turns, their order.
"""
import contextlib
import hashlib
import http.client
import json
import os
import pathlib
import re
import secrets
import select
import socket
import subprocess
import sys
import time
import urllib.parse

OBJECT = "\ufffc"  # stands for an embedded element in accessible text
DEPTH = 70
TEXT_LIMIT = 24000
CHAT = re.compile(r"/chat/([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})(?:$|[?#])")
CHAT_ATTACHMENTS = "c4a7c4a7-0000-4000-8000-000000000000"
PHOTO = re.compile(r"[0-9a-f]{32}\.(?:png|jpg)")
NUMBER = re.compile(r"\D*(\d+)\D+(\d+)\D*$")
BLOCKS = {"p", "ul", "ol", "pre", "table", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "hr"}
EMBEDDED = {"button", "svg", "time"}


class Refused(Exception):
    """An operation the window did not allow; the phone shows the reason."""


class Desktop:
    """The accessible elements of Claude Desktop. Tests replace this class."""

    def __init__(self):
        runtime = pathlib.Path("/run/desktop-session")
        try:
            os.kill(int((runtime / "app-pid").read_text()), 0)
            os.environ["DBUS_SESSION_BUS_ADDRESS"] = (runtime / "bus-address").read_text()
        except (OSError, ValueError):
            raise Refused("closed")
        os.environ.update(DISPLAY=":78", XAUTHORITY=str(runtime / "Xauthority"), XDG_RUNTIME_DIR=str(runtime))
        try:
            import warnings
            warnings.simplefilter("ignore")
            import gi
            gi.require_version("Atspi", "2.0")
            from gi.repository import Atspi
        except (ImportError, ValueError):
            raise Refused("component")
        self.api = Atspi
        if Atspi.init() not in (0, 1):
            raise Refused("component")
        Atspi.set_timeout(1500, 5000)

    def attrs(self, node):
        try:
            return node.get_attributes() or {}
        except Exception:
            return {}

    def role(self, node):
        try:
            return node.get_role_name()
        except Exception:
            return ""

    def name(self, node):
        try:
            return node.get_name() or ""
        except Exception:
            return ""

    def kids(self, node):
        try:
            return [k for k in (node.get_child_at_index(i) for i in range(node.get_child_count())) if k]
        except Exception:
            return []

    def text(self, node):
        try:
            return self.api.Text.get_text(node, 0, -1)
        except Exception:
            return None

    def embedded(self, node, offset):
        try:
            index = self.api.Hypertext.get_link_index(node, offset)
            return self.api.Hypertext.get_link(node, index).get_object(0)
        except Exception:
            return None

    def link(self, node):
        try:
            return self.api.Hyperlink.get_uri(node.get_hyperlink(), 0) or ""
        except Exception:
            return ""

    def state(self, node, name):
        try:
            return node.get_state_set().contains(getattr(self.api.StateType, name))
        except Exception:
            return False

    def press(self, node):
        try:
            return bool(self.api.Action.do_action(node, 0))
        except Exception:
            return False

    def focus(self, node):
        try:
            return bool(self.api.Component.grab_focus(node))
        except Exception:
            return False

    def parent(self, node):
        try:
            return node.get_parent()
        except Exception:
            return None

    def place(self, node):
        """Left, top, width and height on the screen."""
        try:
            area = self.api.Component.get_extents(node, self.api.CoordType.SCREEN)
            return (area.x, area.y, area.width, area.height) if area.width > 0 and area.height > 0 else None
        except Exception:
            return None

    def screen(self):
        try:
            size = subprocess.run(["xdotool", "getdisplaygeometry"], capture_output=True, text=True, timeout=3).stdout.split()
            return (int(size[0]), int(size[1]))
        except (OSError, ValueError, IndexError, subprocess.SubprocessError):
            return None

    def erase(self):
        """Empty the box that has the focus."""
        try:
            return subprocess.run(["xdotool", "key", "--clearmodifiers", "ctrl+a", "BackSpace"], timeout=3).returncode == 0
        except (OSError, subprocess.SubprocessError):
            return False

    def application(self):
        for app in self.kids(self.api.get_desktop(0)):
            if self.name(app) == "claude-desktop":
                return app

    def type(self, text):
        """Commit text through the input method of the desktop session."""
        def ask(payload):
            with socket.socket(socket.AF_UNIX) as conn:
                conn.settimeout(3)
                conn.connect(str(pathlib.Path.home() / ".cache/input-method/input.sock"))
                conn.sendall(json.dumps(payload).encode() + b"\n")
                return json.loads(conn.makefile("rb").readline(32769))
        try:
            for part in pieces(text, 6000):
                status, end = {}, time.monotonic() + 3
                while not (status.get("available") and status.get("context")) and time.monotonic() < end:
                    status = ask({"mode": "status"})  # follows the focus a moment later
                    time.sleep(.05)
                session = secrets.token_hex(16)
                if not (status.get("available") and status.get("context") and
                        ask({"mode": "begin", "context": status["context"], "session": session, "sequence": 0}).get("available") and
                        ask({"mode": "commit", "session": session, "sequence": 1, "text": part}).get("available")):
                    return False
            return True
        except (OSError, ValueError):
            return False


def pieces(text, limit):
    """Split text into parts of at most limit UTF-8 bytes."""
    part, size = [], 0
    for char in text:
        width = len(char.encode())
        if part and size + width > limit:
            yield "".join(part)
            part, size = [], 0
        part.append(char)
        size += width
    if part:
        yield "".join(part)


class Files:
    """The service of the desktop session that hands files to a window."""

    SOCKET = "/run/desktop-session/files.sock"

    def call(self, path, body):
        connection = http.client.HTTPConnection("localhost", timeout=20)
        try:
            connection.sock = socket.socket(socket.AF_UNIX)
            connection.sock.settimeout(20)
            connection.sock.connect(self.SOCKET)
            connection.request("POST", path, body)
            answer = connection.getresponse()
            data = answer.read()
            return json.loads(data) if answer.status == 200 else None
        except (OSError, ValueError, http.client.HTTPException):
            return None
        finally:
            connection.close()

    def drop(self, x, y, files):
        """Drop files on a point of the screen, given as parts of its size."""
        self.upload_id = None
        request = self.call("/start", json.dumps({"kind": "drop", "x": x, "y": y}))
        if not request:
            return False
        for file in files:
            query = urllib.parse.urlencode({"id": request["id"], "name": file["name"]})
            try:
                with open(file["path"], "rb") as stream:
                    accepted = self.call("/upload?" + query, stream.read())
            except OSError:
                accepted = None
            if not accepted:
                self.call("/cancel", json.dumps({"id": request["id"]}))
                return False
        if not self.call("/finish", json.dumps({"id": request["id"]})):
            return False
        self.upload_id = request["id"]
        return True


def discard(files):
    """The window has copies of its own once the message is out."""
    for file in files:
        path = pathlib.Path(file["path"])
        try:
            if "cli-attachments" in path.parts and ".." not in path.parts:
                path.unlink()
                if re.fullmatch("[0-9a-f]{32}", path.parent.name):
                    path.parent.rmdir()
        except OSError:
            pass


def letters(value):
    return re.sub(r"\W+", "", value)


def same_text(shown, wanted):
    """The box may turn some characters into formatting, so compare letters."""
    if letters(wanted):
        return letters(shown) == letters(wanted)
    return "".join(shown.split()) == "".join(wanted.split())


class Page:
    """Finds elements and turns a message into Markdown."""

    def __init__(self, ui):
        self.ui = ui

    def find(self, node, test, depth=0):
        if depth > DEPTH:
            return None
        if test(node):
            return node
        for kid in self.ui.kids(node):
            found = self.find(kid, test, depth + 1)
            if found:
                return found

    def every(self, node, test, found=None, depth=0):
        found = [] if found is None else found
        if depth > DEPTH:
            return found
        if test(node):
            found.append(node)
        else:
            for kid in self.ui.kids(node):
                self.every(kid, test, found, depth + 1)
        return found

    def tag(self, node):
        return self.ui.attrs(node).get("tag", "")

    def is_role(self, node, *names):
        return self.ui.attrs(node).get("xml-roles", "") in names

    def raw(self, node):
        """Exact text, including that of embedded elements."""
        text = self.ui.text(node)
        if text is None:
            return "".join(map(self.raw, self.ui.kids(node)))
        if OBJECT not in text:
            return text
        out = []
        for offset, char in enumerate(text):
            if char == OBJECT:
                inner = self.ui.embedded(node, offset)
                char = self.raw(inner) if inner else ""
            out.append(char)
        return "".join(out)

    def inline(self, node):
        tag, kids = self.tag(node), self.ui.kids(node)
        if tag in EMBEDDED:
            return ""
        if tag == "br":
            return "\n"
        if tag == "img":
            return "[" + (self.ui.name(node) or "图片") + "]"
        if tag == "code":
            text = self.raw(node)
            ticks = "`" * (max(map(len, re.findall("`+", text)), default=0) + 1)
            return ticks + text + ticks
        text = "".join(map(self.inline, kids)) if kids else self.raw(node)
        if not text.strip():
            return text
        if tag == "a":
            link = self.ui.link(node)
            return "[%s](%s)" % (text, link) if link.startswith(("https://", "http://")) else text
        mark = {"strong": "**", "b": "**", "em": "*", "i": "*", "del": "~~", "s": "~~"}.get(tag, "")
        return mark + text + mark

    def fence(self, node):
        text = self.raw(node)
        text = text[:-1] if text.endswith("\n") else text
        language = next((m[1] for m in (re.search(r"language-([\w+#.-]+)", self.ui.attrs(n).get("class", ""))
                                        for n in [node] + self.ui.kids(node)) if m), "")
        ticks = "`" * max(3, max(map(len, re.findall("`+", text)), default=0) + 1)
        return "%s%s\n%s\n%s" % (ticks, language, text, ticks)

    def blocks(self, node, out):
        """Append (kind, Markdown) for each part of a reply."""
        for kid in self.ui.kids(node):
            attrs = self.ui.attrs(kid)
            tag, classes = attrs.get("tag", ""), attrs.get("class", "").split()
            if "sr-only" in classes or tag in EMBEDDED or attrs.get("xml-roles") in ("toolbar", "status"):
                continue
            if tag in BLOCKS:
                out.append(("text", self.block(kid, tag)))
                continue
            code = self.find(kid, lambda n: self.tag(n) in ("pre", "code"))
            if "group/copy" in classes and code:
                out.append(("text", self.fence(code)))  # the header above it repeats the language
            elif "cds-row-line" in classes:
                # Beside its label the row has words for screen readers only.
                label = self.find(kid, lambda n: "cds-row-label" in self.ui.attrs(n).get("class", "").split())
                out.append(("thinking", " ".join(self.raw(label or kid).split())))
            elif self.find(kid, lambda n: self.tag(n) in BLOCKS or "cds-row-line" in self.ui.attrs(n).get("class", "").split()):
                self.blocks(kid, out)
            elif code and "\n" in self.raw(code).strip():
                out.append(("text", self.fence(code)))
            else:
                out.append(("text", self.inline(kid).strip()))

    def block(self, node, tag):
        if tag == "p":
            return self.inline(node).strip("\n")
        if tag == "pre":
            return self.fence(node)
        if tag in ("ul", "ol"):
            return self.items(node)
        if tag == "table":
            return self.table(node)
        if tag == "hr":
            return "---"
        if tag == "blockquote":
            inner = []
            self.blocks(node, inner)
            return "\n".join("> " + line for line in "\n\n".join(text for _, text in inner).split("\n"))
        return "#" * int(tag[1]) + " " + self.inline(node).strip()

    def items(self, node):
        out = []
        for item in self.ui.kids(node):
            if self.tag(item) != "li":
                continue
            mark, text, rest = "- ", [], []
            for kid in self.ui.kids(item):
                tag = self.tag(kid)
                if tag == "::marker":
                    label = self.raw(kid).strip()
                    mark = label + " " if re.fullmatch(r"\d+[.)]", label) else "- "
                elif tag in BLOCKS and tag != "p":
                    rest.append(self.block(kid, tag))
                elif tag not in BLOCKS and self.find(kid, lambda n: self.tag(n) in BLOCKS - {"p"}):
                    inner = []
                    self.blocks(kid, inner)
                    rest.extend(part for _, part in inner)
                else:
                    text.append(("\n\n" if tag == "p" and text else "") + self.inline(kid))
            indent = "\n" + " " * len(mark)
            out.append(mark + "\n".join(["".join(text).strip(), *rest]).replace("\n", indent))
        return "\n".join(out)

    def table(self, node):
        rows = [[self.inline(cell).replace("|", "\\|").replace("\n", " ").strip()
                 for cell in self.every(row, lambda n: self.tag(n) in ("th", "td"))]
                for row in self.every(node, lambda n: self.tag(n) == "tr")]
        rows = [row for row in rows if row]
        if not rows:
            return ""
        rows.insert(1, ["---"] * len(rows[0]))
        return "\n".join("| " + " | ".join(row) + " |" for row in rows)


class Composer(Page):
    """The box a message is written in. A page sets entry, the box itself, box
    with its buttons and frame, which also holds what is attached."""

    def __init__(self, ui, files=None):
        super().__init__(ui)
        self.files = files or Files()
        self.entry = self.box = self.frame = None

    def button(self, pattern, root):
        return root and self.find(root, lambda n: "button" in self.ui.role(n) and re.match(pattern, self.ui.name(n), re.I))

    def attached(self):
        return self.every(self.frame, lambda n: "button" in self.ui.role(n) and re.match(r"remove (?!queued)", self.ui.name(n), re.I)) if self.frame else []

    def content(self):
        """What the box holds: text and names of files."""
        return (self.raw(self.entry).replace(OBJECT, "").strip(), [self.ui.name(n) for n in self.attached()]) if self.entry else ("", [])

    def draft(self):
        """Something the user has begun to write on the computer."""
        return any(self.content())

    def wait(self, test, seconds):
        end = time.monotonic() + seconds
        while True:
            found = test()
            if found or time.monotonic() > end:
                return found
            time.sleep(.05)

    def fill(self, text, files, send):
        """Attach the files, write the text and return the button that sends
        them. If a part fails, what was put in is taken back."""
        try:
            if files:
                self.attach(files)
            if text:
                if not self.ui.focus(self.entry) or not self.wait(lambda: self.ui.state(self.entry, "FOCUSED"), 2) or not self.ui.type(text):
                    raise Refused("focus")
                if not self.wait(lambda: same_text(self.raw(self.entry), text), 5):
                    raise Refused("text")
            # The button works once the files have been taken in.
            button = self.wait(lambda: next((b for b in [self.button(send, self.box)] if b and self.ui.state(b, "ENABLED")), None), 20 if files else 3)
            if not button:
                raise Refused("files" if files else "page")
            return button
        except Refused:
            self.clear(text)
            raise

    def attach(self, files):
        area, size = self.ui.place(self.entry), self.ui.screen()
        if not area or not size:
            raise Refused("files")
        x, y = (area[0] + area[2] / 2) / size[0], (area[1] + area[3] / 2) / size[1]
        if not 0 < x < 1 or not 0 < y < 1 or not self.files.drop(x, y, files):
            raise Refused("files")
        if not self.wait(lambda: len(self.attached()) >= len(files), 10):
            raise Refused("files")

    def clear(self, text):
        """Take back what this request put into the box, and only that."""
        for _ in range(8):
            button = next(iter(self.attached()), None)
            if not button or not self.ui.press(button):
                break
            time.sleep(.2)
        left = self.content()[0]
        if left and letters(text).startswith(letters(left)) and self.ui.focus(self.entry):
            self.ui.erase()


class Chat(Composer):
    def __init__(self, ui, files=None):
        super().__init__(ui, files)
        self.app = self.nav = None
        self.area = {}  # the main area with its feed, form and title
        self.dialog = False
        self.title = self.current = ""
        self.key = ""  # the chat that the known messages belong to
        self.known = {}  # number -> (from the user, prompt or parts, names of files)
        self.pictures = {}
        share = pathlib.Path.home() / ".local/share"
        root = "cage" if not os.path.lexists(share / "workbench") and (share / "cage").is_dir() else "workbench"
        self.folder = share / root / "cli-attachments" / CHAT_ATTACHMENTS
        self.quiet = ()
        self.settled = 0
        self.chats = None
        self.listed = 0
        self.sent = {}

    # Reading

    def locate(self):
        """Find the areas of the window. Messages are many, so stay out of them."""
        self.app = self.ui.application()
        if not self.app:
            raise Refused("closed")
        mains, documents, navs = [], [], []
        self.dialog = False

        def scan(node, area, depth=0):
            if depth > DEPTH:
                return
            role, attrs = self.ui.role(node), self.ui.attrs(node)
            tag, kind = attrs.get("tag"), attrs.get("xml-roles")
            if role == "document web":
                documents.append(node)
            if tag == "main":
                area = {"main": node}
                mains.append(area)
            if kind == "navigation":
                navs.append(node)
                return
            if area is not None:
                if kind == "feed" or role == "form":
                    area["feed" if kind == "feed" else "form"] = node
                    return
                if tag == "h2":
                    area.setdefault("title", node)
                if role == "button" and re.match("load earlier", self.ui.name(node), re.I):
                    area["earlier"] = node
            if role in ("dialog", "alert dialog") and self.ui.state(node, "SHOWING"):
                self.dialog = True
            for kid in self.ui.kids(node):
                scan(kid, area, depth + 1)
        scan(self.app, None)
        if not documents:
            raise Refused("component")  # opened without the accessibility option
        # The innermost main area that has a composer belongs to Chat.
        self.area = next((area for area in reversed(mains) if "form" in area), {})
        self.nav = next((nav for nav in navs if self.chat_links(nav)), None)

    def composer(self):
        form = self.area.get("form")
        return form and self.find(form, lambda n: self.ui.role(n) == "entry" and self.ui.state(n, "EDITABLE"))

    def compose_button(self, pattern):
        return self.area.get("form") and self.button(pattern, self.area["form"])

    def button(self, pattern, root=None):
        return super().button(pattern, root or self.app)

    def chat_links(self, nav):
        return self.every(nav, lambda n: self.ui.role(n) == "link" and CHAT.search(self.ui.link(n)))

    def read_list(self):
        """The chats in the sidebar; None while the window hides it."""
        if not self.nav or not self.ui.state(self.nav, "SHOWING"):
            return None
        current, chats = "", []
        for link in self.chat_links(self.nav):
            ident = CHAT.search(self.ui.link(link))[1]
            if self.ui.attrs(link).get("current", "false") != "false":
                current = ident
            if all(chat["id"] != ident for chat in chats):
                chats.append({"id": ident, "title": " ".join(self.ui.name(link).split())[:200]})
        self.chats = chats
        return current

    def articles(self):
        feed = self.area.get("feed")
        return self.every(feed, lambda n: self.is_role(n, "article")) if feed else []

    def heading(self):
        title = self.area.get("title")
        return " ".join(self.ui.name(title).split())[:200] if title and self.area.get("feed") else ""

    def message(self, article):
        """Whether the user wrote it, its text or its parts, and its files."""
        bubble = self.find(article, lambda n: "message-bubble" in self.ui.attrs(n).get("class", ""))
        heading = self.find(article, lambda n: self.tag(n) in ("h2", "h3") and "sr-only" in self.ui.attrs(n).get("class", ""))
        if bubble or (heading and self.ui.name(heading).startswith("You said")):
            parts = self.every(bubble or article, lambda n: self.tag(n) == "p") or [bubble or article]
            files = self.every(article, lambda n: n is not bubble and self.ui.name(n) and (
                "cds-attachment" in self.ui.attrs(n).get("class", "").split() or self.tag(n) == "img"))
            return True, "\n\n".join(map(self.raw, parts))[:TEXT_LIMIT], [" ".join(self.ui.name(n).split())[:200] for n in files][:20]
        parts = []
        self.blocks(article, parts)
        return False, [{"type": kind, "text": text[:TEXT_LIMIT]} for kind, text in parts if text], []

    def look(self):
        """Read the window once and return the header of a report."""
        now = time.monotonic()
        alive = self.area and all(self.ui.state(self.area[part], "SHOWING") for part in ("main", "form"))
        if not alive or now - self.listed > 3:
            self.locate()
            self.listed, self.current = now, self.read_list()
        if not self.area:
            self.known, self.key, self.pictures = {}, "", {}
            return {"page": "other", "chat": "", "title": "", "busy": False, "can_send": False}
        articles, title = self.articles(), self.heading()
        if title != self.title:  # another chat was opened on the computer
            self.title = title
            self.locate()
            self.listed, self.current = now, self.read_list()
            articles = self.articles()
        key = ""
        if articles:
            same = [chat["id"] for chat in self.chats or [] if chat["title"] == title]
            key = self.current or (same[0] if len(same) == 1 else "") or "t" + hashlib.sha256(title.encode()).hexdigest()[:20]
        if key != self.key:
            self.key, self.known, self.quiet, self.pictures = key, {}, (), {}
        names = [NUMBER.match(self.ui.name(a)) for a in articles]
        # Only a finished message carries its number.
        busy = bool(self.compose_button("stop ")) or bool(names and not names[-1])
        signature = (key, tuple(m and m[0] for m in names), title)
        self.settled = 0 if busy or signature != self.quiet else self.settled + 1
        self.quiet = signature
        if self.settled < 3:
            self.remember(articles, names)
        entry = self.entry = self.composer()
        self.box = self.frame = self.area.get("form")
        model = self.compose_button("model: ")
        return {"page": "chat" if articles else "new", "chat": key, "title": title, "busy": busy,
                "can_send": bool(entry), "draft": self.draft(),
                "model": self.ui.name(model).partition(": ")[2][:60] if model else "",
                "earlier": bool(self.known) and min(self.known) > 1,
                "choice": self.dialog}

    def remember(self, articles, names):
        number, total, seen = 0, 0, []
        for article, match in zip(articles, names):
            number = int(match[1]) if match else number + 1
            total = max(total, int(match[2]) if match else number)
            seen.append((number, article))
        for number, article in seen:
            # Only the newest exchange still changes. Read the others again
            # once the page has come to rest.
            if number in self.known and number <= total - 2 and self.settled != 2:
                continue
            self.known[number] = self.message(article)
        self.known = {n: m for n, m in self.known.items() if n <= total}
        # Keep one unbroken stretch up to the newest message.
        first = total
        while first - 1 in self.known:
            first -= 1
        self.known = {n: m for n, m in self.known.items() if n >= first}

    def picture_index(self, number, prompt):
        # Never use a file name or URL from the accessibility tree as a path.
        # An edited message must not inherit the old message's pictures.
        digest = hashlib.sha256(f"{self.key}\0{number}\0{prompt}".encode()).hexdigest()
        return self.folder / (digest + ".json")

    def keep_pictures(self, chat, number, text, files):
        """Only a confirmed send binds a cleaned upload to a chat article."""
        entry = self.known.get(number)
        if (not files or not entry or not entry[0] or not self.key or self.folder.is_symlink()
                or (chat and self.key != chat) or (text and not same_text(entry[1], text[:TEXT_LIMIT]))):
            return files
        photos, discardable = {}, []
        for file in files:
            path = pathlib.Path(file["path"])
            if path.parent == self.folder and PHOTO.fullmatch(path.name):
                photos[file["name"]] = path.name
            else:
                discardable.append(file)
        if photos:
            index = self.picture_index(number, entry[1])
            self.pictures[index] = photos
            # A title-derived key is not a chat ID. Never restore it in a
            # different window. The normal temporary-upload sweep removes
            # both pictures and indexes; neither contains the prompt.
            if not self.key.startswith("t"):
                try:
                    with index.open("x", encoding="ascii") as out:
                        json.dump(photos, out)
                except OSError:
                    pass
        return discardable

    def message_pictures(self, number, prompt):
        index = self.picture_index(number, prompt)
        if index not in self.pictures:
            photos = {}
            if not self.key.startswith("t") and not self.folder.is_symlink() and not index.is_symlink():
                try:
                    with index.open(encoding="ascii") as stream:
                        saved = json.loads(stream.read(1024))
                    if isinstance(saved, dict):
                        photos = {k: v for k, v in saved.items() if isinstance(v, str) and PHOTO.fullmatch(v)}
                except (ValueError, OSError):
                    pass
            self.pictures[index] = photos
        return {k: "a." + CHAT_ATTACHMENTS + "." + v for k, v in self.pictures[index].items()
                if (self.folder / v).is_file() and not (self.folder / v).is_symlink()}

    def turns(self, busy):
        turns = []
        for number in sorted(self.known):
            mine, content, files = self.known[number]
            if mine or not turns:
                start = number if mine else number - 1
                pictures = self.message_pictures(number, content) if mine else {}
                names = [name for name in files if name not in pictures]
                turns.append({"id": "%s.%d" % (self.key, start), "prompt": content if mine else "", "status": "completed", "items": [],
                              **({"prompt_files": names} if names else {}), **({"prompt_images": list(pictures.values())} if pictures else {})})
            if not mine:
                turns[-1]["items"].extend(content)
        if turns and busy:
            turns[-1]["status"] = "running"
        return turns

    # Operations

    def fresh(self):
        self.listed = 0
        return self.look()

    def sidebar(self):
        """Show the sidebar when the window is too narrow for it."""
        self.fresh()
        if self.nav and self.ui.state(self.nav, "SHOWING"):
            return False
        show = self.button("(show|open|expand) sidebar")
        if not show or not self.ui.press(show) or not self.wait(lambda: self.fresh() and self.nav, 4):
            raise Refused("sidebar")
        return True

    def hide_sidebar(self):
        """Put away a sidebar that covers a narrow page; the same button toggles it."""
        self.fresh()
        toggle = self.nav and self.ui.state(self.nav, "SHOWING") and self.button(r"\w+ sidebar")
        if toggle and self.ui.press(toggle):
            self.wait(lambda: self.fresh() and not (self.nav and self.ui.state(self.nav, "SHOWING")), 3)

    def listing(self):
        self.chat_tab()  # the Code page lists its sessions instead
        if self.sidebar():
            self.hide_sidebar()

    def chat_tab(self):
        """Leave the Code or Cowork page."""
        if self.fresh()["page"] != "other":
            return
        test = lambda: self.find(self.app, lambda n: self.ui.role(n) == "radio button" and re.fullmatch(r"(Claude|Chat)(,.*)?", self.ui.name(n)))
        tab, show = test(), None
        if not tab:
            show = self.button("(show|open|expand) sidebar")
            if show:
                self.ui.press(show)
                tab = self.wait(test, 4)
        if not tab or not self.ui.press(tab) or not self.wait(lambda: self.fresh()["page"] != "other", 8):
            raise Refused("page")
        if show:
            self.hide_sidebar()

    def open(self, ident):
        self.chat_tab()
        if self.key == ident:
            return
        opened = self.sidebar()
        link = next((n for n in self.chat_links(self.nav) if CHAT.search(self.ui.link(n))[1] == ident), None)
        if not link:
            if opened:
                self.hide_sidebar()
            raise Refused("missing")
        title = " ".join(self.ui.name(link).split())[:200]
        shown = self.ui.press(link) and self.wait(lambda: self.shows(ident, title), 10)
        if opened:
            self.hide_sidebar()
        if not shown:
            raise Refused("page")

    def shows(self, ident, title):
        header = self.fresh()
        return header["page"] == "chat" and (header["chat"] == ident or header["title"] == title)

    def new(self):
        self.chat_tab()
        if self.fresh()["page"] == "new":
            return
        opened = self.sidebar()
        link = self.find(self.app, lambda n: self.ui.role(n) == "link" and re.search(r"claude\.ai/new$", self.ui.link(n)))
        shown = link and self.ui.press(link) and self.wait(lambda: self.fresh()["page"] == "new", 8)
        if opened:
            self.hide_sidebar()
        if not shown:
            raise Refused("page")

    def earlier(self):
        before = min(self.known, default=1)
        if before <= 1:
            return

        def loaded():
            self.quiet = ()
            self.look()
            return min(self.known, default=1) < before
        for _ in range(4):  # a press is ignored while the page still settles
            self.fresh()
            more = self.area.get("earlier")
            if more and self.ui.press(more) and self.wait(loaded, 2):
                return
        raise Refused("earlier")

    def model_context(self, chat):
        header = self.fresh()
        if header["page"] == "other" or header["chat"] != chat:
            raise Refused("model_changed")
        if header["busy"]:
            raise Refused("model_busy")
        if header["choice"] or not header["model"]:
            raise Refused("model_button")
        return header["model"]

    def model_popup(self):
        menus = []

        def scan(node, depth=0):
            if depth > DEPTH:
                return
            kind = self.ui.attrs(node).get("xml-roles")
            if kind in ("navigation", "feed", "article") or self.ui.role(node) == "entry":
                return
            if kind in ("menu", "listbox") or self.ui.role(node) in ("menu", "list box"):
                if self.ui.state(node, "SHOWING"):
                    menus.append(node)
                return
            for child in self.ui.kids(node):
                scan(child, depth + 1)

        scan(self.app)
        if len(menus) > 1:
            raise Refused("model_menu")
        return menus[0] if menus else None

    def model_items(self, menu):
        return self.every(menu, lambda node: self.is_role(node, "menuitemradio", "option", "menuitem")
                          or self.ui.role(node) in ("radio menu item", "menu item", "list item"))

    def submenu(self, menu, name):
        """Open a submenu, which is empty until then, and return its items."""
        item = next((item for item in self.model_items(menu) if re.match(name + r"\b", self.ui.name(item))), None)
        if not item:
            return []
        counts = [0]

        def filled():
            inside = lambda node: self.ui.role(node) == "menu" and re.match(name + r"\b", self.ui.name(node))
            menu = self.model_popup()
            box = menu and self.find(menu, inside)
            items = self.model_items(box) if box else []
            counts.append(len(items))
            return items if counts[-1] == counts[-2] > 0 else None

        items = self.ui.press(item) and self.wait(filled, 2)
        if not items:
            raise Refused("model_menu")
        return items

    def effort_options(self, menu):
        """How thoroughly Claude thinks; not every model has the choice."""
        items = [item for item in self.submenu(menu, "Effort") if self.ui.role(item) == "radio menu item" or self.is_role(item, "menuitemradio")]
        return {self.ui.name(item).split()[0]: item for item in items if self.ui.name(item).split() and self.ui.state(item, "ENABLED")}

    def model_options(self, items, current):
        # The menu holds other choices too, such as the effort. Only models
        # carry a version, so those stay apart from items without one.
        groups = {(True, True): {}, (True, False): {}, (False, True): {}}
        for item in items:
            # An item that needs scrolling is VISIBLE but not SHOWING.
            if not self.ui.state(item, "VISIBLE") or not self.ui.state(item, "ENABLED"):
                continue
            selectable = self.is_role(item, "menuitemradio", "option") or self.ui.role(item) == "radio menu item"
            name = " ".join(self.ui.name(item).split())
            label = re.match(r"(?:Claude )?[A-Za-z][\w-]*(?: [A-Za-z][\w-]*)? \d+(?:\.\d+)*(?=\s|$)", name)
            if not label and not selectable:
                continue
            model = label[0] if label else name
            if not model or len(model) > 60:
                continue
            options = groups[selectable, bool(label)]
            if model in options:
                raise Refused("model_menu")
            options[model] = item
        for options in groups.values():
            if any(current == name or current.startswith(name + " ") for name in options):
                return options
        raise Refused("model_menu")

    @contextlib.contextmanager
    def model_menu(self, chat):
        """The open menu and the choice it starts from. Closes it again."""
        current = self.model_context(chat)
        button = self.compose_button("model: ")
        if not button or not self.ui.state(button, "ENABLED"):
            raise Refused("model_button")
        if self.model_popup() or not self.ui.press(button):
            raise Refused("model_menu")
        try:
            menu = self.wait(self.model_popup, 2)
            if not menu:
                raise Refused("model_menu")
            yield menu, current
        finally:
            if self.model_popup() and self.ui.state(button, "SHOWING"):
                if not self.ui.press(button) or not self.wait(lambda: not self.model_popup(), 1):
                    raise Refused("model_menu")

    def all_models(self, menu, current):
        # In a chat the menu itself has only the current one.
        return self.model_options(self.model_items(menu) + self.submenu(menu, "More models"), current)

    def models(self, chat):
        with self.model_menu(chat) as (menu, current):
            efforts = list(self.effort_options(menu))  # The next submenu closes this one.
            return list(self.all_models(menu, current)), efforts

    def set_model(self, chat, target):
        with self.model_menu(chat) as (menu, current):
            self.pick(chat, current, self.all_models(menu, current), target, "model",
                      lambda shown: shown == target or shown.startswith(target + " "))

    def set_effort(self, chat, target):
        with self.model_menu(chat) as (menu, current):
            self.pick(chat, current, self.effort_options(menu), target, "effort", lambda shown: shown.endswith(" " + target))

    def pick(self, chat, current, options, target, kind, shows):
        if target not in options:
            raise Refused(kind + "_missing")
        if self.model_context(chat) != current:
            raise Refused(kind + "_unconfirmed")
        if shows(current):
            return
        if not self.ui.press(options[target]) or not self.wait(lambda: shows(self.model_context(chat)), 3):
            raise Refused(kind + "_unconfirmed")

    def stop(self):
        button = self.compose_button("stop ")
        if button and self.ui.press(button):
            self.wait(lambda: not self.look()["busy"], 3)

    def send(self, chat, text, files=(), now=False):
        header = self.fresh()
        if header["page"] == "other" or header["chat"] != chat:
            raise Refused("changed")
        if header["busy"] and now:
            self.stop()
            header = self.wait(lambda: next((h for h in [self.fresh()] if not h["busy"]), None), 6) or header
        if header["busy"]:
            raise Refused("busy")
        if not self.entry:
            raise Refused("page")
        # A draft typed on the computer is the user's, never overwrite it.
        if self.draft():
            raise Refused("draft")
        button = self.fill(text, files, "send")
        before = max(self.known, default=0)
        if not self.ui.press(button) or not self.wait(lambda: self.look()["page"] == "chat" and max(self.known, default=0) > before, 12):
            raise Refused("unsent")
        discard(self.keep_pictures(chat, before + 1, text, files))

    def run(self, command):
        op, ident = command.get("op"), command.get("id", "")
        if ident in self.sent:  # the phone repeats a request whose answer was lost
            return self.sent[ident]
        answer = {"done": ident}
        try:
            if op == "send":
                self.send(command.get("chat", ""), command.get("text", ""), command.get("files") or [], bool(command.get("now")))
            elif op == "models":
                answer["models"], answer["efforts"] = self.models(command.get("chat", ""))
            elif op == "model":
                self.set_model(command.get("chat", ""), command["model"])
            elif op == "effort":
                self.set_effort(command.get("chat", ""), command["effort"])
            elif op == "open":
                self.open(command["chat"])
            elif op in ("new", "stop", "earlier"):
                getattr(self, op)()
            elif op == "list":
                self.listing()
            else:
                raise Refused("page")
        except Refused as error:
            answer["error"] = str(error)
        self.sent[ident] = answer
        while len(self.sent) > 64:
            self.sent.pop(next(iter(self.sent)))
        return answer


class Reports:
    """Sends what changed since the last report."""

    def __init__(self, write):
        self.write = write
        self.header, self.turns, self.chats = None, {}, None

    def send(self, header, turns, chats):
        changed = []
        for turn in turns:
            old = self.turns.get(turn["id"])
            if old == turn:
                continue
            same = 0
            if old:
                while same < min(len(old["items"]), len(turn["items"])) and old["items"][same] == turn["items"][same]:
                    same += 1
            changed.append({**turn, "items": turn["items"][same:], "items_from": same})
        order = [turn["id"] for turn in turns]
        header = {**header, "order": order}
        if header == self.header and not changed and chats == self.chats:
            return False
        report = {**header, "turns": changed}
        if chats != self.chats:
            report["chats"] = chats
        self.header, self.turns, self.chats = header, {turn["id"]: turn for turn in turns}, chats
        self.write(report)
        return True


def follow(lines, write, ui=None):
    chat = Chat(ui or Desktop())
    reports = Reports(write)
    missing = pinged = 0
    while True:
        try:
            header = chat.look()
            missing = 0
        except Refused as error:
            # The page may still be loading; a missing window is soon certain.
            missing += 1
            if missing > (2 if str(error) == "closed" else 12):
                raise
            chat.area = {}
            header = None
        if header:
            reports.send(header, chat.turns(header["busy"]), chat.chats)
        if time.monotonic() - pinged > 10:
            write({"ping": True})
            pinged = time.monotonic()
        line = lines(.2 if header and header["busy"] else .7)
        if line is None:
            return
        if line:
            answer = chat.run(json.loads(line))
            try:
                header = chat.look()
                reports.send(header, chat.turns(header["busy"]), chat.chats)
            except Refused:
                pass
            write(answer)


def main():
    out = sys.stdout

    def write(value):
        out.write(json.dumps(value, ensure_ascii=False, separators=(",", ":")) + "\n")
        out.flush()

    pending = b""

    def lines(seconds):
        """The next command, an empty string after the wait, None at the end."""
        nonlocal pending
        if b"\n" not in pending:
            if not select.select([0], [], [], seconds)[0]:
                return ""
            data = os.read(0, 1 << 16)
            if not data:
                return None
            pending += data
            if b"\n" not in pending:
                return ""
        line, _, pending = pending.partition(b"\n")
        return line.decode() or ""

    try:
        follow(lines, write)
    except Refused as error:
        write({"fail": str(error)})
    except BrokenPipeError:
        pass


if __name__ == "__main__":
    main()

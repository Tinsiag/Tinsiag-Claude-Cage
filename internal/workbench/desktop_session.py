"""Work a Claude Code session that Claude Desktop runs, for a paired phone.

The message goes through the window's own input box, so that Desktop and the
phone show the same conversation and Desktop keeps running it. Runs once per
request, after desktop_chat.py and with its names: Desktop, Files, Composer.
"""
SETTLE = 8  # seconds for the window to show another session
SUFFIX = re.compile(r" [A-Z][a-z]+(?: [a-z]+){0,3}")  # a state after the title in the sidebar
RENAME = ", rename session"
TAB = re.compile(r"(Claude|Chat|Code|Cowork)(?:,.*)?")  # "Code, awaiting your input"


def alive(pid):
    """Only looks. On Windows, where the tests run too, os.kill(pid, 0) sends
    Ctrl+C to every program that shares the console."""
    return os.path.isdir("/proc/%d" % pid)


def read_object(path, limit=1 << 20):
    try:
        with open(path, encoding="utf-8") as stream:
            value = json.loads(stream.read(limit))
        return value if isinstance(value, dict) else {}
    except (OSError, ValueError):
        return {}


class Session(Composer):
    def __init__(self, ui, config, cli_id, files=None, home=None):
        super().__init__(ui, files)
        self.config, self.cli_id = pathlib.Path(config), cli_id
        self.found = ("", [])  # in the session's box when it was shown
        self.queued = False  # Claude was at work when the message went out
        self.home = home or pathlib.Path.home()
        self.index = self.home / ".config/Claude/claude-code-sessions"
        row = self.registration()
        # Desktop also knows sessions it does not run now, and starts them
        # again. One it cannot take is then simply continued elsewhere.
        self.live = bool(row)
        try:
            self.scan()
        except Refused:
            raise self.lost("closed")
        self.title, self.shared = self.identify(row)

    # Which session

    def registration(self):
        """What Claude Code recorded for the live process of the session."""
        for path in self.config.glob("sessions/*.json"):
            row = read_object(path)
            if row.get("sessionId") == self.cli_id and isinstance(row.get("pid"), int) and alive(row["pid"]):
                return row
        return {}

    def lost(self, reason):
        return Refused(reason if self.live else "gone")

    def identify(self, row):
        """The title Desktop shows, and whether other sessions share it."""
        own, titles = None, []
        for path in self.index.glob("*/*/local_*.json"):
            entry = read_object(path, 4 << 20)
            if entry.get("isArchived") or not isinstance(entry.get("title"), str):
                continue
            titles.append(entry["title"])
            if entry.get("cliSessionId") == self.cli_id and (not row or entry.get("sessionId") == row.get("hostSessionId")):
                own = entry["title"]
        if own is None:
            raise Refused("gone")  # not Desktop's, or of another profile
        if not own.strip():
            raise self.lost("missing")
        return own, titles.count(own) > 1

    def recent(self):
        """The last texts of the conversation, newest first."""
        path = next(iter(self.config.glob("projects/*/" + self.cli_id + ".jsonl")), None)
        texts = []
        try:
            with open(path, "rb") as stream:
                stream.seek(max(0, os.fstat(stream.fileno()).st_size - (1 << 20)))
                rows = stream.read().split(b"\n")
        except (OSError, TypeError):
            return []
        for line in reversed(rows):
            try:
                row = json.loads(line)
                content = row["message"]["content"] if row.get("type") in ("user", "assistant") and not row.get("isSidechain") else None
            except (ValueError, KeyError, TypeError, AttributeError):
                continue
            blocks = [{"type": "text", "text": content}] if isinstance(content, str) else content if isinstance(content, list) else []
            for block in blocks:
                text = letters(block.get("text", "")) if isinstance(block, dict) and block.get("type") == "text" else ""
                if len(text) >= 8 and not block["text"].lstrip().startswith("<"):
                    texts.append(text[:40])
            if len(texts) >= 6:
                break
        return texts

    # Reading the window

    def scan(self):
        """Find the parts of the page. Messages are many, so stay out of them."""
        self.app = self.ui.application()
        if not self.app:
            raise Refused("closed")
        heads, entries, self.tabs = [], [], {}
        self.feed = self.aside = None

        def walk(node, main, depth=0):
            if depth > DEPTH:
                return
            role, attrs = self.ui.role(node), self.ui.attrs(node)
            tag, kind, name = attrs.get("tag"), attrs.get("xml-roles"), self.ui.name(node)
            if tag == "aside":
                if self.ui.state(node, "SHOWING"):
                    self.aside = node
                return
            if kind == "navigation":
                return
            main = main or tag == "main"
            if kind == "feed":
                self.feed = node
                return
            if role == "radio button" and (tab := TAB.fullmatch(name)):
                self.tabs[tab[1]] = node
            if "button" in role and name.endswith(RENAME):
                heads.append(node)
            if main and role == "entry" and self.ui.state(node, "EDITABLE") and self.ui.state(node, "SHOWING"):
                entries.append(node)
                return
            for kid in self.ui.kids(node):
                walk(kid, main, depth + 1)
        walk(self.app, False)
        # Side by side sessions have several of each; which belong together
        # is not certain, and a message must never reach another session.
        self.split = len(heads) > 1 or len(entries) > 1
        self.page = next((name for name, tab in self.tabs.items() if self.ui.state(tab, "CHECKED")), "")
        self.head = heads[0] if heads else None
        self.entry = entries[0] if entries else None
        # The buttons are a few levels above the box. Further up are the
        # messages, and looking through those takes seconds.
        self.box = self.frame = None
        node = self.entry if self.page in ("Code", "") else None
        for _ in range(10):
            if not node or self.tag(node) == "main":
                break
            if self.button("add$", node):
                self.box, self.frame = node, self.ui.parent(node) or node
                break
            node = self.ui.parent(node)

    def heading(self):
        return self.ui.name(self.head)[:-len(RENAME)] if self.head else ""

    def shown(self):
        self.scan()
        if self.split or self.page not in ("Code", "") or self.heading() != self.title or not self.box:
            return False
        if not self.shared:
            return True
        known = self.recent()
        articles = self.every(self.feed, lambda n: self.is_role(n, "article"))[-4:] if self.feed else []
        text = "".join(letters(self.raw(article)) for article in articles)
        return any(part in text for part in known)

    def asks(self):
        """The session is shown, but a question took the place of its box."""
        def empty():
            self.scan()
            return self.page in ("Code", "") and self.heading() == self.title and not self.entry
        return empty() and not self.wait(lambda: not empty(), 1)

    def rows(self, title):
        """The sidebar's links with a title; those without a state first."""
        def own(node):
            name = self.ui.name(node)
            return self.ui.role(node) == "link" and name.startswith(title) and (name == title or SUFFIX.fullmatch(name[len(title):]))
        return sorted(self.every(self.aside, own), key=lambda n: len(self.ui.name(n))) if self.aside else []

    # Working the window

    def show(self):
        """Bring the session into the window. Returns the way back."""
        if self.shown():
            return None
        if self.split:
            raise Refused("split")
        if self.asks():
            raise Refused("question")
        if self.draft():
            raise Refused("draft")
        page = self.page if self.page != "Code" else ""
        before = (page, self.heading())
        if page:
            code = self.tabs.get("Code")
            if not code or not self.ui.press(code) or not self.wait(lambda: self.scan() or self.page == "Code" and (self.aside or self.box), SETTLE):
                raise Refused("page")
        if self.wait(self.shown, .4):
            return before
        if not self.aside:
            opener = self.button("(show|open|expand) sidebar", self.app)
            if not opener or not self.ui.press(opener) or not self.wait(lambda: self.scan() or self.aside, 4):
                raise Refused("sidebar")
        for index in range(len(self.rows(self.title))):
            rows, old = self.rows(self.title), self.heading()
            if index >= len(rows) or not self.ui.press(rows[index]):
                break
            # Stop waiting as soon as the window settled on another session.
            self.wait(lambda: self.shown() or self.heading() not in ("", old, self.title), SETTLE)
            if self.shown():
                return before
            if self.asks():
                self.back(before)
                raise Refused("question")
        self.back(before)
        raise self.lost("missing")

    def back(self, before):
        """Return to what the window showed, unless someone began to use it."""
        if not before:
            return
        self.scan()
        if self.split or self.draft() and self.content() != self.found:
            return
        page, title = before
        target = self.tabs.get(page) if page else next(iter(self.rows(title)), None) if title else None
        if target:
            self.ui.press(target)

    def bind_images(self, files):
        """Keep the cleaned picture under the drop's identity. The transcript
        can mention the drop as soon as the send button is pressed."""
        upload = getattr(self.files, "upload_id", None)
        if not isinstance(upload, str) or not re.fullmatch(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}", upload):
            return []
        folders = [self.home / ".local/share" / root / "cli-attachments" / self.cli_id for root in ("workbench", "cage")]
        bound = []
        for file in files:
            path, name = pathlib.Path(file["path"]), file["name"]
            if not (path.parent in folders and re.fullmatch(r"[0-9a-f]{32}\.(png|jpg)", path.name)
                    and re.fullmatch(r"image-\d+\.(png|jpg)", name) and name.endswith(path.suffix)
                    and sum(other["name"] == name for other in files) == 1):
                continue
            key = hashlib.sha256(f"{self.config}\0{upload}\0{name}".encode()).hexdigest()[:32]
            alias = path.with_name(key + path.suffix)
            try:
                if path.is_file() and path.resolve() == path:
                    os.link(path, alias)
                    bound.append({"path": str(alias)})
            except OSError:
                pass  # The message can still go out with a file name.
        return bound

    def send(self, text, files=(), now=False):
        before = self.show()
        try:
            self.found = self.content()
            if any(self.found):
                raise Refused("draft")
            working = self.button("stop", self.box)
            button = self.fill(text, files, r"(send|queue)(?! now)")
            bound = self.bind_images(files)
            if not self.ui.press(button) or not self.wait(lambda: not self.draft(), 8):
                discard(bound)
                raise Refused("unsent")
            self.queued = bool(working)
            discard(files)
            if now and working:
                self.hurry(text)
        except Refused:
            self.back(before)
            raise
        return before

    def waiting(self):
        """Messages queued at the end of the conversation, newest first, each
        with the button that sends it at once."""
        articles = self.every(self.feed, lambda n: self.is_role(n, "article"))[-12:] if self.feed else []
        return [(article, button) for article in reversed(articles) for button in [self.button("send now$", article)] if button]

    def hurry(self, text):
        """Press Desktop's own "Send now" of a queued message."""
        wanted = letters(text)[:60]

        def own():
            self.scan()
            return next((button for article, button in self.waiting() if wanted in letters(self.raw(article))), None)
        button = self.wait(own, 2)
        # Without the button Claude has read the message by now.
        return bool(button and self.ui.press(button))

    def stop(self):
        before = self.show()
        button = self.button("stop", self.box)
        if button and self.ui.press(button):
            self.wait(lambda: not self.button("stop", self.box), 3)
        return before

    def now(self, text):
        before = self.show()
        self.hurry(text)
        return before


def once(command, write, ui=None, **parts):
    """Carry out one request, answer, and put the window back."""
    before = session = None
    try:
        session = Session(ui or Desktop(), command["config"], command["cli_id"], **parts)
        op = command["op"]
        if op == "send":
            before = session.send(command.get("text", ""), command.get("files") or [], bool(command.get("now")))
        elif op in ("now", "stop"):
            before = session.now(command.get("text", "")) if op == "now" else session.stop()
        else:
            raise Refused("page")
        write({"done": True, "queued": session.queued})
    except Refused as error:
        write({"error": str(error)})
        return
    session.back(before)


if __name__ == "__main__":
    def answer(value):
        print(json.dumps(value, ensure_ascii=False), flush=True)
    once(json.loads(sys.stdin.readline()), answer)

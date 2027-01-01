import concurrent.futures
import importlib.util
import io
import base64
import hashlib
import json
import stat
import os
from pathlib import Path
import select
import subprocess
import sys
import tempfile
import time
import unittest
import uuid
from unittest.mock import patch

sys.dont_write_bytecode = True
source = Path(__file__).with_name("cli_channel.py").resolve()
spec = importlib.util.spec_from_file_location("channel", source)
channel = importlib.util.module_from_spec(spec)
spec.loader.exec_module(channel)


class ChannelTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        # macOS /var and /private/var identify one directory. Match the
        # production config resolver so catalog order cannot duplicate it.
        self.home = Path(temporary.name).resolve()
        self.env = {**os.environ, "HOME": str(self.home), "CLAUDE_CONFIG_DIR": str(self.home / ".claude"), "TMPDIR": str(self.home)}
        environment = patch.dict(os.environ, self.env)
        environment.start()
        self.addCleanup(environment.stop)
        self.root = self.home / ".local/share/workbench/cli-channels"
        root_patch = patch.object(channel, "ROOT", self.root)
        root_patch.start()
        self.addCleanup(root_patch.stop)
        self.session = str(uuid.uuid4())
        self.project = str(self.home / "project")

    def history(self, session, workspace, messages):
        path = self.home / ".claude/projects/project" / (session + ".jsonl")
        path.parent.mkdir(parents=True, exist_ok=True)
        rows = [{"cwd": workspace, "uuid": str(uuid.uuid4()), **message} for message in messages]
        path.write_text("\n".join(json.dumps(row) for row in rows) + "\n")
        return path

    def test_permission_request_is_complete_only_when_the_record_confirms_it(self):
        long = "echo " + "x" * 400
        ask = lambda shown, *calls: channel.complete_request({"id": "a", "tool": "Bash", "input": shown, "preview": True}, list(calls))
        full = lambda shown, *calls: (lambda result: None if result["preview"] else result["input"])(ask(shown, *calls))
        self.assertIsNone(full({"command": "ls"}))
        self.assertEqual(full({"command": "ls"}, {"command": "ls"}), {"command": "ls"})
        # What the preview left out is shown; another command is not taken for it.
        self.assertEqual(full({"command": "ls"}, {"command": "ls", "description": "d"}), {"command": "ls", "description": "d"})
        self.assertIsNone(full({"command": "rm x"}, {"command": "ls"}))
        self.assertEqual(ask({"command": "rm x"}, {"command": "ls"})["input"], {"command": "rm x"})
        for shown in ({"command": long[:200] + "…"}, {"command": long[:200] + "… (205 more)"}, {"preview": '{"command":"' + long[:150]}, {"preview": '{"command": "' + long[:150] + "…"}):
            self.assertEqual(full(shown, {"command": long}), {"command": long}, shown)
        for shown in ({"command": long[:200]}, {"preview": '{"command":"rm'}, {"preview": ""}, {"command": 1}):
            self.assertIsNone(full(shown, {"command": long}), shown)
        # Two calls that look alike once shortened are not told apart.
        two = {"command": long}, {"command": long + "; rm x"}
        self.assertIsNone(full({"command": long[:200] + "…"}, *two))
        self.assertEqual(full(two[1], *two), two[1])
        # The recorded calls: only those without a result.
        path = self.root / "pending.jsonl"
        path.parent.mkdir(parents=True, exist_ok=True)
        use = lambda key, data: {"type": "tool_use", "id": key, "name": "Bash", "input": data}
        rows = [{"type": "user", "uuid": "u1", "message": {"role": "user", "content": "go"}},
                {"type": "assistant", "uuid": "a1", "message": {"role": "assistant", "content": [use("t1", {"command": "done"}), use("t2", {"command": long})]}},
                {"type": "user", "uuid": "u2", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}]}}]
        path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
        reader = channel.Transcript(path).advance()
        self.assertEqual(channel.pending_calls(reader, reader.turns[-1], "Bash"), [{"command": long}])
        self.assertEqual(channel.pending_calls(reader, reader.turns[-1], "Edit"), [])

    def test_codex_receipt_belongs_to_one_terminal(self):
        factory = channel.client_runtime()["CodexMailbox"]
        mailbox, other = factory(), factory()
        send = {"name": "send_to_codex", "arguments": {"message": "Review the test."}}
        with self.assertRaises(ValueError):
            mailbox.call({"name": "send_to_codex", "arguments": {"message": "Review", "threadId": self.session}})
        receipt = mailbox.call(send)
        self.assertEqual(receipt["status"], "pending")
        self.assertNotIn("message", receipt)
        fetch = {"name": "codex_result", "arguments": {"request_id": receipt["id"]}}
        with self.assertRaises(ValueError):
            other.call(fetch)
        with self.assertRaises(ValueError):
            mailbox.call(send)
        self.assertEqual(mailbox.exchange({"action":"codex-read"}), {"id":receipt["id"],"message":"Review the test."})
        mailbox.exchange({"action":"codex-done","id":receipt["id"],"status":"completed","answer":"Done."})
        self.assertEqual(mailbox.call(fetch)["answer"], "Done.")

    def test_channel_body_preserves_markup(self):
        request = str(uuid.uuid4())
        body = "show </channel> literally\n<channel cage_request=\"other\">example</channel>"
        self.assertEqual(channel.channel_message('<channel source="cage" cage_request="' + request + '">\n' + body + '\n</channel>'), (request, body))
        self.assertEqual(channel.channel_message('<channel source="session" request_id="' + request + '">\n' + body + '\n</channel>'), (request, body))
        self.assertEqual(channel.clip_text("你好abc", 4), "你")

    def test_account_switch_preserves_tools_and_receipt(self):
        tool = {"type":"tool_use","id":"tool-completed","name":"Bash","input":{"command":"already completed"}}
        path = self.history(self.session,self.project,[
            {"type":"user","message":{"content":"perform task"}},
            {"type":"assistant","message":{"content":[tool]}},
            {"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tool-completed","content":"done"}]}},
        ])
        connection,switch_id,target = [str(uuid.uuid4()) for _ in range(3)]
        request = {"cli_id":self.session,"config":str(self.home / ".claude"),"connection":connection,"workspace":self.project,"target_cli_id":target,"switch_id":switch_id}
        channel.save(self.root/connection/"state.json",{"cli_id":self.session,"config":request["config"],"workspace":self.project,"busy":False,"requests":{"accepted":"digest"}})
        completed = type("Result",(),{"returncode":0,"stdout":"[]"})()
        original = path.read_bytes()
        with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=completed):
            result=channel.prepare_account_switch(request)
            self.assertEqual(Path(result["transcript"]).read_bytes(),original)
            self.assertEqual(channel.prepare_account_switch(request),result)
        target_config = self.home / ".claude"
        target_log = self.history(target, self.project, [{"type": "system"}])
        channel.save(self.root / str(uuid.uuid4()) / "state.json", {
            "cli_id": target, "config": str(target_config), "resume_transcript": result["transcript"],
        })
        pending = channel.view(target_config, target)
        self.assertFalse(pending["native_history"])
        self.assertEqual(pending["turns"][0]["prompt"], "perform task")
        target_log.write_bytes(original)
        self.assertTrue(channel.view(target_config, target)["native_history"])
        receipt=channel.read_json(Path(result["transcript"]).with_name("receipt.json"))
        self.assertEqual(receipt["requests"],{"accepted":"digest"})
        self.assertEqual(path.read_bytes(),original)
        payload={"hook_event_name":"PreToolUse","session_id":self.session}
        with patch.object(channel.sys,"stdin",io.StringIO(json.dumps(payload))):
            denied=channel.hook(connection)
        self.assertEqual(denied["hookSpecificOutput"]["permissionDecision"],"deny")
        self.assertTrue(channel.cancel_account_switch(request)["ok"])
        self.assertFalse(Path(result["transcript"]).exists())
        self.assertTrue(path.exists())

    def test_account_switch_accepts_project_worktrees_and_refuses_other_projects(self):
        completed=type("Result",(),{"returncode":0,"stdout":"[]"})()
        for cwd,accepted in ((self.project+"/.claude/worktrees/agent-live",True),(self.project+"/src",True),
                             (self.project+"-other",False),(str(self.home/"elsewhere"),False)):
            session,connection,switch_id,target=[str(uuid.uuid4()) for _ in range(4)]
            path=self.history(session,cwd,[{"type":"user","message":{"content":"start"}},{"type":"assistant","message":{"content":"continued in worktree"}}])
            request={"cli_id":session,"config":str(self.home/".claude"),"connection":connection,"workspace":self.project,"target_cli_id":target,"switch_id":switch_id}
            channel.save(self.root/connection/"state.json",{"cli_id":session,"config":request["config"],"workspace":self.project,"busy":False})
            # The idle source CLI reports the worktree it last worked in.
            live=[{"pid":4242,"sessionId":session,"cwd":cwd,"status":"idle","kind":"interactive"}]
            with patch.object(channel,"active_sessions",return_value=live),patch.object(channel.subprocess,"run",return_value=completed), \
                    patch.object(channel,"terminate_cli") as terminate:
                if accepted:
                    self.assertEqual(Path(channel.prepare_account_switch(request)["transcript"]).read_bytes(),path.read_bytes())
                    terminate.assert_called_once_with(4242)
                else:
                    with self.assertRaisesRegex(ValueError,"尚未安全停止"): channel.prepare_account_switch(request)
                    terminate.assert_not_called()
            # Without a live process the frozen history is checked on its own.
            with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=completed):
                if not accepted:
                    with self.assertRaisesRegex(ValueError,"历史项目"): channel.prepare_account_switch(request)
                    self.assertFalse((self.root.parent/"cli-account-switches"/switch_id/"history.jsonl").exists())

    def test_account_switch_continues_a_session_never_opened_through_cage(self):
        path=self.history(self.session,self.project,[{"type":"user","message":{"content":"older work"}}])
        backups=self.home/".claude/file-history"/self.session; backups.mkdir(parents=True); (backups/"x@v1").write_text("checkpoint")
        switch_id,target=str(uuid.uuid4()),str(uuid.uuid4())
        request={"cli_id":self.session,"config":str(self.home/".claude"),"connection":"","workspace":self.project,"target_cli_id":target,"switch_id":switch_id}
        completed=type("Result",(),{"returncode":0,"stdout":"[]"})()
        running=[{"sessionId":self.session,"pid":4242,"cwd":self.project,"status":"idle","kind":"interactive"}]
        # A process (for example the account's own Desktop) still owns it: refuse, and never signal it.
        with patch.object(channel,"active_sessions",return_value=running),patch.object(channel.subprocess,"run",return_value=completed),patch.object(channel,"terminate_cli") as terminate:
            with self.assertRaisesRegex(ValueError,"正在运行"): channel.prepare_account_switch(request)
            terminate.assert_not_called()
        agent_running=type("Result",(),{"returncode":0,"stdout":json.dumps([{"sessionId":self.session,"pid":os.getpid()}])})()
        with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=agent_running),patch.object(channel,"terminate_cli") as terminate:
            with self.assertRaisesRegex(ValueError,"正在运行"): channel.prepare_account_switch(request)
            terminate.assert_not_called()
        self.assertFalse((self.root.parent/"cli-account-switches"/switch_id).exists())
        with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=completed):
            transcript=Path(channel.prepare_account_switch(request)["transcript"])
            self.assertEqual(channel.prepare_account_switch(request)["transcript"],str(transcript))
        self.assertEqual(transcript.read_bytes(),path.read_bytes())
        self.assertEqual((transcript.parent/"file-history"/self.session/"x@v1").read_text(),"checkpoint")
        self.assertEqual(json.loads((transcript.parent/"receipt.json").read_text())["binding"]["connection"],"")
        self.assertEqual(list(self.root.glob("*/state.json")),[])
        self.assertTrue(path.exists())
        self.assertTrue(channel.cancel_account_switch(request)["ok"])
        self.assertFalse(transcript.exists())
        self.assertTrue(path.exists())

    def test_account_switch_refuses_busy_and_unresolved_tools(self):
        path=self.history(self.session,self.project,[{"type":"assistant","message":{"content":[{"type":"tool_use","id":"uncertain","name":"Bash","input":{}}]}}])
        connection,switch_id,target=[str(uuid.uuid4()) for _ in range(3)]
        request={"cli_id":self.session,"config":str(self.home/".claude"),"connection":connection,"workspace":self.project,"target_cli_id":target,"switch_id":switch_id}
        state={"cli_id":self.session,"config":request["config"],"workspace":self.project,"busy":True}
        channel.save(self.root/connection/"state.json",state)
        with patch.object(channel.os,"kill") as kill:
            with self.assertRaises(ValueError): channel.prepare_account_switch(request)
            kill.assert_not_called()
        state["busy"]=False
        channel.save(self.root/connection/"state.json",state)
        completed=type("Result",(),{"returncode":0,"stdout":"[]"})()
        with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=completed):
            with self.assertRaisesRegex(ValueError,"工具"): channel.prepare_account_switch(request)
        self.assertTrue(path.exists())
        self.assertFalse((self.root.parent/"cli-account-switches"/switch_id/"history.jsonl").exists())

    def test_account_switch_ignores_api_request_blob_snapshots(self):
        tool_id = "toolu_01done"
        tool = {"type": "tool_use", "id": tool_id, "name": "Bash", "input": {"command": "already completed"}}
        blob_only = {"type": "tool_use", "id": "toolu_blob_only", "name": "Bash", "input": {"command": "blob-command-secret"}}
        path = self.home / ".claude/projects/project" / (self.session + ".jsonl")
        path.parent.mkdir(parents=True, exist_ok=True)
        rows = [
            {"type": "api-request-blob", "hash": "user-first", "sessionId": self.session,
             "message": {"role": "user", "content": "blob-user-secret"}},
            {"type": "user", "cwd": self.project, "uuid": str(uuid.uuid4()),
             "message": {"role": "user", "content": "perform task"}},
            {"type": "assistant", "cwd": self.project, "uuid": str(uuid.uuid4()),
             "message": {"role": "assistant", "content": [tool]}},
            {"type": "api-request-blob", "hash": "before-result", "sessionId": self.session,
             "message": {"role": "assistant", "content": [tool, {"type": "text", "text": "blob-before-secret"}]}},
            {"type": "user", "cwd": self.project, "uuid": str(uuid.uuid4()),
             "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": tool_id, "content": "done"}]}},
            {"type": "api-request-blob", "hash": "after-result", "sessionId": self.session, "uuid": str(uuid.uuid4()),
             "message": {"role": "assistant", "content": [tool, blob_only, {"type": "text", "text": "blob-after-secret"}]}},
            {"type": "api-request-blob", "hash": "system", "sessionId": self.session,
             "message": {"role": "system", "content": "blob-system-secret"}},
            {"type": "assistant", "isSidechain": True, "cwd": self.project, "uuid": str(uuid.uuid4()),
             "message": {"content": [{"type": "tool_use", "id": "side-tool", "name": "Bash", "input": {}}]}},
        ]
        path.write_text("".join(json.dumps(row) + "\n" for row in rows))
        connection, switch_id, target = [str(uuid.uuid4()) for _ in range(3)]
        request = {"cli_id": self.session, "config": str(self.home / ".claude"), "connection": connection,
                   "workspace": self.project, "target_cli_id": target, "switch_id": switch_id}
        channel.save(self.root / connection / "state.json",
                     {"cli_id": self.session, "config": request["config"], "workspace": self.project, "busy": False})
        completed = type("Result", (), {"returncode": 0, "stdout": "[]"})()
        original = path.read_bytes()
        with patch.object(channel, "active_sessions", return_value=[]), patch.object(channel.subprocess, "run", return_value=completed):
            result = channel.prepare_account_switch(request)
        self.assertEqual(Path(result["transcript"]).read_bytes(), original)
        view = channel.view(self.home / ".claude", self.session)
        self.assertEqual([turn["prompt"] for turn in view["turns"]], ["perform task"])
        self.assertEqual(view["turns"][0]["text"], "")
        self.assertEqual([(item["id"], item["status"]) for item in view["turns"][0]["tools"]], [(tool_id, "completed")])
        self.assertEqual(view["title"], "perform task")
        rendered = json.dumps(view)
        for secret in ("blob-user-secret", "blob-before-secret", "blob-after-secret", "blob-system-secret", "blob-command-secret", "toolu_blob_only", "side-tool"):
            self.assertNotIn(secret, rendered)
        workspace, title = channel.history_summary(path)
        self.assertEqual((workspace, title), (self.project, "perform task"))

        # A tool_result that exists only inside a snapshot does not complete the tool.
        open_session = str(uuid.uuid4())
        open_path = self.home / ".claude/projects/project" / (open_session + ".jsonl")
        open_rows = [
            {"type": "assistant", "cwd": self.project, "uuid": str(uuid.uuid4()),
             "message": {"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_open", "name": "Bash", "input": {}}]}},
            {"type": "api-request-blob", "hash": "result-only", "sessionId": open_session,
             "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_open", "content": "not a turn"}]}},
        ]
        open_path.write_text("".join(json.dumps(row) + "\n" for row in open_rows))
        open_connection, open_switch, open_target = [str(uuid.uuid4()) for _ in range(3)]
        open_request = {"cli_id": open_session, "config": request["config"], "connection": open_connection,
                        "workspace": self.project, "target_cli_id": open_target, "switch_id": open_switch}
        channel.save(self.root / open_connection / "state.json",
                     {"cli_id": open_session, "config": request["config"], "workspace": self.project, "busy": False})
        with patch.object(channel, "active_sessions", return_value=[]), patch.object(channel.subprocess, "run", return_value=completed):
            with self.assertRaisesRegex(ValueError, "历史仍有结果未确认的工具，不能自动接续"):
                channel.prepare_account_switch(open_request)
        self.assertFalse((self.root.parent / "cli-account-switches" / open_switch / "history.jsonl").exists())

    def test_failure_hook_reports_kind_and_new_turn_clears_it(self):
        payload={"hook_event_name":"StopFailure","session_id":self.session,"error":"rate_limit","error_details":"private upstream diagnostic"}
        with patch.object(channel.sys,"stdin",io.StringIO(json.dumps(payload))):channel.hook(self.session)
        state=channel.read_json(self.root/self.session/"state.json")
        self.assertEqual(state["account_failure"],"rate_limit")
        self.assertNotIn("private upstream",json.dumps(state))
        with patch.object(channel.sys,"stdin",io.StringIO(json.dumps({**payload,"hook_event_name":"UserPromptSubmit"}))):channel.hook(self.session)
        self.assertNotIn("account_failure",channel.read_json(self.root/self.session/"state.json"))

    def test_first_display_delta_after_launch(self):
        with channel.state_file(self.session) as state:
            state["display"] = None
        payload = {"hook_event_name":"MessageDisplay","session_id":self.session,"message_id":"reply","index":0,"delta":"hello"}
        with patch.object(channel.sys,"stdin",io.StringIO(json.dumps(payload))):
            channel.hook(self.session)
        self.assertEqual(channel.read_json(self.root / self.session / "state.json")["display"]["text"],"hello")

    def test_a_late_display_delta_does_not_open_the_next_turn(self):
        def fire(event, **fields):
            with patch.object(channel.sys, "stdin", io.StringIO(json.dumps({"hook_event_name": event, "session_id": self.session, **fields}))):
                channel.hook(self.session)
            return channel.read_json(self.root / self.session / "state.json").get("display")
        fire("UserPromptSubmit", prompt="first")
        self.assertEqual(fire("MessageDisplay", message_id="a", index=0, delta="old reply")["text"], "old reply")
        fire("Stop")
        self.assertIsNone(fire("MessageDisplay", message_id="a", index=1, delta=" ends"))
        self.assertIsNone(fire("UserPromptSubmit", prompt="second"))
        self.assertEqual(fire("MessageDisplay", message_id="b", index=0, delta="new")["text"], "new")

    def test_ready_channel_wins_over_a_newer_unready_duplicate(self):
        config = str(channel.config_directory("default"))
        ready, starting = str(uuid.uuid4()), str(uuid.uuid4())
        channel.save(self.root / ready / "state.json", {"cli_id":self.session,"config":config,"pid":os.getpid(),"channel_pid":os.getpid(),"updated_at":1})
        channel.save(self.root / starting / "state.json", {"cli_id":self.session,"config":config,"pid":os.getpid(),"channel_pid":None,"updated_at":2})
        self.assertEqual(channel.connection_for(self.session,Path(config))[0],ready)

    def test_launch_retains_pending_permission_mode(self):
        config = str(channel.config_directory("default"))
        channel.save(channel.handoff_receipt(config,self.session),{"resume_task":True,"permission_mode":"manual"})
        connection = str(uuid.uuid4())
        with patch.object(channel,"migrate_cage_policy"), patch.object(channel,"active_session",return_value=False), patch.object(channel.os,"execvpe") as execute:
            channel.launch({"id":connection,"resume":self.session,"prefix":["claude"],"config":config})
        self.assertEqual(execute.call_args.args[1][-2:],["--permission-mode","manual"])
        self.assertTrue(channel.read_json(self.root / connection / "state.json")["resume_task"])

    def test_launch_selects_the_configured_session_channel(self):
        connection = str(uuid.uuid4())
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": connection, "prefix": ["claude"]})
        args = execute.call_args.args[1]
        config = channel.read_json(Path(args[args.index("--mcp-config") + 1]))
        selected = args[args.index("--dangerously-load-development-channels") + 1]
        self.assertEqual(selected, "server:" + connection)
        self.assertEqual(list(config["mcpServers"]), [connection])
        settings = channel.read_json(Path(args[args.index("--settings") + 1]))
        self.assertNotIn("cage", json.dumps(config).lower())
        self.assertNotIn("cage", json.dumps(settings).lower())
        self.assertFalse(any(key.upper().startswith("CAGE_") for key in execute.call_args.args[2]))

    def own(self, before, after=(), fresh=False, session=None, **patches):
        """Runs the `claude` a user typed at the computer; returns its request and the exec call."""
        request = {"id": str(uuid.uuid4()), "session_id": session or self.session, "fresh": fresh, "prefix": ["claude"], "arguments": [list(before), list(after)]}
        with patch.object(channel, "migrate_cage_policy", **patches), patch.object(channel.os, "execvpe") as execute:
            channel.launch_own(request)
        execute.assert_called_once()
        return request, execute.call_args.args

    def test_a_command_typed_at_the_computer_reaches_the_phone(self):
        config = str(channel.config_directory("default"))
        channel.save(channel.handoff_receipt(config, self.session), {"resume_task":True, "permission_mode":"manual"})
        request, (_, args, environment) = self.own(["fix it", "--model", "opus"], ["--", "-x"], fresh=True)
        self.assertEqual(args[:4], ["claude", "fix it", "--model", "opus"])
        # Only the end of the options may follow the list of channels.
        self.assertEqual(args[-6:], ["--dangerously-load-development-channels", "server:" + request["id"], "--session-id", self.session, "--", "-x"])
        self.assertNotIn("LOGIN_CONNECTION", environment)
        state = channel.read_json(self.root / request["id"] / "state.json")
        self.assertEqual((state["cli_id"], state["config"], state["pid"], state["login_subject"]), (self.session, config, os.getpid(), None))
        # The user is at the computer: nothing continues or asks on its own.
        self.assertEqual((state["resume_task"], state["handoff_permission_mode"]), (False, ""))
        self.assertNotIn("--permission-mode", args)
        request, (_, args, _) = self.own(["--resume", self.session])
        self.assertEqual(args[:3], ["claude", "--resume", self.session])
        self.assertNotIn("--session-id", args)
        self.assertEqual(args[-1], "server:" + request["id"])

    def test_a_command_typed_at_the_computer_runs_whatever_happens(self):
        # Another process has this session: two connections would compete.
        sessions = self.home / ".claude/sessions"
        sessions.mkdir(parents=True)
        (sessions / "1.json").write_text(json.dumps({"sessionId": self.session, "pid": os.getpid()}))
        request, (_, args, _) = self.own(["--resume", self.session])
        self.assertEqual(args, ["claude", "--resume", self.session])
        self.assertTrue(channel.read_json(self.root / request["id"] / "state.json")["closed"])
        _, (_, args, environment) = self.own(["hello"], ["--", "-x"], session=str(uuid.uuid4()), side_effect=OSError())
        self.assertEqual(args, ["claude", "hello", "--", "-x"])
        self.assertNotIn("LOGIN_CONNECTION", environment)

    def test_truncated_guest_cli_explains_reinstall_and_keeps_history(self):
        tool = self.home / "claude"
        tool.write_text('#!/bin/sh\necho "error: claude is truncated. Part of its embedded program is missing." >&2\nexit 1\n')
        tool.chmod(0o700)
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "still readable"}}])
        (self.home / ".claude/sessions").mkdir(parents=True)
        with patch.dict(os.environ, {"PATH": str(self.home)}), patch.object(sys, "platform", "linux"):
            with self.assertRaises(channel.ClaudeMissing):
                channel.discover({"accounts": ["default"], "workspaces": [self.project]})
            item = channel.view(self.home / ".claude", self.session)
            self.assertEqual([turn["prompt"] for turn in item["turns"]], ["still readable"])
            tool.write_text("#!/bin/sh\necho 'other CLI error' >&2\nexit 1\n")
            with self.assertRaisesRegex(ValueError, "无法检查原会话"):
                channel.running_sessions()

    @unittest.skipUnless(sys.platform.startswith("linux"), "missing CLI diagnostics are specific to the Linux guest")
    def test_missing_cli_is_explained_and_saved_history_stays_readable(self):
        empty = self.home / "no-tools"
        empty.mkdir()
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "kept across the update"}}])
        (self.home / ".claude/sessions").mkdir(parents=True)
        with patch.dict(os.environ, {"PATH": str(empty)}), patch.dict(channel.client_runtime(), {"claude_installing": lambda: False}):
            with self.assertRaises(channel.ClaudeMissing) as raised:
                channel.running_sessions(str(self.home / ".claude"))
            self.assertEqual(str(raised.exception), channel.CLAUDE_MISSING_MESSAGE)
            # Discovery and opening surface it; the controller maps the exit.
            with self.assertRaises(channel.ClaudeMissing):
                channel.discover({"accounts": ["default"], "workspaces": [self.project]})
            # A new terminal says the same instead of a bare "No such file".
            with patch.object(channel, "migrate_cage_policy"), self.assertRaises(channel.ClaudeMissing):
                channel.launch({"id": str(uuid.uuid4()), "prefix": ["claude"]})
            # The saved transcript stays readable without the CLI.
            item = channel.view(self.home / ".claude", self.session)
            self.assertEqual([turn["prompt"] for turn in item["turns"]], ["kept across the update"])
            self.assertFalse(item["running"])
        # While the installer holds its lock the existing notice still applies.
        with patch.dict(os.environ, {"PATH": str(empty)}), patch.dict(channel.client_runtime(), {"claude_installing": lambda: True}):
            with self.assertRaises(SystemExit) as installing:
                channel.running_sessions(str(self.home / ".claude"))
            self.assertEqual(installing.exception.code, 76)

    @unittest.skipUnless(sys.platform.startswith("linux"), "missing CLI diagnostics are specific to the Linux guest")
    def test_missing_cli_exit_status_reaches_the_controller(self):
        empty = self.home / "no-tools"
        empty.mkdir()
        request = {"accounts": ["default"], "workspaces": [self.project]}
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "kept"}}])
        result = subprocess.run([sys.executable, "-I", str(source), "discover", json.dumps(request)],
                                env={**self.env, "PATH": str(empty)}, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, channel.CLAUDE_MISSING_EXIT, result.stderr)
        self.assertIn(channel.CLAUDE_MISSING_MESSAGE, result.stderr)
        self.assertNotIn("Traceback", result.stderr)

    def test_launch_adds_bound_directories_as_literal_arguments(self):
        directory = self.home / "backend ' $literal"
        directory.mkdir()
        connection = str(uuid.uuid4())
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": connection, "prefix": ["claude"], "additional_directories": [str(directory)]})
        args = execute.call_args.args[1]
        self.assertEqual(args[args.index("--add-dir") + 1], str(directory))
        self.assertFalse(any(key.upper().startswith("CAGE_") for key in execute.call_args.args[2]))
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
            with self.assertRaisesRegex(ValueError, "项目文件夹未连接"):
                channel.launch({"id": str(uuid.uuid4()), "prefix": ["claude"], "additional_directories": [str(directory / "missing")]})
            execute.assert_not_called()

    def enter_repository(self, git=True):
        repository = Path(self.project)
        repository.mkdir(exist_ok=True)
        if git:
            subprocess.run(["git", "init", "--quiet", str(repository)], check=True)
        previous = os.getcwd()
        os.chdir(repository)
        self.addCleanup(os.chdir, previous)
        return repository

    def test_launch_adds_worktree_pair_only_for_a_fresh_git_root_launch(self):
        repository = self.enter_repository()
        connection = str(uuid.uuid4())
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": connection, "session_id": self.session, "prefix": ["claude"], "worktree": "feature-a"})
        args = execute.call_args.args[1]
        self.assertEqual(args.count("--worktree"), 1)
        self.assertEqual(args[args.index("--worktree") + 1], "feature-a")
        self.assertEqual(args[args.index("--session-id") + 1], self.session)
        self.assertNotIn("--resume", args)
        # The CLI starts from the base tree; its SessionStart hook moves the record.
        self.assertEqual(channel.read_json(self.root / connection / "state.json")["workspace"], str(repository))
        # Ordinary and resumed launches are unchanged.
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": str(uuid.uuid4()), "prefix": ["claude"]})
        self.assertNotIn("--worktree", execute.call_args.args[1])
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel, "active_session", return_value=False), \
                patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": str(uuid.uuid4()), "resume": self.session, "prefix": ["claude"]})
        self.assertNotIn("--worktree", execute.call_args.args[1])
        self.assertEqual(execute.call_args.args[1][execute.call_args.args[1].index("--resume") + 1], self.session)

    def test_launch_refuses_unsafe_worktree_requests_without_starting(self):
        repository = self.enter_repository()
        (repository / ".claude/worktrees/taken").mkdir(parents=True)
        requests = [{"worktree": name} for name in (
            "", "-x", "--help", "#12", "12", "https://github.com/o/r/pull/1", "a/b", "../x", "..", "a.b",
            "a b", "a;b", "$(id)", "`id`", "x" * 65, 7, ["feature"])]
        requests += [
            {"worktree": "feature-a", "resume": self.session},
            {"worktree": "feature-a", "resume_transcript": "/tmp/history.jsonl", "switch_id": str(uuid.uuid4())},
            {"worktree": "feature-a", "prefix": ["ccs", "work"]},
            {"worktree": "taken"},
        ]
        for extra in requests:
            connection = str(uuid.uuid4())
            request = {"id": connection, "prefix": ["claude"], **extra}
            with self.subTest(extra=extra), patch.object(channel, "migrate_cage_policy"), \
                    patch.object(channel, "active_session", return_value=False), patch.object(channel.os, "execvpe") as execute:
                with self.assertRaises(ValueError):
                    channel.launch(request)
                execute.assert_not_called()
                self.assertFalse((self.root / connection).exists())

    def test_launch_refuses_worktree_outside_a_main_git_root(self):
        repository = self.enter_repository(git=False)
        for marker in (None, "file"):
            if marker == "file":
                (repository / ".git").write_text("gitdir: /elsewhere\n")
            with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as execute:
                with self.assertRaisesRegex(ValueError, "Git 仓库根目录"):
                    channel.launch({"id": str(uuid.uuid4()), "prefix": ["claude"], "worktree": "feature-a"})
                execute.assert_not_called()

    def test_worktree_preserves_branch_when_previous_directory_is_gone(self):
        repository = self.enter_repository()
        subprocess.run(["git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                        "commit", "--quiet", "--allow-empty", "-m", "Original work"], cwd=repository, check=True)
        subprocess.run(["git", "branch", "worktree-archived"], cwd=repository, check=True)
        with self.assertRaisesRegex(ValueError, "同名独立工作树分支已存在"):
            channel.worktree_arguments({"prefix": ["claude"], "worktree": "archived"})
        self.assertEqual(channel.worktree_arguments({"prefix": ["claude"], "worktree": "fresh"}), ["--worktree", "fresh"])

    @unittest.skipIf(os.name == "nt", "fixture uses POSIX symbolic links")
    def test_worktree_requires_parent_inside_the_project_without_redirect(self):
        repository = self.enter_repository()
        elsewhere = self.home / "different"
        elsewhere.mkdir()
        (repository / ".claude").symlink_to(elsewhere, target_is_directory=True)
        with self.assertRaisesRegex(ValueError, "通过链接指向其他位置"):
            channel.worktree_arguments({"prefix": ["claude"], "worktree": "feature-a"})

    def enter_linked_worktree(self):
        repository = self.enter_repository()
        subprocess.run(["git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                        "commit", "--quiet", "--allow-empty", "-m", "Original work"], check=True)
        tree = repository / ".claude/worktrees/cage-0123abcd"
        subprocess.run(["git", "worktree", "add", "--quiet", "--detach", str(tree)], check=True)
        (tree / "src").mkdir()
        return repository, tree

    @unittest.skipIf(os.name == "nt", "the managed terminal runs in the POSIX guest")
    def test_real_worktree_resume_and_switch_reject_replacements_before_launch(self):
        repository, tree = self.enter_linked_worktree()
        sibling = tree.with_name("other")
        subprocess.run(["git", "worktree", "add", "--quiet", "--detach", str(sibling)], check=True)
        binary = self.home / "bin/claude"
        binary.parent.mkdir()
        binary.write_text("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '[]'; exit; fi\npwd -P > cli-started\n")
        binary.chmod(0o700)
        env = {**self.env, "PATH": str(binary.parent) + os.pathsep + os.environ["PATH"]}
        switch_id = str(uuid.uuid4())
        history = self.root.parent / "cli-account-switches" / switch_id / "history.jsonl"
        history.parent.mkdir(parents=True)
        history.write_text("{}\n")
        for mode in ("resume", "switch"):
            def launch(directory, allowed):
                request = {"id": str(uuid.uuid4()), "prefix": ["claude"], "worktree_root": str(tree)}
                if mode == "resume":
                    request["resume"] = self.session
                else:
                    request.update(resume_transcript=str(history), switch_id=switch_id)
                result = subprocess.run([sys.executable, "-I", str(source), "launch", json.dumps(request)],
                                        cwd=directory, env=env, capture_output=True, text=True, timeout=10)
                marker = directory / "cli-started"
                if allowed:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(marker.read_text().strip(), str(directory))
                    marker.unlink()
                else:
                    self.assertFalse(marker.exists(), f"{mode} started in {directory.resolve()}")
                    self.assertIn("工作树", result.stderr)
                    self.assertFalse((self.root / request["id"] / "state.json").exists())
            with self.subTest(mode=mode):
                launch(tree / "src", True)
                marker = tree / ".git"
                saved = marker.read_bytes()
                marker.write_bytes((sibling / ".git").read_bytes())
                try:
                    launch(tree, False)
                finally:
                    marker.write_bytes(saved)
                original = tree.with_name("parked")
                tree.rename(original)
                tree.symlink_to(repository, target_is_directory=True)
                try:
                    launch(tree, False)
                finally:
                    tree.unlink()
                    original.rename(tree)
                self.assertFalse((repository / "cli-started").exists())
                # A new repository at the recorded path is not this project's linked worktree.
                tree.rename(original)
                subprocess.run(["git", "init", "--quiet", str(tree)], check=True)
                try:
                    launch(tree, False)
                finally:
                    tree.rename(tree.with_name("unrelated-" + mode))
                    original.rename(tree)
                self.assertEqual(history.read_text(), "{}\n")

    def test_switch_from_worktree_subdirectory_keeps_history_in_the_same_tree(self):
        _, tree = self.enter_linked_worktree()
        state = {"cli_id": self.session, "config": str(self.home / ".claude"), "workspace": str(tree / "src")}
        connection = str(uuid.uuid4())
        request = {**state, "worktree_root": str(tree), "connection": connection,
                   "target_cli_id": str(uuid.uuid4())}
        live = [{"pid": 4242, "sessionId": self.session, "cwd": str(tree), "status": "idle", "kind": "interactive"}]
        for cwd in (str(tree), str(tree / ".." / "other")):
            path = self.history(self.session, cwd, [{"type": "user", "message": {"content": "start"}},
                                {"type": "assistant", "cwd": str(tree / "src"), "message": {"content": "done"}}])
            request["switch_id"] = str(uuid.uuid4())
            channel.save(self.root / connection / "state.json", state)
            with self.subTest(cwd=cwd), patch.object(channel, "running_sessions", return_value=live if cwd == str(tree) else []), \
                    patch.object(channel, "terminate_cli") as terminate:
                if cwd == str(tree):
                    result = channel.prepare_account_switch(request)
                    terminate.assert_called_once_with(4242)
                    self.assertEqual(Path(result["transcript"]).read_bytes(), path.read_bytes())
                else:
                    with self.assertRaisesRegex(ValueError, "历史项目"):
                        channel.prepare_account_switch(request)

    def test_handoff_refuses_unregistered_worktree_before_stopping_source(self):
        repository = self.enter_repository()
        tree = repository / ".claude/worktrees/feature"
        tree.mkdir(parents=True)
        config = str(self.home / ".claude")
        connection = str(uuid.uuid4())
        state = {"cli_id": self.session, "config": config, "workspace": str(tree)}
        channel.save(self.root / connection / "state.json", state)
        request = {**state, "worktree_root": str(tree), "connection": connection,
                   "target_cli_id": str(uuid.uuid4()), "switch_id": str(uuid.uuid4())}
        live = [{"pid": 4242, "sessionId": self.session, "cwd": str(tree), "status": "idle", "kind": "interactive"}]
        with patch.object(channel, "running_sessions", return_value=live), patch.object(channel, "live", return_value=False), \
                patch.object(channel, "terminate_cli") as terminate:
            for action in (channel.handoff_session, channel.prepare_account_switch):
                with self.subTest(action=action.__name__), self.assertRaisesRegex(ValueError, "工作树"):
                    action(request)
            terminate.assert_not_called()
        self.assertEqual(channel.read_json(self.root / connection / "state.json"), state)

    def test_session_start_records_the_worktree_directory(self):
        connection = str(uuid.uuid4())
        tree = self.project + "/.claude/worktrees/feature-a"
        channel.save(self.root / connection / "state.json", {"cli_id": self.session, "workspace": self.project})
        payload = {"hook_event_name": "SessionStart", "session_id": self.session, "cwd": tree}
        with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
            channel.hook(connection)
        self.assertEqual(channel.read_json(self.root / connection / "state.json")["workspace"], tree)

    @unittest.skipIf(os.name == "nt", "POSIX executable fixture")
    def test_bound_directory_reaches_isolated_child_and_host_write(self):
        default = Path(self.project)
        default.mkdir()
        extra = self.home / "backend ' $literal"
        extra.mkdir()
        binaries = self.home / "bin"
        binaries.mkdir()
        executable = binaries / "claude"
        executable.write_text("#!" + sys.executable + "\n" +
            "import json,os,sys\nfrom pathlib import Path\n" +
            "directory=Path(sys.argv[sys.argv.index('--add-dir')+1])\n" +
            "(directory/'from-child.txt').write_text('shared')\n" +
            "print(json.dumps({'cwd':os.getcwd(),'args':sys.argv[1:],'env':dict(os.environ)}))\n")
        executable.chmod(0o700)
        env = {**self.env, "PATH": str(binaries) + os.pathsep + os.environ.get("PATH", os.defpath), "CAGE_TEST_INTERNAL": "must-stay-internal"}
        request = {"id": str(uuid.uuid4()), "prefix": ["claude"], "additional_directories": [str(extra)]}
        result = subprocess.run([sys.executable, "-I", str(source), "launch", json.dumps(request)],
            cwd=default, env=env, capture_output=True, text=True, timeout=10, check=True)
        received = json.loads(result.stdout)
        self.assertEqual(received["cwd"], str(default))
        self.assertEqual(received["args"][received["args"].index("--add-dir")+1], str(extra))
        self.assertFalse(any(key.upper().startswith("CAGE_") for key in received["env"]))
        self.assertEqual((extra / "from-child.txt").read_text(), "shared")

    def test_handoff_preserves_executing_tools(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project}
        for status in ("busy", None):
            rows = [{"sessionId":self.session, "pid":1234, "cwd":self.project, "status":status, "kind":"interactive"}]
            with patch.object(channel, "active_sessions", return_value=rows), patch.object(channel.os, "kill") as kill:
                self.assertTrue(channel.handoff_session(request)["running"])
                kill.assert_not_called()

    def test_handoff_names_a_busy_claude_desktop(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project}
        row = {"sessionId":self.session, "pid":1234, "cwd":self.project, "status":"busy", "kind":"interactive"}
        for entrypoint, expected in (("claude-desktop", {"running":True, "claude_desktop":True}), ("cli", {"running":True, "terminal":True})):
            with patch.object(channel, "active_sessions", return_value=[{**row, "entrypoint":entrypoint}]), patch.object(channel.os, "kill") as kill:
                self.assertEqual(channel.handoff_session(request), expected)
                kill.assert_not_called()

    def test_discovery_reports_where_a_session_last_ran(self):
        path = self.history(self.session, self.project, [{"type":"user", "entrypoint":"claude-desktop", "message":{"content":"title"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        with patch.object(channel, "running_sessions", return_value=[]):
            self.assertEqual([channel.discover(request)[0]["origin"] for _ in range(2)], ["desktop", "desktop"])
            with path.open("a") as stream:
                # Tool output that mentions the field is not the row's own.
                stream.write(json.dumps({"type":"user", "entrypoint":"cli", "message":{"content":'{"entrypoint":"claude-desktop"}'}}) + "\n")
            self.assertEqual(channel.discover(request)[0]["origin"], "")

    def test_handoff_leaves_the_users_own_terminal_alone_until_asked(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project}
        for status in ("idle", "waiting"):
            row = {"sessionId":self.session, "pid":1234, "cwd":self.project, "status":status, "kind":"interactive"}
            for entrypoint, stopped in (("cli", False), ("", False), ("claude-desktop", True)):
                with self.subTest(status=status, entrypoint=entrypoint), patch.object(channel, "active_sessions", return_value=[{**row, "entrypoint":entrypoint}]), \
                        patch.object(channel, "live", return_value=False), patch.object(channel.os, "kill") as kill:
                    self.assertEqual(channel.handoff_session(request), {"running":False} if stopped else {"running":True, "terminal":True})
                    self.assertEqual(kill.called, stopped)
                    self.assertTrue(channel.handoff_session({**request, "takeover":True}) == {"running":False} and kill.called)

    def test_handoff_rechecks_idle_identity_and_waits_for_exit(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project, "takeover":True}
        row = {"sessionId":self.session, "pid":1234, "cwd":self.project, "status":"idle", "kind":"interactive"}
        with patch.object(channel, "active_sessions", return_value=[row]), patch.object(channel, "live", return_value=False), patch.object(channel.os, "kill") as kill:
            self.assertFalse(channel.handoff_session(request)["running"])
            kill.assert_called_once_with(1234, channel.signal.SIGTERM)
        with patch.object(channel, "active_sessions", side_effect=[[row], [{**row, "status":"busy"}]]), patch.object(channel.os, "kill") as kill:
            self.assertTrue(channel.handoff_session(request)["running"])
            kill.assert_not_called()

    def test_handoff_accepts_a_session_in_a_project_worktree(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project, "takeover":True}
        for cwd, accepted in ((self.project + "/.claude/worktrees/agent", True), (self.project + "-other", False)):
            row = {"sessionId":self.session, "pid":1234, "cwd":cwd, "status":"idle", "kind":"interactive"}
            with patch.object(channel, "active_sessions", return_value=[row]), patch.object(channel, "live", return_value=False), patch.object(channel.os, "kill") as kill:
                if accepted:
                    self.assertFalse(channel.handoff_session(request)["running"])
                    kill.assert_called_once_with(1234, channel.signal.SIGTERM)
                else:
                    with self.assertRaisesRegex(ValueError, "项目已变化"):
                        channel.handoff_session(request)
                    kill.assert_not_called()

    def test_account_switch_carries_rewind_backups_to_the_target_account(self):
        self.history(self.session, self.project, [{"type":"user","message":{"content":"edit"}}])
        backups = self.home / ".claude/file-history" / self.session
        backups.mkdir(parents=True)
        (backups / "abc@v1").write_text("before edit")
        connection, switch_id, target = [str(uuid.uuid4()) for _ in range(3)]
        request = {"cli_id":self.session,"config":str(self.home / ".claude"),"connection":connection,"workspace":self.project,"target_cli_id":target,"switch_id":switch_id}
        channel.save(self.root/connection/"state.json",{"cli_id":self.session,"config":request["config"],"workspace":self.project,"busy":False})
        completed = type("Result",(),{"returncode":0,"stdout":"[]"})()
        with patch.object(channel,"active_sessions",return_value=[]),patch.object(channel.subprocess,"run",return_value=completed):
            transcript = channel.prepare_account_switch(request)["transcript"]
        (backups / "abc@v1").write_text("changed after the freeze")
        target_config = self.home / "target-config"
        target_config.mkdir()
        with patch.dict(os.environ, {"CLAUDE_CONFIG_DIR": str(target_config)}), patch.object(channel, "migrate_cage_policy"), \
                patch.object(channel, "active_session", return_value=False), patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": switch_id, "prefix": ["claude"], "session_id": target, "resume_transcript": transcript, "switch_id": switch_id})
        arguments = execute.call_args.args[1]
        self.assertIn("--fork-session", arguments)
        self.assertEqual((target_config / "file-history" / self.session / "abc@v1").read_text(), "before edit")
        self.assertTrue(channel.cancel_account_switch(request)["ok"])
        self.assertEqual((target_config / "file-history" / self.session / "abc@v1").read_text(), "before edit")

    def test_handoff_waiting_task_requires_fresh_approval(self):
        request = {"cli_id":self.session, "config":str(self.home / ".claude"), "workspace":self.project, "takeover":True}
        row = {"sessionId":self.session, "pid":1234, "cwd":self.project, "status":"waiting", "kind":"interactive"}
        with patch.object(channel, "active_sessions", return_value=[row]), patch.object(channel, "live", return_value=False), patch.object(channel.os, "kill") as kill:
            self.assertFalse(channel.handoff_session(request)["running"])
            kill.assert_called_once_with(1234, channel.signal.SIGTERM)
        self.assertTrue(channel.read_json(channel.handoff_receipt(request["config"], self.session))["resume_task"])
        with patch.object(channel, "active_sessions", return_value=[{**row, "cwd":self.project + "-other"}]), patch.object(channel.os, "kill") as kill:
            with self.assertRaises(ValueError): channel.handoff_session(request)
            kill.assert_not_called()

    @patch.object(channel, "running_sessions", return_value=[])
    def test_catalog_activity_requires_live_busy_process(self, _registry):
        self.history(self.session, self.project, [{"type":"user", "message":{"content":"hello"}}])
        connection = str(uuid.uuid4())
        with channel.state_file(connection) as state:
            state.update(cli_id=self.session, config=str(self.home / ".claude"), workspace=self.project,
                         pid=os.getpid(), busy=True)
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        item = channel.discover(request)[0]
        self.assertTrue(item["active"])
        self.assertTrue(item["running"])
        self.assertTrue(channel.view(self.home / ".claude", self.session)["active"])
        with channel.state_file(connection) as state:
            state["busy"] = False
        item = channel.discover(request)[0]
        self.assertFalse(item["active"], "idle CLI was shown as active")
        self.assertTrue(item["running"], "idle owned process was shown as stopped")
        with channel.state_file(connection) as state:
            state.update(busy=True, closed=True)
        item = channel.discover(request)[0]
        self.assertFalse(item["active"], "closed CLI retained activity")
        self.assertFalse(item["running"])

    def test_discovery_reports_external_idle_process_and_clears_after_exit(self):
        self.history(self.session, self.project, [{"type":"user", "message":{"content":"hello"}}])
        other = str(uuid.uuid4())
        self.history(other, self.project, [{"type":"user", "message":{"content":"other"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        registry = [{"sessionId": self.session, "pid": os.getpid(), "status":"idle"}]
        registration = self.home / ".claude/sessions" / (str(os.getpid()) + ".json")
        channel.save(registration, registry[0])
        completed = subprocess.CompletedProcess([], 0, json.dumps(registry), "")
        with patch.object(channel.subprocess, "run", return_value=completed) as run:
            found = {item["cli_id"]: item for item in channel.discover(request)}
            self.assertTrue(found[self.session]["running"])
            self.assertFalse(found[self.session]["active"])
            self.assertFalse(found[other]["running"])
            self.assertEqual(run.call_count, 1, "registry must be read once per config, not per history")
            self.assertEqual(run.call_args.kwargs["env"]["CLAUDE_CONFIG_DIR"], str(self.home / ".claude"))
            # Unchanged registrations reuse the listing on later polls.
            self.assertTrue({item["cli_id"]: item for item in channel.discover(request)}[self.session]["running"])
            self.assertEqual(run.call_count, 1, "unchanged registrations reran the registry listing")
            # The CLI removes its registration when it exits.
            completed.stdout = "[]"
            registration.unlink()
            self.assertFalse(any(item["running"] for item in channel.discover(request)))
            self.assertEqual(run.call_count, 2)

    def test_discovery_identifies_desktop_from_live_registration_only(self):
        self.history(self.session, self.project, [{"type":"user", "entrypoint":"claude-desktop", "message":{"content":"hello"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        row = {"sessionId":self.session, "pid":os.getpid(), "startedAt":123, "status":"idle"}
        registry = self.home / ".claude/sessions" / (str(os.getpid()) + ".json")
        channel.save(registry, {**row, "entrypoint":"claude-desktop"})
        with patch.object(channel, "running_sessions", return_value=[row]):
            for entrypoint in ("claude-desktop", "claude-desktop-3p", "local-agent", "local_agent", "remote_desktop", "cli", "claude-vscode", "sdk-ts", "", "future-client"):
                with self.subTest(entrypoint=entrypoint):
                    channel.save(registry, {**row, "entrypoint":entrypoint})
                    self.assertEqual(channel.discover(request)[0]["claude_desktop"], entrypoint in ("claude-desktop", "claude-desktop-3p", "local-agent", "local_agent", "remote_desktop"))
            for invalid in ({**row, "startedAt":122}, {**row, "sessionId":str(uuid.uuid4())}, {**row, "pid":1}):
                channel.save(registry, {**invalid, "entrypoint":"claude-desktop"})
                self.assertFalse(channel.discover(request)[0]["claude_desktop"], "stale registration claimed Desktop ownership")
            registry.write_text("invalid json")
            self.assertFalse(channel.discover(request)[0]["claude_desktop"])
            registry.unlink()
            self.assertFalse(channel.discover(request)[0]["claude_desktop"], "transcript origin was used as live ownership")
            row["entrypoint"] = "claude-desktop"
            channel.save(registry, row)  # the CLI rewrites its registration
            self.assertTrue(channel.discover(request)[0]["claude_desktop"], "explicit CLI source was ignored")
            registry.unlink()
        with patch.object(channel, "running_sessions", return_value=[]):
            self.assertFalse(channel.discover(request)[0]["claude_desktop"])

    def test_discovery_running_flag_follows_process_and_registrations(self):
        self.history(self.session, self.project, [{"type":"user", "message":{"content":"hello"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        registrations = self.home / ".claude/sessions"
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        rows = [{"sessionId": self.session, "pid": child.pid, "status": "idle"}]
        listing = patch.object(channel, "running_sessions", side_effect=lambda config="": [dict(row) for row in rows])
        calls = listing.start()
        self.addCleanup(listing.stop)
        channel.save(registrations / (str(child.pid) + ".json"), rows[0])
        self.assertTrue(channel.discover(request)[0]["running"])
        self.assertTrue(channel.discover(request)[0]["running"])
        self.assertEqual(calls.call_count, 1)
        # A process that dies without removing its registration is not running
        # on the very next poll: liveness is checked on every call.
        child.kill(); child.wait()
        self.assertFalse(channel.discover(request)[0]["running"])
        self.assertEqual(calls.call_count, 1)
        # A new registration reruns the listing on the next poll.
        other = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (other.kill(), other.wait()))
        rows[:] = [{"sessionId": self.session, "pid": other.pid, "status": "idle"}]
        channel.save(registrations / (str(other.pid) + ".json"), rows[0])
        self.assertTrue(channel.discover(request)[0]["running"])
        self.assertEqual(calls.call_count, 2)
        # The listing is also refreshed after AGENTS_REFRESH seconds.
        with patch.object(channel.time, "time", return_value=time.time() + channel.AGENTS_REFRESH + 1):
            channel.discover(request)
        self.assertEqual(calls.call_count, 3)

    @unittest.skipUnless(os.name == "posix", "requires POSIX job control")
    def test_a_process_check_that_times_out_does_not_end_the_session(self):
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"])
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        slow = subprocess.TimeoutExpired(["ps"], 2)
        with patch.object(channel.sys, "platform", "darwin"), patch.object(channel.os, "name", "posix"), \
                patch.object(channel.subprocess, "check_output", side_effect=slow):
            self.assertEqual(channel.process_status(child.pid), "running")
            self.assertTrue(channel.live(child.pid))
        gone = subprocess.CalledProcessError(1, ["ps"])
        with patch.object(channel.sys, "platform", "darwin"), patch.object(channel.os, "name", "posix"), \
                patch.object(channel.subprocess, "check_output", side_effect=gone):
            self.assertEqual(channel.process_status(child.pid), "exited")

    def test_paused_terminal_owns_session_without_channel_input_or_handoff(self):
        config = self.home / ".claude"
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "retain history"}}])
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        connection = str(uuid.uuid4())
        request = {"cli_id": self.session, "config": str(config), "workspace": self.project,
                   "connection": connection, "switch_id": str(uuid.uuid4()), "target_cli_id": str(uuid.uuid4())}
        catalog = {"accounts": ["default"], "workspaces": [self.project]}
        with channel.state_file(connection) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project, pid=child.pid,
                         pid_birth=channel.process_birth(child.pid), busy=True, channel_pid=os.getpid())
        running_token = channel.view_token(config, self.session)[0]
        os.kill(child.pid, channel.signal.SIGSTOP)
        self.assertTrue(os.WIFSTOPPED(os.waitpid(child.pid, os.WUNTRACED)[1]))
        with patch.object(channel, "running_sessions", return_value=[]), patch.object(channel, "terminate_cli") as terminate:
            self.assertEqual(channel.active_session_state(self.session, str(config)), {"running": True, "paused": True})
            self.assertTrue(channel.active_session(self.session, str(config)))
            paused_view = channel.view(config, self.session)
            self.assertNotEqual(channel.view_token(config, self.session)[0], running_token)
            for item in (paused_view, channel.discover(catalog)[0]):
                self.assertTrue(item["paused"])
                self.assertTrue(item["running"])
                self.assertFalse(item["active"])
                self.assertEqual(item["workspace"], self.project)
            self.assertEqual(paused_view["turns"][0]["prompt"], "retain history")
            self.assertFalse(paused_view["can_send"])
            self.assertFalse(paused_view["channel_ready"])
            for action in ("send", "approve", "stop", "resume"):
                self.assertIn("暂停", channel.rpc({**request, "action": action})["error"])
            self.assertTrue(channel.handoff_session(request)["paused"])
            with self.assertRaisesRegex(ValueError, "暂停"):
                channel.prepare_account_switch(request)
            terminate.assert_not_called()
            self.assertNotIn("account_switch", channel.read_json(self.root / connection / "state.json"))
            self.assertFalse(channel.handoff_receipt(config, self.session).exists())
        os.kill(child.pid, channel.signal.SIGCONT)
        self.assertTrue(os.WIFCONTINUED(os.waitpid(child.pid, os.WCONTINUED)[1]))
        resumed = channel.view(config, self.session)
        self.assertFalse(resumed["paused"])
        self.assertTrue(resumed["can_send"])

    @unittest.skipUnless(os.name == "posix", "requires POSIX job control")
    def test_view_stays_readable_when_suspended_hook_holds_receipt_lock(self):
        config = self.home / ".claude"
        row_id = str(uuid.uuid4())
        connection = str(uuid.uuid4())
        self.history(self.session, self.project, [{"type": "user", "uuid": row_id, "message": {"content": "delivered"}}])
        folder = self.root / connection
        folder.mkdir(parents=True)
        # Freeze a real lock owner, just as Ctrl+Z can stop a foreground hook.
        child = subprocess.Popen([sys.executable, "-c", (
            "import fcntl, os, signal, sys\n"
            "with open(sys.argv[1], 'a') as lock:\n"
            "    fcntl.flock(lock, fcntl.LOCK_EX)\n"
            "    os.kill(os.getpid(), signal.SIGSTOP)\n"), str(folder / "lock")])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        self.assertTrue(os.WIFSTOPPED(os.waitpid(child.pid, os.WUNTRACED)[1]))
        path = folder / "state.json"
        channel.save(path, {"cli_id": self.session, "config": str(config), "workspace": self.project,
                            "pid": child.pid, "pid_birth": channel.process_birth(child.pid),
                            "sent": [{"id": row_id, "text": "delivered"}]})
        # A view that waited for the held lock would never return; the limit
        # only has to outlast a slow interpreter start on a loaded runner.
        read = subprocess.run([sys.executable, "-I", str(source), "view", "-"],
                              input=json.dumps({"cli_id": self.session, "connection": connection, "config": str(config)}),
                              text=True, env=self.env, capture_output=True, check=True, timeout=15)
        view = json.loads(read.stdout)
        self.assertTrue(view["paused"])
        self.assertEqual([turn["prompt"] for turn in view["turns"]], ["delivered"])
        self.assertTrue(channel.read_json(path)["sent"])
        os.kill(child.pid, channel.signal.SIGCONT)
        child.wait(timeout=3)
        channel.view(config, self.session)
        self.assertEqual(channel.read_json(path)["sent"], [])

    @unittest.skipUnless(os.name == "posix", "requires POSIX job control")
    def test_stale_pid_cannot_occupy_or_handoff_an_unrelated_stopped_process(self):
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        os.kill(child.pid, channel.signal.SIGSTOP)
        self.assertTrue(os.WIFSTOPPED(os.waitpid(child.pid, os.WUNTRACED)[1]))
        connection = str(uuid.uuid4())
        config = self.home / ".claude"
        state = {"cli_id": self.session, "config": str(config), "workspace": self.project,
                 "pid": child.pid, "channel_pid": os.getpid()}
        path = self.root / connection / "state.json"
        with patch.object(channel, "running_sessions", return_value=[]) as registry, patch.object(channel, "terminate_cli") as terminate:
            for metadata in ({}, {"pid_birth": "previous-process"}):
                with self.subTest(metadata=metadata):
                    channel.save(path, {**state, **metadata})
                    self.assertFalse(channel.active_session(self.session, str(config)))
                    self.assertFalse(channel.view(config, self.session)["paused"])
                    self.assertFalse(channel.handoff_session(state)["running"])
                    terminate.assert_not_called()
            self.assertTrue(registry.called)
        channel.save(path, state)
        with patch.object(channel, "running_sessions", return_value=[{"sessionId": self.session, "pid": child.pid}]):
            # waitpid has already reported the stop. On a busy macOS runner,
            # ps can still answer late or time out once and look like "running".
            deadline = time.monotonic() + 6
            observed = None
            while True:
                observed = channel.process_status(child.pid)
                paused = channel.view(config, self.session)["paused"] and channel.active_session_state(self.session, str(config))["paused"]
                if paused or time.monotonic() >= deadline:
                    break
                time.sleep(0.1)
            self.assertTrue(paused, f"stopped pid {child.pid} last process status {observed}")

    @unittest.skipUnless(os.name == "posix", "requires POSIX job control")
    def test_paused_manually_reopened_session_blocks_handoff_and_switch(self):
        config = self.home / ".claude"
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "history"}}])
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        os.kill(child.pid, channel.signal.SIGSTOP)
        self.assertTrue(os.WIFSTOPPED(os.waitpid(child.pid, os.WUNTRACED)[1]))
        row = {"sessionId": self.session, "pid": child.pid, "cwd": self.project,
               "status": "waiting", "kind": "interactive"}
        channel.save(config / "sessions" / (str(child.pid) + ".json"), row)
        old = str(uuid.uuid4())
        channel.save(self.root / old / "state.json",
                     {"cli_id": self.session, "config": str(config), "workspace": self.project,
                      "pid": os.getpid(), "closed": True, "busy": True, "channel_pid": os.getpid()})
        req = {"cli_id": self.session, "config": str(config), "workspace": self.project,
               "connection": "", "switch_id": str(uuid.uuid4()), "target_cli_id": str(uuid.uuid4())}
        with patch.object(channel, "running_sessions", return_value=[row]), patch.object(channel, "terminate_cli") as terminate:
            self.assertTrue(channel.active_session_state(self.session, str(config))["paused"])
            detail = channel.view(config, self.session)
            listing = channel.discover({"accounts": ["default"], "workspaces": [self.project]})[0]
            for item in (detail, listing):
                self.assertTrue(item["running"])
                self.assertTrue(item["external_running"])
                self.assertTrue(item["paused"])
                self.assertFalse(item["active"])
                self.assertEqual(item["connection"], "")
            self.assertFalse(detail["can_send"])
            token = channel.view_token(config, self.session)[0]
            self.assertTrue(channel.handoff_session(req)["paused"])
            with self.assertRaisesRegex(ValueError, "暂停"):
                channel.prepare_account_switch(req)
            self.assertFalse(channel.handoff_receipt(config, self.session).exists())
            terminate.assert_not_called()
            os.kill(child.pid, channel.signal.SIGCONT)
            self.assertTrue(os.WIFCONTINUED(os.waitpid(child.pid, os.WCONTINUED)[1]))
            self.assertNotEqual(channel.view_token(config, self.session)[0], token)
            detail = channel.view(config, self.session)
            self.assertTrue(detail["external_running"])
            self.assertFalse(detail["paused"])
            self.assertFalse(detail["channel_ready"])

    def test_discovery_fresh_request_bypasses_guest_listing_cache(self):
        # A forced refresh from the workbench ("fresh") must rerun the process
        # listing even when the guest's cached listing is still valid.
        self.history(self.session, self.project, [{"type":"user", "message":{"content":"hello"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        rows = [{"sessionId": self.session, "pid": child.pid, "status": "idle"}]
        listing = patch.object(channel, "running_sessions", side_effect=lambda config="": [dict(row) for row in rows])
        calls = listing.start()
        self.addCleanup(listing.stop)
        channel.save(self.home / ".claude/sessions" / (str(child.pid) + ".json"), rows[0])
        channel.discover(request)
        channel.discover(request)
        self.assertEqual(calls.call_count, 1)
        self.assertTrue(channel.discover({**request, "fresh": True})[0]["running"])
        self.assertEqual(calls.call_count, 2)
        channel.running_sessions_cached(str(self.home / ".claude"), fresh=True)
        self.assertEqual(calls.call_count, 3)
        # Without fresh the refreshed cache is used again.
        channel.discover(request)
        self.assertEqual(calls.call_count, 3)

    def test_view_token_changes_with_every_view_input(self):
        config = self.home / ".claude"
        path = self.history(self.session, self.project, [{"type":"user", "message":{"content":"hello"}}])
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        connection = str(uuid.uuid4())
        with channel.state_file(connection) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project, pid=child.pid)
        token, running = channel.view_token(config, self.session)
        self.assertTrue(running)
        self.assertEqual(channel.view_token(config, self.session), (token, True), "token is not stable")
        tokens = {token}
        def changed(step):
            current, _ = channel.view_token(config, self.session)
            self.assertNotIn(current, tokens, step + " kept the previous token")
            tokens.add(current)
        with path.open("a") as stream:
            stream.write(json.dumps({"type":"assistant", "uuid":str(uuid.uuid4()), "message":{"content":"reply"}}) + "\n")
        changed("an appended transcript")
        info = path.stat()
        time.sleep(0.05)  # change times advance at the kernel clock tick
        rewritten = path.read_text().replace("reply", "REPLY")
        path.write_text(rewritten)
        os.utime(path, ns=(info.st_atime_ns, info.st_mtime_ns))
        changed("an in-place rewrite with the same size and time")
        with channel.state_file(connection) as state:
            state["busy"] = True
        changed("a connection state change")
        child.kill(); child.wait()
        changed("a process exit")
        self.assertFalse(channel.view_token(config, self.session)[1])
        other = str(uuid.uuid4())
        with channel.state_file(other) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project)
        changed("another connection for the session")
        path.unlink()
        changed("a removed transcript")

    def test_discovery_while_last_character_is_being_written(self):
        path = self.history(self.session, self.project, [{"type": "system"}])
        other = str(uuid.uuid4())
        self.history(other, self.project, [{"type": "user", "message": {"content": "second"}}])
        last = ('{"type":"user","uuid":"' + str(uuid.uuid4()) + '","message":{"content":"更新"}}\n').encode()
        split = last.index("新".encode()) + 1
        with path.open("ab") as stream:
            stream.write(last[:split])
        before = path.read_bytes()
        request = {"accounts": ["default"], "workspaces": {self.project: self.project}}
        with patch.object(channel, "running_sessions", return_value=[]):
            rows = {r["cli_id"]: r["title"] for r in channel.discover(request)}
            self.assertEqual(rows, {self.session: "Claude Code", other: "second"})
            self.assertEqual(channel.view(self.home / ".claude", self.session)["turns"], [])
            # A best-effort display read must not relax deletion checks.
            with self.assertRaises(channel.PurgeNotStarted):
                channel.purge_session({"cli_id": self.session, "account": "default", "workspace": self.project})
            self.assertEqual(path.read_bytes(), before)
            with path.open("ab") as stream:
                stream.write(last[split:])
            rows = {r["cli_id"]: r["title"] for r in channel.discover({**request, "fresh": True})}
            self.assertEqual(rows[self.session], "更新")
            self.assertEqual(channel.view(self.home / ".claude", self.session)["turns"][0]["prompt"], "更新")

    def test_invalid_utf8_between_turns_cannot_move_a_reply_to_an_earlier_turn(self):
        path = self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "first"}},
            {"type": "assistant", "message": {"content": "reply one"}},
            {"type": "user", "message": {"content": "second"}},
            {"type": "assistant", "message": {"content": "reply two"}},
        ])
        path.write_bytes(path.read_bytes().replace(b"second", b"\xe6"))
        with self.assertRaises(UnicodeDecodeError):
            channel.view(self.home / ".claude", self.session)

    def test_purge_checks_an_incomplete_tail_even_after_finding_the_title(self):
        path = self.history(self.session, self.project, [{"type": "user", "message": {"content": "first"}}])
        with path.open("ab") as stream:
            stream.write(('{"type":"system","data":"' + "中" * 25000 + '"}\n').encode())
            stream.write(b'{"cwd":"/other","type":"user","message":{"content":"\xe6')
        before = path.read_bytes()
        request = {"cli_id": self.session, "account": "default", "workspace": self.project}
        with patch.object(channel, "active_session", return_value=False):
            with self.assertRaises(channel.PurgeNotStarted):
                channel.purge_session(request)
            self.assertEqual(path.read_bytes(), before)
            # The 64 KiB sample itself can begin in the middle of a valid character.
            path.write_bytes(before[:before.rindex(b"\n")+1])
            self.assertTrue(channel.purge_session(request)["ok"])

    def test_discovery_summary_cache_follows_transcript_changes(self):
        path = self.history(self.session, self.project, [{"type":"user", "message":{"content":"first title"}}])
        request = {"accounts":["default"], "workspaces":{self.project:self.project}}
        with patch.object(channel, "running_sessions", return_value=[]):
            with patch.object(channel, "history_summary", wraps=channel.history_summary) as summary:
                self.assertEqual(channel.discover(request)[0]["title"], "first title")
                self.assertEqual(channel.discover(request)[0]["title"], "first title")
                self.assertEqual(summary.call_count, 1, "unchanged transcript was reread")
                with path.open("a") as stream:
                    stream.write(json.dumps({"type":"custom-title", "customTitle":"renamed", "uuid":str(uuid.uuid4())}) + "\n")
                self.assertEqual(channel.discover(request)[0]["title"], "renamed")
                self.assertEqual(summary.call_count, 2)
                path.unlink()
                self.assertEqual(channel.discover(request), [])
        cached = channel.read_json(channel.cache_path("summaries", str(self.home / ".claude")))
        self.assertEqual(cached, {}, "removed transcript kept a cache entry")
        self.assertTrue(str(channel.cache_path("agents", "x")).startswith(str(self.home)))

    def test_auto_title_skips_command_records_and_refreshes_legacy_cache(self):
        config = self.home / ".claude"
        request = {"accounts": ["default"], "workspaces": {self.project: self.project}}
        cases = (
            ("pasted-with-request", [
                {"type": "user", "message": {"content": '<pasted_content id="1">long log</pasted_content>\n检查错误'}},
            ], "检查错误"),
            ("paste-only", [
                {"type": "user", "message": {"content": '<pasted_content id="2">\n第一行\n第二行\n</pasted_content>'}},
            ], "第一行 第二行"),
            ("model-only-tag", [
                {"type": "user", "message": {"content": "<command-name>/model</command-name>"}},
                {"type": "user", "message": {"content": "Review the demo project"}},
            ], "Review the demo project"),
            ("clear-with-metadata-and-output", [
                {"type": "user", "message": {"content": "<local-command-caveat>Caveat: local commands</local-command-caveat>"}},
                {"type": "user", "message": {"content": "<command-name>/clear</command-name>\n            <command-message>clear</command-message>\n            <command-args></command-args>"}},
                {"type": "user", "message": {"content": "<local-command-stdout></local-command-stdout>"}},
                {"type": "user", "message": {"content": "<command-message>model</command-message>\n<command-name>/model</command-name>\n<command-args>opus</command-args>"}},
                {"type": "user", "message": {"content": "<local-command-stderr>Set model failed</local-command-stderr>"}},
                {"type": "user", "isCompactSummary": True, "message": {"content": "compacted summary"}},
                {"type": "user", "message": {"content": "Fix the login redirect"}},
            ], "Fix the login redirect"),
            ("command-only-session", [
                {"type": "user", "message": {"content": "<command-name>/clear</command-name>\n<command-message>clear</command-message>\n<command-args></command-args>"}},
                {"type": "user", "message": {"content": "<local-command-stdout></local-command-stdout>"}},
            ], "Claude Code"),
            ("command-only-with-custom-title", [
                {"type": "user", "message": {"content": "<command-name>/clear</command-name>"}},
                {"type": "custom-title", "customTitle": "Pinned manual title"},
            ], "Pinned manual title"),
            ("plain-text-mentioning-tag", [
                {"type": "user", "message": {"content": "为什么显示 <command-name>/clear</command-name>"}},
            ], "为什么显示 <command-name>/clear</command-name>"[:40]),
            ("tag-prefix-with-plain-text", [
                {"type": "user", "message": {"content": "<command-name>/clear</command-name> 怎么跳过"}},
            ], "<command-name>/clear</command-name> 怎么跳过"[:40]),
            ("unclosed-tag-kept", [
                {"type": "user", "message": {"content": "<command-name>/clear"}},
            ], "<command-name>/clear"),
            ("custom-title-not-filtered", [
                {"type": "user", "message": {"content": "Review the demo project"}},
                {"type": "custom-title", "customTitle": "<command-name>/clear</command-name>"},
            ], "<command-name>/clear</command-name>"),
        )
        with patch.object(channel, "running_sessions", return_value=[]):
            for name, messages, expected in cases:
                with self.subTest(case=name):
                    session = str(uuid.uuid4())
                    path = self.history(session, self.project, messages)
                    try:
                        workspace, summary_title = channel.history_summary(path)
                        self.assertEqual(workspace, self.project)
                        self.assertEqual(summary_title or "Claude Code", expected)
                        opened = channel.view(config, session)
                        self.assertEqual(opened["title"], expected)
                        if name.startswith("paste"):
                            self.assertEqual(opened["turns"][0]["prompt"], messages[0]["message"]["content"])
                        if name == "model-only-tag":
                            self.assertEqual([t["prompt"] for t in opened["turns"]],
                                             ["<command-name>/model</command-name>", "Review the demo project"])
                        found = {item["cli_id"]: item for item in channel.discover(request)}
                        self.assertEqual(found[session]["title"], expected)
                    finally:
                        path.unlink(missing_ok=True)

        # Legacy v1 summary cache entries (3-element list) must be recomputed once.
        legacy_session = str(uuid.uuid4())
        path = self.history(legacy_session, self.project, [
            {"type": "user", "message": {"content": "<command-name>/clear</command-name>"}},
            {"type": "user", "message": {"content": "Real prompt after clear"}},
        ])
        summary_path = channel.cache_path("summaries", str(config))
        channel.save(summary_path, {str(path): [channel.stamp(path.lstat()), self.project, "<command-name>/clear</command-name>"]})
        with patch.object(channel, "running_sessions", return_value=[]):
            with patch.object(channel, "history_summary", wraps=channel.history_summary) as summary:
                self.assertEqual(channel.discover(request)[0]["title"], "Real prompt after clear")
                self.assertEqual(summary.call_count, 1, "legacy cached command title was not refreshed")
                self.assertEqual(channel.discover(request)[0]["title"], "Real prompt after clear")
                self.assertEqual(summary.call_count, 1, "refreshed versioned summary cache was not reused")

    def test_purge_removes_only_target_transcripts_and_retries(self):
        target = self.history(self.session, self.project, [{"type":"user", "message":{"content":"delete this"}}])
        other = self.history(str(uuid.uuid4()), self.project, [{"type":"user", "message":{"content":"keep this"}}])
        child = target.parent / self.session / "subagents" / "agent-fixture.jsonl"
        child.parent.mkdir(parents=True)
        child.write_text("child history")
        project_file = self.home / "project" / "main.py"
        project_file.parent.mkdir()
        project_file.write_text("project content")
        request = {"cli_id":self.session, "account":"default", "workspace":self.project, "expect_history":True}
        with patch.object(channel, "active_session", return_value=True):
            with self.assertRaises(ValueError): channel.purge_session(request)
        self.assertTrue(target.exists())
        with patch.object(channel, "active_session", return_value=False):
            with self.assertRaises(ValueError): channel.purge_session({**request, "workspace":self.project + "-other"})
            self.assertTrue(channel.purge_session(request)["ok"])
            self.assertTrue(channel.purge_session(request)["ok"])
        self.assertFalse(target.exists())
        self.assertFalse(child.parent.parent.exists())
        self.assertTrue(other.exists())
        self.assertEqual(project_file.read_text(), "project content")

    def test_purge_finishes_terminal_session_that_never_wrote_history(self):
        # Claude Code writes <id>.jsonl only after the first turn. A terminal
        # opened and closed without a conversation leaves only its channel.
        config = channel.config_directory("default").resolve()
        (config / "projects").mkdir(parents=True)
        state = self.root / str(uuid.uuid4()) / "state.json"
        channel.save(state, {"cli_id": self.session, "config": str(config), "workspace": self.project, "closed": True})
        request = {"cli_id": self.session, "account": "default", "workspace": self.project, "expect_history": True}
        other = self.home / "other-config"
        (other / "projects").mkdir(parents=True)
        with patch.object(channel, "active_session", return_value=False):
            # The channel proves only its own config; another one still fails.
            with self.assertRaisesRegex(ValueError, "未找到原始会话"):
                channel.purge_session({**request, "config": str(other)})
            self.assertEqual(channel.purge_session(request), {"ok": True})
            self.assertEqual(channel.purge_session(request), {"ok": True})
        self.assertFalse(state.parent.exists())

    def test_only_cage_default_policy_is_migrated(self):
        policy = self.home / "managed-settings.json"
        original = {"permissions": {"defaultMode": "bypassPermissions"}, "tui": "fullscreen"}
        policy.write_text(json.dumps(original))
        def path(value):
            return policy if str(value) == "/etc/claude-code/managed-settings.json" else Path(value)
        def migrate(args, **kwargs):
            code = args[-1].replace("/etc/claude-code/managed-settings.json", str(policy))
            exec(code, {"__name__": "migration_test"})
        with patch.object(channel, "Path", path), patch.object(channel.sys, "platform", "linux"), patch.object(channel.subprocess, "run", side_effect=migrate) as run:
            self.assertTrue(channel.migrate_cage_policy())
            self.assertTrue(json.loads(policy.read_text())["channelsEnabled"])
            backup = policy.with_name("managed-settings.json.before-channels")
            self.assertEqual(json.loads(backup.read_text()), original)
            blocked = {**original, "channelsEnabled": False}
            policy.write_text(json.dumps(blocked))
            channel.migrate_cage_policy()
            self.assertEqual(json.loads(policy.read_text()), blocked)
            self.assertEqual(run.call_count, 1)

    @patch.object(channel, "running_sessions", return_value=[])
    def test_history_projects_and_channel_identity(self, _registry):
        request = str(uuid.uuid4())
        self.history(self.session, self.project + "/nested", [
            {"type": "user", "message": {"content": "desktop question"}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "desktop answer"}]}},
            {"type": "assistant", "message": {"model":"<synthetic>", "content": [{"type": "text", "text": "No response requested."}]}},
            {"type": "user", "isMeta": True, "message": {"content": "system metadata"}},
            {"type": "user", "isMeta": True, "message": {"content": '<channel source="cage" cage_request="' + request + '">\nphone question\n</channel>'}},
            {"type": "user", "message": {"content": [{"type": "tool_result", "content": "private tool output"}]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "phone answer"}]}},
        ])
        self.history(str(uuid.uuid4()), self.project + "-other", [{"type": "user", "message": {"content": "outside project"}}])
        found = channel.discover({"accounts": ["default"], "workspaces": [self.project]})
        self.assertEqual([item["cli_id"] for item in found], [self.session])
        view = channel.view(channel.config_directory("default"), self.session)
        self.assertFalse(view["can_send"])
        self.assertEqual(len(view["turns"]), 2)
        self.assertEqual(view["turns"][1]["id"], request)
        self.assertEqual(view["turns"][1]["prompt"], "phone question")
        self.assertEqual(view["turns"][1]["text"], "phone answer")
        self.assertNotIn("private tool output", json.dumps(view))

    @unittest.skipUnless(os.name == "posix", "guest relocation runs on POSIX")
    def test_discover_keeps_active_account_terminal_after_relocation(self):
        account = "a" * 24
        former = self.home / ".local/share/cage"
        config = former / "claude-accounts" / account / "config"
        history = config / "projects/project" / (self.session + ".jsonl")
        history.parent.mkdir(parents=True)
        history.write_text(json.dumps({"cwd": self.project, "uuid": self.session, "type": "user",
                                       "message": {"content": "existing history"}}) + "\n")
        connection = str(uuid.uuid4())
        state = former / "cli-channels" / connection / "state.json"
        state.parent.mkdir(parents=True)
        state.write_text(json.dumps({"cli_id": self.session, "workspace": self.project, "config": str(config),
                                     "pid": os.getpid(), "pid_birth": channel.process_birth(os.getpid())}))
        relocation = source.parents[1] / "cage/data-relocate.py"
        subprocess.run([sys.executable, "-I", str(relocation), str(self.home), "test"],
                       check=True, capture_output=True, env=self.env)

        with patch.object(channel, "running_sessions", return_value=[{"sessionId": self.session, "pid": os.getpid()}]):
            rows = channel.discover({"accounts": [account], "workspaces": [self.project], "fresh": True})
            self.assertEqual(len(rows), 1)
            self.assertEqual(rows[0]["cli_id"], self.session)
            self.assertEqual(rows[0]["connection"], connection)
            self.assertTrue(rows[0]["running"])
            self.assertFalse(rows[0]["external_running"])
            view = channel.view(channel.config_directory(account), self.session)
            self.assertEqual(view["connection"], connection)
            self.assertEqual([turn["prompt"] for turn in view["turns"]], ["existing history"])

    @unittest.skipUnless(os.name == "posix", "guest relocation runs on POSIX")
    def test_recovered_history_reads_appends_through_both_paths(self):
        account = "a" * 24
        share = self.home / ".local/share"
        share.mkdir(parents=True)
        moved = self.home / "other-volume"
        moved.mkdir()
        current = share / "workbench"
        current.symlink_to(moved)
        former = share / "cage"
        former.symlink_to("workbench")
        relative = Path("claude-accounts", account, "config")
        name = Path("projects/project", self.session + ".jsonl")
        recovery = share / "workbench.recovered-fixture"
        recovery.mkdir(mode=0o700)
        backing = recovery / "cage" / relative / name
        backing.parent.mkdir(parents=True)
        normal = current / relative / name
        normal.parent.mkdir(parents=True)
        normal.symlink_to(backing)
        unrelated = str(uuid.uuid4())
        (normal.parent / (unrelated + ".jsonl")).symlink_to(backing)

        def append(writer, content):
            row = {"cwd": self.project, "uuid": str(uuid.uuid4()), "type": "user", "message": {"content": content}}
            writer.write(json.dumps(row) + "\n")
            writer.flush()

        with backing.open("a", encoding="utf-8") as writer, patch.object(channel, "running_sessions", return_value=[]):
            append(writer, "first prompt")
            config = current / relative
            request = {"accounts": [account], "workspaces": [self.project]}
            first = channel.discover(request)
            self.assertEqual([row["cli_id"] for row in first], [self.session])
            token = channel.view_token(config, self.session)

            append(writer, "old terminal appended this")
            self.assertNotEqual(channel.view_token(config, self.session), token)
            self.assertEqual([row["cli_id"] for row in channel.discover(request)], [self.session])
            self.assertEqual(channel.view(config, unrelated)["turns"], [])
            for root in (former, current, moved):
                self.assertEqual([row["prompt"] for row in channel.view(root / relative, self.session)["turns"]],
                                 ["first prompt", "old terminal appended this"])

        subpath = name.parent / self.session / "subagents"
        children = config / subpath
        children.mkdir(parents=True)
        stored = recovery / "cage" / relative / subpath
        stored.mkdir(parents=True)
        for filename in ("agent-linked.jsonl", "agent-hardlinked.jsonl", "agent-conflict.jsonl"):
            (stored / filename).write_text(filename)
        (children / "agent-linked.jsonl").symlink_to(stored / "agent-linked.jsonl")
        os.link(stored / "agent-hardlinked.jsonl", children / "agent-hardlinked.jsonl")
        (children / "agent-conflict.jsonl").write_text("different current data")
        (children / "agent-foreign.jsonl").symlink_to(stored / "agent-conflict.jsonl")

        purge = {"cli_id": self.session, "config": str(config), "workspace": self.project, "expect_history": True}
        unlink = Path.unlink
        def interrupted(path, *args, **kwargs):
            if path == normal.parent.resolve() / normal.name:
                raise OSError("interrupted before removing alias")
            return unlink(path, *args, **kwargs)
        with patch.object(channel, "active_session", return_value=False):
            with patch.object(Path, "unlink", interrupted), self.assertRaisesRegex(OSError, "interrupted"):
                channel.purge_session(purge)
            self.assertFalse(backing.exists())
            self.assertTrue(normal.is_symlink())
            self.assertEqual(channel.purge_session(purge), {"ok": True})
            self.assertEqual(channel.purge_session(purge), {"ok": True})
        self.assertFalse(os.path.lexists(normal))
        self.assertFalse((stored / "agent-linked.jsonl").exists())
        self.assertFalse((stored / "agent-hardlinked.jsonl").exists())
        self.assertEqual((stored / "agent-conflict.jsonl").read_text(), "agent-conflict.jsonl")

    def test_transcript_keeps_inline_images_with_their_own_message(self):
        def image(data):
            return {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": data}}

        first, second = image("Zmlyc3QtaW1hZ2U="), image("c2Vjb25kLWltYWdl")
        remote = {"type": "image", "source": {"type": "url", "url": "https://example.invalid/private"}}
        path = self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "之前的文字"}},
            {"type": "user", "message": {"content": [first, remote, second]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "两张"}, second]}},
            {"type": "assistant", "message": {"content": [first]}},
            {"type": "assistant", "isSidechain": True, "message": {"content": [second]}},
            {"type": "api-request-blob", "message": {"role": "assistant", "content": [first]}},
            {"type": "user", "message": {"content": [{"type": "tool_result", "content": [first]}]}},
            {"type": "user", "isMeta": True, "message": {"content": [second]}},
        ])
        path.write_bytes(path.read_text().replace("\\u4e4b", "之").replace("\n", "\r\n").encode())
        config = self.home / ".claude"
        turns = channel.view(config, self.session)["turns"]
        self.assertEqual([(t["prompt"], t["text"]) for t in turns], [("之前的文字", ""), ("", "两张")])
        self.assertNotIn("Zmlyc3QtaW1hZ2U=", json.dumps(turns))
        self.assertNotIn("example.invalid", json.dumps(turns))
        self.assertNotIn("images", turns[0])
        def load(key):
            return channel.read_message_image(config, self.session, key, 0, 64)
        refs = turns[1]["prompt_images"] + turns[1]["images"]
        self.assertEqual([load(ref)["data"] for ref in refs],
                         [item["source"]["data"] for item in [first, second, second, first]])
        with path.open("a") as f:
            f.write('{"type":"system"}\n')
        self.assertEqual(turns, channel.view(config, self.session)["turns"])
        path.write_bytes(path.read_bytes().replace(b"Zmlyc3QtaW1hZ2U=", b"c2Vjb25kLWltYWdl"))
        self.assertFalse(load(refs[0]), "a stale reference must not return a replacement image")

    def test_steps_show_the_pictures_their_tools_returned(self):
        def image(data):
            return {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": data}}

        def call(key, name, **args):
            return {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": key, "name": name, "input": args}]}}

        def result(key, content):
            return {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": key, "content": content}]}}

        first, second = image("Zmlyc3QtaW1hZ2U="), image("c2Vjb25kLWltYWdl")
        remote = {"type": "image", "source": {"type": "url", "url": "https://example.invalid/private"}}
        path = self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "截图看看"}},
            call("a", "mcp__computer__screenshot"),
            result("a", [{"type": "text", "text": "屏幕"}, first, remote, second]),
            call("b", "Read", file_path="/x.png"),
            result("b", [second] * 30),
            call("c", "Bash", command="ls"),
            result("c", "没有图片"),
            {"type": "assistant", "message": {"content": "看完了"}},
        ])
        config = self.home / ".claude"
        turn = channel.view(config, self.session)["turns"][0]
        shot, read, command = [item for item in turn["items"] if item["type"] == "tool"]

        def load(key):
            return channel.read_message_image(config, self.session, key, 0, 64).get("data")
        self.assertEqual([load(ref) for ref in shot["images"]], ["Zmlyc3QtaW1hZ2U=", "c2Vjb25kLWltYWdl"])
        self.assertEqual(len(read["images"]), channel.STEP_IMAGES_LIMIT)
        self.assertEqual(len(set(shot["images"] + read["images"])), 2 + channel.STEP_IMAGES_LIMIT)
        self.assertNotIn("images", command)
        self.assertNotIn("images", turn)
        self.assertNotIn("prompt_images", turn)
        self.assertNotIn("Zmlyc3QtaW1hZ2U=", json.dumps(turn))
        self.assertNotIn("example.invalid", json.dumps(turn))
        origin, position, _, digest = shot["images"][0].split(".")
        for place in ("0", "0-0", "0-2", "0-9", "0-1-0", "0-", "-1", "x"):
            self.assertIsNone(load(".".join((origin, position, place, digest))), place)
        path.write_bytes(path.read_bytes().replace(b"Zmlyc3QtaW1hZ2U=", b"c2Vjb25kLWltYWdl"))
        self.assertIsNone(load(shot["images"][0]), "a stale reference must not return a replacement image")

    def test_large_message_images_do_not_consume_the_history_text_budget(self):
        image = {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "QUJD" * (1100 << 10)}}
        path = self.history(self.session, self.project, [
            {"type": "user", "message": {"content": [image, {"type": "text", "text": "第一张"}]}},
            {"type": "assistant", "message": {"content": "回答"}},
            {"type": "user", "message": {"content": "再看一次"}},
        ])
        self.assertEqual(channel.history_summary(path, display=True), (self.project, "第一张"))
        view = channel.view(self.home / ".claude", self.session)
        self.assertLess(len(json.dumps(view)), 4096)
        self.assertFalse(view["history_truncated"])
        self.assertEqual([t["prompt"] for t in view["turns"]], ["第一张", "再看一次"])
        ref = view["turns"][0]["prompt_images"][0]
        piece = channel.read_message_image(self.home / ".claude", self.session, ref, 2, 5)
        self.assertEqual(piece["data"], "Q0FCQ0E=")
        self.assertEqual(piece["size"], 3 * (1100 << 10))

    def test_oversized_image_cannot_attach_a_reply_to_the_previous_prompt(self):
        self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "第一问"}},
            {"type": "assistant", "message": {"content": "原回复"}},
            {"type": "user", "message": {"content": [{"type": "image", "source": {"type": "base64", "data": "QUJD" * 400}}]}},
            {"type": "assistant", "message": {"content": "不能接在第一问后面"}},
            {"type": "user", "message": {"content": "最后一问"}},
            {"type": "assistant", "message": {"content": "新回复"}},
        ])
        with patch.object(channel, "HISTORY_ROW_LIMIT", 1024):
            view = channel.view(self.home / ".claude", self.session)
        self.assertEqual([(t["prompt"], t["text"]) for t in view["turns"]], [("第一问", "原回复"), ("最后一问", "新回复")])
        self.assertTrue(view["history_truncated"])

    def test_history_budget_keeps_complete_recent_turns_at_utf8_boundary(self):
        messages = []
        for prompt in ["first", "第二行\n\"测试\"🫖", "newest"]:
            messages += [
                {"type": "user", "message": {"content": prompt}},
                {"type": "assistant", "message": {"content": "回答\\路径\t途中"}},
            ]
        path = self.history(self.session, self.project, messages)
        config = self.home / ".claude"
        full = channel.view(config, self.session, path)
        self.assertFalse(full["history_truncated"])
        turns = full["turns"]
        self.assertEqual(len(turns), 3)
        # The steps have their own budget and take none of this one.
        self.assertTrue(all(turn["items"] for turn in turns))
        plain = [{key: value for key, value in turn.items() if key != "items"} for turn in turns[-2:]]
        recent = len(json.dumps(plain, ensure_ascii=False).encode("utf-8"))
        for limit, count in [(recent, 2), (recent - 1, 1), (1, 1)]:
            with self.subTest(limit=limit), patch.object(channel, "HISTORY_LIMIT", limit):
                result = channel.view(config, self.session, path)
                self.assertEqual(result["turns"], turns[-count:])
                self.assertTrue(result["history_truncated"])

    def test_history_pairs_tool_only_rows_and_keeps_task_notice(self):
        self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "run"}},
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "id": "tool-1", "name": "Bash", "input": {"description": "检查结果", "command": "private-command"}},
                {"type": "tool_use", "id": "tool-2", "name": "Read", "input": {"file_path": "result.md"}},
            ]}},
            {"type": "user", "message": {"content": [
                {"type": "tool_result", "tool_use_id": "tool-2", "content": "private-output"},
                {"type": "tool_result", "tool_use_id": "tool-1", "is_error": True},
            ]}},
            {"type": "user", "isMeta": True, "message": {"content": "<task-notification><summary>完成</summary></task-notification>"}},
        ])
        view = channel.view(channel.config_directory("default"), self.session)
        self.assertEqual(len(view["turns"]), 2)
        tools = view["turns"][0]["tools"]
        self.assertEqual([(t["name"], t["status"], t["detail"]) for t in tools],
                         [("Bash", "failed", "检查结果"), ("Read", "completed", "result.md")])
        self.assertTrue(view["turns"][1]["prompt"].startswith("<task-notification>"))
        self.assertNotIn("private-", json.dumps(view))

    def worked(self):
        patch = [{"oldStart": 3, "oldLines": 2, "newStart": 3, "newLines": 3, "lines": [" a", "-b", "+c", "+d"]}]
        return [
            {"type": "user", "timestamp": "2026-12-26T08:00:00.500Z", "message": {"content": "修一下"}},
            {"type": "assistant", "message": {"content": [{"type": "thinking", "thinking": "先看代码", "signature": "x"}]}},
            {"type": "assistant", "message": {"content": [{"type": "thinking", "thinking": "", "signature": "x"}]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "我先看看"}]}},
            {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": "e", "name": "Edit", "input": {"file_path": self.project + "/src/a.js", "old_string": "b", "new_string": "c\nd"}}]}},
            {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": "b", "name": "Bash", "input": {"command": "npm  test"}}]}},
            {"type": "user", "toolUseResult": {"filePath": self.project + "/src/a.js", "structuredPatch": patch}, "message": {"content": [{"type": "tool_result", "tool_use_id": "e", "content": "updated"}]}},
            {"type": "attachment", "attachment": {"type": "hook_additional_context", "content": [channel.NOTE_INTRODUCTION + "\n\n[消息 " + self.session + "]\n也看看 b.js"]}},
            {"type": "attachment", "attachment": {"type": "queued_command", "commandMode": "task-notification", "prompt": "internal"}},
            {"type": "user", "toolUseResult": {"stdout": "ok", "bashEditDiff": {"files": [{"filePath": self.project + "/lock", "hunks": patch, "created": False}]}},
             "message": {"content": [{"type": "tool_result", "tool_use_id": "b", "is_error": True, "content": [{"type": "text", "text": "1 failed"}]}]}},
            {"type": "assistant", "message": {"content": [{"type": "text", "text": "好了"}]}},
        ]

    def test_steps_keep_the_order_of_reasoning_answers_and_tools(self):
        self.history(self.session, self.project, self.worked())
        config = self.home / ".claude"
        turn, = channel.view(config, self.session)["turns"]
        items = turn["items"]
        self.assertEqual([(i["type"], i.get("text") or i["name"]) for i in items], [
            ("thinking", "先看代码"), ("text", "我先看看"), ("tool", "Edit"), ("tool", "Bash"), ("user", "也看看 b.js"), ("text", "好了")])
        edit, bash = items[2:4]
        self.assertEqual((edit["status"], edit["detail"], edit["changes"]), ("completed", "src/a.js", [{"path": "src/a.js", "added": 2, "removed": 1}]))
        self.assertEqual((bash["status"], bash["detail"], bash["changes"][0]["path"]), ("failed", "npm test", "lock"))
        self.assertEqual((turn["text"], turn["started_at"]), ("我先看看\n\n好了", 1798272000500))
        # Details are read one step at a time and only while the row is unchanged.
        detail = channel.read_step(config, self.session, edit["ref"])
        self.assertEqual(detail["patch"][0]["path"], "src/a.js")
        self.assertEqual(detail["patch"][0]["hunks"][0]["lines"], [" a", "-b", "+c", "+d"])
        self.assertNotIn("old_string", detail["input"])
        self.assertNotIn("output", detail)
        self.assertEqual((channel.read_step(config, self.session, bash["ref"])["input"], channel.read_step(config, self.session, bash["ref"])["output"]),
                         ({"command": "npm  test"}, "1 failed"))
        for wrong in (edit["ref"].replace("t.", "x."), edit["ref"][:-1] + ("0" if edit["ref"][-1] != "0" else "1"), "t.0.0.x", "", "t.-1.0.x-1"):
            self.assertEqual(channel.read_step(config, self.session, wrong), {}, wrong)

    def test_long_step_output_keeps_its_beginning_and_end(self):
        output = "begin\n" + "中" * 40000 + "\nlast error"
        self.history(self.session, self.project, [
            {"type": "user", "message": {"content": "run"}},
            {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": "b", "name": "Bash", "input": {"command": "x"}}]}},
            {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "b", "content": output}]}},
        ])
        item, = channel.view(self.home / ".claude", self.session)["turns"][0]["items"]
        detail = channel.read_step(self.home / ".claude", self.session, item["ref"])
        self.assertTrue(detail["truncated"])
        self.assertTrue(detail["output"].startswith("begin\n中") and detail["output"].endswith("中\nlast error"))
        self.assertLess(len(detail["output"].encode()), channel.STEP_TEXT_LIMIT + 16)

    def test_long_turn_keeps_its_newest_steps(self):
        rows = [{"type": "user", "message": {"content": "go"}}] + [
            {"type": "assistant", "message": {"content": [{"type": "text", "text": f"{index:04d}" + "x" * 996}]}} for index in range(400)]
        self.history(self.session, self.project, rows)
        turn, = channel.view(self.home / ".claude", self.session)["turns"]
        self.assertTrue(turn["items_dropped"])
        self.assertTrue(turn["items"][-1]["text"].startswith("0399"))
        self.assertLess(sum(len(item["text"]) for item in turn["items"]), channel.STEPS_LIMIT + 1)
        self.assertGreater(len(turn["items"]), 150)

    def test_reader_continues_where_it_stopped_even_inside_a_character(self):
        path = self.history(self.session, self.project, self.worked())
        path.write_text("".join(json.dumps(json.loads(line), ensure_ascii=False) + "\n" for line in path.read_text().splitlines()), encoding="utf-8")
        data, whole = path.read_bytes(), channel.Transcript(path).advance().turns
        for cut in (len(data) // 3, data.index("好了".encode()) + 1, len(data) - 1):
            path.write_bytes(data[:cut])
            reader = channel.Transcript(path).advance(follow=True)
            self.assertTrue(reader.continues())
            with path.open("ab") as stream:
                stream.write(data[cut:])
            self.assertTrue(reader.continues())
            self.assertEqual(reader.advance(follow=True).turns, whole, cut)
        path.write_bytes(data.replace("好了".encode(), "变了".encode()))
        self.assertFalse(reader.continues(), "a rewritten conversation must be read again")

    def test_view_delta_repeats_only_the_changed_steps(self):
        path = self.history(self.session, self.project, self.worked())
        config = self.home / ".claude"
        reader = channel.Transcript(path)
        first = channel.view(config, self.session, reader=reader.advance(follow=True))
        full = channel.view_delta(None, first)
        self.assertEqual((full["turns"][0]["items_from"], len(full["turns"][0]["items"])), (0, 6))
        again = channel.view(config, self.session, reader=reader.advance(follow=True))
        self.assertIsNone(channel.view_delta(first, again))
        with path.open("a") as stream:
            for row in ({"type": "assistant", "message": {"content": "还有一点"}}, {"type": "user", "message": {"content": "继续"}}):
                stream.write(json.dumps({"uuid": str(uuid.uuid4()), **row}) + "\n")
        delta = channel.view_delta(again, channel.view(config, self.session, reader=reader.advance(follow=True)))
        self.assertEqual([(t["prompt"], t["items_from"], [i["text"] for i in t["items"]]) for t in delta["turns"]], [("修一下", 6, ["还有一点"]), ("继续", 0, [])])
        self.assertEqual(delta["order"], [t["id"] for t in delta["turns"]])

    def test_an_interrupted_turn_is_stopped_and_adds_no_message(self):
        marker = {"type": "user", "interruptedMessageId": "m", "message": {"content": [{"type": "text", "text": "[Request interrupted by user for tool use]"}]}}
        self.history(self.session, self.project, [*self.worked()[:4], marker])
        turn, = channel.view(self.home / ".claude", self.session)["turns"]
        self.assertEqual((turn["prompt"], turn["status"]), ("修一下", "stopped"))
        self.history(self.session, self.project, [*self.worked()[:4], marker, {"type": "user", "message": {"content": "继续"}}])
        turns = channel.view(self.home / ".claude", self.session)["turns"]
        self.assertEqual([(t["prompt"], t["status"]) for t in turns], [("修一下", "stopped"), ("继续", "completed")])

    def test_view_shows_live_text_and_waiting_messages_in_order(self):
        self.history(self.session, self.project, self.worked()[:4])
        note = str(uuid.uuid4())
        with channel.state_file(str(uuid.uuid4())) as state:
            state.update(cli_id=self.session, config=str(self.home / ".claude"), workspace=self.project, pid=os.getpid(), busy=True,
                         display={"id": "m", "text": "正在写"}, notes=[{"id": note, "text": "别提交"}])
        turn, = channel.view(self.home / ".claude", self.session)["turns"]
        self.assertEqual(turn["status"], "running")
        self.assertEqual([(i["type"], i["text"]) for i in turn["items"]], [("thinking", "先看代码"), ("text", "我先看看"), ("text", "正在写"), ("user", "别提交")])
        self.assertTrue(turn["items"][-1]["waiting"])

    def test_follow_streams_changes_until_the_host_hangs_up(self):
        path = self.history(self.session, self.project, self.worked()[:3])
        process = subprocess.Popen([sys.executable, "-I", str(source), "follow", "-"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, env=self.env)
        self.addCleanup(lambda: (process.kill(), process.wait(), process.stdout.close()))
        process.stdin.write(json.dumps({"cli_id": self.session, "config": str(self.home / ".claude")}) + "\n")
        process.stdin.flush()
        first = json.loads(process.stdout.readline())
        self.assertEqual(len(first["turns"][0]["items"]), 1)
        written = time.monotonic()
        with path.open("a") as stream:
            stream.write(json.dumps({"uuid": str(uuid.uuid4()), "type": "assistant", "message": {"content": "新的一段"}}) + "\n")
        delta = json.loads(process.stdout.readline())
        self.assertLess(time.monotonic() - written, 1)
        self.assertEqual((delta["turns"][0]["items_from"], delta["turns"][0]["items"]), (1, [{"type": "text", "text": "新的一段"}]))
        process.stdin.close()
        self.assertEqual(process.wait(timeout=5), 0)

    def test_desktop_session_reports_its_work_without_being_taken_over(self):
        self.history(self.session, self.project, [{**row, "entrypoint": "claude-desktop"} for row in self.worked()])
        config = self.home / ".claude"
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        channel.save(config / "sessions" / f"{child.pid}.json", {"pid": child.pid, "sessionId": self.session, "entrypoint": "claude-desktop", "status": "busy"})
        reader = channel.Transcript(channel.session_transcript(config, self.session)).advance(follow=True)
        with patch.object(channel.subprocess, "run", side_effect=AssertionError("following must not start a process")):
            view = channel.view(config, self.session, reader=reader)
        self.assertEqual((view["claude_desktop"], view["external_busy"], view["external_running"], view["can_send"], view["origin"]), (True, True, True, False, "desktop"))
        self.assertIsNone(child.poll())

    def test_launch_asks_for_reasoning_unless_the_user_decided(self):
        for chosen, expected in ((None, True), (False, None), (True, None)):
            connection = str(uuid.uuid4())
            channel.save(self.home / ".claude/settings.json", {} if chosen is None else {"showThinkingSummaries": chosen})
            with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe"):
                channel.launch({"id": connection, "prefix": ["claude"]})
            self.assertEqual(json.loads((self.root / connection / "settings.json").read_text()).get("showThinkingSummaries"), expected)

    def test_launch_applies_only_known_options(self):
        def arguments(options, **request):
            with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe") as started:
                channel.launch({"id": str(uuid.uuid4()), "prefix": ["claude"], "options": options, **request})
            return started.call_args.args[1]
        args = arguments({"model": "opus", "effort": "high", "permission_mode": "plan"})
        self.assertEqual([args[args.index(name) + 1] for name in ("--model", "--effort", "--permission-mode")], ["opus", "high", "plan"])
        args = arguments({"model": "--dangerously-skip-permissions", "effort": "x", "permission_mode": "bypassPermissions"})
        self.assertFalse({"--model", "--effort", "--permission-mode", "--dangerously-skip-permissions"} & set(args))

    def test_pictures_are_read_only_from_their_session_folder(self):
        config, name = self.home / ".claude", "a" * 32 + ".png"
        image = b"\x89PNG" + bytes(range(256)) * 4
        stored = channel.store_attachment({"cli_id": self.session, "name": name, "data": base64.b64encode(image).decode()})["path"]
        self.assertEqual(stat.S_IMODE(os.stat(stored).st_mode), 0o600)
        tag = f'\n\n<attached_image path="{stored}" />'
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "看这个" + tag}},
            {"type": "assistant", "effort": "high", "message": {"model": "claude-opus-5-6", "content": [{"type": "text", "text": "ok"}]}},
            {"type": "permission-mode", "permissionMode": "plan"}])
        view = channel.view(config, self.session)
        reference = "a." + self.session + "." + name
        self.assertEqual((view["turns"][0]["prompt"], view["turns"][0]["prompt_images"], view["title"]), ("看这个", [reference], "看这个"))
        self.assertEqual((view["model"], view["effort"], view["permission_mode"]), ("claude-opus-5-6", "high", "plan"))
        parts = [channel.read_message_image(config, self.session, reference, offset, 700) for offset in (0, 700)]
        self.assertEqual(b"".join(base64.b64decode(part["data"]) for part in parts), image)
        for bad in ("a." + self.session + ".../../state.json", "a.x." + name, "a." + self.session + "." + "b" * 32 + ".png", "a."):
            self.assertEqual(channel.read_message_image(config, self.session, bad, 0, 10), {}, bad)
        with self.assertRaises(ValueError):
            channel.store_attachment({"cli_id": self.session, "name": "../x.png", "data": ""})
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel.os, "execvpe"):
            channel.launch({"id": (connection := str(uuid.uuid4())), "session_id": self.session, "prefix": ["claude"]})
        rules = json.loads((self.root / connection / "settings.json").read_text())["permissions"]
        self.assertEqual(rules, {"allow": ["Read(/" + str(Path(stored).parent) + "/**)"]})

    def test_files_keep_their_name_and_stay_in_their_session_folder(self):
        config, folder = self.home / ".claude", "c" * 32
        def store(name):
            return channel.store_attachment({"cli_id": self.session, "name": name, "data": base64.b64encode(b"text").decode()})["path"]
        stored = store(folder + "/报告 1.pdf")
        self.assertTrue(stored.endswith("/cli-attachments/" + self.session + "/" + folder + "/报告 1.pdf"))
        self.assertEqual((Path(stored).read_bytes(), stat.S_IMODE(os.stat(stored).st_mode), stat.S_IMODE(os.stat(Path(stored).parent).st_mode)), (b"text", 0o600, 0o700))
        for bad in ("x.pdf", folder + "/../x.pdf", folder + "/a/b.pdf", folder + "/", folder + "/..", folder + "/.bashrc", folder + '/a".pdf', folder + "/a\n.pdf", "C" * 32 + "/x.pdf"):
            with self.assertRaises(ValueError, msg=bad):
                store(bad)
        picture = channel.store_attachment({"cli_id": self.session, "name": "a" * 32 + ".png", "data": ""})["path"]
        chat = "c4a7c4a7-0000-4000-8000-000000000000"
        kept, unsent = [channel.store_attachment({"cli_id": chat, "name": number * 32 + "/a.txt", "data": "", "temporary": True})["path"] for number in "de"]
        os.utime(Path(unsent).parent, (0, 0))
        channel.store_attachment({"cli_id": chat, "name": "f" * 32 + ".png", "data": "", "temporary": True})
        self.assertEqual((Path(kept).exists(), Path(unsent).exists(), Path(stored).exists()), (True, False, True))
        dropped = "/run/desktop-session/uploads/%s/%s/" % (uuid.uuid4(), uuid.uuid4())
        self.history(self.session, self.project, [
            {"type": "user", "message": {"content": f'看这两个\n\n<attached_file path="{stored}" />\n\n<attached_image path="{picture}" />'}},
            {"type": "user", "message": {"content": f'@"{dropped}a b.txt" @{dropped}c.zip\n比较一下 @/not/dropped.txt'}},
            {"type": "user", "message": {"content": "@/etc/hosts 是什么"}}])
        first, second, third = channel.view(config, self.session)["turns"]
        self.assertEqual((first["prompt"], first["prompt_files"], len(first["prompt_images"])), ("看这两个", ["报告 1.pdf"], 1))
        self.assertEqual((second["prompt"], second["prompt_files"]), ("比较一下 @/not/dropped.txt", ["a b.txt", "c.zip"]))
        self.assertEqual(third["prompt"], "@/etc/hosts 是什么")
        self.assertNotIn("prompt_files", third)

    def test_desktop_drop_shows_only_the_current_sessions_clean_picture(self):
        config, upload = self.home / ".claude", str(uuid.uuid4())
        dropped = f"/run/desktop-session/uploads/{upload}/{uuid.uuid4()}/image-1.png"
        alias = hashlib.sha256(f"{config}\0{upload}\0image-1.png".encode()).hexdigest()[:32] + ".png"
        channel.store_attachment({"cli_id": self.session, "name": alias, "data": "UE5H"})
        reference = f"a.{self.session}.{alias}"
        self.history(self.session, self.project, [
            {"type": "user", "message": {"content": f'@"{dropped}" caption'}},
            {"type": "attachment", "attachment": {"type": "queued_command", "commandMode": "prompt", "prompt": f"@{dropped} next"}},
        ])
        turn, = channel.view(config, self.session)["turns"]
        self.assertEqual((turn["prompt"], turn["prompt_images"]), ("caption", [reference]))
        self.assertNotIn("prompt_files", turn)
        item, = turn["items"]
        self.assertEqual((item["text"], item["images"]), ("next", [reference]))
        self.assertEqual(channel.read_message_image(config, self.session, reference, 0, 3)["data"], "UE5H")
        self.assertEqual(channel.read_message_image(config, str(uuid.uuid4()), reference, 0, 3), {})
        for path, account, session in ((dropped, config, str(uuid.uuid4())), (dropped, config.parent, self.session),
                                       (dropped.replace(upload, str(uuid.uuid4())), config, self.session),
                                       (dropped.replace("/run/", "/other/"), config, self.session)):
            self.assertEqual(channel.take_attachments("@" + path, account, session), ("", [], ["image-1.png"]))

    def test_messages_sent_in_desktop_wait_and_then_join_the_turn(self):
        def image(data):
            return {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": data}}
        config = self.home / ".claude"
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        def register(status):
            channel.save(config / "sessions" / f"{child.pid}.json", {"pid": child.pid, "sessionId": self.session, "entrypoint": "claude-desktop", "status": status, "startedAt": 1_000_000_000_000})
        register("busy")
        def view():
            return channel.view(config, self.session, reader=channel.Transcript(path).advance(follow=True))
        path = self.history(self.session, self.project, [{"type": "user", "timestamp": "2026-12-27T10:00:00.000Z", "message": {"content": "开始"}}])
        def append(*rows):
            with path.open("a") as stream:
                stream.writelines(json.dumps({"timestamp": "2026-12-27T10:00:01.000Z", **row}) + "\n" for row in rows)
        def queue(operation, **values):
            return {"type": "queue-operation", "operation": operation, **values}
        def waiting():
            turn = view()["turns"][-1]
            self.assertEqual(turn["status"], "running")
            return [(item["text"], item.get("waiting", False)) for item in turn.get("items", [])]
        append(queue("enqueue", content="先别提交"), queue("enqueue", content="<task-notification>x</task-notification>"), queue("enqueue"))
        self.assertEqual(waiting(), [("先别提交", True), ("", True)])
        append(queue("remove", content="先别提交", reason="absorbed_mid_turn"),
               {"uuid": str(uuid.uuid4()), "type": "attachment", "attachment": {"type": "queued_command", "commandMode": "prompt", "prompt": "先别提交"}},
               queue("remove", content="看图", reason="absorbed_mid_turn"),
               {"uuid": str(uuid.uuid4()), "type": "attachment", "attachment": {"type": "queued_command", "commandMode": "prompt", "prompt": [image("Zmlyc3QtaW1hZ2U="), {"type": "text", "text": "看图"}]}})
        self.assertEqual(waiting(), [("先别提交", False), ("看图", False)])
        reference, = view()["turns"][-1]["items"][-1]["images"]
        self.assertEqual(channel.read_message_image(config, self.session, reference, 0, 64)["data"], "Zmlyc3QtaW1hZ2U=")
        # The turn ends, the next message starts another one.
        append(queue("dequeue"), queue("enqueue", content="下一件"), queue("dequeue"), {"uuid": str(uuid.uuid4()), "type": "user", "message": {"content": "下一件"}})
        self.assertEqual(waiting(), [])
        self.assertEqual([turn["status"] for turn in view()["turns"]], ["completed", "running"])
        # What an earlier process left behind does not wait for this one.
        append(queue("enqueue", content="旧的"))
        channel.save(config / "sessions" / f"{child.pid}.json", {"pid": child.pid, "sessionId": self.session, "entrypoint": "claude-desktop", "status": "waiting", "startedAt": 4_000_000_000_000})
        shown = view()
        self.assertEqual((shown["external_busy"], shown["external_waiting"], shown["active"], shown["awaiting_approval"], shown["turns"][-1].get("items", [])), (False, True, True, True, []))
        register("idle")
        shown = view()
        self.assertEqual((shown["active"], shown["turns"][-1]["status"]), (False, "completed"))

    def test_an_ended_terminal_does_not_speak_for_the_session_desktop_continues(self):
        config, child = self.home / ".claude", subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(lambda: (child.kill(), child.wait()))
        with channel.state_file(str(uuid.uuid4())) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project, pid=2 ** 22 + 1, closed=True, stopped=True, busy=True, updated_at=1000,
                         display={"id": "m", "text": "旧的回复"}, sent=[{"id": str(uuid.uuid4()), "text": "没送到"}])
        self.history(self.session, self.project, [{"type": "user", "timestamp": "2026-12-27T10:00:00.000Z", "message": {"content": "在 Desktop 里问"}}])
        channel.save(config / "sessions" / f"{child.pid}.json", {"pid": child.pid, "sessionId": self.session, "entrypoint": "claude-desktop", "status": "busy"})
        with patch.object(channel, "observed_status", return_value="running"):
            turn, = channel.view(config, self.session)["turns"]
        self.assertEqual((turn["prompt"], turn["status"], turn.get("items", [])), ("在 Desktop 里问", "running", []))

    def test_a_terminal_stuck_at_its_start_leaves_the_session_to_desktop(self):
        config = self.home / ".claude"
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "继续"}}])
        children = [subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"]) for _ in range(2)]
        for child in children:
            self.addCleanup(lambda child=child: (child.kill(), child.wait()))
        terminal, desktop = children
        connection = str(uuid.uuid4())
        with channel.state_file(connection) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project, pid=terminal.pid, pid_birth=channel.process_birth(terminal.pid), channel_pid=None, updated_at=time.time())
        def row(child, entrypoint, status):
            channel.save(config / "sessions" / f"{child.pid}.json", {"pid": child.pid, "sessionId": self.session, "entrypoint": entrypoint, "status": status, "startedAt": 1})
        def view():
            return channel.view(config, self.session, reader=channel.Transcript(channel.session_transcript(config, self.session)).advance(follow=True))
        def listed():
            rows = [json.loads(path.read_text()) for path in (config / "sessions").glob("*.json")]
            with patch.object(channel, "running_sessions", return_value=rows):
                item, = channel.discover({"accounts": ["default"], "workspaces": {self.project: self.project}, "fresh": True})
            return item
        # Alone, the terminal owns its session while it starts.
        self.assertEqual((view()["connection"], view()["claude_desktop"], view()["external_running"]), (connection, False, False))
        row(terminal, "cli", "idle")
        row(desktop, "claude-desktop", "busy")
        shown, item = view(), listed()
        self.assertEqual((shown["connection"], shown["claude_desktop"], shown["external_busy"], shown["turns"][-1]["status"]), ("", True, True, "running"))
        self.assertEqual((item["connection"], item["claude_desktop"], item["external_running"], item["active"]), ("", True, True, True))
        # With its channel the terminal takes messages itself.
        with channel.state_file(connection) as state:
            state["channel_pid"] = os.getpid()
        self.assertEqual((view()["connection"], view()["can_send"], view()["external_running"], listed()["external_running"]), (connection, True, False, False))

    def test_view_token_follows_the_work_of_a_session_in_desktop(self):
        config = self.home / ".claude"
        self.history(self.session, self.project, [{"type": "user", "message": {"content": "继续"}}])
        tokens = []
        for status in ("busy", "waiting", "idle"):
            channel.save(config / "sessions/1.json", {"pid": os.getpid(), "sessionId": self.session, "entrypoint": "claude-desktop", "status": status})
            with patch.object(channel, "observed_status", return_value="running"):
                tokens.append(channel.view_token(config, self.session)[0])
        self.assertEqual(len(set(tokens)), 3)

    def test_release_stops_only_an_idle_session(self):
        config, connection = str(self.home / ".claude"), str(uuid.uuid4())
        row = {"sessionId": self.session, "pid": 4321, "cwd": self.project, "status": "idle", "kind": "interactive"}
        request = {"cli_id": self.session, "config": config}
        def attempt(state, rows, status="running", alive=(False,)):
            state = {"cli_id": self.session, "config": config, "pid": 4321, "workspace": self.project, **state}
            channel.save(self.root / connection / "state.json", state)
            with patch.object(channel, "active_sessions", return_value=rows), patch.object(channel, "terminal_status", return_value=status), \
                    patch.object(channel, "any_paused", return_value=False), patch.object(channel, "process_fingerprint", return_value="same"), \
                    patch.object(channel, "connection_for", return_value=(connection, state)), \
                    patch.object(channel, "live", side_effect=alive), patch.object(channel, "terminate_cli") as stop:
                try:
                    return channel.release_session(request), stop.call_count
                except ValueError as error:
                    return str(error), stop.call_count
        self.assertEqual(attempt({}, [row]), ({"stopped": True}, 1))
        self.assertEqual(channel.read_json(self.root / connection / "state.json")["account_switch"], "options")
        self.assertEqual(attempt({}, [], status="exited"), ({"stopped": False}, 0))
        for state, rows in (({"busy": True}, [row]), ({"approvals": [{"id": "x"}]}, [row]), ({"notes": [{"id": "x"}]}, [row]),
                            ({}, [{**row, "status": "busy"}]), ({}, [{**row, "pid": 99}]), ({}, [])):
            message, stopped = attempt(state, rows)
            self.assertEqual((message, stopped), ("请等这一轮结束后再切换", 0))
            self.assertNotIn("account_switch", channel.read_json(self.root / connection / "state.json"))
        self.assertIn("其他窗口", attempt({}, [row], status="exited")[0])

    def test_concurrent_send_and_stale_approval(self):
        with channel.state_file(self.session) as state:
            state.update(cli_id=self.session, config=str(channel.config_directory("default")), workspace=self.project, pid=os.getpid())
        process = subprocess.Popen([sys.executable, "-I", str(source), "serve", self.session],
                                   env=self.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        def stop():
            process.stdin.close()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            process.stdout.close()
            process.stderr.close()
        self.addCleanup(stop)
        def event(message):
            process.stdin.write(json.dumps({"jsonrpc": "2.0", **message}) + "\n")
            process.stdin.flush()
        event({"id": 1, "method": "initialize", "params": {"protocolVersion": "2024-11-05"}})
        handshake = json.loads(process.stdout.readline())["result"]
        self.assertIn("claude/channel/permission", handshake["capabilities"]["experimental"])
        self.assertNotIn("cage", json.dumps(handshake).lower())
        self.assertNotIn("guest", json.dumps(handshake).lower())
        event({"method": "notifications/initialized"})
        def rpc(**fields):
            result = subprocess.run([sys.executable, "-I", str(source), "rpc", "-"], env=self.env, text=True,
                                    input=json.dumps({"cli_id": self.session, "connection": self.session, **fields}), capture_output=True, check=True)
            return json.loads(result.stdout)
        request = str(uuid.uuid4())
        with concurrent.futures.ThreadPoolExecutor(2) as workers:
            replies = list(workers.map(lambda _: rpc(action="send", request_id=request, text="once"), range(2)))
        self.assertEqual(replies, [{"ok": True}, {"ok": True}])
        sent = json.loads(process.stdout.readline())
        self.assertEqual(sent["params"]["meta"]["request_id"], request)
        self.assertFalse(select.select([process.stdout], [], [], 0.1)[0])
        self.assertIn("error", rpc(action="send", request_id=request, text="changed"))
        event({"method": "notifications/claude/channel/permission_request", "params": {
            "request_id": "abcde", "tool_name": "Bash", "input_preview": '{"command":"echo test"}'}})
        path = self.root / self.session / "state.json"
        deadline = time.monotonic() + 3
        while time.monotonic() < deadline and not channel.read_json(path).get("approvals"):
            time.sleep(0.01)
        approval = channel.read_json(path)["approvals"][0]
        self.assertIn("error", rpc(action="approve", approval_id=str(uuid.uuid4()), allow=True))
        self.assertEqual(rpc(action="approve", approval_id=approval["id"], allow=False), {"ok": True})
        self.assertEqual(json.loads(process.stdout.readline())["params"], {"request_id": "abcde", "behavior": "deny"})
        self.assertIn("error", rpc(action="approve", approval_id=approval["id"], allow=True))
        with channel.state_file(self.session) as state:
            state["resume_task"] = True
        self.assertEqual(rpc(action="resume"), {"ok":True})
        self.assertEqual(rpc(action="resume"), {"ok":True})
        resumed = json.loads(process.stdout.readline())
        self.assertEqual(resumed["params"]["meta"], {"resume":"true"})
        self.assertFalse(select.select([process.stdout], [], [], 0.1)[0], "resume was injected twice")

    def test_launch_preserves_status_line_padding_and_utf8_state(self):
        utf8_path = self.root / "utf8.json"
        channel.save(utf8_path, {"title": "中文会话🚀"})
        self.assertEqual(channel.read_json(utf8_path)["title"], "中文会话🚀")
        fake_account = self.home / "claude-account"
        fake_account.write_text(
            "def profile(name): return name\n"
            "def has_status_line(base): return False\n"
            "def status_line(command): return {'type': 'command', 'command': command, 'padding': 2}\n",
            encoding="utf-8",
        )
        connection = str(uuid.uuid4())
        account_id = "1" * 24
        with patch.object(channel, "migrate_cage_policy"), patch.object(channel, "active_session", return_value=False), \
                patch.object(channel.os, "execvpe") as execute:
            channel.launch({"id": connection, "session_id": self.session,
                            "prefix": ["env", "ACCOUNT_SUBJECT=" + "a" * 64, str(fake_account), "run", account_id]})
        self.assertTrue(execute.called)
        settings = channel.read_json(self.root / connection / "settings.json")
        self.assertEqual(settings["statusLine"]["padding"], 2)

    def test_clear_reuses_terminal_without_resuming_previous_account_history(self):
        connection, fresh = str(uuid.uuid4()), str(uuid.uuid4())
        config = self.home / ".claude"
        old = self.history(self.session, self.project, [{"type": "user", "message": {"content": "original task"}}])
        original = old.read_bytes()
        frozen = self.root.parent / "cli-account-switches" / connection / "history.jsonl"
        frozen.parent.mkdir(parents=True)
        frozen.write_bytes(original)
        with channel.state_file(connection) as state:
            state.update(cli_id=self.session, config=str(config), workspace=self.project,
                         channel_pid=os.getpid(), pid=os.getpid(), account_resume=True,
                         resume_task=True, resume_transcript=str(frozen))
        def fire(event, session_id, **extra):
            payload = {"hook_event_name": event, "session_id": session_id, "cwd": self.project, **extra}
            with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
                channel.hook(connection)
        fire("SessionStart", self.session, source="compact")
        prior = channel.view(config, self.session)
        self.assertTrue(prior["resume_pending"])
        self.assertEqual(prior["turns"][0]["prompt"], "original task")
        fire("StopFailure", self.session, error="rate_limit")
        fire("SessionEnd", self.session, reason="clear")
        fire("SessionStart", fresh, source="clear")
        view = channel.view(config, fresh)
        self.assertEqual(view["connection"], connection)
        self.assertTrue(view["running"])
        self.assertEqual(view["turns"], [])
        self.assertEqual(view["account_failure"], "")
        self.assertFalse(view["resume_pending"])
        self.assertTrue(view["can_send"])
        self.assertEqual(frozen.read_bytes(), original)
        self.assertEqual(old.read_bytes(), original)
        self.assertEqual(channel.view(config, self.session)["turns"][0]["prompt"], "original task")
        # A delayed end notification for the old session cannot take the PTY back.
        fire("UserPromptSubmit", fresh)
        fire("SessionEnd", self.session, reason="clear")
        self.assertTrue(channel.view(config, fresh)["active"])

    def test_turn_completion_state_deduplicates_and_suppresses_failures(self):
        connection = str(uuid.uuid4())
        state_path = self.root / connection / "state.json"
        def fire(event_name, **extra):
            payload = {"hook_event_name": event_name, "session_id": self.session, "cwd": self.project, **extra}
            with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
                channel.hook(connection)

        # Stray Stop before any prompt does not advance turn_done.
        fire("Stop")
        self.assertIsNone(channel.read_json(state_path).get("turn_done"))

        # Turn 1 completes normally; duplicate Stop keeps turn_done at 1.
        fire("UserPromptSubmit")
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 1)
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 1)

        # Turn 2 ends with StopFailure; subsequent Stop must not advance turn_done.
        fire("UserPromptSubmit")
        fire("StopFailure", error="rate_limit")
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 1)

        # Turn 3 canceled via stopped flag; Stop must not advance turn_done.
        fire("UserPromptSubmit")
        with channel.state_file(connection) as state:
            state["stopped"] = True
            state["busy"] = False
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 1)

        # Turn 4 ends via SessionEnd; no completion advance.
        fire("UserPromptSubmit")
        fire("SessionEnd")
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 1)

        # Turn 5 completes normally (continuous second completed turn).
        fire("UserPromptSubmit")
        fire("Stop")
        self.assertEqual(channel.read_json(state_path).get("turn_done"), 2)

    def test_late_stop_does_not_release_a_newer_send(self):
        connection = str(uuid.uuid4())
        state_path = self.root / connection / "state.json"
        transcript = self.home / "transcript.jsonl"
        transcript.write_text(json.dumps({"type": "user", "message": {"content": "earlier"}}) + "\n")
        def fire(event_name):
            payload = {"hook_event_name": event_name, "session_id": self.session, "cwd": self.project, "transcript_path": str(transcript)}
            with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
                channel.hook(connection)

        fire("UserPromptSubmit")
        # The phone stops the turn, then a new send is admitted before the
        # cancelled turn's Stop hook arrives.
        with channel.state_file(connection) as state:
            state.update(stopped=True, busy=False)
        request_id = str(uuid.uuid4())
        with channel.state_file(connection) as state:
            state.pop("stopped", None)
            state["pending_send"] = request_id
        fire("Stop")
        state = channel.read_json(state_path)
        self.assertEqual(state.get("pending_send"), request_id, "late Stop released the newer send")
        self.assertIsNone(state.get("turn_done"), "late Stop counted as a completed reply")
        # Once Claude has taken the message, its own Stop completes the turn.
        with transcript.open("a") as stream:
            stream.write(json.dumps({"type": "user", "isMeta": True, "message": {"content": f'<channel source="cage" request_id="{request_id}">\nhi\n</channel>'}}) + "\n")
        fire("Stop")
        state = channel.read_json(state_path)
        self.assertIsNone(state.get("pending_send"))
        self.assertEqual(state.get("turn_done"), 1)
        # A missing transcript never releases a send.
        with channel.state_file(connection) as state:
            state["pending_send"] = str(uuid.uuid4())
        transcript.unlink()
        fire("Stop")
        self.assertIsNotNone(channel.read_json(state_path).get("pending_send"))

    def watcher(self, request):
        source = Path(__file__).with_name("cli_events_watch.py")
        helper = Path(__file__).with_name("cli_channel.py").read_text(encoding="utf-8")
        # Mirror the host: the watcher reuses cli_channel.py's ROOT line.
        root = next(line for line in helper.split("\n") if line.startswith("ROOT = "))
        shared = helper.split("# --- shared with the watcher\n", 1)[1].split("# --- end shared\n", 1)[0]
        script = self.home / "watch.py"
        script.write_text("import os\nfrom pathlib import Path\n_controller_context = dict(os.environ)\n" + root + "\nimport json\n" + shared + source.read_text(encoding="utf-8"))
        # select() sees only the OS pipe. A text wrapper can read ahead
        # and hide the final event from the next readiness check.
        watcher = subprocess.Popen(
            [sys.executable, "-I", str(script), json.dumps(request)],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, bufsize=0, env=self.env,
        )
        self.addCleanup(lambda: (watcher.kill(), watcher.wait(timeout=5), watcher.stdout.close(), watcher.stderr.close()))
        return watcher

    def read_event(self, watcher, timeout=5):
        ready = select.select([watcher.stdout], [], [], timeout)[0]
        self.assertTrue(ready, "watcher produced no event")
        return json.loads(watcher.stdout.readline())

    def test_watch_streams_fresh_events_for_active_connections(self):
        for inotify in (True, False):
            with self.subTest(inotify=inotify):
                stale, active, old, late = (str(uuid.uuid4()) for _ in range(4))
                now = time.time()
                channel.save(self.root / stale / "state.json", {"cli_id": self.session, "turn_done": 3, "updated_at": now})
                channel.save(self.root / active / "state.json", {"cli_id": self.session, "turn_done": 1, "updated_at": now})
                # A completion from before the stream started is a backlog.
                channel.save(self.root / old / "state.json", {"cli_id": self.session, "turn_done": 4, "updated_at": now - 600,
                                                             "approvals": [{"id": "a-old"}]})
                watcher = self.watcher({"connections": [active, old, late], "heartbeat": 30, "inotify": inotify})
                # The first event also waits for the guest Python interpreter to start.
                first = self.read_event(watcher, timeout=15)
                self.assertEqual(first["id"], f"{active}:turn:1")
                self.assertEqual(first["event"], "turn_completed")
                channel.save(self.root / active / "state.json", {"cli_id": self.session, "turn_done": 2, "updated_at": time.time()})
                self.assertEqual(self.read_event(watcher)["id"], f"{active}:turn:2")
                # Inactive connections are never read.
                channel.save(self.root / stale / "state.json", {"cli_id": self.session, "turn_done": 4, "updated_at": time.time()})
                channel.save(self.root / old / "state.json", {"cli_id": self.session, "turn_done": 5, "updated_at": time.time()})
                self.assertEqual(self.read_event(watcher)["id"], f"{old}:turn:5")
                # A connection whose directory appears after the watcher started.
                channel.save(self.root / late / "state.json", {"cli_id": self.session, "approvals": [{"id": "a1"}], "updated_at": time.time()})
                event = self.read_event(watcher)
                self.assertEqual((event["id"], event["event"]), (f"{late}:approval:a1", "approval_requested"))
                self.assertFalse(select.select([watcher.stdout], [], [], 0.3)[0], "unexpected extra event")

    def fire_hook(self, connection, **payload):
        payload.setdefault("session_id", self.session)
        with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
            channel.hook(connection)
        return channel.read_json(self.root / connection / "state.json")

    def test_tool_hooks_record_only_safe_activity_for_the_companion(self):
        connection = str(uuid.uuid4())
        state = self.fire_hook(connection, hook_event_name="PreToolUse", tool_name="Edit", tool_use_id="t1",
                               tool_input={"file_path": "/home/u/project/src/Secret Plan.cs", "old_string": "password=hunter2", "new_string": "x"})
        self.assertEqual(state["tool"]["name"], "Edit")
        self.assertEqual((state["tool"]["detail"], state["tool"]["phase"], state["tool"]["id"]), ("Secret Plan.cs", "running", "t1"))
        self.assertNotIn("hunter2", json.dumps(state))
        first = state["activity_seq"]
        state = self.fire_hook(connection, hook_event_name="PreToolUse", tool_name="Bash", tool_use_id="t2",
                               tool_input={"command": "curl -H 'Authorization: Bearer abc' x", "description": "Run   unit tests"})
        self.assertEqual(state["tool"]["detail"], "Run unit tests")
        self.assertNotIn("Bearer", json.dumps(state))
        self.assertGreater(state["activity_seq"], first)
        state = self.fire_hook(connection, hook_event_name="PreToolUse", tool_name="WebFetch", tool_use_id="t3",
                               tool_input={"url": "https://user:pw@docs.example.com:443/a?token=1", "prompt": "summarize"})
        self.assertEqual(state["tool"]["detail"], "docs.example.com")
        state = self.fire_hook(connection, hook_event_name="PreToolUse", tool_name="Grep", tool_use_id="t4", tool_input={"pattern": "api_key"})
        self.assertEqual(state["tool"]["detail"], "")
        state = self.fire_hook(connection, hook_event_name="PostToolUseFailure", tool_name="Grep", tool_use_id="t4", tool_input={})
        self.assertEqual(state["tool"]["phase"], "failed")
        state = self.fire_hook(connection, hook_event_name="Stop", transcript_path=str(self.home / "missing.jsonl"))
        self.assertNotIn("tool", state)

    def test_prompt_submit_confirms_the_pending_companion_message(self):
        connection = str(uuid.uuid4())
        with channel.state_file(connection) as state:
            state["pending_send"] = "req-1"
        state = self.fire_hook(connection, hook_event_name="UserPromptSubmit")
        self.assertEqual(state["delivered_request"], "req-1")
        self.assertEqual(state["prompt_seq"], 1)
        self.assertNotIn("pending_send", state)

    def test_watch_streams_activity_only_when_asked(self):
        connection = str(uuid.uuid4())
        channel.save(self.root / connection / "state.json", {"cli_id": self.session, "busy": True, "activity_seq": 3, "updated_at": time.time(),
                                                            "tool": {"name": "Read", "id": "t", "phase": "running", "detail": "a.cs", "at": 1},
                                                            "display": {"id": "m", "text": "hello", "index": 0}, "approvals": [{"id": "a", "tool": "Bash"}]})
        watcher = self.watcher({"connections": [connection], "heartbeat": 30, "activity": True})
        first = self.read_event(watcher, timeout=15)
        self.assertEqual(first["event"], "activity")
        self.assertEqual(first["activity"]["tool"], {"name": "Read", "id": "t", "phase": "running", "detail": "a.cs"})
        self.assertEqual((first["activity"]["busy"], first["activity"]["approvals"], first["activity"]["approval_tool"]), (True, 1, "Bash"))
        # Streamed text is coalesced but the newest text always arrives.
        for index in range(20):
            channel.save(self.root / connection / "state.json", {"cli_id": self.session, "busy": True, "activity_seq": 3, "updated_at": time.time(),
                                                                "tool": {"name": "Read", "id": "t", "phase": "running", "detail": "a.cs"},
                                                                "display": {"id": "m", "text": "hello" + "!" * index, "index": index}, "approvals": [{"id": "a", "tool": "Bash"}]})
            time.sleep(0.02)
        events = []
        deadline = time.time() + 3
        while time.time() < deadline:
            if not select.select([watcher.stdout], [], [], 0.6)[0]:
                break
            event = json.loads(watcher.stdout.readline())
            if event["event"] == "activity":
                events.append(event)
        self.assertLess(len(events), 20)
        self.assertEqual(events[-1]["activity"]["display"], "hello" + "!" * 19)
        # The approval banner still arrives as before.
        approvals = [e for e in events if e["event"] == "approval_requested"]
        self.assertEqual(approvals, [])

    # ---------------------------------------------------------------- notes

    def registry(self, status, since):
        channel.save(self.home / ".claude/sessions" / f"{os.getpid()}.json",
                     {"pid": os.getpid(), "sessionId": self.session, "status": status, "statusUpdatedAt": round(since * 1000)})

    def serving(self):
        """A live channel server for self.session; returns its event reader and rpc."""
        with channel.state_file(self.session) as state:
            state.update(cli_id=self.session, config=str(self.home / ".claude"), workspace=self.project, pid=os.getpid())
        process = subprocess.Popen([sys.executable, "-I", str(source), "serve", self.session],
                                   env=self.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        self.addCleanup(lambda: (process.stdin.close(), process.wait(timeout=5), process.stdout.close()))
        self.addCleanup(os.chdir, os.getcwd()) # rpc works from the connection's directory
        process.stdin.write(json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}}) + "\n")
        process.stdin.flush()
        process.stdout.readline()
        def sent(timeout):
            return json.loads(process.stdout.readline())["params"] if select.select([process.stdout], [], [], timeout)[0] else None
        return sent, lambda **fields: channel.rpc({"cli_id": self.session, "connection": self.session, "action": "send", **fields})

    def fire_output(self, event, **payload):
        payload = {"hook_event_name": event, "session_id": self.session, "cwd": self.project, **payload}
        with patch.object(channel.sys, "stdin", io.StringIO(json.dumps(payload))):
            return channel.hook(self.session)

    def note_state(self):
        return channel.read_json(self.root / self.session / "state.json")

    def test_note_reaches_a_working_session_after_its_current_tool(self):
        sent, rpc = self.serving()
        transcript = self.home / "t.jsonl"
        transcript.write_text("{}\n")
        where = {"transcript_path": str(transcript)}
        self.fire_output("UserPromptSubmit", **where)
        note, body = str(uuid.uuid4()), "先不要提交 Git"
        # Without asking for a note, a working session still refuses.
        self.assertIn("error", rpc(request_id=str(uuid.uuid4()), text="x"))
        reply = rpc(request_id=note, text=body, note=True)
        self.assertEqual((reply["ok"], reply["held"]), (True, True))
        self.assertTrue(rpc(request_id=note, text=body, note=True)["held"], "a repeat must not queue twice")
        self.assertEqual(len(self.note_state()["notes"]), 1)
        # A subagent's tool does not take it; the main conversation's does, once.
        self.assertEqual(self.fire_output("PostToolUse", tool_name="Read", agent_id="a1", **where), {})
        answer = self.fire_output("PostToolUse", tool_name="Read", **where)["hookSpecificOutput"]
        self.assertEqual(answer["hookEventName"], "PostToolUse")
        self.assertIn(body, answer["additionalContext"])
        self.assertEqual(self.fire_output("PostToolUse", tool_name="Read", **where), {})
        # Handed over is not delivered: that takes the transcript.
        self.assertNotIn(note, self.note_state().get("delivered_requests", []))
        with transcript.open("a") as stream:
            stream.write(json.dumps({"attachment": {"content": [answer["additionalContext"]]}}, ensure_ascii=False) + "\n")
        self.fire_output("Stop", **where)
        state = self.note_state()
        self.assertEqual(state["delivered_requests"], [note])
        self.assertEqual((state["notes"], state.get("handed")), ([], None))
        self.assertIsNone(sent(0.6), "a delivered note was sent again")

    def test_notes_no_tool_took_are_sent_when_the_turn_ends(self):
        sent, rpc = self.serving()
        where = {"transcript_path": str(self.home / "missing.jsonl")}
        self.fire_output("UserPromptSubmit", **where)
        notes = [str(uuid.uuid4()) for _ in range(2)]
        for index, note in enumerate(notes):
            self.assertTrue(rpc(request_id=note, text=f"第{index}条", note=True)["held"])
        self.assertIsNone(sent(0.5), "sent into a running turn")
        self.fire_output("Stop", **where)
        event = sent(3)
        self.assertEqual((event["content"], event["meta"]["request_id"]), ("第0条\n\n第1条", notes[0]))
        self.fire_output("UserPromptSubmit", **where)
        self.assertEqual(self.note_state()["delivered_requests"], notes)
        self.assertIsNone(sent(0.5))

    def test_interrupted_turn_does_not_keep_the_session_busy(self):
        sent, rpc = self.serving()
        self.fire_output("UserPromptSubmit")
        # Esc: no Stop hook. Only Claude's own registry says it is idle again.
        self.registry("idle", time.time() - 60)
        self.assertIn("error", rpc(request_id=str(uuid.uuid4()), text="x"), "an idle report from before this turn is not news")
        self.registry("busy", time.time() + 1)
        self.assertIn("error", rpc(request_id=str(uuid.uuid4()), text="x"))
        self.registry("idle", time.time() + 1)
        request = str(uuid.uuid4())
        self.assertEqual(rpc(request_id=request, text="继续"), {"ok": True})
        self.assertEqual(sent(2)["meta"]["request_id"], request)

    def test_note_survives_an_interrupt_and_a_new_session_frees_its_id(self):
        sent, rpc = self.serving()
        self.fire_output("UserPromptSubmit")
        note = str(uuid.uuid4())
        self.assertTrue(rpc(request_id=note, text="改用方案二", note=True)["held"])
        self.registry("idle", time.time() + 1)
        self.assertEqual(sent(3)["meta"]["request_id"], note)
        # A session that ends drops what was not delivered, and the id may be sent again.
        self.registry("busy", time.time() + 1)
        self.fire_output("UserPromptSubmit")
        other = str(uuid.uuid4())
        self.assertTrue(rpc(request_id=other, text="y", note=True)["held"])
        self.fire_output("SessionEnd", reason="other")
        state = self.note_state()
        self.assertNotIn("notes", state)
        self.assertNotIn(other, state["requests"])
        self.assertIn(note, state["requests"])

    def test_watch_reports_an_interrupted_turn_as_idle(self):
        connection = str(uuid.uuid4())
        now = time.time()
        channel.save(self.root / connection / "state.json", {"cli_id": self.session, "config": str(self.home / ".claude"), "pid": os.getpid(),
                                                            "busy": True, "activity_seq": 3, "updated_at": now, "hook_at": now,
                                                            "notes": [{"id": "n1", "text": "private words"}]})
        watcher = self.watcher({"connections": [connection], "heartbeat": 30, "activity": True})
        first = self.read_event(watcher, timeout=15)["activity"]
        self.assertEqual((first["busy"], first["held_requests"]), (True, ["n1"]))
        self.assertNotIn("private", json.dumps(first))
        self.registry("idle", now + 1)
        second = self.read_event(watcher, timeout=3)["activity"]
        self.assertEqual((second["busy"], second["stopped"]), (False, True))

if __name__ == "__main__":
    unittest.main()

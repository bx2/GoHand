"""Use the reference ACP peer and real streamable HTTP MCP fixture, on both CLIs."""

import ast
import contextlib
import json
import os
import queue
import re
import shlex
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from mcp import STDIO_SERVER
from parity import (
    BINARY,
    MODULE,
    REFERENCE,
    REFERENCE_CLI,
    REFERENCE_SESSION,
    FakeResponses,
    call,
    clean,
    say,
    setup,
)


def load(name, file):
    # Use just the fixture; the reference test runner (pytest) isn't required.
    src = REFERENCE / "tests" / (file + ".py")
    node = next(
        n for n in ast.parse(src.read_text()).body if getattr(n, "name", None) == name
    )
    scope = dict(
        globals(),
        BaseHTTPRequestHandler=BaseHTTPRequestHandler,
        ThreadingHTTPServer=ThreadingHTTPServer,
        re=re,
        time=time,
        uuid=uuid,
    )
    exec(compile(ast.Module([node], type_ignores=[]), str(src), "exec"), scope)
    return scope[name]


http_server = load("http_server", "test_acp_mcp")


class Peer(load("Peer", "test_acp")):
    def __init__(self, cmd, env, cwd):
        self.proc = subprocess.Popen(
            [*cmd, "acp"],
            env=env,
            cwd=cwd,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        self.inbox = queue.Queue()
        self.seen = []
        self.n = 0
        threading.Thread(target=self.read, daemon=True).start()

    def updates(self, kind):
        return [
            v["params"]["update"]
            for v in self.seen
            if v.get("params", {}).get("update", {}).get("sessionUpdate") == kind
        ]

    def __enter__(self):
        return self

    def __exit__(self, *args):
        try:
            super().close()
        finally:
            self.proc.stdout.close()
            self.proc.stderr.close()


class Editor(unittest.TestCase):
    def compare(self, method):
        with tempfile.TemporaryDirectory() as d:
            answers = []
            for i, cli in enumerate((REFERENCE_CLI, [BINARY])):
                root = Path(d).resolve() / str(i)
                root.mkdir()
                cwd, home, env = setup(root, {})
                env["LOCAL_VALUE"] = "do-not-expand"

                def configure(server):
                    (home / "config.json").write_text(
                        json.dumps(
                            dict(
                                model="offline",
                                api_base=server.url,
                                api_key_env="TEST_TOKEN",
                                session_titles="off",
                            )
                        )
                    )

                result = method(cli, cwd, home, env, configure)
                raw = json.dumps(
                    clean(result, root), ensure_ascii=False, sort_keys=True, indent=2
                )
                for name in (BINARY, shlex.join(REFERENCE_CLI), MODULE):
                    raw = raw.replace(name + " mcp ", "CLI mcp ")
                answers.append(json.loads(raw))
            if answers[0] != answers[1]:
                import difflib

                lines = lambda x: json.dumps(x, indent=2).splitlines()
                self.fail(
                    "\n".join(difflib.unified_diff(*map(lines, answers), n=1))[:3000]
                )

    def test_reload(self):
        def scenario(cli, cwd, home, env, configure):
            png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
            command = "printf acp > result.txt; printf running"
            srv = FakeResponses(
                [[call("bash", 1, command=command)], [say("Done ✓")], [say("Resumed")]]
            )
            self.addCleanup(srv.close)
            configure(srv)
            with Peer(cli, env, cwd) as peer:
                self.assertEqual(
                    peer.response(peer.send("session/new"))["error"]["code"], -32600
                )
                hello = peer.initialize()
                sid = peer.new(cwd)
                for blocks in ([], [{"type": "audio"}], [{"type": "text", "text": 42}]):
                    self.assertEqual(
                        peer.response(
                            peer.send(
                                "session/prompt", dict(sessionId=sid, prompt=blocks)
                            )
                        )["error"]["code"],
                        -32602,
                    )
                blocks = [
                    dict(type="image", mimeType="image/png", data=png),
                    dict(
                        type="resource",
                        resource=dict(uri="file:///a.py", text="print(2)"),
                    ),
                    dict(type="resource_link", name="reference", uri="file:///b.md"),
                ]
                self.assertEqual(
                    peer.request("session/prompt", dict(sessionId=sid, prompt=blocks))[
                        "stopReason"
                    ],
                    "end_turn",
                )
                self.assertEqual((cwd / "result.txt").read_text(), "acp")
                self.assertEqual(
                    peer.updates("tool_call")[0]["toolCallId"],
                    peer.updates("tool_call_update")[-1]["toolCallId"],
                )
                self.assertEqual(
                    peer.updates("tool_call_update")[-1]["status"], "completed"
                )
            with Peer(cli, env, cwd) as peer:
                peer.initialize()
                for invalid in ["../bad", "..", "invalid", "/tmp"]:
                    self.assertEqual(
                        peer.response(
                            peer.send(
                                "session/load",
                                dict(cwd=str(cwd), sessionId=invalid, mcpServers=[]),
                            )
                        )["error"]["code"],
                        -32602,
                    )
                peer.request(
                    "session/load", dict(cwd=str(cwd), sessionId=sid, mcpServers=[])
                )
                self.assertTrue(
                    any(
                        u["content"].get("data") == png
                        for u in peer.updates("user_message_chunk")
                    )
                )
                self.assertTrue(peer.updates("tool_call"))
                self.assertEqual(
                    peer.response(peer.prompt(sid, "continue"))["result"]["stopReason"],
                    "end_turn",
                )
                return [
                    hello["agentCapabilities"],
                    srv.requests,
                    peer.updates("agent_message_chunk"),
                ]

        self.compare(scenario)

    def test_cancel(self):
        def scenario(cli, cwd, home, env, configure):
            cmd = "echo $$ > cmd.pid; printf started; sleep 20; touch fail"
            srv = FakeResponses([[call("bash", 1, command=cmd)], [say("Again")]])
            self.addCleanup(srv.close)
            configure(srv)
            with Peer(cli, env, cwd) as peer:
                peer.initialize()
                sid = peer.new(cwd)
                rid = peer.prompt(sid, "wait")
                peer.until(
                    lambda m: any(
                        c.get("content", {}).get("text") == "started"
                        for c in m.get("params", {})
                        .get("update", {})
                        .get("content", [])
                        if isinstance(c, dict)
                    )
                )
                pid = int((cwd / "cmd.pid").read_text())
                self.assertEqual(
                    peer.response(peer.prompt(sid, "more"))["error"]["code"], -32000
                )
                peer.send("session/cancel", dict(sessionId=sid), notification=True)
                self.assertEqual(
                    peer.response(rid)["result"]["stopReason"], "cancelled"
                )
                with self.assertRaises(ProcessLookupError):
                    os.kill(pid, 0)
                self.assertFalse((cwd / "fail").exists())
                self.assertEqual(
                    peer.response(peer.prompt(sid, "continue"))["result"]["stopReason"],
                    "end_turn",
                )
                return srv.requests

        self.compare(scenario)

    def test_private_mcp(self):
        def scenario(cli, cwd, home, env, configure):
            script = cwd / "fake.py"
            script.write_text(STDIO_SERVER)
            command = (
                shlex.join(cli)
                + " mcp call host echo "
                + shlex.quote('{"text":"literal"}')
            )
            srv = FakeResponses([[call("bash", 1, command=command)], [say("Done")]])
            self.addCleanup(srv.close)
            configure(srv)
            spec = dict(
                name="host",
                command=sys.executable,
                args=[str(script)],
                env=[dict(name="FAKE_TOKEN", value="${LOCAL_VALUE}")],
            )
            with Peer(cli, env, cwd) as peer:
                peer.initialize()
                sid = peer.new(cwd, [spec])
                self.assertEqual(
                    peer.response(peer.prompt(sid, "call"))["result"]["stopReason"],
                    "end_turn",
                )
                output = next(
                    i["output"]
                    for i in srv.requests[1]["input"]
                    if i.get("type") == "function_call_output"
                )
                self.assertIn("literal | roots: -32601 | token: ${LOCAL_VALUE}", output)
                self.assertNotIn("FAKE_TOKEN", str(srv.requests))
                self.assertNotIn(
                    "FAKE_TOKEN", (home / "sessions" / sid / "config.json").read_text()
                )
            path = str(home / "sessions" / sid)
            session_key = REFERENCE_SESSION if cli == REFERENCE_CLI else "GOHAND_SESSION"
            p = subprocess.run(
                [*cli, "mcp", "tools", "host"],
                cwd=cwd,
                env={**env, session_key: path},
                capture_output=True,
                timeout=5,
            )
            self.assertEqual(p.returncode, 1)
            self.assertIn(b"reconnect", p.stderr)
            return srv.requests

        self.compare(scenario)

    def test_http_concurrent(self):
        def scenario(cli, cwd, home, env, configure):
            barrier = threading.Barrier(2)

            def tool(_):
                barrier.wait(5)
                return [
                    call(
                        "bash",
                        1,
                        command=shlex.join(cli)
                        + ' mcp call host echo "{}"; pwd > cwd.txt',
                    )
                ]

            with Peer(cli, env, cwd) as peer, contextlib.ExitStack() as stack:
                peer.initialize()
                sessions = {}
                for label in ("left", "right"):
                    spec, seen, _, secret = stack.enter_context(http_server(label))
                    directory = cwd / label
                    directory.mkdir()
                    srv = FakeResponses([tool, [say(label)]])
                    self.addCleanup(srv.close)
                    configure(srv)
                    sid = peer.new(directory, [spec])
                    sessions[sid] = (directory, srv, secret, seen)
                pending = {peer.prompt(sid, "start") for sid in sessions}
                while pending:
                    msg = peer.until(lambda m: m.get("id") in pending)
                    self.assertEqual(msg["result"]["stopReason"], "end_turn")
                    pending.remove(msg["id"])
                for directory, srv, secret, seen in sessions.values():
                    self.assertEqual(
                        (directory / "cwd.txt").read_text().strip(), str(directory)
                    )
                    self.assertNotIn(secret, str(srv.requests))
                    output = next(
                        i["output"]
                        for i in srv.requests[1]["input"]
                        if i.get("type") == "function_call_output"
                    )
                    self.assertIn(directory.name, output)
                    self.assertEqual(seen[-1][0]["method"], "tools/call")
                return [srv.requests for _, srv, _, _ in sessions.values()]

        self.compare(scenario)


if __name__ == "__main__":
    unittest.main(verbosity=2)

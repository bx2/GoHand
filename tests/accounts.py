"""Exercise production URL and credential selection using loopback services only."""

import base64
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import unittest
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from unittest.mock import patch

from parity import (
    BINARY,
    MODULE,
    ROOT,
    FakeChat,
    FakeResponses,
    call,
    clean,
    fakes,
    say,
    setup,
)

PYTHON = [sys.executable, "-u", "-m", MODULE]
# Redirect *after* the reference has chosen the credential and built the body.
ROUTE = f"""
import os, re, sys
from {MODULE} import cli
from {MODULE}.runtime import providers
original = providers._post
def local(agent, url, *args):
    url = re.sub(r'^https://(api.openai.com|openrouter.ai)/', os.environ['GOHAND_TEST_ENDPOINT']+'/',url)
    assert url.startswith('http://127.0.0.1:')
    return original(agent, url, *args)
providers._post = local
sys.exit(cli.main(sys.argv[1:]))
"""


def run(cmd, cwd, env, stdin=None):
    p = subprocess.run(
        cmd, input=stdin, env=env, cwd=cwd, timeout=12, text=True, capture_output=True
    )
    if p.returncode:
        raise AssertionError((cmd, p.stdout, p.stderr))
    return p.stdout


class Accounts(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        exe = str(Path(tmp.name) / "fixture")
        subprocess.run(
            ["go", "test", "-c", "-o", exe, "./internal/cli"], cwd=ROOT, check=True
        )
        cls.adapter = [exe, "-test.run=^TestFixtureCLI$", "--"]

    def login(self, cli, server, cwd, env):
        with subprocess.Popen(
            [*cli, "login", "--no-browser", "--port", "0"],
            cwd=cwd,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        ) as p:
            try:
                self.assertIn("ChatGPT", p.stdout.readline())
                url = p.stdout.readline().strip()
                self.assertTrue(
                    url.startswith(server.url + "/api/accounts/authorize?"), url
                )
                q = dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(url).query))
                server.nonce = q["nonce"]
                self.assertTrue(q["redirect_uri"].startswith("http://127.0.0.1:"))

                def callback(state):
                    qs = urllib.parse.urlencode(
                        dict(code="one-time", state=state, client_id=server.client_id)
                    )
                    with urllib.request.urlopen(
                        q["redirect_uri"] + "?" + qs, timeout=5
                    ) as r:
                        return r.status

                with self.assertRaises(urllib.error.HTTPError) as err:
                    callback("wrong")
                self.assertEqual(err.exception.code, 400)
                err.exception.close()
                self.assertEqual(callback(q["state"]), 200)
                out, err = p.communicate(timeout=10)
                self.assertEqual(p.returncode, 0, err)
                self.assertIn("dev@example.com", out)
            finally:
                if p.poll() is None:
                    p.kill()
        form = server.forms[0]
        verifier = form["code_verifier"]
        digest = hashlib.sha256(verifier.encode()).digest()
        self.assertEqual(
            q["code_challenge"], base64.urlsafe_b64encode(digest).decode().rstrip("=")
        )
        self.assertEqual(form["redirect_uri"], q["redirect_uri"])
        self.assertEqual(q["code_challenge_method"], "S256")
        self.assertIn("chatgpt.tokens.use.direct", q["scope"])
        self.assertEqual(q["client_id"], "dynamic_agent_client")
        self.assertEqual(form["client_id"], server.client_id)
        return {
            k: q[k]
            for k in (
                "scope",
                "client_id",
                "resource",
                "response_type",
                "code_challenge_method",
            )
        }

    def scenario(self, root, go, router=False):
        root.mkdir()
        cwd, home, env = setup(root, {})
        cli = [BINARY] if go else PYTHON
        adapter = self.adapter if go else [sys.executable, "-c", ROUTE]
        auth = fakes.FakeAuth(rotate_refresh_tokens=True)
        self.addCleanup(auth.close)
        env["GOHAND_AUTH_BASE" if go else MODULE.upper() + "_AUTH_BASE"] = auth.url
        path = home / "auth.json"
        if router:
            run(
                [*cli, "login", "openrouter", "--default"],
                cwd,
                env,
                "fake-router-key\n",
            )
            args = ["--model", "anthropic/claude-opus-5.5"]
            model = FakeChat(
                [
                    dict(
                        content="Working",
                        reasoning_details=[
                            {"type": "reasoning.text", "text": "Review"}
                        ],
                        tool_calls=[("bash", {"command": "echo Hello"})],
                    ),
                    dict(content="Done"),
                ]
            )
            expected = "Bearer fake-router-key"
            registration = None
        else:
            registration = self.login(cli, auth, cwd, env)
            saved = json.loads(path.read_text())
            self.assertEqual(saved["accounts"]["user-1"]["refresh_token"], "refresh-1")
            saved["accounts"]["user-1"]["expires_at"] = 0
            path.write_text(json.dumps(saved))
            env["OPENAI_API_KEY"] = "not-the-plan"
            args = ["--persistent"]
            model = FakeResponses(
                [
                    [dict(call("curr_time", 1), namespace="clock")],
                    [dict(call("sleep", 2, duration_ms=1), namespace="clock")],
                    [dict(say("Done"), phase="final_answer")],
                ]
            )
            expected = "Bearer access-2"
        self.addCleanup(model.close)
        env["GOHAND_TEST_ENDPOINT"] = model.url
        self.assertEqual(path.stat().st_mode & 0o077, 0)
        original = fakes.send_sse
        with patch.object(
            fakes, "send_sse", lambda h, events: original(h, events, None)
        ):
            events = run([*adapter, *args, "--json", "-p", "check"], cwd, env)
        self.assertEqual(len(model.requests), 2 if router else 3)
        for hdr, body in zip(model.headers, model.requests):
            fields = {k.lower(): v for k, v in hdr.items()}
            self.assertEqual(fields["authorization"], expected)
            self.assertIn("x-session-id" if router else "session_id", fields)
            if not router:
                self.assertEqual(body["reasoning"], {"effort": "disabled"})
        history = next((home / "sessions").iterdir())
        context = json.loads((history / "transcript.json").read_text())
        self.assertNotIn("<persistent_mode>", str(context))
        if go:
            recorded = (history / "session.jsonl").read_text()
            self.assertNotIn(expected[7:], recorded)
        if router:
            run([*cli, "logout", "openrouter"], cwd, env)
            self.assertNotIn("fake-router-key", path.read_text())
        else:
            self.assertEqual(len(auth.forms), 2)
            self.assertEqual(auth.forms[1]["refresh_token"], "refresh-1")
            self.assertIn("revoked", run([*cli, "logout"], cwd, env))
            self.assertEqual(auth.revoked[0]["token"], "refresh-2")
            self.assertNotIn(
                "refresh_token", json.loads(path.read_text())["accounts"]["user-1"]
            )
        data = clean(
            dict(
                registration=registration,
                refresh=auth.forms[1:],
                revoked=auth.revoked,
                context=context,
                requests=model.requests,
                events=[json.loads(line) for line in events.splitlines()],
            ),
            root,
        )
        value = json.dumps(data, sort_keys=True, indent=2)
        value = re.sub(r"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC", "TIME", value)
        return re.sub(r"Waited [\d.]+ seconds", "Waited TIME seconds", value)

    def compare(self, router):
        self.maxDiff = 5000
        with tempfile.TemporaryDirectory() as d:
            root = Path(d).resolve()
            a = json.loads(self.scenario(root / "ref", False, router))
            b = json.loads(self.scenario(root / "go", True, router))
            if a != b:
                import difflib

                lines = lambda x: json.dumps(x, indent=2).splitlines()
                self.fail(
                    "\n".join(difflib.unified_diff(lines(a), lines(b), n=1))[:3000]
                )

    def test_subscription(self):
        self.compare(False)

    def test_openrouter(self):
        self.compare(True)

"""Exercise GoHand's parallel tool against both local provider fixtures."""

import json
import subprocess
import tempfile
import unittest
from pathlib import Path

from parity import BINARY, FakeChat, FakeResponses, call, say, setup


class Parallel(unittest.TestCase):
    def test_batch(self):
        commands = [
            {"command": "echo one; exit 7", "description": "Fail one command"},
            {"command": "echo two", "description": "Print another result"},
        ]
        for chat in (False, True):
            with self.subTest(chat=chat), tempfile.TemporaryDirectory() as d:
                if chat:
                    server = FakeChat(
                        [
                            {"tool_calls": [("parallel", {"commands": commands})]},
                            {"content": "Done"},
                        ]
                    )
                else:
                    server = FakeResponses(
                        [[call("parallel", 1, commands=commands)], [say("Done")]]
                    )
                self.addCleanup(server.close)
                cwd, _home, env = setup(
                    Path(d).resolve(),
                    {
                        "model": "openai/gpt-5.4" if chat else "fake",
                        "provider": "openai-chat" if chat else "openai-responses",
                        "api_base": server.url,
                        "api_key_env": "TEST_TOKEN",
                    },
                )
                run = subprocess.run(
                    [BINARY, "--json", "-p", "check"],
                    cwd=cwd,
                    env=env,
                    capture_output=True,
                    text=True,
                    timeout=15,
                    check=False,
                )
                self.assertEqual(run.returncode, 0, (run.stdout, run.stderr))
                self.assertEqual(len(server.requests), 2)
                req, follow = server.requests
                names = [tool.get("function", tool)["name"] for tool in req["tools"]]
                self.assertEqual(names, ["bash", "parallel"])
                events = [json.loads(line) for line in run.stdout.splitlines()]
                start, end = [e for e in events if e["type"].startswith("tool_")]
                self.assertEqual(start["args"], {"commands": commands})
                self.assertEqual([r["exit_code"] for r in end["results"]], [7, 0])
                if chat:
                    outputs = [
                        m["content"] for m in follow["messages"] if m["role"] == "tool"
                    ]
                else:
                    outputs = [
                        m["output"]
                        for m in follow["input"]
                        if m["type"] == "function_call_output"
                    ]
                self.assertEqual(outputs, [end["result"]])
                self.assertIn("[1]\none\n[exit 7,", outputs[0])
                self.assertIn("[2]\ntwo\n[exit 0,", outputs[0])
                self.assertEqual(events[-1]["summary"], "Done")

"""CLI parity against the fork's stdio server, with Pi configuration checks."""

import ast
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from parity import BINARY, setup
from parity import REFERENCE as FORK


def fixture(module, name):
    tree = ast.parse((FORK / "tests" / (module + ".py")).read_text())
    return next(
        ast.literal_eval(s.value)
        for s in tree.body
        if isinstance(s, ast.Assign) and s.targets[0].id == name
    )


STDIO_SERVER = fixture("test_mcp", "STDIO_SERVER")
CRASHABLE_SERVER = fixture("test_mcp_persistent_crash", "CRASHABLE_SERVER")


class MCP(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.cwd, self.home, self.env = setup(Path(tmp.name).resolve(), {})
        self.env["MY_SECRET"] = "fake-secret"
        self.script = self.cwd / "server.py"
        self.script.write_text(STDIO_SERVER)

    def cli(self, program, *args, code=0):
        p = subprocess.run(
            [*program, "mcp", *args],
            capture_output=True,
            env=self.env,
            cwd=self.cwd,
            text=True,
            timeout=12,
        )
        self.assertEqual(p.returncode, code, (p.stdout, p.stderr))
        return p.stdout.replace("freehand mcp", "gohand mcp"), p.stderr

    def test_compare(self):
        def scenario(cli):
            return [
                self.cli(
                    cli,
                    "add",
                    "test",
                    "--env",
                    "FAKE_TOKEN=${MY_SECRET}",
                    "--",
                    sys.executable,
                    str(self.script),
                ),
                self.cli(cli, "list"),
                self.cli(cli, "tools", "test"),
                self.cli(cli, "call", "test", "echo", '{"text":"hello"}'),
                self.cli(cli, "call", "test", "fail", code=1),
                self.cli(cli, "call", "test", "missing", code=1),
                self.cli(cli, "remove", "test"),
            ]

        py = scenario([sys.executable, "-m", "freehand"])
        self.assertEqual(py, scenario([BINARY]))
        self.assertIn("hello | roots: -32601 | token: fake-secret", py[3][0])

    def test_pi(self):
        config = Path(self.env["PI_CODING_AGENT_DIR"]) / "mcp.json"
        config.parent.mkdir(parents=True)
        config.write_text(
            json.dumps(
                {
                    "mcpServers": {
                        "demo": {
                            "type": "stdio",
                            "command": sys.executable,
                            "args": ["server.py"],
                            "env": {"FAKE_TOKEN": "!printf ok"},
                            "exposure": "hidden",
                            "toolExposure": {"echo": "direct"},
                        },
                        "off": {"command": "off", "enabled": False},
                    }
                }
            )
        )
        self.assertEqual(self.cli([BINARY], "tools", "demo")[0], "echo  Say it back.\n")
        self.assertIn("token: ok", self.cli([BINARY], "call", "demo", "echo")[0])
        self.cli([BINARY], "call", "demo", "fail", code=1)
        local = self.cwd / ".pi" / "mcp.json"
        local.parent.mkdir()
        local.write_text('{"mcpServers":{"demo":{"enabled":false}}}')
        self.assertIn("demo", self.cli([BINARY], "list")[0])
        (self.home / "config.json").write_text(
            json.dumps({"projects": {str(self.cwd): "trusted"}})
        )
        self.assertIn("No MCP servers", self.cli([BINARY], "list")[0])

    def test_persistent(self):
        self.script.write_text(CRASHABLE_SERVER)
        self.cli(
            [BINARY],
            "add",
            "one",
            "--persistent",
            "--",
            sys.executable,
            str(self.script),
        )

        def call():
            return self.cli([BINARY], "call", "one", "ping_pid")[0].strip()

        a = call()
        self.assertEqual(a.replace(" n=1", " n=2"), call())
        self.cli([BINARY], "call", "one", "crash", code=1)
        self.assertNotEqual(a, call())
        self.cli([BINARY], "call", "one", "crash", code=1)


if __name__ == "__main__":
    unittest.main(verbosity=2)

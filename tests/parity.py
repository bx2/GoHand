"""Run with the reference checkout’s virtual environment, after `go build -o gohand .`.

Each test starts independent local providers and homes for the two real CLIs.
No API keys, internet, or project settings are required.
"""

import base64
import difflib
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from importlib import import_module
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
REFERENCE = Path(os.environ.get("GOHAND_REFERENCE", Path(sys.prefix).parent)).resolve()
if not (REFERENCE / "tests" / "fakes.py").is_file():
    raise ImportError("Set GOHAND_REFERENCE to the Python reference checkout (see README.md).")
BINARY = os.environ.get("GOHAND_BINARY", str(ROOT / "gohand"))
sys.path[:0] = [str(REFERENCE / "tests"), str(REFERENCE / "src")]
import fakes
from fake_providers import FakeChat
from fakes import FakeResponses, call, say
from pty_driver import environment

# Use the same package and environment as the reference’s own test fixtures.
MODULE = fakes.PKG.name
REFERENCE_CLI = [sys.executable, "-m", MODULE]
REFERENCE_SESSION = MODULE.upper() + "_SESSION"
estimate = import_module(f"{MODULE}.runtime.compaction").estimate


def edit_transcript(items):
    # Each CLI exports its own session directory for tools. Use the same command
    # on both so the resulting tool calls and context can be compared verbatim.
    target = '${GOHAND_SESSION:-$' + REFERENCE_SESSION + '}/transcript.json'
    body = json.dumps({"items": items}, separators=(",", ":"))
    return call("bash", 1, command=f"echo '{body}' > \"{target}\"")


def shared_tools(tools):
    # The reference has no explicit parallel tool. Compare every other tool as-is.
    return [t for t in tools if t.get("function", t).get("name") != "parallel"]


def shared_prompt(prompt):
    return prompt.replace("\nTools: bash and parallel.\n", "\nTool: bash.\n")


def clean(x, root):
    if isinstance(x, str):
        x = shared_prompt(x).replace(str(root), "$ROOT")
        x = re.sub(r"sessions/\d{8}-\d{6}-[a-f0-9]+", "sessions/SESSION", x)
        x = re.sub(r"\b\d{8}-\d{6}-[a-f0-9]+\b", "SESSION", x)
        x = re.sub(r"\[exit (-?\d+), [\d.]+s\]", r"[exit \1, TIME]", x)
        x = re.sub(r"(exit -?\d+ · )[0-9.]+s", r"\1TIME", x)
        x = re.sub(r"\d+\.\d min elapsed", "TIME min elapsed", x)
        x = re.sub(r"(compaction-\d+-)[a-f0-9]{8}.json", r"\1ARCHIVE.json", x)
        return x
    if isinstance(x, list):
        return [clean(v, root) for v in x]
    if isinstance(x, dict):
        if "tools" in x and ("input" in x or "messages" in x):
            x = dict(x, tools=shared_tools(x["tools"]))
        return {
            k: clean(v, root) if k != "prompt_cache_key" else "CACHE"
            for k, v in x.items()
        }
    return x


def setup(root, settings):
    home = root / "settings"
    cwd = root / "work"
    home.mkdir()
    cwd.mkdir()
    (home / "config.json").write_text(json.dumps(settings))
    env = environment(root, home, GOHAND_HOME=str(home), TEST_TOKEN="a-fake-key")
    env.update(
        XDG_CONFIG_HOME=str(root / ".config"),
        PI_CODING_AGENT_DIR=str(root / ".pi" / "agent"),
    )
    for key in ("GOHAND_SESSION", REFERENCE_SESSION, "GIT_DIR", "GIT_WORK_TREE"):
        env.pop(key, None)
    return cwd, home, env


class Parity(unittest.TestCase):
    maxDiff = 4000

    def compare(self, script, runs, chat=False, settings=None, prepare=None):
        def run(root, cli):
            server = (FakeChat if chat else FakeResponses)(script)
            self.addCleanup(server.close)
            cfg = dict(
                api_base=server.url,
                api_key_env="TEST_TOKEN",
                model="fake",
                **(settings or {}),
            )
            if chat:
                cfg.update(provider="openai-chat", model="openai/gpt-5.4")
            cwd, home, env = setup(root, cfg)
            if prepare:
                prepare(cwd, home)
            results = []
            for args in runs:
                if "{session}" in args:
                    session_id = results[-1]["out"][0]["id"]
                    args = [session_id if arg == "{session}" else arg for arg in args]
                p = subprocess.run(
                    [*cli, *args],
                    cwd=cwd,
                    env=env,
                    input="check stdin\n",
                    capture_output=True,
                    text=True,
                    timeout=15,
                )
                self.assertEqual(p.returncode, 0, (p.stdout, p.stderr))
                results.append(
                    dict(
                        out=[json.loads(line) for line in p.stdout.splitlines()]
                        if "--json" in args
                        else p.stdout,
                        err=p.stderr,
                    )
                )
            paths = [d for d in (home / "sessions").iterdir() if d.is_dir()]
            self.assertTrue(
                all(
                    h.get("authorization") == "Bearer a-fake-key"
                    for h in [
                        {k.lower(): v for k, v in header.items()}
                        for header in server.headers
                    ]
                )
            )
            self.assertEqual(len(server.requests), len(script))
            contexts = [json.loads((d / "transcript.json").read_text()) for d in paths]
            # The two CLIs release independently. Each session event must
            # identify the binary that actually created or resumed it.
            version = subprocess.check_output(
                [*cli, "--version"], cwd=cwd, env=env, text=True, timeout=5
            ).split()[-1]
            for run in results:
                if not isinstance(run["out"], list):
                    continue
                for event in run["out"]:
                    if event["type"] == "session":
                        self.assertEqual(event.pop("version"), version)
                    if event["type"] == "compaction":
                        # Compare the estimate without the extra prompt and schema cost.
                        req = server.requests[0]
                        prompt, tools = req["instructions"], req["tools"]
                        event["estimated_tokens_after"] -= (
                            estimate(prompt) - estimate(shared_prompt(prompt))
                            + estimate(tools) - estimate(shared_tools(tools))
                        )
            return clean(
                dict(
                    paths=server.paths,
                    requests=server.requests,
                    results=results,
                    contexts=sorted(contexts, key=lambda c: len(c["items"])),
                ),
                root,
            )

        with tempfile.TemporaryDirectory() as d:
            root = Path(d).resolve()
            py, go = root / "py", root / "go"
            py.mkdir()
            go.mkdir()
            a = run(py, REFERENCE_CLI)
            b = run(go, [BINARY])

            def lines(x):
                return json.dumps(
                    x, ensure_ascii=False, indent=2, sort_keys=True
                ).splitlines()

            if a != b:
                self.fail(
                    "\n".join(
                        difflib.unified_diff(
                            lines(a), lines(b), "reference", "gohand", n=1
                        )
                    )[:6500]
                )

    def test_tool_resume(self):
        self.compare(
            [
                [
                    say("Checking"),
                    call(
                        "bash",
                        1,
                        command="echo checked > f; cat f",
                        timeout_s=2,
                        description="Check output",
                    ),
                ],
                [say("Done")],
                [say("Next")],
            ],
            [["--json", "-p", "check"], ["--json", "--resume", "{session}", "-p", "continue"]],
        )

    def test_persistent(self):
        timing = [
            {
                "type": "reasoning_deadline",
                "id": "rd_1",
                "deadline": "2026-12-19T10:00:00Z",
                "reason": "activated",
            },
            {"type": "clock_call", "id": "cc", "call_id": "time"},
            {
                "type": "clock_call_output",
                "id": "cco",
                "call_id": "time",
                "output": "time",
            },
        ]
        self.compare(
            [
                [
                    *timing,
                    dict(say("Working"), phase="commentary"),
                    call("bash", 1, command="printf one"),
                ],
                [dict(say("Done"), phase="final_answer")],
                [say("Next")],
            ],
            [
                ["--json", "--persistent", "-p", "-"],
                ["--json", "--effort", "high", "--resume", "{session}", "-p", "continue"],
            ],
        )

    def test_chat(self):
        self.compare(
            [
                dict(
                    content="Working",
                    reasoning="Thinking",
                    reasoning_details=[{"type": "reasoning.text", "text": "Reason"}],
                    tool_calls=[("bash", {"command": "echo test"})],
                ),
                dict(content="Done"),
            ],
            [["--json", "-p", "go"]],
            chat=True,
        )

    def test_edit(self):
        self.compare(
            [[edit_transcript([])], [say("after edit")]],
            [["--json", "-p", "go"]],
        )

    def test_resume_legacy_image(self):
        # Earlier builds used the reference snapshot format. Generate an actual
        # link and blob with its writer, without retaining a source image file.
        imagefiles = import_module(f"{MODULE}.runtime.imagefiles")
        encoded = (
            "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlE"
            "QVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
        )
        server = FakeResponses([[say("first")], [say("resumed")]])
        self.addCleanup(server.close)
        with tempfile.TemporaryDirectory() as d:
            cwd, home, env = setup(
                Path(d).resolve(), {"api_base": server.url, "api_key_env": "TEST_TOKEN"}
            )

            def run(*args):
                subprocess.run(
                    [BINARY, *args], cwd=cwd, env=env, capture_output=True,
                    timeout=10, check=True,
                )

            run("-p", "first")
            (session,) = (home / "sessions").iterdir()
            path = session / "transcript.json"
            saved = json.loads(path.read_text())
            url = imagefiles._store(session, base64.b64decode(encoded))
            saved["items"][0]["content"].append({"type": "input_image", "image_url": url})
            path.write_text(json.dumps(saved))
            run("--resume", session.name, "-p", "again")
            image = server.requests[1]["input"][0]["content"][-1]
            self.assertEqual(image["image_url"], "data:image/png;base64," + encoded)
            run("trace", session.name, "--verify")

    def test_plain_tools(self):
        self.compare(
            [
                [
                    say("Checking"),
                    call(
                        "bash",
                        1,
                        command="echo checked > f; cat f",
                        timeout_s=2,
                        description="Check output",
                    ),
                    call("bash", 2, command="echo Notok; exit 2"),
                ],
                [say("Done")],
            ],
            [["-p", "go"]],
        )

    def test_fork(self):
        self.compare(
            [[say("yes")], [say("Next")]],
            [["--json", "-p", "ask"], ["--json", "--resume", "{session}", "--fork", "-p", "continue"]],
        )

    def test_personal(self):
        def setup(cwd, home):
            (home / "commands").mkdir()
            (home / "commands" / "do.md").write_text("Do $ARGUMENTS.")
            (home / "AGENTS.md").write_text("Personal")
            skill = home.parent / ".agents" / "skills" / "sample"
            skill.mkdir(parents=True)
            (skill / "SKILL.md").write_text(
                "---\nname: sample\ndescription: read it\n---\nBody"
            )

        self.compare(
            [[say("ok")], [say("ok")]],
            [["--json", "-p", "/do things"], ["--json", "--resume", "{session}", "-p", "/sample now"]],
            prepare=setup,
        )

    def test_compact_resume(self):
        self.compare(
            [[say("first answer " * 500)], [say("short summary")], [say("Done")]],
            [["--json", "-p", "first"], ["--json", "--resume", "{session}", "-p", "next"]],
            settings={
                "compaction": {
                    "enabled": True,
                    "threshold_tokens": 1000,
                    "keep_recent_tokens": 1,
                }
            },
        )

    def test_rejected_edit(self):
        real = fakes.send_sse

        def reject(handler, events):
            events = list(events)
            if events[0]["response"]["id"] == "resp1":
                return fakes.send_json(
                    handler, 400, {"error": {"message": "invalid input"}}
                )
            real(handler, events)

        with patch.object(fakes, "send_sse", reject):
            self.compare(
                [[edit_transcript([{"type": "bad_edit"}])], [], [say("recovered")]],
                [["--json", "-p", "go"]],
            )

    def test_tool_validation(self):
        self.compare(
            [
                [
                    call("bash", 1, command="echo no", timeout_s=0),
                    call("bash", 2),
                    call("unknown", 3),
                ],
                [say("Done")],
            ],
            [["--json", "-p", "go"]],
        )

    def test_shell_hooks(self):
        self.compare(
            [
                [
                    call("bash", 1, command="echo blocked"),
                    call("bash", 2, command="echo $HELLO"),
                ],
                [say("done")],
            ],
            [["--json", "-p", "go"]],
            settings={
                "shell_environment_policy": {"set": {"HELLO": "HelloWorld"}},
                "hooks": {
                    "pre_bash": "if grep -q blocked; then echo denied >&2; exit 7; fi"
                },
            },
        )

    def test_default_model(self):
        self.compare(
            [[call("bash", 1, command="true")], [say("ok")]],
            [["--model", "gpt-6.1-sol", "--json", "-p", "go"]],
        )

    def test_plain(self):
        self.compare([[say("summary")]], [["-p", "go"]])


if __name__ == "__main__":
    unittest.main(verbosity=2)

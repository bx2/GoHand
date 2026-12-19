"""Use the reference PTY driver with each executable."""

import difflib
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import unittest
from importlib import import_module
from pathlib import Path
from unittest.mock import patch

from parity import BINARY, MODULE, REFERENCE_CLI, FakeResponses, call, clean, say, setup

# isort: split
# parity adds the reference test directory to the import path.
from fake_ws import FakeResponsesWS
from pty_driver import Pty

brand = import_module(f"{MODULE}.brand")
SCREEN_WINDOW = 2226  # The fixture's 1,000 input tokens fill 45% of this window.


def banner_text(match):
    # The marks use different braille cells and colors. Preserve the starting
    # column and all styling of the text beside them. Go tests check the mark.
    mark, text = match.groups()
    width = len(re.sub(r"\x1b\[[0-9;]*m", "", mark))
    return " " * width + text if text else ""


def screen(term, cols, rows):
    with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
        frame = Path(tmp) / "frame"
        frame.write_bytes((term.raw + "\x1b]2;frame-loaded\x07").encode())

        def tmux(*args):
            return subprocess.check_output(
                ["tmux", "-u", "-f", "/dev/null", "-S", tmp + "/socket", *args],
                cwd=tmp, text=True, timeout=5,
            )

        tmux("new-session", "-d", "-x", str(cols), "-y", str(rows),
             "/bin/sh", "-c", "stty raw -echo; cat frame; exec sleep 10")
        try:
            for _ in range(80):
                if tmux("display-message", "-p", "#{pane_title}").strip() == "frame-loaded":
                    break
                time.sleep(0.025)
            else:
                raise AssertionError("tmux did not finish drawing the frame")
            cursor = tmux("display-message", "-p", "#{cursor_x},#{cursor_y}")
            view = tmux("capture-pane", "-pe")
            if term.proc.args[0] != BINARY:
                view = view.replace(brand.NAME, "GoHand").replace(brand.SLOGAN, "Terminal agent")
                # GoHand right-aligns the window size in place of the reference
                # label. Compare the rest of the meter, including ANSI styles.
                size = str(SCREEN_WINDOW)
                view = re.sub(
                    r"(\x1b\[[0-9;]*m)context (?=\x1b\[[0-9;]*m━)",
                    " " * (len("context") - len(size)) + rf"\g<1>{size} ", view,
                )
            # The projects version their banners independently (see TestWelcome).
            view = re.sub(r"(GoHand(?:\x1b\[[0-9;]*m)*  v)\d+\.\d+\.\d+", r"\g<1>VERSION", view, count=1)
            view = re.sub(
                r"(?m)^(  (?:[ \u2800-\u28ff]|\x1b\[[0-9;]*m)*[\u2800-\u28ff]\x1b\[39m)(.*)$",
                banner_text, view, count=len(brand.MARK),
            )
            view = re.sub(r"Worked for \d+s", "Worked for Ns", view)
            view = re.sub(r"\d+\.\d+s", "N.Ns", view)
            return cursor + view
        finally:
            tmux("kill-server")


class Terminal(unittest.TestCase):
    def compare(
        self,
        script,
        exercise,
        args=(),
        cols=100,
        rows=30,
        settings=None,
        endpoint=FakeResponses,
        answer="answer!",
    ):
        def run(root, python):
            root.mkdir()
            srv = endpoint(script)
            if isinstance(srv, FakeResponsesWS):
                srv.requests = srv.creates if endpoint is FakeResponsesWS else srv.http
                srv.paths = []
            self.addCleanup(srv.close)
            cfg = {
                "api_base": srv.url,
                "api_key_env": "TEST_TOKEN",
                "model": "gpt-6.3-astra",
                "theme": "dark",
                "session_titles": "off",
                "projects": {str(root / "work"): "trusted"},
            }
            cfg.update(settings or {})
            cwd, home, env = setup(root, cfg)
            # Both PTYs must advertise the same color depth regardless of the
            # test runner's terminal: the frame checks compare ANSI styles too.
            env["COLORTERM"] = "truecolor"
            launch = list(args)
            if isinstance(srv, FakeResponsesWS):
                # mid_turn_steering is a session setting, not a global one.
                # Seed a session through each actual CLI, then resume it.
                class WithModels(srv.httpd.RequestHandlerClass):
                    def do_GET(self):
                        if self.path.endswith("/models"):
                            from fakes import send_json

                            return send_json(self, 200, {"data": []})
                        srv.upgrades += 1
                        super().do_GET()

                srv.httpd.RequestHandlerClass = WithModels
                srv.upgrades = 0
                from contextlib import closing

                with closing(FakeResponses([[say("start")]])) as first:
                    cli = REFERENCE_CLI if python else [BINARY]
                    proc = subprocess.run(
                        [*cli, "--api-base", first.url, "--json", "-p", "init"],
                        env=env,
                        cwd=cwd,
                        capture_output=True,
                        text=True,
                        timeout=8,
                        check=True,
                    )
                    session = Path(json.loads(proc.stdout.splitlines()[0])["path"])
                path = session / "config.json"
                data = json.loads(path.read_text())
                data.update(mid_turn_steering=True, api_base=srv.url)
                path.write_text(json.dumps(data))
                launch = ["--resume", session.name]
            popen = subprocess.Popen

            def start(argv, **kwargs):
                if python:
                    return popen(argv, **kwargs)
                self.assertEqual(argv[:3], REFERENCE_CLI)
                return popen([BINARY, *argv[3:]], **kwargs)

            with patch("subprocess.Popen", start):
                term = Pty(launch, cwd, env, cols=cols, rows=rows)
            try:
                term.wait_for("Ask anything", timeout=6)
                exercise(term, srv, cwd)
                term.send("\x04")
                self.assertEqual(term.wait_exit(6), 0, term.text[-2000:])
                self.assertFalse(term.mode(1049))
                self.assertTrue(term.mode(7))
                self.assertIsNot(term.mode(25), False)
                for n in (1000, 1003, 1006, 2004):
                    self.assertIsNot(term.mode(n), True)
                self.assertNotIn("DATA RACE", term.text)
                if script:
                    self.assertIn("Session saved", term.text)
                    if not python:
                        (session,) = (home / "sessions").iterdir()
                        self.assertIn(f"gohand --resume {session.name}", term.text)
                        self.assertNotIn("gohand -c", term.text)
                    after = re.sub(
                        r"\x1b\[[0-9;?]*[@-~]",
                        "",
                        term.raw.rsplit("\x1b[?1049l", 1)[-1],
                    )
                    self.assertIn("› ", after)
                    self.assertIn(answer, after)
                    self.assertLess(after.index(answer), after.index("Session saved"))
                self.assertEqual(
                    len(srv.requests),
                    len(script),
                    (
                        getattr(srv, "paths", []),
                        [
                            (
                                r.get("model"),
                                r.get("stream"),
                                r.get("reasoning"),
                                str(r.get("input"))[:160],
                                r.get("instructions", "")[:50],
                            )
                            for r in srv.requests
                        ],
                    ),
                )
                if isinstance(srv, FakeResponsesWS):
                    self.assertGreater(srv.upgrades, 0)
                    return clean({"requests": srv.requests, "steers": srv.steers}, root)
                return clean(srv.requests, root)
            finally:
                term.close()

        with tempfile.TemporaryDirectory() as d:
            path = Path(d).resolve()
            a = run(path / "py", True)
            b = run(path / "go", False)
            if a != b:

                def lines(x):
                    return json.dumps(
                        x, ensure_ascii=False, indent=2, sort_keys=True
                    ).splitlines()

                self.fail(
                    "\n".join(
                        difflib.unified_diff(
                            lines(a), lines(b), "reference", "gohand", n=1
                        )
                    )[:5500]
                )

    @unittest.skipUnless(shutil.which("tmux"), "screen comparisons need tmux")
    def test_rendered_timeline(self):
        cols, rows = 82, 35
        frames = []

        def turn(term, srv, cwd):
            def capture():
                # The receipt can precede the final idle redraw. Check the
                # rendered screen, not the initial prompt in the PTY history.
                for _ in range(5):
                    frame = screen(term, cols, rows)
                    if "Ask anything" in frame:
                        break
                self.assertIn("Ask anything", frame)
                self.assertIn("gpt-6.3-astra", frame)
                return frame

            term.send("Please check the files\r")
            term.wait_for("Worked for", 6)
            term.wait_for("45%", 3)
            folded = capture()
            self.assertIn("Worked for", folded)
            term.send("\x0f")
            term.wait_for("(no output)", 3)
            expanded = capture()
            frames.append((folded, expanded))

        self.compare(
            [
                [
                    say("I’ll take a look.\n\nHere are the **files** in `this directory`."),
                    call("bash", 1, command="cat /dev/null"),
                    call("bash", 2, command="printf failure; exit 1"),
                ],
                [say("I checked. Here is a long answer that should wrap around at the very last word.\n\n- first\n- second\n\nanswer!")],
            ],
            turn,
            cols=cols,
            rows=rows,
            settings={"context_window": SCREEN_WINDOW, "reasoning_effort": "persistent"},
        )
        self.maxDiff = None
        for original, port in zip(*frames):
            self.assertMultiLineEqual(original, port)

    @unittest.skipUnless(shutil.which("tmux"), "screen comparisons need tmux")
    def test_rendered_scrollback(self):
        cols, rows = 82, 35
        frames = []

        def turn(term, srv, cwd):
            term.send("Check the files\r")
            term.wait_for("Worked for", 6)
            term.send("\x1b[5~")
            term.wait_for("newer lines", 3)
            term.send("ok so the cli doesnt look visually like the original version: left is original, right is new")
            term.wait_for("right is new", 3)
            scrolled = screen(term, cols, rows)
            term.send("\x1b[F\x0c")
            time.sleep(0.25)
            current = screen(term, cols, rows)
            self.assertNotIn("newer lines", current)
            self.assertIn("right is new", current)
            frames.append((scrolled, current))
            term.send("\x15")

        self.compare(
            [
                [say("\n\n".join(f"Here is paragraph {i}." for i in range(13))), call("bash", 1, command="cat /dev/null")],
                [say("\n\n".join(f"Next paragraph {i}." for i in range(14)) + "\n\nanswer!")],
            ],
            turn,
            cols=cols,
            rows=rows,
            settings={"theme": "light", "context_window": SCREEN_WINDOW, "reasoning_effort": "persistent"},
        )
        self.maxDiff = None
        self.assertIn("28 newer lines", frames[0][0])
        for original, port in zip(*frames):
            self.assertMultiLineEqual(original, port)

    def test_multiline(self):
        def multiline(term, srv, cwd):
            term.send("first line" + chr(92) + "\rsecond line\r")
            term.wait_for("Worked for", 6)
            self.assertTrue(
                srv.requests[0]["input"][0]["content"][0]["text"].endswith(
                    "first line\nsecond line"
                )
            )

        self.compare([[say("answer!")]], multiline)

    def test_export(self):
        def export(term, srv, cwd):
            (cwd / "shot.png").write_bytes(b"\x89PNG\r\n\x1a\n" + b"a" * 32)
            term.send("check shot.png <here>\r")
            term.wait_for("Worked for", 6)
            term.send("/export report.html\r")
            path = cwd / "report.html"
            for i in range(100):
                if path.exists():
                    break
                time.sleep(0.025)
            page = path.read_text()
            for part in (
                "&lt;here&gt;",
                "<strong>good</strong>",
                '<pre class="out">from-command</pre>',
                "data:image/png;base64,",
                "Model calls",
            ):
                self.assertIn(part, page[:100000], part)

        self.compare(
            [
                [call("bash", 1, command="echo from-command")],
                [say("All **good**. answer!")],
            ],
            export,
        )

    def test_interactive(self):
        def turn(term, srv, cwd):
            term.send("check something\r")
            term.wait_for("Worked for", 6)
            term.wait_for("answer!", 2)
            self.assertEqual((cwd / "message").read_text(), "checked\n")

        self.compare(
            [
                [
                    say("Checking"),
                    call(
                        "bash",
                        1,
                        command="echo checked > message; cat message",
                        description="Check output",
                        timeout_s=2,
                    ),
                ],
                [say("Here is the answer!")],
            ],
            turn,
        )

    def test_initial_message(self):
        def initial(term, srv, cwd):
            term.wait_for("answer!", 6)
            term.wait_for("Worked for", 6)
            self.assertEqual(srv.requests[0]["reasoning"]["effort"], "low")

        self.compare(
            [[say("answer!")]],
            initial,
            args=["--effort", "low", "fix the failing test"],
        )

    def test_shortcuts(self):
        def small(term, srv, cwd):
            term.send("?\x0c")
            term.wait_for("1/4 · ↑↓ more · esc close", 3)
            term.send("\x1b[6~\x0c")
            term.wait_for("2/4", 2)
            term.send("\x1b[B\x0c")
            term.wait_for("3/4", 2)
            term.send("\x1b[B\x0c")
            term.wait_for("4/4", 2)
            term.wait_for("ctrl+d", 2)
            term.send("\x1b")

        self.compare([], small, cols=40, rows=12)

    def test_auto_title(self):
        def title(term, srv, cwd):
            term.send("title test\r")
            term.wait_for("Worked for", 6)
            for i in range(100):
                if len(srv.requests) == 2:
                    break
                time.sleep(0.02)
            time.sleep(0.1)

        self.compare(
            [[say("answer!")], [say("A simple title")]],
            title,
            settings={"session_titles": "auto"},
        )

    def test_effort(self):
        def effort(term, srv, cwd):
            term.send("draft\x1b< test\r")
            term.wait_for("Worked for", 6)
            self.assertEqual(srv.requests[0]["reasoning"]["effort"], "medium")
            self.assertTrue(
                srv.requests[0]["input"][0]["content"][0]["text"].endswith("draft test")
            )

        self.compare([[say("answer!")]], effort, settings={"reasoning_effort": "high"})

    def test_queued(self):
        def slow(_):
            time.sleep(0.65)
            return [call("bash", 1, command="printf queued")]

        def queue(term, srv, cwd):
            term.send("look at this\r")
            for i in range(75):
                if srv.requests:
                    break
                time.sleep(0.03)
            term.send("one more thing\r")
            term.wait_for("answer!", 6)
            term.wait_for("Worked for", 4)

        self.compare([slow, [say("answer!")]], queue)

    def test_shell(self):
        def share(term, srv, cwd):
            term.send("!echo visible-output\r")
            term.wait_for("The model will see this output", 4)
            term.send("!!echo private-output\r")
            term.wait_for("private-output", 3)
            time.sleep(0.25)
            term.send("what did my command print?\r")
            term.wait_for("Worked for", 6)
            self.assertNotIn("private-output", str(srv.requests))

        self.compare([[say("answer!")]], share)

    def test_stop(self):
        def stop(term, srv, cwd):
            term.send("try it\r")
            for i in range(150):
                if (cwd / "pid").exists():
                    break
                time.sleep(0.03)
            pid = int((cwd / "pid").read_text())
            term.send("\x1b")
            term.wait_for("Interrupted", 5)
            time.sleep(0.35)
            with self.assertRaises(ProcessLookupError):
                os.kill(pid, 0)
            term.send("ok next one\r")
            term.wait_for("answer!", 6)
            time.sleep(0.4)

        self.compare(
            [
                [say("Checking"), call("bash", 1, command="echo $$ > pid; sleep 30")],
                [say("answer!")],
            ],
            stop,
        )

    def test_attachment(self):
        def attach(term, srv, cwd):
            (cwd / "shot.png").write_bytes(b"\x89PNG\r\n\x1a\n" + b"a" * 32)
            term.send("what is in shot.png?\r")
            term.wait_for("Worked for", 6)
            self.assertIn("input_image", str(srv.requests[0]["input"]))

        self.compare([[say("answer!")]], attach)

    def test_paste(self):
        def paste(term, srv, cwd):
            source = "some unicode 🍎\n" * 100 + "last line"
            term.send("Read: \x1b[200~" + source + "\x1b[201~")
            time.sleep(0.25)
            term.send("\r")
            term.wait_for("Worked for", 6)
            self.assertIn(source, srv.requests[0]["input"][0]["content"][0]["text"])

        self.compare([[say("answer!")]], paste)

    def test_withdraw(self):
        def slow(_):
            time.sleep(0.9)
            return [call("bash", 1, command="printf queued")]

        def withdraw(term, srv, cwd):
            term.send("start now\r")
            for i in range(100):
                if srv.requests:
                    break
                time.sleep(0.03)
            term.send("follow up\r")
            time.sleep(0.15)
            term.send("\x1b[A")
            time.sleep(0.1)
            term.send(" revised\r")
            term.wait_for("Worked for", 6)
            self.assertEqual(str(srv.requests[1]["input"]).count("follow up"), 1)

        self.compare([slow, [say("answer!")]], withdraw)

    def test_rewind(self):
        def rewind(term, srv, cwd):
            term.send("write file\r")
            term.wait_for("Worked for", 6)
            self.assertTrue((cwd / "created").is_file())
            term.send("\x1b\x1b")
            term.wait_for("Rewind", 3)
            time.sleep(0.3)
            term.send("\r")
            term.wait_for("Restore code and conversation", 5)
            time.sleep(0.25)
            term.send("\r")
            term.wait_for("Rewound to before", 5)
            self.assertFalse((cwd / "created").exists())
            time.sleep(0.25)
            term.send("\x15retry\r")
            term.wait_for("answer!", 6)
            time.sleep(0.3)

        self.compare(
            [
                [call("bash", 1, command="echo hello > created")],
                [say("wrote")],
                [say("answer!")],
            ],
            rewind,
        )

    def test_undo(self):
        def undo(term, srv, cwd):
            term.send("write file\r")
            term.wait_for("Worked for", 6)
            self.assertTrue((cwd / "created").is_file())
            term.send("/undo\r")
            term.wait_for("Undo these changes?", 5)
            time.sleep(0.3)
            term.send("\x1b[B\r")
            term.wait_for("Undone:", 5)
            self.assertFalse((cwd / "created").exists())
            time.sleep(0.35)
            term.send("next\r")
            term.wait_for("answer!", 6)
            time.sleep(0.4)

        self.compare(
            [
                [call("bash", 1, command="echo hello > created")],
                [say("wrote")],
                [say("answer!")],
            ],
            undo,
        )

    def test_persistent_effort(self):
        def effort(term, srv, cwd):
            term.send("/effort\r")
            term.wait_for("Reasoning effort", 4)
            time.sleep(0.3)
            term.send("\x1b>" * 6 + "\r")
            time.sleep(0.4)
            term.send("draft\x1b[D!\r")
            term.wait_for("Worked for", 6)
            self.assertEqual(
                srv.requests[0]["reasoning"]["experimental"]["persistent"]["deadline"],
                "24h",
            )

        self.compare([[say("answer!")]], effort)

    def test_steer(self):
        def steer(term, srv, cwd):
            term.send("start now\r")
            self.assertTrue(srv.holding.wait(4))
            term.send("also this\r")
            term.wait_for("Worked for", 6)
            time.sleep(0.25)
            self.assertEqual(len(srv.steers), 1)
            term.send("and now?\r")
            term.wait_for("answer!", 6)
            time.sleep(0.35)
            self.assertEqual(str(srv.requests[1]["input"]).count("also this"), 1)

        self.compare(
            [
                {
                    "hold": True,
                    "output": [say("starting")],
                    "continue": [say("steered")],
                },
                [say("answer!")],
            ],
            steer,
            settings={"mid_turn_steering": True},
            endpoint=FakeResponsesWS,
        )

    def test_upgrade_refused(self):
        def fallback(term, srv, cwd):
            term.send("try an upgrade\r")
            term.wait_for("Worked for", 6)
            term.wait_for("answer!", 2)
            time.sleep(0.3)

        self.compare(
            [[say("answer!")]],
            fallback,
            settings={"mid_turn_steering": True},
            endpoint=lambda script: FakeResponsesWS(script, 405),
        )

    def test_partial(self):
        import ast
        import http.server
        import threading

        import fakes
        from parity import REFERENCE as REF

        path = REF / "tests" / "test_web_server_extras.py"
        source = path.read_text()
        fixture = next(
            n
            for n in ast.parse(source).body
            if isinstance(n, ast.ClassDef) and n.name == "Stalls"
        )
        ns = {**vars(fakes), **vars(http.server), "threading": threading}
        exec(ast.get_source_segment(source, fixture), ns)

        def stop(term, srv, cwd):
            term.send("tell me\r")
            until = time.monotonic() + 5
            while not srv.requests and time.monotonic() < until:
                time.sleep(0.025)
            self.assertTrue(srv.requests)
            time.sleep(0.25)
            term.send("\x03")
            term.wait_for("Interrupted", 5)
            time.sleep(0.15)
            term.send("what had you said?\r")
            term.wait_for("go on", 6)
            term.wait_for("Worked for", 6)
            self.assertEqual(str(srv.requests[1]["input"]).count("Half of a reply"), 1)

        self.compare(
            [None, None], stop, endpoint=lambda _: ns["Stalls"](), answer="go on"
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)

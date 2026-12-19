"""Check that account discovery and public model metadata stay separate."""

import json
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from parity import BINARY, setup


class Catalog(unittest.TestCase):
    def test_model_lists(self):
        def scenario(root, cmd):
            calls = []
            entry = dict(
                name="New",
                limit={"context": 1234, "output": 250},
                modalities={"input": ["image", "text"]},
                reasoning=True,
                cost={"input": 2, "output": 5},
                reasoning_options=[
                    {"type": "effort", "values": ["medium", "high", "fake"]}
                ],
            )

            class Provider(BaseHTTPRequestHandler):
                def log_message(self, *a):
                    pass

                def do_GET(self):
                    calls.append((self.path, self.headers.get("authorization")))
                    if self.path == "/catalog":
                        data = {
                            "openai": {"models": {"gpt-new": entry}},
                            "router": {
                                "api": "https://openrouter.ai/api/v1",
                                "models": {
                                    "openai/gpt-new": entry,
                                    "test/only": dict(
                                        entry, reasoning_options=[{"type": "toggle"}]
                                    ),
                                },
                            },
                        }
                    else:
                        data = {
                            "data": [
                                {"id": "gpt-x", "name": "Example"},
                                {"id": "gpt-z"},
                            ]
                        }
                    raw = json.dumps(data).encode()
                    self.send_response(200)
                    self.send_header("Content-type", "application/json")
                    self.end_headers()
                    self.wfile.write(raw)

            with ThreadingHTTPServer(("127.0.0.1", 0), Provider) as server:
                threading.Thread(target=server.serve_forever, daemon=True).start()
                try:
                    url = f"http://127.0.0.1:{server.server_port}"
                    cwd, home, env = setup(
                        root, dict(api_base=url, api_key_env="TEST_TOKEN")
                    )
                    outputs = []
                    for args in [[], ["--sync", "--catalog-url", url + "/catalog"]]:
                        p = subprocess.run(
                            [*cmd, "models", *args],
                            env=env,
                            cwd=cwd,
                            text=True,
                            capture_output=True,
                            timeout=10,
                        )
                        self.assertEqual(p.returncode, 0, p.stderr)
                        outputs.append(p.stdout.replace(str(root), "ROOT"))
                    self.assertEqual(
                        calls, [("/models", "Bearer a-fake-key"), ("/catalog", None)]
                    )
                    cache = json.loads((home / "models.json").read_text())
                    return outputs, cache["models"], cache["efforts"]
                finally:
                    server.shutdown()

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            py = root / "py"
            go = root / "go"
            py.mkdir()
            go.mkdir()
            self.assertEqual(
                scenario(py, [sys.executable, "-m", "freehand"]), scenario(go, [BINARY])
            )

"""Offline checks for the steering pilot. Run with python3 test_report.py."""

import contextlib
import io
import json
from pathlib import Path
import unittest

import report


class ParentActivity(unittest.TestCase):
    def test_wait_and_resumption(self):
        def worker(name, status, ms):
            return {"id": name, "status": status, "ms": ms}

        def tool(name, start, end):
            return [{"name": name, "event": "tool_start", "ms": start},
                    {"name": name, "event": "tool_end", "ms": end}]

        row = {
            "agents": [worker("a", "running", 5), worker("b", "running", 10),
                       worker("b", "done", 20), worker("a", "stopped", 30),
                       worker("a", "running", 40), worker("a", "done", 60)],
            "parent_ms": 50, "elapsed_ms": 60,
            "parent_steps": [{"event": "model_call", "ms": 1}, {"event": "usage", "ms": 15}],
            "parent_tools": tool("parallel", 15, 23) + tool("wait_agent", 23, 43),
        }
        t = report.activity(row)
        self.assertEqual((t["live"], t["model"], t["parallel"], t["wait_agent"]), (45, 10, 8, 10))
        self.assertEqual((t["tail"], t["drain"]), (0, 10))
        row.update(parent_ms=80, elapsed_ms=80)
        self.assertEqual(report.activity(row)["tail"], 20)
        row["agents"] = None
        self.assertIsNone(report.activity(row)["tail"])
        self.assertEqual(report.activity(row)["live"], 0)

    def test_incomplete_worker_lifetime(self):
        with self.assertRaisesRegex(ValueError, "never stopped"):
            report.activity({"agents": [{"id": "a", "status": "running", "ms": 5}], "elapsed_ms": 10})
        with self.assertRaisesRegex(ValueError, "outside trial"):
            report.activity({"agents": [{"id": "a", "status": "running", "ms": 15}], "elapsed_ms": 10})


class SteeringReport(unittest.TestCase):
    def setUp(self):
        data = Path(__file__).with_name("steering.jsonl").read_text()
        self.rows = [json.loads(line) for line in data.splitlines()]

    def render(self):
        with contextlib.redirect_stdout(io.StringIO()) as out:
            report.summarize(self.rows)
        return out.getvalue()

    def test_matched_trials(self):
        self.assertIn("4 trials · steering", self.render())
        self.rows[0]["time_limit_s"] += 1
        with self.assertRaisesRegex(ValueError, "expected one matched"):
            self.render()

    def test_missing_activity(self):
        self.rows[0]["parent_tools"] = []
        with self.assertRaisesRegex(ValueError, "missing tool activity"):
            self.render()

    def test_required_without_workers(self):
        single = next(r for r in self.rows if r["mode"] == "single")
        required = next(r for r in self.rows if r["mode"] == "required")
        self.rows = [dict(single, mode="required", offered_tools=required["offered_tools"])]
        text = self.render()
        self.assertIn("Required delegation was not observed", text)
        self.assertIn("| required | yes |", text)
        self.assertIn("Incomplete steering block", text)


if __name__ == "__main__":
    unittest.main()

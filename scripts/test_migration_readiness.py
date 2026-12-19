from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch


wait_for_database = runpy.run_path(
    str(Path(__file__).resolve().parents[1] / "deploy/migrate-connect.py")
)["wait_for_database"]


class MigrationReadinessTests(unittest.TestCase):
    def probe(self, *statuses):
        results = [subprocess.CompletedProcess([], status) for status in statuses]
        with patch("subprocess.run", side_effect=results) as run, patch("time.sleep") as sleep:
            env = {b"PGHOST": b"database", b"PGPASSWORD": b"test"}
            try:
                wait_for_database(env)
            finally:
                self.assertEqual(run.call_count, len(statuses))
                self.assertEqual(sleep.call_count, len(statuses) - 1)
            for call in run.call_args_list:
                self.assertEqual(call.args, (["pg_isready", "-q", "-t", "2"],))
                self.assertEqual(call.kwargs["stdin"], subprocess.DEVNULL)
                self.assertEqual(call.kwargs["env"], env)

    def test_initially_ready(self):
        self.probe(0)

    def test_transient_connection_failure_then_startup_then_ready(self):
        self.probe(2, 1, 0)

    def test_invalid_probe_fails_immediately(self):
        with self.assertRaisesRegex(SystemExit, "configuration"):
            self.probe(3)

    def test_unavailable_database_stops_before_migration(self):
        with self.assertRaisesRegex(SystemExit, "not ready"):
            self.probe(*([2] * 6))

    def test_multiple_hosts_share_the_overall_deadline(self):
        env = {b"PGHOST": b"first,second,third"}
        responses = [subprocess.CompletedProcess([], status) for status in (2, 0)]
        with patch("time.monotonic", side_effect=[100, 100, 107]), patch("time.sleep"), \
                patch("subprocess.run", side_effect=responses) as run:
            wait_for_database(env)
        self.assertEqual([call.kwargs["timeout"] for call in run.call_args_list], [30, 23])
        self.assertEqual(run.call_args.kwargs["env"], env)

    def test_probe_timeout_is_terminal(self):
        with patch("subprocess.run", side_effect=subprocess.TimeoutExpired("pg_isready", 30)) as run:
            with self.assertRaisesRegex(SystemExit, "timed out"):
                wait_for_database({})
            run.assert_called_once()

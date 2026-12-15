"""Regression coverage for missing release tooling and repeated failed inputs."""
import importlib.util
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

root = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('runner', root / 'auto-update.py')
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class VerifierTests(unittest.TestCase):
    def test_release_workflows_have_jq(self):
        self.assertIn('jq', (root / 'Dockerfile.verify').read_text().split())

    def test_cooldown_only_binds_the_exact_release_and_fork(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(runner, 'STATE', Path(tmp)):
            with patch.object(runner, 'run', side_effect=['fork', 'release']):
                session = runner.RepairSession('v1.0.0')
            deadline = time.time() + 3600
            for key, until, expected in [('fork:release', deadline, deadline),
                                         ('fix:release', deadline, None),
                                         ('fork:release', time.time() - 60, None)]:
                runner.save('repair-backoff.json', {'key': key, 'retry_after': until})
                self.assertEqual(session.retry_after(), expected)

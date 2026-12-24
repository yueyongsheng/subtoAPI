"""Run locally with python -B -m unittest test_conversation_history_disk."""

import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

from conversation_history_disk import PAUSE_MARKER, capacity, read_pause_marker


def info(used, reserved=0):
    return SimpleNamespace(f_blocks=1_000_000 + reserved, f_bfree=1_000_000 + reserved - used,
                           f_bavail=1_000_000 - used, f_frsize=1, f_favail=100)


class DiskGuardTests(unittest.TestCase):
    def test_hysteresis_and_precision(self):
        for used in (0, 699999, 700000, 779999, 780000, 799999, 800000,
                     849999, 850000, 899999, 900000, 1000000):
            for previous in (True, False):
                for reserved in (0, 50000):
                    snap = capacity(info(used, reserved), previous)
                    self.assertEqual(snap['warning'], used >= 700000)
                    self.assertEqual(snap['pause'], used >= (780000 if previous else 800000))
                    self.assertEqual(snap['prepare'], used >= 800000)
                    self.assertEqual(snap['critical'], used >= 850000)
                    self.assertEqual(snap['urgent'], used >= 900000)
                    self.assertEqual(snap['minimum_bytes_to_below_78'], max(0, used - 779999))
                    self.assertEqual(snap['minimum_bytes_to_below_80'], max(0, used - 799999))
                    self.assertEqual(snap['history_action'] == 'hold', 780000 <= used < 800000)

    def test_marker_is_read_only(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            marker = directory / PAUSE_MARKER
            self.assertFalse(read_pause_marker(directory))
            self.assertFalse(marker.exists())
            marker.touch()
            self.assertTrue(capacity(info(790000), read_pause_marker(directory))['pause'])
            self.assertFalse(capacity(info(779999), read_pause_marker(directory))['pause'])
            self.assertTrue(marker.exists())
            marker.write_bytes(b'unexpected')
            with self.assertRaises(ValueError):
                read_pause_marker(directory)
            self.assertEqual(marker.read_bytes(), b'unexpected')

    def test_invalid_capacity(self):
        for used in (-1, 1000001):
            with self.assertRaises(ValueError):
                capacity(info(used))
        sample = info(0)
        sample.f_bavail = 0
        with self.assertRaises(ValueError):
            capacity(sample)

import datetime as datetime_module
import importlib.util
import re
import types
import unittest
from pathlib import Path
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "mysql_to_pg_verify", Path(__file__).with_name("verify.py")
)
verify = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify)


class LegacyDatetime:
    @staticmethod
    def fromisoformat(value):
        match = re.search(r"\.(\d+)(?=[+-]\d{2}:\d{2}$|$)", value)
        if match and len(match.group(1)) not in (3, 6):
            raise ValueError("unsupported fractional-second precision")
        return datetime_module.datetime.fromisoformat(value)


class VerifyTimestampTests(unittest.TestCase):
    def test_normalize_postgres_fractional_seconds_on_legacy_python(self):
        with patch.object(
            verify,
            "datetime",
            types.SimpleNamespace(
                datetime=LegacyDatetime,
                timezone=datetime_module.timezone,
            ),
        ):
            self.assertEqual(
                verify.normalize_ts("2026-10-20T01:59:49.11+00:00"),
                "2026-10-20T01:59:49.110000",
            )


if __name__ == "__main__":
    unittest.main()

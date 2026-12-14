#!/usr/bin/env python3
import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import backup_dsn  # noqa: E402


class BackupDSNTests(unittest.TestCase):
    def test_database_names_and_default_users_keep_significant_whitespace(self) -> None:
        for primary, secondary in [
            ("host=pg dbname='adty'", "host=pg dbname='adty '"),
            ("host=pg dbname='adty'", "host=pg dbname=' adty'"),
            ("postgres://u:p@pg/adty", "postgres://u:p@pg/adty%20"),
            ("host=pg user='adty'", "host=pg user='adty '"),
        ]:
            with self.subTest(primary=primary, secondary=secondary):
                self.assertFalse(backup_dsn.is_same_physical_dsn(primary, secondary), "distinct log database must reach authoritative identity lookup and backup")
        self.assertTrue(backup_dsn.is_same_physical_dsn("host=pg dbname='adty '", "postgres://u:p@pg/adty%20"))

    def test_same_physical_dsn_matches_equivalent_url_and_keyword_forms(self) -> None:
        url_a = "postgres://adty:secret@127.0.0.1:5432/adty?sslmode=disable&TimeZone=Asia/Shanghai"
        url_b = "postgresql://adty:other@localhost/adty?sslmode=require&application_name=log"
        kw_c = "host=127.0.0.1 port=5432 user=adty dbname=adty sslmode=disable"
        kw_d = "host=::1 database=adty"

        self.assertTrue(backup_dsn.is_same_physical_dsn(url_a, url_b))
        self.assertTrue(backup_dsn.is_same_physical_dsn(url_a, kw_c))
        self.assertTrue(backup_dsn.is_same_physical_dsn(url_a, kw_d))
        self.assertTrue(backup_dsn.is_same_physical_dsn(url_a, ""))

    def test_same_physical_dsn_distinguishes_different_db_port_or_host(self) -> None:
        primary = "postgres://adty:secret@postgres:5432/adty?sslmode=disable"
        diff_db = "postgres://adty:secret@postgres:5432/adty_logs?sslmode=disable"
        diff_port = "postgres://adty:secret@postgres:5433/adty?sslmode=disable"
        diff_host = "postgres://adty:secret@pg-log.internal:5432/adty?sslmode=disable"

        self.assertFalse(backup_dsn.is_same_physical_dsn(primary, diff_db))
        self.assertFalse(backup_dsn.is_same_physical_dsn(primary, diff_port))
        self.assertFalse(backup_dsn.is_same_physical_dsn(primary, diff_host))

    def test_parse_dsn_rejects_malformed_inputs(self) -> None:
        for bad in ("", "   ", "postgres://u:p@h/db?bad=%ZZ", "host=abc\x00def", "not-a-kv-pair"):
            with self.assertRaises(ValueError, msg=bad):
                backup_dsn.parse_dsn_fields_pure(bad)

    def test_repeated_url_params_keep_first_value_matching_pgx(self) -> None:
        fields = backup_dsn.parse_dsn_fields_pure(
            "postgres://u:p@pg:5432/ignored?dbname=first_db&dbname=second_db"
        )
        self.assertEqual(fields["dbname"], "first_db")

    def test_service_hostaddr_or_multihost_forces_authoritative_db_check(self) -> None:
        self.assertFalse(
            backup_dsn.is_same_physical_dsn("service=primary_db", "service=log_db")
        )
        self.assertFalse(
            backup_dsn.is_same_physical_dsn(
                "host=db.internal hostaddr=10.0.0.1 dbname=adty",
                "host=db.internal hostaddr=10.0.0.2 dbname=adty",
            )
        )
        self.assertFalse(
            backup_dsn.is_same_physical_dsn(
                "postgres://u:p@pg1:5432,pg2:5432/adty",
                "postgres://u:p@pg1:5432/adty",
            )
        )
        self.assertTrue(backup_dsn.is_same_physical_dsn("service=same_db", "service=same_db"))


if __name__ == "__main__":
    unittest.main()

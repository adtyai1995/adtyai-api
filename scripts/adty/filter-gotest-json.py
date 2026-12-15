#!/usr/bin/env python3
"""Summarise go test -json input and fail closed on invalid or incomplete required-test evidence."""
import argparse
import json
import sys

MODULE = "github.com/QuantumNous/new-api"
PG18 = [
    (f"{MODULE}/model", "TestAdtyEdgeMigrationPostgres18"),
    (f"{MODULE}/controller", "TestAdtyEpayAndSiteAuthPostgreSQL18Acceptance"),
    (f"{MODULE}/model", "TestQuotaDisplayTypeDatabaseMatrix/postgres"),
    (f"{MODULE}/model", "TestUsageLogPaginationDatabaseMatrix/postgres"),
    (f"{MODULE}/model", "TestUsageLogStatisticsTimeWindowsDatabaseMatrix/postgres"),
    (f"{MODULE}/model", "TestUsageLogLegacyIndexMigrationDatabaseMatrix/postgres/primary"),
    (f"{MODULE}/model", "TestUsageLogLegacyIndexMigrationDatabaseMatrix/postgres/separate"),
    (f"{MODULE}/model", "TestChannelSupplyCostMigration"),
    (f"{MODULE}/service", "TestAdtyPG18ConcurrencySiteCloseVsWalletAndWithdraw"),
    (f"{MODULE}/service", "TestAdtyPG18ConcurrencyReferralWithdrawVsOptionUpdates"),
    (f"{MODULE}/service", "TestPartnerV2PG18RealDatabaseEndToEndAcceptance"),
    (f"{MODULE}/model", "TestPG18IntegratedStartupWithSeparateLogs"),
]
DOCS = [(f"{MODULE}/router", "TestAdtyDocsBuiltDistZeroWhiteLabelLeak")]

MODES = {"pg18": PG18, "docs": DOCS, "all": []}
ACTIONS = {"start", "run", "pause", "cont", "pass", "bench", "fail", "output", "skip"}


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mode", choices=sorted(MODES), default="all")
    return parser.parse_args()


def read_events():
    events = []
    for line_number, raw_line in enumerate(sys.stdin.buffer, 1):
        try:
            line = raw_line.decode("utf-8")
        except UnicodeDecodeError as exc:
            raise ValueError(f"line {line_number} is not valid UTF-8: {exc}") from exc
        if not line.strip():
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError as exc:
            raise ValueError(f"line {line_number} is not valid JSON: {exc}") from exc
        if not isinstance(event, dict):
            raise ValueError(f"line {line_number} JSON root must be an object")
        action = event.get("Action")
        package = event.get("Package")
        test = event.get("Test")
        if not isinstance(action, str) or action not in ACTIONS:
            raise ValueError(f"line {line_number} missing valid Action")
        if not isinstance(package, str) or not package:
            raise ValueError(f"line {line_number} missing valid Package")
        if test is not None and not isinstance(test, str):
            raise ValueError(f"line {line_number} Test must be string or null")
        if "Output" in event and not isinstance(event["Output"], str):
            raise ValueError(f"line {line_number} Output must be string")
        events.append(event)
    if not events:
        raise ValueError("empty input: no go test -json events to verify")
    return events


def summarize(mode, events):
    required = MODES[mode]
    seen = {key: set() for key in required}
    failures = []
    package_failures = set()
    counts = {"pass": 0, "fail": 0, "skip": 0}
    packages = set()
    completed_packages = {}

    for event in events:
        action = event["Action"]
        test = event.get("Test")
        package = event["Package"]
        packages.add(package)
        if not test and action in {"pass", "fail", "skip"}:
            completed_packages[package] = action
        key = (package, test)
        if key in seen and action in {"run", "pass", "fail", "skip"}:
            seen[key].add(action)
        if test and action in counts:
            counts[action] += 1
        if action == "fail":
            if test:
                failures.append(f"{package}::{test}")
            else:
                package_failures.add(package)

    print(
        f"events={len(events)} tests pass={counts['pass']} fail={counts['fail']} "
        f"skip={counts['skip']} package_fail={len(package_failures)}"
    )
    incomplete_packages = packages - completed_packages.keys()
    ok = not failures and not package_failures and not incomplete_packages
    for package in sorted(incomplete_packages):
        print("INCOMPLETE PKG:", package)
    for package, name in required:
        actions = seen[package, name]
        passed = actions == {"run", "pass"} and completed_packages.get(package) == "pass"
        print(f"[{'PASS' if passed else 'FAIL'}] {package}::{name} {sorted(actions)}")
        ok = ok and passed
    for failure in failures[:30]:
        print("FAILED TEST:", failure)
    for package in sorted(package_failures):
        print("FAILED PKG:", package)
    return 0 if ok else 1


def main():
    args = parse_args()
    try:
        events = read_events()
    except ValueError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2
    return summarize(args.mode, events)


if __name__ == "__main__":
    raise SystemExit(main())

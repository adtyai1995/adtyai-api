"""Rebuild the pinned factory sources from Git, including any previous releases."""

from pathlib import Path
import re
import subprocess
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo


# Add a revision before upgrading built-ins. A key/version must identify one source.
revisions = ["07b0df12d191faacf68c394bf16a5cd00094fb02"]
root = Path(__file__).resolve().parent.parent
sources = {}
for revision in revisions:
    paths = subprocess.check_output(
        ["git", "ls-tree", "-r", "--name-only", revision, "plugins/tasks"], cwd=root
    ).decode().splitlines()
    for path in paths:
        if not path.endswith("/plugin.js"):
            continue
        data = subprocess.check_output(["git", "show", f"{revision}:{path}"], cwd=root)
        version = re.search(rb'^  version: "([^"]+)",', data, re.MULTILINE).group(1).decode()
        name = f"{Path(path).parent.name}@{version}.js"
        if sources.setdefault(name, data) != data:
            raise ValueError(f"conflicting factory sources for {name}")

with ZipFile(root / "plugins/factory-history.zip", "w") as archive:
    for name, source in sorted(sources.items()):
        entry = ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
        entry.create_system = 3
        entry.external_attr = 0o100644 << 16
        archive.writestr(entry, source, compress_type=ZIP_DEFLATED, compresslevel=9)

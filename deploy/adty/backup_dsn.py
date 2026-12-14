#!/usr/bin/env python3
"""PostgreSQL DSN normalization, pg_dump command emission, and physical-DB equivalence checks."""
from __future__ import annotations

import ctypes
import ctypes.util
import os
import re
import shlex
import sys
from urllib.parse import parse_qsl, unquote, urlsplit


class _PQConninfoOption(ctypes.Structure):
    _fields_ = [
        (name, ctypes.c_char_p)
        for name in ("keyword", "envvar", "compiled", "val", "label", "dispchar")
    ] + [("dispsize", ctypes.c_int)]


_PGX_ONLY_KEYS = {
    "statement_cache_capacity",
    "description_cache_capacity",
    "default_query_exec_mode",
}

_PGX_UNSUPPORTED_KEYS = {
    "min_protocol_version",
    "max_protocol_version",
    "krbspn",
}

_LOOPBACK_HOSTS = {"localhost", "127.0.0.1", "::1"}


def parse_dsn_fields_pure(raw: str) -> dict[str, str]:
    """Parse PostgreSQL URL or keyword=value DSN without requiring libpq (pure logic for unit tests)."""
    text = raw.removesuffix("\n")
    if not text.strip() or "\x00" in text:
        raise ValueError("empty or null-byte DSN")
    if text.startswith(("postgres://", "postgresql://")):
        base, _, query = text.partition("?")
        if re.search(r"%(?![0-9a-fA-F]{2})", query):
            raise ValueError("invalid percent-encoding in DSN query")
        parsed = urlsplit(base)
        fields: dict[str, str] = {}
        if parsed.username is not None:
            fields["user"] = unquote(parsed.username)
        if parsed.password is not None:
            fields["password"] = unquote(parsed.password)
        hostport = parsed.netloc.rsplit("@", 1)[-1]
        if "," in hostport:
            # Multi-host PostgreSQL URI (e.g. pg1:5432,pg2:5432); preserve raw host list
            # so callers defer to authoritative pg_control_system() identity checks.
            fields["host"] = unquote(hostport)
        else:
            if parsed.hostname is not None:
                fields["host"] = unquote(parsed.hostname)
            if parsed.port is not None:
                fields["port"] = str(parsed.port)
        db = unquote(parsed.path.lstrip("/"))
        if db:
            fields["dbname"] = db
        # pgx uses the first value of a repeated URL parameter.
        for key, value in reversed(parse_qsl(query, keep_blank_values=True, errors="strict")):
            fields["dbname" if key == "database" else key] = value
        return fields

    fields = {}
    token = re.compile(
        r"""\s*([^\s=]+)\s*=\s*('(?:\\.|[^'\\])*'|(?!')(?:\\.|[^\s\\])*)""",
        re.ASCII | re.DOTALL,
    )
    remaining = text
    while remaining.strip():
        match = token.match(remaining)
        if not match:
            raise ValueError("invalid keyword=value DSN syntax")
        key = match[1]
        value = match[2]
        if value.startswith("'"):
            value = value[1:-1]
        fields["dbname" if key == "database" else key] = value.replace("\\\\", "\\").replace("\\'", "'")
        remaining = remaining[match.end() :]
    return fields


def normalize_dsn_identity(raw: str) -> tuple[str, str, str]:
    """Return canonical (host, port, dbname) tuple to detect equivalent physical databases."""
    fields = parse_dsn_fields_pure(raw)
    raw_host = (fields.get("host") or fields.get("hostaddr") or "localhost").strip().lower()
    if raw_host.startswith("[") and raw_host.endswith("]"):
        raw_host = raw_host[1:-1]
    if raw_host in _LOOPBACK_HOSTS or raw_host == "":
        norm_host = "127.0.0.1"
    else:
        norm_host = raw_host
    norm_port = (fields.get("port") or "5432").strip()
    # libpq database/user values are identifiers, not display text. Quoted or
    # percent-encoded whitespace is significant and can name another database.
    norm_db = fields.get("dbname") or fields.get("user") or "postgres"
    return (norm_host, norm_port, norm_db)


def _dsn_requires_authoritative_db_check(fields: dict[str, str]) -> bool:
    """Return True when static host/port/dbname comparison cannot safely prove DB equivalence."""
    if any(fields.get(k, "").strip() for k in ("service", "servicefile", "hostaddr")):
        return True
    if "," in fields.get("host", "") or "," in fields.get("port", ""):
        return True
    return False


def is_same_physical_dsn(primary_dsn: str, log_dsn: str) -> bool:
    """Return True when log_dsn is empty or statically provably points to the same physical DB as primary_dsn."""
    if not log_dsn or not log_dsn.strip():
        return True
    if primary_dsn.strip() == log_dsn.strip():
        return True
    primary_fields = parse_dsn_fields_pure(primary_dsn)
    log_fields = parse_dsn_fields_pure(log_dsn)
    if _dsn_requires_authoritative_db_check(primary_fields) or _dsn_requires_authoritative_db_check(log_fields):
        return False
    return normalize_dsn_identity(primary_dsn) == normalize_dsn_identity(log_dsn)


def keyword_dsn(fields: dict[str, str]) -> str:
    if any("\x00" in value for value in fields.values()):
        raise ValueError("null byte in DSN field")
    return " ".join(
        key + "='" + value.replace("\\", "\\\\").replace("'", "\\'") + "'"
        for key, value in fields.items()
    )


def _load_libpq():
    library = ctypes.util.find_library("pq")
    if not library:
        raise ValueError("libpq not found")
    pq = ctypes.CDLL(library)
    pq.PQconninfoParse.argtypes = [ctypes.c_char_p, ctypes.POINTER(ctypes.c_void_p)]
    pq.PQconninfoParse.restype = ctypes.POINTER(_PQConninfoOption)
    pq.PQconninfoFree.argtypes = [ctypes.POINTER(_PQConninfoOption)]
    pq.PQfreemem.argtypes = [ctypes.c_void_p]
    pq.PQconndefaults.restype = ctypes.POINTER(_PQConninfoOption)
    return pq


def _parse_libpq(pq, raw: str) -> dict[str, str]:
    error = ctypes.c_void_p()
    options = pq.PQconninfoParse(raw.encode(), ctypes.byref(error))
    if not options:
        if error.value:
            pq.PQfreemem(error)
        raise ValueError("PQconninfoParse failed")
    fields: dict[str, str] = {}
    try:
        index = 0
        while options[index].keyword:
            option = options[index]
            if option.val is not None:
                fields[option.keyword.decode()] = option.val.decode()
            index += 1
    finally:
        pq.PQconninfoFree(options)
    return fields


def emit_shell_command(raw: str, mode: str) -> str:
    """Validate DSN via libpq and emit a shell script running pg_dump or psql identity probe."""
    pq = _load_libpq()
    text = raw.removesuffix("\n")
    if not text.strip() or "\x00" in text:
        raise ValueError("empty or null-byte DSN")

    if text.startswith(("postgres://", "postgresql://")):
        base, _, query = text.partition("?")
        fields = _parse_libpq(pq, base)
        if re.search(r"%(?![0-9a-fA-F]{2})", query):
            raise ValueError("invalid percent-encoding")
        for key, value in reversed(parse_qsl(query, keep_blank_values=True, errors="strict")):
            fields["dbname" if key == "database" else key] = value
    else:
        fields = parse_dsn_fields_pure(text)

    defaults = pq.PQconndefaults()
    if not defaults:
        raise ValueError("PQconndefaults failed")
    connection_keys: set[str] = set()
    try:
        index = 0
        while defaults[index].keyword:
            connection_keys.add(defaults[index].keyword.decode())
            index += 1
    finally:
        pq.PQconninfoFree(defaults)

    # PG18 clients support this even when Debian's host parser is libpq15/16.
    connection_keys.add("sslnegotiation")
    for key in _PGX_ONLY_KEYS:
        fields.pop(key, None)
    servicefile = fields.pop("servicefile", None)
    runtime_options: list[str] = []
    for key in list(fields):
        if key in connection_keys:
            continue
        if key in _PGX_UNSUPPORTED_KEYS or not re.fullmatch(
            r"[A-Za-z_][A-Za-z_0-9]*(?:\.[A-Za-z_][A-Za-z_0-9]*)*", key
        ):
            raise ValueError(f"unsupported DSN option: {key}")
        value = fields.pop(key)
        escaped = re.sub(r"([\\\s])", r"\\\1", key + "=" + value, flags=re.ASCII)
        runtime_options.append("-c " + escaped)
    if runtime_options:
        fields["options"] = " ".join(filter(None, (fields.get("options", ""), *runtime_options)))

    negotiation = fields.pop("sslnegotiation", None)
    if negotiation not in (None, "postgres", "direct"):
        raise ValueError("invalid sslnegotiation")
    if negotiation == "direct" and fields.get("sslmode", "prefer") == "prefer":
        fields["sslmode"] = "require"
    fields = _parse_libpq(pq, keyword_dsn(fields))
    if negotiation is not None:
        fields["sslnegotiation"] = negotiation
    password = fields.pop("password", "")
    if fields.get("sslpassword"):
        raise ValueError("sslpassword unsupported")

    lines: list[str] = []
    if servicefile is not None:
        if "\x00" in servicefile:
            raise ValueError("null byte in servicefile")
        lines.append("export PGSERVICEFILE=" + shlex.quote(servicefile))
    lines.append("export PGPASSWORD=" + shlex.quote(password))
    quoted_dsn = shlex.quote(keyword_dsn(fields))
    if mode == "dump":
        lines.append("exec pg_dump --format=custom --dbname=" + quoted_dsn)
    elif mode == "identity":
        lines.append(
            "exec psql -v ON_ERROR_STOP=1 -At -F '|' --dbname="
            + quoted_dsn
            + " -c \"SELECT system_identifier, current_database() FROM pg_control_system()\""
        )
    else:
        raise ValueError(f"unknown mode: {mode}")
    return "\n".join(lines) + "\n"


def _main(argv: list[str]) -> int:
    if len(argv) < 2:
        sys.stderr.write("Usage: backup_dsn.py <dump|identity|same>\n")
        return 2
    cmd = argv[1]
    try:
        if cmd in ("dump", "identity"):
            raw = os.fdopen(3, "rb").read().decode()
            sys.stdout.write(emit_shell_command(raw, cmd))
            return 0
        if cmd == "same":
            primary = os.fdopen(3, "rb").read().decode()
            secondary = os.fdopen(4, "rb").read().decode()
            return 0 if is_same_physical_dsn(primary, secondary) else 1
        sys.stderr.write(f"backup: unknown backup_dsn command: {cmd}\n")
        return 2
    except Exception:
        sys.stderr.write(
            "backup: PostgreSQL connection parsing failed; python3 and libpq are required\n"
        )
        return 2


if __name__ == "__main__":
    raise SystemExit(_main(sys.argv))

#!/usr/bin/env python3
"""Separate authenticated key recovery package; private recovery keys stay offline."""
from __future__ import annotations

import argparse
from datetime import datetime, timedelta, timezone
import json
import os
import posixpath
import re
import stat
from pathlib import Path
import subprocess
import sys


class _DERReader:
    """Read the small, fixed DER envelope emitted by this backup format."""
    def __init__(self, data: bytes):
        self.data = data
        self.offset = 0

    def read(self, tag: int) -> bytes:
        start = self.offset
        if start + 2 > len(self.data) or self.data[start] != tag:
            raise ValueError('unsupported key recovery envelope')
        size = self.data[start + 1]
        start += 2
        if size & 0x80:
            count = size & 0x7f
            if not 1 <= count <= 4 or start + count > len(self.data) or self.data[start] == 0:
                raise ValueError('invalid key recovery DER length')
            size = int.from_bytes(self.data[start:start + count], 'big')
            start += count
            if size < 128:
                raise ValueError('noncanonical key recovery DER length')
        end = start + size
        if end > len(self.data):
            raise ValueError('truncated key recovery envelope')
        self.offset = end
        return self.data[start:end]

    def end(self) -> None:
        if self.offset != len(self.data):
            raise ValueError('unexpected key recovery envelope data')


def _validate_envelope(data: bytes) -> None:
    # CVE-2026-34182 affects CMS authentication in older OpenSSL builds.
    # Require exactly our AuthEnvelopedData/AES-256-GCM profile before decrypting,
    # including the full 128-bit MAC; OpenSSL alone is not the format validator.
    root = _DERReader(data)
    content = _DERReader(root.read(0x30))
    root.end()
    if content.read(0x06) != bytes.fromhex('2a864886f70d0109100117'):
        raise ValueError('key recovery requires authenticated CMS')
    wrapped = _DERReader(content.read(0xa0))
    content.end()
    envelope = _DERReader(wrapped.read(0x30))
    wrapped.end()
    if envelope.read(0x02) != b'\x00' or not envelope.read(0x31):
        raise ValueError('unsupported key recovery recipients')
    encrypted = _DERReader(envelope.read(0x30))
    if encrypted.read(0x06) != bytes.fromhex('2a864886f70d010701'):
        raise ValueError('unsupported key recovery content type')
    algorithm = _DERReader(encrypted.read(0x30))
    if algorithm.read(0x06) != bytes.fromhex('60864801650304012e'):
        raise ValueError('key recovery requires AES-256-GCM')
    parameters = _DERReader(algorithm.read(0x30))
    algorithm.end()
    if len(parameters.read(0x04)) != 12 or parameters.read(0x02) != b'\x10':
        raise ValueError('key recovery requires a 128-bit GCM tag')
    parameters.end()
    if not encrypted.read(0x80):
        raise ValueError('empty key recovery ciphertext')
    encrypted.end()
    if len(envelope.read(0x04)) != 16:
        raise ValueError('key recovery requires a 128-bit GCM tag')
    envelope.end()


def _remote_target(value: str) -> tuple[str, str, str]:
    # Require SSH rsync destinations with absolute paths. Shell syntax and
    # relative home paths are not stable identities for separation checks.
    match = re.fullmatch(r'(?P<user>[A-Za-z0-9_][A-Za-z0-9_.-]*)@(?P<host>\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9][A-Za-z0-9_.-]*):(?P<path>/[A-Za-z0-9_./-]*)', value)
    if not match:
        raise ValueError('backup targets require explicit SSH account, host and absolute path')
    return (match['user'], match['host'].lower().rstrip('.'), posixpath.normpath('/' + match['path'].lstrip('/')))


def validate_remotes(database: str, keys: str) -> None:
    if _remote_target(database) == _remote_target(keys):
        raise ValueError('database and key backups require separate remote targets')


def _openssl(args: list[str], data: bytes) -> bytes:
    result = subprocess.run(['openssl', 'cms', *args], input=data,
                            capture_output=True, timeout=60, check=False)
    if result.returncode:
        raise ValueError('key recovery cryptographic operation failed')
    return result.stdout


def _validate(keys: object) -> dict[str, str]:
    if not isinstance(keys, dict) or set(keys) != {'SESSION_SECRET', 'CRYPTO_SECRET'}:
        raise ValueError('invalid key recovery content')
    if any(not isinstance(value, str) or len(value) < 32 or '\x00' in value
           for value in keys.values()) or keys['SESSION_SECRET'] == keys['CRYPTO_SECRET']:
        raise ValueError('invalid key recovery content')
    return keys


def _write_new(path: Path, data: bytes) -> None:
    # Never replace an existing file, including a symlink supplied as an output.
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, 'O_NOFOLLOW', 0), 0o600)
    try:
        with os.fdopen(fd, 'wb') as output:
            output.write(data)
            output.flush()
            os.fsync(output.fileno())
    except BaseException:
        path.unlink(missing_ok=True)
        raise


def seal(keys: dict[str, str], certificate: Path, output: Path) -> None:
    payload = json.dumps({'version': 1, 'created_at': datetime.now(
        timezone(timedelta(hours=8), 'Asia/Shanghai')).isoformat(timespec='seconds'),
        'keys': _validate(keys)}, ensure_ascii=False).encode()
    encrypted = _openssl(['-encrypt', '-binary', '-aes-256-gcm', '-outform', 'DER',
                          '-recip', str(certificate), '-keyopt', 'rsa_padding_mode:oaep',
                          '-keyopt', 'rsa_oaep_md:sha256'], payload)
    _validate_envelope(encrypted)
    _write_new(output, encrypted)


def restore(package: Path, certificate: Path, private_key: Path, output: Path,
            passphrase_file: Path | None = None) -> None:
    with package.open('rb') as source:
        encrypted = source.read(1024 * 1024 + 1)
    if len(encrypted) > 1024 * 1024:
        raise ValueError('key recovery package too large')
    _validate_envelope(encrypted)
    args = ['-decrypt', '-binary', '-inform', 'DER', '-recip', str(certificate),
            '-inkey', str(private_key)]
    if passphrase_file is not None:
        info = passphrase_file.stat()
        if not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077:
            raise ValueError('private recovery passphrase file must be owner-only')
        args += ['-passin', 'file:' + str(passphrase_file)]
    else:
        args += ['-passin', 'pass:']
    plaintext = _openssl(args, encrypted)
    payload = json.loads(plaintext)
    if not isinstance(payload, dict) or payload.get('version') != 1:
        raise ValueError('unsupported key recovery package')
    _validate(payload.get('keys'))
    _write_new(output, plaintext)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='command', required=True)
    backup = commands.add_parser('backup')
    backup.add_argument('--deploy-dir', type=Path, required=True)
    backup.add_argument('--certificate', type=Path, required=True)
    backup.add_argument('--output', type=Path, required=True)
    recover = commands.add_parser('restore')
    recover.add_argument('--package', type=Path, required=True)
    recover.add_argument('--certificate', type=Path, required=True)
    recover.add_argument('--private-key', type=Path, required=True)
    recover.add_argument('--passphrase-file', type=Path)
    recover.add_argument('--output', type=Path, required=True)
    remotes = commands.add_parser('validate-remotes')
    remotes.add_argument('--database', required=True)
    remotes.add_argument('--keys', required=True)
    args = parser.parse_args()
    if args.command == 'backup':
        result = subprocess.run(['docker', 'compose', '-f', str(args.deploy_dir / 'docker-compose.yml'),
            'exec', '-T', 'adtyai-api', 'sh', '-c',
            'printf "%s\\000%s" "$SESSION_SECRET" "$CRYPTO_SECRET"'],
            check=True, capture_output=True, timeout=30)
        values = result.stdout.decode().split('\x00')
        if len(values) != 2:
            raise ValueError('cannot read running API recovery keys')
        seal(dict(zip(['SESSION_SECRET', 'CRYPTO_SECRET'], values)), args.certificate, args.output)
    elif args.command == 'restore':
        restore(args.package, args.certificate, args.private_key, args.output, args.passphrase_file)
    else:
        validate_remotes(args.database, args.keys)


if __name__ == '__main__':
    try:
        main()
    except Exception:
        # Never print subprocess output, plaintext payloads, environment or keys.
        print('key recovery operation failed; check inputs, permissions and recovery key', file=sys.stderr)
        sys.exit(1)

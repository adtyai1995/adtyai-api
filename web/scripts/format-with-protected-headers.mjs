/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { spawnSync } from 'node:child_process'
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, relative } from 'node:path'

const mode = process.argv[2]

if (mode !== '--check' && mode !== '--write') {
  console.error(
    'Usage: node scripts/format-with-protected-headers.mjs --check|--write'
  )
  process.exit(2)
}

const root = process.cwd()
const excludedDirs = new Set([
  '.git',
  '.tanstack',
  'build',
  'coverage',
  'dist',
  'node_modules',
])
const headerExtensions = new Set([
  '.cjs',
  '.cts',
  '.js',
  '.jsx',
  '.mjs',
  '.mts',
  '.ts',
  '.tsx',
])
const protectedHeaderPattern =
  /^\/\*\nCopyright \(C\)[\s\S]*?QuantumNous[\s\S]*?\*\/\n+/

function extensionOf(path) {
  const index = path.lastIndexOf('.')
  return index === -1 ? '' : path.slice(index)
}

function resolveOxfmtBin() {
  const localBin = join(
    root,
    'node_modules',
    '.bin',
    process.platform === 'win32' ? 'oxfmt.cmd' : 'oxfmt'
  )
  return existsSync(localBin) ? localBin : 'oxfmt'
}

function walk(dir, files = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!excludedDirs.has(entry.name)) {
        walk(join(dir, entry.name), files)
      }
      continue
    }

    if (entry.isFile()) {
      files.push(join(dir, entry.name))
    }
  }

  return files
}

function stripProtectedHeaders(files) {
  const headers = new Map()

  for (const file of files) {
    if (!headerExtensions.has(extensionOf(file))) {
      continue
    }

    const content = readFileSync(file, 'utf8')
    const match = content.match(protectedHeaderPattern)
    if (!match) {
      continue
    }

    headers.set(file, match[0])
    writeFileSync(file, content.slice(match[0].length))
  }

  return headers
}

function restoreProtectedHeaders(headers) {
  for (const [file, header] of headers) {
    const content = readFileSync(file, 'utf8').replace(/^\n+/, '')
    if (!content.startsWith(header)) {
      writeFileSync(file, header + content)
    }
  }
}

function runReadOnlyCheck(files) {
  const scratchDir = mkdtempSync(join(tmpdir(), 'adty-oxfmt-check-'))
  try {
    for (const cfgFile of ['.oxfmtrc.json', '.gitignore']) {
      const src = join(root, cfgFile)
      if (existsSync(src)) {
        copyFileSync(src, join(scratchDir, cfgFile))
      }
    }

    const originals = new Map()
    for (const file of files) {
      const rel = relative(root, file)
      const dest = join(scratchDir, rel)
      mkdirSync(dirname(dest), { recursive: true })
      const raw = readFileSync(file)
      if (headerExtensions.has(extensionOf(file))) {
        const text = raw.toString('utf8')
        const match = text.match(protectedHeaderPattern)
        if (match) {
          const stripped = Buffer.from(text.slice(match[0].length), 'utf8')
          writeFileSync(dest, stripped)
          originals.set(rel, {
            raw,
            header: match[0],
            dest,
          })
          continue
        }
      }
      writeFileSync(dest, raw)
      originals.set(rel, { raw, header: null, dest })
    }

    const result = spawnSync(
      resolveOxfmtBin(),
      ['-c', '.oxfmtrc.json', '--ignore-path', '.gitignore', '--write', '.'],
      {
        cwd: scratchDir,
        stdio: 'inherit',
      }
    )
    let exitCode = result.status ?? 1
    if (exitCode !== 0) {
      return exitCode
    }

    const changed = []
    for (const [rel, entry] of originals) {
      let current = readFileSync(entry.dest)
      if (entry.header) {
        const body = current.toString('utf8').replace(/^\n+/, '')
        current = Buffer.from(entry.header + body, 'utf8')
      }
      if (!entry.raw.equals(current)) {
        changed.push(rel)
      }
    }
    if (changed.length > 0) {
      console.error('Format issues found in protected-header-safe check:')
      for (const file of changed) {
        console.error(file)
      }
      exitCode = 1
    }
    return exitCode
  } finally {
    rmSync(scratchDir, { recursive: true, force: true })
  }
}

const files = walk(root).filter(
  (file) => statSync(file).size < 10 * 1024 * 1024
)

if (mode === '--check') {
  process.exit(runReadOnlyCheck(files))
}

let headers = new Map()
let exitCode = 0

try {
  headers = stripProtectedHeaders(files)
  const result = spawnSync(
    resolveOxfmtBin(),
    ['-c', '.oxfmtrc.json', '--ignore-path', '.gitignore', '--write', '.'],
    {
      cwd: root,
      stdio: 'inherit',
    }
  )
  exitCode = result.status ?? 1
  restoreProtectedHeaders(headers)
} finally {
  restoreProtectedHeaders(headers)
}

process.exit(exitCode)

// Pure-logic unit tests for ADTY engineering gate and release scripts (TOOL-10).
// Run via: node --test scripts/adty/adty_scripts_test.mjs
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

import {
  decodeAnchor,
  isPlaceholderPath,
  listRepoFiles,
  slugifyHeading,
} from './doc-refs.mjs'
import { isLikelyUntranslated } from '../../web/scripts/sync-i18n.mjs'

const scriptDir = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(scriptDir, '..', '..')
const hasBash = process.platform !== 'win32'

test('doc-refs pure helpers: slugifyHeading, decodeAnchor, isPlaceholderPath', () => {
  assert.equal(slugifyHeading('1. Hello `World` [Link](a.md) ### '), '1-hello-world-link')
  assert.equal(slugifyHeading('中文 标题 & Test'), '中文-标题--test')
  assert.equal(decodeAnchor('%E4%B8%AD%E6%96%87'), '中文')
  assert.equal(decodeAnchor('%ZZ-bad'), '%zz-bad')

  assert.equal(isPlaceholderPath('foo/bar.go'), true)
  assert.equal(isPlaceholderPath('path/to/your-file.ts'), true)
  assert.equal(isPlaceholderPath('.cursor/rules.md'), true)
  assert.equal(isPlaceholderPath('@/lib/api.ts'), true)
  assert.equal(isPlaceholderPath('service/adty_site_close.go'), false)
  assert.equal(isPlaceholderPath('web/src/lib/api.ts'), false)
})

test('doc-refs listRepoFiles fails loudly on broken git repo and walks non-git directories', () => {
  const scratch = mkdtempSync(path.join(tmpdir(), 'adty-doc-refs-test-'))
  try {
    // 1) Empty directory without .git must fail loudly rather than silently returning [].
    assert.throws(() => listRepoFiles(scratch), /0 files/)

    // 2) Directory without .git with real files walks them cleanly.
    writeFileSync(path.join(scratch, 'README.md'), '# ok\n')
    mkdirSync(path.join(scratch, 'node_modules'), { recursive: true })
    writeFileSync(path.join(scratch, 'node_modules', 'ignored.js'), '// skip\n')
    const walked = listRepoFiles(scratch)
    assert.deepEqual(walked, ['README.md'])

    // 3) Broken .git directory must NOT be swallowed; it must throw.
    writeFileSync(path.join(scratch, '.git'), 'gitdir: /nonexistent/broken/gitdir\n')
    assert.throws(() => listRepoFiles(scratch), /git ls-files failed/)
  } finally {
    rmSync(scratch, { recursive: true, force: true })
  }
})

test('i18n-check / sync-i18n isLikelyUntranslated catches English prose and preserves technical tokens', () => {
  assert.equal(
    isLikelyUntranslated({ locale: 'zh', baseValue: 'Save settings', value: 'Save settings' }),
    true
  )
  assert.equal(
    isLikelyUntranslated({ locale: 'zh', baseValue: 'Payment failed', value: 'Payment failed' }),
    true
  )
  assert.equal(
    isLikelyUntranslated({ locale: 'zh', baseValue: 'Save settings', value: '保存设置' }),
    false
  )
  assert.equal(
    isLikelyUntranslated({ locale: 'zh', baseValue: 'API Key', value: 'API 密钥' }),
    false
  )
  assert.equal(
    isLikelyUntranslated({ locale: 'zh', baseValue: 'USD', value: 'USD' }),
    false
  )
})

test('go-test-packages.sh enumerates root module packages and excludes relaykit/web/docs-site', { skip: !hasBash }, () => {
  const res = spawnSync('bash', [path.join(scriptDir, 'go-test-packages.sh')], {
    cwd: repoRoot,
    encoding: 'utf8',
  })
  assert.equal(res.status, 0, res.stderr)
  const pkgs = res.stdout
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean)
  assert.ok(pkgs.includes('.'), 'must include root package .')
  assert.ok(pkgs.includes('./service/...'), 'must include ./service/...')
  assert.ok(pkgs.includes('./pkg/...'), 'must include ./pkg/...')
  assert.ok(!pkgs.some((p) => p.includes('relaykit')), 'must exclude standalone relaykit module')
  assert.ok(!pkgs.some((p) => p.includes('web') || p.includes('docs-site')), 'must exclude frontend/docs')
})

test('verify-prod-images.sh accepts immutable sha-7 tags and rejects latest/main/foreign images', { skip: !hasBash }, () => {
  const script = path.join(scriptDir, 'verify-prod-images.sh')
  const ok = spawnSync(
    'bash',
    [
      script,
      'ghcr.io/adtyai1995/adtyai-api:sha-22c79e2',
      'ghcr.io/adtyai1995/adtyai-edge:sha-9bf3e0e',
    ],
    { encoding: 'utf8' }
  )
  assert.equal(ok.status, 0, ok.stderr)

  for (const bad of [
    'ghcr.io/adtyai1995/adtyai-api:latest',
    'ghcr.io/adtyai1995/adtyai-api:main',
    'ghcr.io/adtyai1995/adtyai-api:merge-feature',
    'ghcr.io/adtyai1995/adtyai-api:sha-22C79E2',
    'ghcr.io/adtyai1995/adtyai-api:sha-22c79e',
    'ghcr.io/other/adtyai-api:sha-22c79e2',
  ]) {
    const res = spawnSync('bash', [script, bad], { encoding: 'utf8' })
    assert.notEqual(res.status, 0, `expected failure for ${bad}`)
  }

  const scratch = mkdtempSync(path.join(tmpdir(), 'adty-verify-img-'))
  try {
    const envOk = path.join(scratch, 'ok.env')
    writeFileSync(
      envOk,
      'ADTY_IMAGE=ghcr.io/adtyai1995/adtyai-api:sha-abcdef0\nEDGE_IMAGE=ghcr.io/adtyai1995/adtyai-edge:sha-1234567\n'
    )
    assert.equal(spawnSync('bash', [script, '--env-file', envOk], { encoding: 'utf8' }).status, 0)

    const envBad = path.join(scratch, 'bad.env')
    writeFileSync(envBad, 'ADTY_IMAGE=ghcr.io/adtyai1995/adtyai-api:latest\n')
    assert.notEqual(spawnSync('bash', [script, '--env-file', envBad], { encoding: 'utf8' }).status, 0)
  } finally {
    rmSync(scratch, { recursive: true, force: true })
  }
})

test('promote-main-image.sh rejects malformed digest or commit SHA before calling gh', { skip: !hasBash }, () => {
  const script = path.join(scriptDir, 'promote-main-image.sh')
  const badDigest = spawnSync('bash', [script, 'sha256:not-a-valid-digest'], {
    env: {
      ...process.env,
      GITHUB_REPOSITORY: 'adtyai1995/adtyai-api',
      GITHUB_SHA: '0123456789abcdef0123456789abcdef01234567',
    },
    encoding: 'utf8',
  })
  assert.notEqual(badDigest.status, 0)
  assert.match(badDigest.stderr, /Invalid image digest or commit SHA/)

  const badSha = spawnSync('bash', [script, `sha256:${'a'.repeat(64)}`], {
    env: {
      ...process.env,
      GITHUB_REPOSITORY: 'adtyai1995/adtyai-api',
      GITHUB_SHA: 'shortsha',
    },
    encoding: 'utf8',
  })
  assert.notEqual(badSha.status, 0)
  assert.match(badSha.stderr, /Invalid image digest or commit SHA/)
})

test('run-go-tests.sh rejects GOFLAGS that silently filter or skip tests', { skip: !hasBash }, () => {
  const script = path.join(scriptDir, 'run-go-tests.sh')
  for (const flags of ['-run=^$', '-skip=TestFoo', '-short', '-v -run None']) {
    const res = spawnSync('bash', [script, '--', '.'], {
      cwd: repoRoot,
      env: { ...process.env, GOFLAGS: flags },
      encoding: 'utf8',
    })
    assert.notEqual(res.status, 0, `expected GOFLAGS rejection for ${flags}`)
    assert.match(res.stderr, /refusing GOFLAGS/)
  }
})

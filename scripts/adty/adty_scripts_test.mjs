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
import {
  extractBlock,
  placeholderSignature,
  readStringExpr,
  readStringOrTernaryExpr,
  stripComments,
} from '../../web/scripts/adty/i18n-check-lib.mjs'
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

test('i18n-check stripComments drops comments but keeps strings and line numbers', () => {
  assert.equal(stripComments('a // note\nb'), 'a \nb')
  // A block comment disappears but its line breaks stay, so later line numbers hold.
  assert.equal(stripComments('a /* x\ny */ b'), 'a \n b')
  // Comment markers inside a string are text, not comments.
  assert.equal(stripComments("const u = 'http://x' // tail"), "const u = 'http://x' ")
  assert.equal(stripComments('t("a/*b*/c")'), 't("a/*b*/c")')
  // In a Go raw string a backslash does not escape the closing backtick.
  const goSource = 'a := `x\\` // c\nb'
  assert.equal(stripComments(goSource, true), 'a := `x\\` \nb')
  // In JavaScript it does, so the string runs on and nothing after it is a comment.
  assert.equal(stripComments(goSource, false), goSource)
})

test('i18n-check readStringExpr reads literals and concatenations and refuses everything else', () => {
  assert.equal(readStringExpr('   \'x\',', 0)?.value, 'x')
  assert.equal(readStringExpr("'Hello' + \" world\")", 0)?.value, 'Hello world')
  assert.equal(readStringExpr("'x'", 0)?.value, 'x')
  assert.equal(readStringExpr("'it\\'s',", 0)?.value, "it's")
  assert.equal(readStringExpr("'a\\nb'\n", 0)?.value, 'a\nb')
  assert.equal(readStringExpr("'\\u00e9'", 0)?.value, 'é')
  assert.equal(readStringExpr("'\\u{1F600}'", 0)?.value, '😀')
  // Not a plain string: a variable operand, another operator, an interpolation.
  assert.equal(readStringExpr("'a' + name)", 0), null)
  assert.equal(readStringExpr("'a' || 'b')", 0), null)
  assert.equal(readStringExpr('`a${b}`', 0), null)
  assert.equal(readStringExpr('name', 0), null)
  assert.equal(readStringExpr("'unterminated", 0), null)
})

test('i18n-check readStringOrTernaryExpr returns every literal a conditional can produce', () => {
  assert.deepEqual(readStringOrTernaryExpr("'A')", 0), ['A'])
  assert.deepEqual(readStringOrTernaryExpr("cond ? 'A' : 'B')", 0), ['A', 'B'])
  assert.deepEqual(readStringOrTernaryExpr("a ? 'A' : b ? 'B' : 'C')", 0), ['A', 'B', 'C'])
  assert.deepEqual(readStringOrTernaryExpr("a?.b ? 'A' : 'B')", 0), ['A', 'B'])
  // A branch that is not a literal makes the whole expression unreadable.
  assert.deepEqual(readStringOrTernaryExpr("cond ? x : 'B')", 0), [])
  assert.deepEqual(readStringOrTernaryExpr("cond ? 'A' : y)", 0), [])
  assert.deepEqual(readStringOrTernaryExpr("a ?? 'x')", 0), [])
  assert.deepEqual(readStringOrTernaryExpr('value)', 0), [])
})

test('i18n-check extractBlock returns the balanced braces after a marker', () => {
  assert.equal(
    extractBlock("const M = { a: '}', b: { c: 1 } }; after", 'const M'),
    "{ a: '}', b: { c: 1 } }"
  )
  assert.equal(extractBlock("const M = { a: 'x\\'}' } tail", 'const M'), "{ a: 'x\\'}' }")
  assert.equal(extractBlock('const M = { a: 1', 'const M'), '{ a: 1')
  assert.equal(extractBlock('const M = 1', 'const M'), '')
  assert.equal(extractBlock('const N = { a: 1 }', 'const M'), '')
})

test('i18n-check placeholderSignature compares placeholder sets regardless of order', () => {
  assert.equal(placeholderSignature('{{b}} and {{a}}'), '{{a}}|{{b}}')
  assert.equal(placeholderSignature('{{b}} and {{a}}'), placeholderSignature('先 {{a}} 再 {{b}}'))
  assert.equal(placeholderSignature('no placeholders'), '')
  assert.equal(placeholderSignature('{single} brace'), '')
  // A dropped, added or repeated placeholder changes the signature.
  assert.notEqual(placeholderSignature('{{a}} {{b}}'), placeholderSignature('{{a}}'))
  assert.notEqual(placeholderSignature('{{a}} {{a}}'), placeholderSignature('{{a}}'))
  assert.notEqual(placeholderSignature('{{a}}'), placeholderSignature('{{ a }}'))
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

test('filter-gotest-json.py enforces all 12 PG18 tests and rejects skips or missing entries', () => {
  const pyBin = ['python3', 'python'].find(
    (cmd) => spawnSync(cmd, ['--version'], { encoding: 'utf8' }).status === 0
  )
  assert.ok(pyBin, 'python3 or python must be available')
  const script = path.join(scriptDir, 'filter-gotest-json.py')
  const mod = 'github.com/QuantumNous/new-api'
  const required = [
    [`${mod}/model`, 'TestAdtyEdgeMigrationPostgres18'],
    [`${mod}/controller`, 'TestAdtyEpayAndSiteAuthPostgreSQL18Acceptance'],
    [`${mod}/model`, 'TestQuotaDisplayTypeDatabaseMatrix/postgres'],
    [`${mod}/model`, 'TestUsageLogPaginationDatabaseMatrix/postgres'],
    [`${mod}/model`, 'TestUsageLogStatisticsTimeWindowsDatabaseMatrix/postgres'],
    [`${mod}/model`, 'TestUsageLogLegacyIndexMigrationDatabaseMatrix/postgres/primary'],
    [`${mod}/model`, 'TestUsageLogLegacyIndexMigrationDatabaseMatrix/postgres/separate'],
    [`${mod}/model`, 'TestChannelSupplyCostMigration'],
    [`${mod}/service`, 'TestAdtyPG18ConcurrencySiteCloseVsWalletAndWithdraw'],
    [`${mod}/service`, 'TestAdtyPG18ConcurrencyReferralWithdrawVsOptionUpdates'],
    [`${mod}/service`, 'TestPartnerV2PG18RealDatabaseEndToEndAcceptance'],
    [`${mod}/model`, 'TestPG18IntegratedStartupWithSeparateLogs'],
  ]
  const buildStream = (override = {}) => {
    const events = []
    const pkgs = new Set()
    for (const [pkg, name] of required) {
      pkgs.add(pkg)
      if (override.omit === name) continue
      events.push({ Action: 'run', Package: pkg, Test: name })
      events.push({ Action: override.skip === name ? 'skip' : 'pass', Package: pkg, Test: name })
    }
    for (const pkg of pkgs) {
      events.push({ Action: override.failPkg === pkg ? 'fail' : 'pass', Package: pkg })
    }
    return events.map((e) => JSON.stringify(e)).join('\n') + '\n'
  }

  const passRes = spawnSync(pyBin, [script, '--mode', 'pg18'], {
    input: buildStream(),
    encoding: 'utf8',
  })
  assert.equal(passRes.status, 0, passRes.stdout + passRes.stderr)
  assert.equal((passRes.stdout.match(/^\[PASS\] /gm) || []).length, 12)

  const skipRes = spawnSync(pyBin, [script, '--mode', 'pg18'], {
    input: buildStream({ skip: 'TestPG18IntegratedStartupWithSeparateLogs' }),
    encoding: 'utf8',
  })
  assert.notEqual(skipRes.status, 0)

  const omitRes = spawnSync(pyBin, [script, '--mode', 'pg18'], {
    input: buildStream({ omit: 'TestPartnerV2PG18RealDatabaseEndToEndAcceptance' }),
    encoding: 'utf8',
  })
  assert.notEqual(omitRes.status, 0)

  const pkgFailRes = spawnSync(pyBin, [script, '--mode', 'pg18'], {
    input: buildStream({ failPkg: `${mod}/service` }),
    encoding: 'utf8',
  })
  assert.notEqual(pkgFailRes.status, 0)
})

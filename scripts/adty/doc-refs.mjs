// adtyai-api 文档与代码路径引用一致性检查：文档必须跟着代码走。
//
//   node scripts/adty/doc-refs.mjs            检查全部现存工程文档与规范中的仓库路径、Markdown 相对链接与页内标题锚点
//   node scripts/adty/doc-refs.mjs --strict   同上（兼容 CI / makefile 严格模式参数）
//   node scripts/adty/doc-refs.mjs --verbose  额外打印扫描统计
//
// 扫描范围：
//   - 显式必检文档（缺失时报错）：AGENTS.md、CLAUDE.md、README.md、README.en.md、PRODUCT.md、DESIGN.md、
//     web/AGENTS.md、web/src/features/reseller/owner/content/manual.zh-CN.md、
//     web/src/features/reseller/owner/content/manual.en.md
//   - 目录递归：docs/**/*.md、.agents/**/*.md
//
// 检查内容：
//   1. Markdown 相对文件链接 [text](path) 必须指向存在的仓库文件。
//   2. Markdown 页内/跨文件标题锚点 [text](#anchor) 与 [text](path.md#anchor) 必须匹配目标文档中的真实标题。
//   3. 正文与行内代码中的仓库代码/配置/脚本/文档路径引用必须指向存在的仓库文件
//      （自动跳过服务器绝对路径 /etc/...、URL、fenced 代码块中的示例脚本以及含占位符的虚拟路径）。
//
// 有错时退出码 1。
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = import.meta.dirname
const repoRoot = path.resolve(scriptDir, '..', '..')
const USAGE = '用法：node scripts/adty/doc-refs.mjs [--verbose] [--strict]'

const REQUIRED_DOC_FILES = [
  'AGENTS.md',
  'CLAUDE.md',
  'README.md',
  'README.en.md',
  'PRODUCT.md',
  'DESIGN.md',
  'web/AGENTS.md',
  'web/src/features/reseller/owner/content/manual.zh-CN.md',
  'web/src/features/reseller/owner/content/manual.en.md',
]
const DOC_SCAN_DIRS = ['docs', '.agents']

const REF_EXTENSIONS = new Set([
  'go',
  'ts',
  'tsx',
  'js',
  'jsx',
  'sh',
  'mjs',
  'mts',
  'json',
  'yml',
  'yaml',
  'css',
  'py',
  'conf',
  'inc',
  'md',
  'txt',
])

// 至少带一个 /，避免把 go.mod、package.json 这种无路径前缀的词当作相对路径；扩展名再按集合过滤。
const REF_PATTERN = /(?:\.{0,2}\/)?[A-Za-z0-9_@.-]+(?:\/[A-Za-z0-9_@.-]+)+\.[A-Za-z0-9]+/g
const MD_LINK_PATTERN = /!?\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g

// 明显属于示例/占位符/IDE 个人配置/临时脚手架的路径（非仓库内应长期存在的源码文件）。
const PLACEHOLDER_PATH_PATTERNS = [
  /(?:^|\/)(?:xxx|example|sample|your[-_]|my[-_]|foo|bar)\b/i,
  /(?:^|\/)(?:add-missing-keys|find-missing-keys|find-untranslated)\.mjs$/,
  /^\.(?:cursor|vscode|claude)\//,
  /^@\/.+/,
]

const problems = []
const headingSlugCache = new Map()

function problem(file, line, message) {
  problems.push({ file, line, message })
}

function toPosix(relPath) {
  return relPath.split(path.sep).join('/')
}

function collectMarkdownFiles(dirRel, out) {
  const absDir = path.join(repoRoot, dirRel)
  if (!existsSync(absDir)) return
  for (const entry of readdirSync(absDir, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === '.git') continue
    const rel = path.join(dirRel, entry.name)
    if (entry.isDirectory()) {
      collectMarkdownFiles(rel, out)
    } else if (entry.isFile() && entry.name.endsWith('.md')) {
      out.push(toPosix(rel))
    }
  }
}

function collectDocFiles() {
  const files = new Set(REQUIRED_DOC_FILES)
  const scanned = []
  for (const dirRel of DOC_SCAN_DIRS) {
    collectMarkdownFiles(dirRel, scanned)
  }
  for (const rel of scanned) {
    files.add(rel)
  }
  return [...files].sort()
}

const WALK_SKIP_DIRS = new Set(['.git', 'node_modules', 'dist', 'build', 'coverage', '.tanstack'])

function walkRepoFiles(rootDir, relDir = '', out = []) {
  const absDir = relDir ? path.join(rootDir, relDir) : rootDir
  for (const entry of readdirSync(absDir, { withFileTypes: true })) {
    if (WALK_SKIP_DIRS.has(entry.name)) continue
    const rel = relDir ? `${relDir}/${entry.name}` : entry.name
    if (entry.isDirectory()) {
      walkRepoFiles(rootDir, rel, out)
    } else if (entry.isFile()) {
      out.push(rel)
    }
  }
  return out
}

export function listRepoFiles(rootDir = repoRoot, options = {}) {
  const { requireGit = false } = options
  const hasGitDir = existsSync(path.join(rootDir, '.git'))
  if (hasGitDir || requireGit) {
    let output
    try {
      output = execFileSync(
        'git',
        ['ls-files', '-z', '--cached', '--others', '--exclude-standard'],
        {
          cwd: rootDir,
          encoding: 'utf8',
          maxBuffer: 64 * 1024 * 1024,
        }
      )
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error)
      throw new Error(`git ls-files failed in ${rootDir}: ${detail}`)
    }
    return output
      .split('\0')
      .filter((rel) => rel !== '' && existsSync(path.join(rootDir, rel)))
  }
  const files = walkRepoFiles(rootDir)
  if (files.length === 0) {
    throw new Error(`repository file scan returned 0 files in ${rootDir}`)
  }
  return files
}

function addSuffixes(target, files) {
  for (const file of files) {
    const parts = file.split('/')
    for (let index = 0; index < parts.length; index += 1) {
      target.add(parts.slice(index).join('/'))
    }
  }
}

export function isPlaceholderPath(reference) {
  return PLACEHOLDER_PATH_PATTERNS.some((pattern) => pattern.test(reference))
}

function referenceExists(reference, docFile, fileSuffixes) {
  const candidates = [
    path.join(repoRoot, reference),
    path.join(repoRoot, 'web', reference),
    path.resolve(repoRoot, path.dirname(docFile), reference),
  ]
  for (const candidate of candidates) {
    if (existsSync(candidate)) {
      return true
    }
  }
  return fileSuffixes.has(reference)
}

export function slugifyHeading(rawHeading) {
  let text = rawHeading.trim()
  // Strip trailing closing ATX hashes
  text = text.replace(/\s+#+\s*$/, '')
  // Replace inline links [label](url) with label
  text = text.replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
  // Strip inline formatting characters
  text = text.replace(/[`*_~]/g, '')
  text = text.trim().toLowerCase()
  // Match GitHub-flavored Markdown heading slugification (Unicode letters/numbers, spaces, hyphens, underscores; each space becomes one hyphen)
  text = text.replace(/[^\p{L}\p{N} _-]/gu, '')
  text = text.replace(/ /g, '-')
  return text
}

function getHeadingSlugs(absPath) {
  if (headingSlugCache.has(absPath)) {
    return headingSlugCache.get(absPath)
  }
  const slugs = new Set()
  if (!existsSync(absPath) || !statSync(absPath).isFile()) {
    headingSlugCache.set(absPath, slugs)
    return slugs
  }
  const counts = new Map()
  const lines = readFileSync(absPath, 'utf8').split(/\r?\n/)
  let inFence = false
  for (const line of lines) {
    const trimmed = line.trimStart()
    if (/^(`{3,}|~{3,})/.test(trimmed)) {
      inFence = !inFence
      continue
    }
    if (inFence) continue
    const m = /^#{1,6}\s+(.+)$/.exec(trimmed)
    if (!m) continue
    const base = slugifyHeading(m[1])
    if (!base) continue
    const seen = counts.get(base) || 0
    counts.set(base, seen + 1)
    slugs.add(seen === 0 ? base : `${base}-${seen}`)
  }
  headingSlugCache.set(absPath, slugs)
  return slugs
}

export function decodeAnchor(rawAnchor) {
  try {
    return decodeURIComponent(rawAnchor).toLowerCase()
  } catch {
    return rawAnchor.toLowerCase()
  }
}

function checkMarkdownLinks(docFile, line, lineNumber) {
  let linkCount = 0
  let anchorCount = 0
  for (const match of line.matchAll(MD_LINK_PATTERN)) {
    const rawTarget = match[1].trim()
    if (!rawTarget || /^[a-z][a-z0-9+.-]*:/i.test(rawTarget)) {
      continue
    }

    const hashIdx = rawTarget.indexOf('#')
    const beforeHash = hashIdx >= 0 ? rawTarget.slice(0, hashIdx) : rawTarget
    const rawAnchor = hashIdx >= 0 ? rawTarget.slice(hashIdx + 1) : ''
    const cleanTarget = beforeHash.split('?')[0]

    if (!cleanTarget && rawAnchor) {
      anchorCount += 1
      const targetAbs = path.join(repoRoot, docFile)
      const slugs = getHeadingSlugs(targetAbs)
      const anchor = decodeAnchor(rawAnchor)
      if (!slugs.has(anchor)) {
        problem(docFile, lineNumber, `Markdown 页内锚点不存在：${rawTarget}`)
      }
      continue
    }

    if (!cleanTarget || cleanTarget.startsWith('/')) {
      continue
    }
    linkCount += 1
    const resolved = path.resolve(repoRoot, path.dirname(docFile), cleanTarget)
    const fromRoot = path.join(repoRoot, cleanTarget)
    let targetAbs = null
    if (existsSync(resolved)) {
      targetAbs = resolved
    } else if (existsSync(fromRoot)) {
      targetAbs = fromRoot
    } else {
      problem(docFile, lineNumber, `Markdown 链接目标不存在：${rawTarget}`)
      continue
    }

    if (rawAnchor && targetAbs.endsWith('.md') && statSync(targetAbs).isFile()) {
      anchorCount += 1
      const slugs = getHeadingSlugs(targetAbs)
      const anchor = decodeAnchor(rawAnchor)
      if (!slugs.has(anchor)) {
        problem(docFile, lineNumber, `Markdown 链接锚点不存在：${rawTarget}`)
      }
    }
  }
  return { linkCount, anchorCount }
}

function checkDocs(docFiles, repoFiles, verbose) {
  const fileSuffixes = new Set()
  addSuffixes(fileSuffixes, repoFiles)

  let referenceCount = 0
  let linkCount = 0
  let anchorCount = 0
  let absoluteCount = 0
  let urlCount = 0
  let skippedPlaceholderCount = 0

  for (const docFile of docFiles) {
    const absolute = path.join(repoRoot, docFile)
    if (!existsSync(absolute) || !statSync(absolute).isFile()) {
      problem(docFile, 1, '文档不存在')
      continue
    }

    const lines = readFileSync(absolute, 'utf8').split(/\r?\n/)
    let inFence = false

    for (const [index, line] of lines.entries()) {
      const trimmed = line.trimStart()
      if (/^(`{3,}|~{3,})/.test(trimmed)) {
        inFence = !inFence
        continue
      }
      if (inFence) {
        continue
      }

      const lineNumber = index + 1
      const linkStats = checkMarkdownLinks(docFile, line, lineNumber)
      linkCount += linkStats.linkCount
      anchorCount += linkStats.anchorCount

      for (const match of line.matchAll(REF_PATTERN)) {
        const raw = match[0]
        const extension = raw.slice(raw.lastIndexOf('.') + 1).toLowerCase()
        if (!REF_EXTENSIONS.has(extension)) {
          continue
        }
        // 服务器绝对路径（如 /etc/nginx/...、/opt/adtyai/...）不是仓库文件。
        if (raw.startsWith('/')) {
          absoluteCount += 1
          continue
        }
        // 紧跟协议或 www. 的 URL 不是仓库文件。
        const before = line.slice(0, match.index)
        if (/(?:[a-z][a-z0-9+.-]*:\/\/|www\.|ghcr\.io\/|github\.com\/)\S*$/i.test(before)) {
          urlCount += 1
          continue
        }
        // 忽略像 e.g./path 或前缀为 / 的片段（如 /opt/adtyai/deploy/... 被剥离首斜杠后）。
        if (match.index > 0 && line[match.index - 1] === '/') {
          absoluteCount += 1
          continue
        }
        // 跳过 Go import 路径与 npm scope（如 github.com/...、@tanstack/...）。
        if (/^(?:github\.com|golang\.org|gorm\.io|gopkg\.in)\//.test(raw)) {
          urlCount += 1
          continue
        }

        const reference = raw.replace(/^\.\//, '')
        if (isPlaceholderPath(reference)) {
          skippedPlaceholderCount += 1
          continue
        }

        referenceCount += 1
        if (referenceExists(reference, docFile, fileSuffixes)) {
          continue
        }
        problem(docFile, lineNumber, `引用的文件不存在：${raw}`)
      }
    }
  }

  if (verbose) {
    console.log(
      `doc-refs: 扫描 ${docFiles.length} 篇文档、${referenceCount} 处路径引用、${linkCount} 处相对链接、${anchorCount} 处标题锚点；` +
        `跳过绝对路径 ${absoluteCount} 处、URL ${urlCount} 处、占位路径 ${skippedPlaceholderCount} 处`
    )
  }
}

function runCLI(argv) {
  let verbose = false
  let requireGit = false
  for (const arg of argv) {
    if (arg === '--verbose') {
      verbose = true
    } else if (arg === '--strict') {
      // 精简版始终采用严格模式，保留 --strict 兼容 CI 与脚本调用。
    } else if (arg === '--require-git') {
      requireGit = true
    } else {
      console.error(USAGE)
      process.exit(2)
    }
  }

  let repoFiles
  try {
    repoFiles = listRepoFiles(repoRoot, { requireGit })
  } catch (error) {
    console.error(`doc-refs: ${error instanceof Error ? error.message : String(error)}`)
    process.exit(1)
  }

  const docFiles = collectDocFiles()
  checkDocs(docFiles, repoFiles, verbose)

  for (const item of problems) {
    console.error(`${item.file}:${item.line} - ${item.message}`)
  }
  if (problems.length > 0) {
    console.error(`doc-refs: ${problems.length} problem(s)`)
    process.exit(1)
  }
  console.log(`doc-refs: 0 problem(s) (${docFiles.length} docs checked)`)
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  runCLI(process.argv.slice(2))
}

// adtyai-api 的文档漂移检查：文档必须跟着代码走。
//
//   node scripts/adty/doc-refs.mjs            和 makefile 的 check-docs、CI 用的一样
//   node scripts/adty/doc-refs.mjs --verbose  额外打印通过项统计
//   node scripts/adty/doc-refs.mjs --strict   删除清单漏项也算失败（默认只 WARN）
//   node scripts/adty/doc-refs.mjs --since=<rev>  只检查 <rev>..HEAD 之间删掉的文件
//
// 两类检查：
//   一、文档里引用的仓库文件必须存在。文档里的路径常常只写文件名后面几段（表格里的
//       `lib/address.ts`）或者写成 `{a.ts,b.tsx}`，所以除了仓库根目录和 web/ 下的精确路径，
//       还按路径结尾在仓库文件里找；`/opt/...` 这种服务器上的绝对路径不查。
//       已删文件在文档里出现是正常的（upstream-touchpoints.md 记的就是删了什么），
//       路径在 docs/adty/deleted-paths.txt 里的不再报。
//   二、docs/adty/deleted-paths.txt 必须覆盖最近删掉且当前已不在工作区的文件（默认只警告，
//       加 --strict 才失败）；同时反向守卫：清单中登记的任意路径若仍存在于工作区则直接报错。
//
// 有错时退出码 1。豁免清单是 scripts/adty/doc-refs-allow.txt，修完以后要清空。
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import path from 'node:path'

const scriptDir = import.meta.dirname
const repoRoot = path.resolve(scriptDir, '..', '..')
const allowListPath = path.join(scriptDir, 'doc-refs-allow.txt')
const deletedListPath = path.join(repoRoot, 'docs/adty/deleted-paths.txt')
const DEFAULT_DEPTH = 200
const USAGE =
  '用法：node scripts/adty/doc-refs.mjs [--verbose] [--strict] [--since=<rev>]（也可以用环境变量 DOC_REFS_SINCE）'

// 这些文档要跟着代码走。别的 README 暂时不查，先只看主文档。
const DOC_FILES = [
  'docs/adty/features.md',
  'docs/adty/deploy.md',
  'docs/adty/conventions.md',
  'docs/adty/upstream-merge.md',
  'docs/adty/upstream-touchpoints.md',
  'docs/authentication.md',
  'AGENTS.md',
  'web/AGENTS.md',
  'README.md',
]

const REF_EXTENSIONS = new Set(['go', 'ts', 'tsx', 'sh', 'mjs', 'json', 'yml', 'yaml', 'css'])
// 至少带一个 /，避免把 go.mod、package.json 这种当路径；扩展名在过滤时再判断。
const REF_PATTERN = /(?:\.{0,2}\/)?[A-Za-z0-9_@.-]+(?:\/[A-Za-z0-9_@.-]+)+\.[A-Za-z0-9]+/g

const problems = []
const warnings = []

function problem(file, line, message, details = []) {
  problems.push({ file, line, message, details })
}

function warning(file, line, message, details = []) {
  warnings.push({ file, line, message, details })
}

function readText(file) {
  return readFileSync(file, 'utf8')
}

function readAllowList() {
  const docPaths = []
  if (!existsSync(allowListPath)) {
    return { docPaths }
  }
  for (const raw of readText(allowListPath).split(/\r?\n/)) {
    const line = raw.trim()
    if (line === '' || line.startsWith('#') || line.startsWith('openapi:')) {
      continue
    }
    docPaths.push(line)
  }
  return { docPaths }
}

// 仓库里的文件（含还没 git add 的新文件），用来按路径结尾查找文档里缩写过的引用。
function listRepoFiles() {
  try {
    const output = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
      cwd: repoRoot,
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
    })
    return output.split('\0').filter(Boolean)
  } catch {
    return []
  }
}

function addSuffixes(target, files) {
  for (const file of files) {
    const parts = file.split('/')
    for (let index = 0; index < parts.length; index += 1) {
      target.add(parts.slice(index).join('/'))
    }
  }
}

function readDeletedPathList() {
  const files = new Set()
  const dirs = []
  const suffixes = new Set()
  if (!existsSync(deletedListPath)) {
    return { files, dirs, suffixes }
  }
  for (const raw of readText(deletedListPath).split(/\r?\n/)) {
    const line = raw.trim()
    if (line === '' || line.startsWith('#')) {
      continue
    }
    if (line.endsWith('/')) {
      dirs.push(line)
    } else {
      files.add(line)
    }
  }
  addSuffixes(suffixes, files)
  return { files, dirs, suffixes }
}

// 文档里的路径是不是回指一个已删文件（这些文档就是在记删除）。
function isDeletedReference(reference, deleted) {
  return (
    deleted.files.has(reference) ||
    deleted.suffixes.has(reference) ||
    deleted.dirs.some((dir) => reference.startsWith(dir) || dir.startsWith(`${reference}/`))
  )
}

function isAllowedDocReference(reference, allow) {
  return allow.docPaths.some((entry) => {
    if (entry === reference || reference.endsWith(`/${entry}`) || entry.endsWith(`/${reference}`)) {
      return true
    }
    // 豁免清单只写文件名时，按文件名匹配
    return !entry.includes('/') && path.posix.basename(reference) === entry
  })
}

// 文档引用是否指向一个真实文件：仓库根目录、web/ 下、按路径结尾都算。
function referenceExists(reference, docFile, fileSuffixes) {
  const candidates = [path.join(repoRoot, reference), path.join(repoRoot, 'web', reference)]
  if (reference.startsWith('./') || reference.startsWith('../')) {
    candidates.push(path.resolve(repoRoot, path.dirname(docFile), reference))
  }
  for (const candidate of candidates) {
    if (existsSync(candidate)) {
      return true
    }
  }
  return fileSuffixes.has(reference)
}

function checkDocReferences(repoFiles, deleted, allow) {
  const fileSuffixes = new Set()
  addSuffixes(fileSuffixes, repoFiles)
  let referenceCount = 0
  let absoluteCount = 0
  let urlCount = 0
  let deletedCount = 0
  let allowedCount = 0

  for (const docFile of DOC_FILES) {
    const absolute = path.join(repoRoot, docFile)
    if (!existsSync(absolute)) {
      problem(docFile, 1, '文档不存在')
      continue
    }
    const lines = readText(absolute).split(/\r?\n/)
    for (const [index, line] of lines.entries()) {
      for (const match of line.matchAll(REF_PATTERN)) {
        const raw = match[0]
        const extension = raw.slice(raw.lastIndexOf('.') + 1)
        if (!REF_EXTENSIONS.has(extension)) {
          continue
        }
        // 服务器上的绝对路径（/opt/adtyai/...）不是仓库文件
        if (raw.startsWith('/')) {
          absoluteCount += 1
          continue
        }
        // 链接里的 URL 不是仓库文件
        const before = line.slice(0, match.index)
        if (/(?:[a-z][a-z0-9+.-]*:\/\/|www\.)\S*$/i.test(before)) {
          urlCount += 1
          continue
        }
        referenceCount += 1
        const reference = raw.replace(/^\.\//, '')
        if (referenceExists(reference, docFile, fileSuffixes)) {
          continue
        }
        if (isDeletedReference(reference, deleted)) {
          deletedCount += 1
          continue
        }
        if (isAllowedDocReference(reference, allow)) {
          allowedCount += 1
          continue
        }
        problem(docFile, index + 1, `引用的文件不存在：${raw}`)
      }
    }
  }

  if (verbose) {
    console.log(
      `文档路径：${DOC_FILES.length} 个文档、${referenceCount} 处引用；` +
        `跳过服务器绝对路径 ${absoluteCount} 处、URL ${urlCount} 处、已删文件 ${deletedCount} 处；` +
        `豁免清单命中 ${allowedCount} 处`
    )
  }
}

// ---------- 检查二：删除清单必须覆盖已删文件，且不得包含实存路径 ----------

function checkDeletedPaths(repoFiles) {
  if (!existsSync(deletedListPath)) {
    problem('docs/adty/deleted-paths.txt', 1, '文件不存在')
    return
  }
  const args = ['log', '--diff-filter=D', '--name-only', '--pretty=format:']
  if (since) {
    args.push(`${since}..HEAD`)
  } else {
    args.push(`--max-count=${DEFAULT_DEPTH}`, 'HEAD')
  }
  let output
  try {
    output = execFileSync('git', args, { cwd: repoRoot, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 })
  } catch (error) {
    problem('docs/adty/deleted-paths.txt', 1, `git log 跑不起来：${error.message}`)
    return
  }
  const deletedFiles = [
    ...new Set(
      output
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter((file) => file !== '' && !existsSync(path.join(repoRoot, file)))
    ),
  ]
  const listed = new Set()
  const listedDirs = []
  let liveConflicts = 0
  for (const [index, line] of readText(deletedListPath).split(/\r?\n/).entries()) {
    const entry = line.trim()
    if (entry === '' || entry.startsWith('#')) {
      continue
    }
    if (entry.endsWith('/')) {
      listedDirs.push(entry)
      const dirPath = path.join(repoRoot, entry.slice(0, -1))
      const hasLiveFiles =
        repoFiles.some((file) => file.startsWith(entry)) ||
        (existsSync(dirPath) && readdirSync(dirPath).length > 0)
      if (hasLiveFiles) {
        liveConflicts += 1
        problem('docs/adty/deleted-paths.txt', index + 1, `已删清单中的目录仍存在于工作区：${entry}`)
      }
    } else {
      listed.add(entry)
      if (existsSync(path.join(repoRoot, entry))) {
        liveConflicts += 1
        problem('docs/adty/deleted-paths.txt', index + 1, `已删清单中的路径仍存在于工作区：${entry}`)
      }
    }
  }
  const missing = deletedFiles.filter(
    (file) => !listed.has(file) && !listedDirs.some((dir) => file.startsWith(dir))
  )
  const range = since ? `${since}..HEAD` : `最近 ${DEFAULT_DEPTH} 个提交`
  if (verbose) {
    console.log(
      `删除清单：${range} 删了 ${deletedFiles.length} 个文件，清单覆盖 ${deletedFiles.length - missing.length} 个，` +
        `实存冲突 ${liveConflicts} 条`
    )
  }
  if (missing.length === 0) {
    return
  }
  const message = `删除清单漏了 ${missing.length} 个已删文件（${range}）`
  const details = missing.slice(0, 50).map((file) => `  ${file}`)
  if (missing.length > 50) {
    details.push(`  ……还有 ${missing.length - 50} 个`)
  }
  if (strict) {
    problem('docs/adty/deleted-paths.txt', 1, message, details)
  } else {
    warning('docs/adty/deleted-paths.txt', 1, message, details)
  }
}

// ---------- 入口 ----------

let verbose = false
let strict = false
let since = process.env.DOC_REFS_SINCE ?? ''
const args = process.argv.slice(2)
for (let index = 0; index < args.length; index += 1) {
  const arg = args[index]
  if (arg === '--verbose') {
    verbose = true
  } else if (arg === '--strict') {
    strict = true
  } else if (arg.startsWith('--since=')) {
    since = arg.slice('--since='.length)
  } else if (arg === '--since') {
    since = args[index + 1] ?? ''
    index += 1
  } else {
    console.error(USAGE)
    process.exit(2)
  }
}
if (since === '' && process.env.DOC_REFS_SINCE) {
  since = process.env.DOC_REFS_SINCE
}

const allow = readAllowList()
const deleted = readDeletedPathList()
const repoFiles = listRepoFiles()
checkDocReferences(repoFiles, deleted, allow)
checkDeletedPaths(repoFiles)

for (const item of warnings) {
  console.error(`WARN ${item.file}:${item.line} - ${item.message}`)
  for (const detail of item.details) {
    console.error(detail)
  }
}
for (const item of problems) {
  console.error(`${item.file}:${item.line} - ${item.message}`)
  for (const detail of item.details) {
    console.error(detail)
  }
}
if (problems.length > 0) {
  console.error(`doc-refs: ${problems.length} problem(s)`)
  process.exit(1)
}
console.log(`doc-refs: 0 problem(s)`)

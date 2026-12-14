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
// Pure source-scanning helpers of the i18n integrity check (i18n-check.mjs):
// comment stripping, string-literal and ternary reading, brace-block extraction
// and `{{placeholder}}` signatures. They only look at their arguments, which is
// what lets scripts/adty/adty_scripts_test.mjs test them directly.

export function stripComments(src, isGo = false) {
  let out = ''
  let i = 0
  const n = src.length
  while (i < n) {
    const ch = src[i]
    const next = src[i + 1]
    if (ch === '/' && next === '/') {
      while (i < n && src[i] !== '\n') i++
      continue
    }
    if (ch === '/' && next === '*') {
      i += 2
      while (i < n && !(src[i] === '*' && src[i + 1] === '/')) {
        if (src[i] === '\n') out += '\n'
        i++
      }
      i += 2
      continue
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      const quote = ch
      out += ch
      i++
      while (i < n) {
        const c = src[i]
        out += c
        if (c === '\\' && !(isGo && quote === '`')) {
          if (i + 1 < n) {
            out += src[i + 1]
            i += 2
            continue
          }
        }
        if (c === quote) {
          i++
          break
        }
        i++
      }
      continue
    }
    out += ch
    i++
  }
  return out
}

function unescapeStr(raw, quote) {
  if (quote === '`') return raw
  let out = ''
  for (let i = 0; i < raw.length; i++) {
    if (raw[i] === '\\' && i + 1 < raw.length) {
      const nx = raw[i + 1]
      if (nx === 'n') {
        out += '\n'
        i++
      } else if (nx === 'r') {
        out += '\r'
        i++
      } else if (nx === 't') {
        out += '\t'
        i++
      } else if (nx === '\\') {
        out += '\\'
        i++
      } else if (nx === '"') {
        out += '"'
        i++
      } else if (nx === "'") {
        out += "'"
        i++
      } else if (nx === 'u' && raw[i + 2] === '{') {
        const close = raw.indexOf('}', i + 3)
        if (close > i + 3) {
          out += String.fromCodePoint(
            Number.parseInt(raw.slice(i + 3, close), 16)
          )
          i = close
        } else {
          out += nx
          i++
        }
      } else if (nx === 'u' && i + 5 < raw.length) {
        out += String.fromCharCode(Number.parseInt(raw.slice(i + 2, i + 6), 16))
        i += 5
      } else {
        out += nx
        i++
      }
    } else {
      out += raw[i]
    }
  }
  return out
}

function readStringLiteral(src, start) {
  const quote = src[start]
  if (quote !== "'" && quote !== '"' && quote !== '`') return null
  let i = start + 1
  let raw = ''
  while (i < src.length) {
    const c = src[i]
    if (c === '\\' && quote !== '`') {
      if (i + 1 < src.length) {
        raw += c + src[i + 1]
        i += 2
        continue
      }
    }
    if (c === quote) {
      if (quote === '`' && raw.includes('${')) return null
      return { value: unescapeStr(raw, quote), end: i + 1 }
    }
    raw += c
    i++
  }
  return null
}

export function readStringExpr(src, start) {
  let i = start
  while (i < src.length && /\s/.test(src[i])) i++
  const first = readStringLiteral(src, i)
  if (!first) return null
  let value = first.value
  i = first.end
  while (true) {
    let j = i
    while (j < src.length && /\s/.test(src[j])) j++
    if (src[j] !== '+') break
    j++
    while (j < src.length && /\s/.test(src[j])) j++
    const next = readStringLiteral(src, j)
    if (!next) return null
    value += next.value
    i = next.end
  }
  let k = i
  while (k < src.length && /\s/.test(src[k])) k++
  const delim = src[k]
  if (delim && ![',', ')', '}', ']', ';', '\n', ':'].includes(delim)) {
    return null
  }
  return { value, end: i }
}

export function readStringOrTernaryExpr(src, start) {
  const direct = readStringExpr(src, start)
  if (direct) return [direct.value]
  let i = start
  let parenDepth = 0
  let bracketDepth = 0
  let braceDepth = 0
  let qMark = -1
  while (i < src.length) {
    const c = src[i]
    if (c === "'" || c === '"' || c === '`') {
      const lit = readStringLiteral(src, i)
      if (!lit) {
        // Advance past template literals containing `${...}` without breaking scan.
        i++
        while (i < src.length) {
          if (src[i] === '\\' && c !== '`') {
            i += 2
            continue
          }
          if (src[i] === c) {
            i++
            break
          }
          i++
        }
        continue
      }
      i = lit.end
      continue
    }
    if (c === '(') parenDepth++
    else if (c === ')') {
      if (parenDepth === 0) break
      parenDepth--
    } else if (c === '[') bracketDepth++
    else if (c === ']') {
      if (bracketDepth === 0) break
      bracketDepth--
    } else if (c === '{') braceDepth++
    else if (c === '}') {
      if (braceDepth === 0) break
      braceDepth--
    } else if (
      parenDepth === 0 &&
      bracketDepth === 0 &&
      braceDepth === 0 &&
      (c === ',' || c === ';')
    ) {
      break
    } else if (
      parenDepth === 0 &&
      bracketDepth === 0 &&
      braceDepth === 0 &&
      c === '?' &&
      src[i + 1] !== '?' &&
      src[i + 1] !== '.'
    ) {
      qMark = i
      break
    }
    i++
  }
  if (qMark === -1) return []
  const consequent = readStringExpr(src, qMark + 1)
  if (!consequent) return []
  let colonIdx = consequent.end
  while (colonIdx < src.length && /\s/.test(src[colonIdx])) colonIdx++
  if (src[colonIdx] !== ':') return []
  const altValues = readStringOrTernaryExpr(src, colonIdx + 1)
  if (altValues.length === 0) return []
  return [consequent.value, ...altValues]
}

export function extractBlock(cleaned, marker) {
  const idx = cleaned.indexOf(marker)
  if (idx === -1) return ''
  const braceStart = cleaned.indexOf('{', idx)
  if (braceStart === -1) return ''
  let depth = 0
  let inStr = null
  for (let i = braceStart; i < cleaned.length; i++) {
    const c = cleaned[i]
    if (inStr) {
      if (c === '\\' && inStr !== '`') {
        i++
        continue
      }
      if (c === inStr) inStr = null
      continue
    }
    if (c === "'" || c === '"' || c === '`') {
      inStr = c
      continue
    }
    if (c === '{') depth++
    else if (c === '}') {
      depth--
      if (depth === 0) return cleaned.slice(braceStart, i + 1)
    }
  }
  return cleaned.slice(braceStart)
}

export function placeholderSignature(str) {
  return (str.match(/\{\{[^{}]+\}\}/g) ?? []).sort().join('|')
}

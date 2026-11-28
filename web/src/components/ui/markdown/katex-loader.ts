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

export type KatexModule = typeof import('katex')
export type KatexRenderer = KatexModule['renderToString']

let loadedKatexRender: KatexRenderer | null = null
let katexLoadPromise: Promise<KatexRenderer | null> | null = null

const MATH_SYNTAX_PATTERN = /\$|\\\(|\\\[|(?:```|~~~)\s*(?:math|katex|latex)\b/i

export function containsMathSyntax(markdown: string): boolean {
  return MATH_SYNTAX_PATTERN.test(markdown)
}

export function getLoadedKatexRenderer(): KatexRenderer | null {
  return loadedKatexRender
}

function resolveKatexRenderer(
  katexModule: KatexModule & { default?: KatexModule }
): KatexRenderer | null {
  if (typeof katexModule.renderToString === 'function') {
    return katexModule.renderToString.bind(katexModule)
  }
  if (typeof katexModule.default?.renderToString === 'function') {
    return katexModule.default.renderToString.bind(katexModule.default)
  }
  return null
}

/**
 * Lazily loads KaTeX and its stylesheet on demand only when markdown actually
 * contains math syntax, caching the resolved renderer across renders.
 */
export function loadKatex(): Promise<KatexRenderer | null> {
  if (loadedKatexRender) {
    return Promise.resolve(loadedKatexRender)
  }
  if (!katexLoadPromise) {
    katexLoadPromise = Promise.all([
      import('katex'),
      import('katex/dist/katex.min.css'),
    ])
      .then(([katexModule]) => {
        const renderer = resolveKatexRenderer(
          katexModule as KatexModule & { default?: KatexModule }
        )
        loadedKatexRender = renderer
        return renderer
      })
      .catch(() => {
        katexLoadPromise = null
        return null
      })
  }
  return katexLoadPromise
}

export function normalizeMathSource(source: string): string {
  return source
    .trim()
    .replace(/^\\\(/, '')
    .replace(/\\\)$/, '')
    .replace(/^\\\[/, '')
    .replace(/\\\]$/, '')
}

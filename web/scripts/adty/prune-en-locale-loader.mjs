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

/**
 * Remove identity entries (`key === value`) from a flat translation dictionary
 * so the bundled English locale only ships overrides while keeping the source
 * `en.json` file untouched for clean upstream merges.
 *
 * @param {Record<string, unknown>} entries
 * @returns {Record<string, unknown>}
 */
function pruneIdentityEntries(entries) {
  const pruned = {}
  for (const [key, value] of Object.entries(entries)) {
    if (typeof value === 'string' && value === key) {
      continue
    }
    pruned[key] = value
  }
  return pruned
}

/**
 * Rspack loader that prunes identity entries from `src/i18n/locales/en.json`
 * at build time and emits an ES module default export.
 *
 * @param {string} source
 * @returns {string}
 */
export default function pruneEnLocaleLoader(source) {
  const parsed = JSON.parse(source)
  if (
    parsed &&
    typeof parsed === 'object' &&
    !Array.isArray(parsed) &&
    Object.hasOwn(parsed, 'translation') &&
    parsed.translation &&
    typeof parsed.translation === 'object' &&
    !Array.isArray(parsed.translation)
  ) {
    return `export default ${JSON.stringify({
      translation: pruneIdentityEntries(parsed.translation),
    })}`
  }

  if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
    return `export default ${JSON.stringify(pruneIdentityEntries(parsed))}`
  }

  return `export default ${JSON.stringify(parsed)}`
}

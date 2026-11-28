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
 * Rspack pre-loader for `katex/dist/katex.min.css`.
 * Strips legacy `.woff` and `.ttf` `@font-face` fallbacks so Rspack only
 * emits the 20 modern `.woff2` KaTeX fonts (saving ~798 KiB of legacy assets).
 */
export default function katexWoff2Loader(source) {
  return source
    .replaceAll(
      /,\s*url\([^)]*\.(?:woff|ttf)(?:[?#][^)]*)?\)\s*format\([^)]*\)/gi,
      ''
    )
    .replaceAll(
      /url\([^)]*\.(?:woff|ttf)(?:[?#][^)]*)?\)\s*format\([^)]*\)\s*,/gi,
      ''
    )
}

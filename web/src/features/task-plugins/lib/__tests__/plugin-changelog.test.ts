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
import { describe, expect, it } from 'vitest'

import { parsePluginChangelog } from '../plugin-changelog'

const IDENTITY = {
  plugin: 'demo-plugin',
  version: '1.2.0',
  locale: 'en',
}
const SOURCE_URL = 'https://example.com/plugins/demo-plugin/1.2.0/CHANGELOG.md'

const BODY = `
# Changelog

## [1.2.0]

### Added

- Support custom timeouts.
`

describe('parsePluginChangelog dependency-free frontmatter parser', () => {
  it('parses valid frontmatter with nested translations map and quoted values', () => {
    const raw = [
      '---',
      'changelogVersion: 1',
      'plugin: "demo-plugin"',
      "version: '1.2.0'",
      'locale: en',
      'translations:',
      '  zh-CN: CHANGELOG.zh-CN.md',
      '---',
      BODY,
    ].join('\n')

    const parsed = parsePluginChangelog(raw, IDENTITY, SOURCE_URL)
    expect(parsed.document.plugin).toBe('demo-plugin')
    expect(parsed.document.version).toBe('1.2.0')
    expect(parsed.document.sections).toHaveLength(1)
    expect(parsed.document.sections[0]?.category).toBe('Added')
    expect(parsed.translations).toEqual({
      'zh-CN': 'CHANGELOG.zh-CN.md',
    })
  })

  it('rejects duplicate top-level and nested keys', () => {
    const duplicateTopLevel = [
      '---',
      'changelogVersion: 1',
      'plugin: demo-plugin',
      'plugin: other-plugin',
      'version: 1.2.0',
      'locale: en',
      '---',
      BODY,
    ].join('\n')

    expect(() =>
      parsePluginChangelog(duplicateTopLevel, IDENTITY, SOURCE_URL)
    ).toThrow('Invalid changelog metadata')

    const duplicateTranslation = [
      '---',
      'changelogVersion: 1',
      'plugin: demo-plugin',
      'version: 1.2.0',
      'locale: en',
      'translations:',
      '  zh-CN: CHANGELOG.zh-CN.md',
      '  zh-CN: CHANGELOG.zh-CN.md',
      '---',
      BODY,
    ].join('\n')

    expect(() =>
      parsePluginChangelog(duplicateTranslation, IDENTITY, SOURCE_URL)
    ).toThrow('Invalid changelog metadata')
  })

  it('rejects YAML anchors, aliases, tags, and flow syntax', () => {
    for (const badLine of [
      'plugin: &anchor demo-plugin',
      'plugin: *alias',
      'plugin: !!str demo-plugin',
      'translations: { zh-CN: CHANGELOG.zh-CN.md }',
      'plugin: [demo-plugin]',
    ]) {
      const raw = [
        '---',
        'changelogVersion: 1',
        badLine,
        'version: 1.2.0',
        'locale: en',
        '---',
        BODY,
      ].join('\n')

      expect(() => parsePluginChangelog(raw, IDENTITY, SOURCE_URL)).toThrow()
    }
  })
})

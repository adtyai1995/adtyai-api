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
// @vitest-environment jsdom
import { act, cleanup, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import {
  I18nextProvider,
  initReactI18next,
  useTranslation,
} from 'react-i18next'
import { afterEach, describe, expect, it } from 'vitest'

import { createI18nOptions } from '../init-options'

function ConsoleLabel() {
  const { t } = useTranslation()
  return <span data-testid='label'>{t('Reseller sites')}</span>
}

afterEach(() => {
  cleanup()
})

describe('i18n console pack async re-render (bindI18nStore)', () => {
  it('configures react.bindI18nStore to added', () => {
    const opts = createI18nOptions('zhCN')
    expect(opts.react?.bindI18nStore).toBe('added')
  })

  it('re-renders already-mounted components when zh-console bundle is merged asynchronously', async () => {
    const instance = i18next.createInstance()
    await instance.use(initReactI18next).init(
      createI18nOptions('zhCN', {
        en: { translation: { 'Reseller sites': 'Reseller sites' } },
        zhCN: { translation: {} },
      })
    )

    render(
      <I18nextProvider i18n={instance}>
        <ConsoleLabel />
      </I18nextProvider>
    )

    expect(screen.getByTestId('label').textContent).toBe('Reseller sites')

    act(() => {
      instance.addResourceBundle(
        'zhCN',
        'translation',
        { 'Reseller sites': '分站管理' },
        true,
        true
      )
    })

    expect(screen.getByTestId('label').textContent).toBe('分站管理')
  })
})

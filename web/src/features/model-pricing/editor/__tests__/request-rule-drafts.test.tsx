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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ModelRatioData } from '@/features/model-pricing/model-pricing-core'

import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
} from '../model-pricing-editor-panel'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('@/features/pricing/hooks/use-pricing-data', () => {
  const models: never[] = []
  return { usePricingData: () => ({ models }) }
})

const BASE_EXPRESSION = 'tier("base", p * 2)'
const HEADER_RULE = '(has(header("anthropic-beta"), "fast-mode") ? 6 : 1)'

function renderPricing(
  requestRuleExpr = HEADER_RULE,
  billingExpr = BASE_EXPRESSION
) {
  const panel = createRef<ModelPricingEditorPanelHandle>()
  render(
    <ModelPricingEditorPanel
      ref={panel}
      editData={{
        name: 'test-model',
        billingMode: 'tiered_expr',
        billingExpr,
        requestRuleExpr,
      }}
    />
  )
  return {
    user: userEvent.setup(),
    expression: () =>
      screen.getByRole<HTMLTextAreaElement>('textbox', {
        name: 'Billing expression',
      }).value,
    async commit() {
      let result: ModelRatioData | null | undefined
      await act(async () => {
        result = await panel.current?.commitDraft()
      })
      return result
    },
  }
}

describe('request rule drafts', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: () => false,
    }))
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
    )
  })

  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it('keeps an empty multiplier blank after blur and saves an explicit zero', async () => {
    const { user, commit, expression } = renderPricing()
    await user.clear(screen.getByPlaceholderText('1.0'))
    await user.click(
      screen.getByRole('textbox', { name: 'Billing expression' })
    )

    expect(screen.getByPlaceholderText<HTMLInputElement>('1.0').value).toBe('')
    expect(await commit()).toBeNull()
    expect(expression()).toBe(`(${BASE_EXPRESSION}) * ${HEADER_RULE}`)

    const multiplier = screen.getByPlaceholderText<HTMLInputElement>('1.0')
    fireEvent.change(multiplier, { target: { value: '6x' } })
    expect(multiplier.value).toBe('6x')
    expect(await commit()).toBeNull()

    fireEvent.change(multiplier, { target: { value: '0' } })
    expect(await commit()).toMatchObject({
      requestRuleExpr: '(has(header("anthropic-beta"), "fast-mode") ? 0 : 1)',
    })
  })

  it('shows compiler failures and prevents committing a raw invalid expression', async () => {
    const { commit } = renderPricing('', 'tier("base", p *')

    expect(
      document.querySelector('[data-billing-invalid="true"]')
    ).not.toBeNull()
    expect(
      screen.getByText('Invalid expression syntax').getAttribute('role')
    ).toBe('alert')
    expect(await commit()).toBeNull()
  })

  it('preserves the string type of a numeric-looking request value on visual edits', async () => {
    const { commit } = renderPricing('(param("service_tier") == "5" ? 2 : 1)')
    fireEvent.change(screen.getByDisplayValue('2'), {
      target: { value: '3' },
    })

    expect(await commit()).toMatchObject({
      requestRuleExpr: '(param("service_tier") == "5" ? 3 : 1)',
    })
  })

  it('blocks incomplete conditions until every condition can be included in the saved rule', async () => {
    const { user, commit, expression } = renderPricing()
    await user.click(screen.getByRole('button', { name: 'Add time condition' }))

    const timeValue = screen.getAllByPlaceholderText('Value')[1]
    await user.click(timeValue)
    await user.click(
      screen.getByRole('textbox', { name: 'Billing expression' })
    )
    expect(
      screen.getAllByPlaceholderText<HTMLInputElement>('Value')[1].value
    ).toBe('')
    expect(await commit()).toBeNull()
    expect(expression()).toBe(`(${BASE_EXPRESSION}) * ${HEADER_RULE}`)

    fireEvent.change(screen.getAllByPlaceholderText('Value')[1], {
      target: { value: '25' },
    })
    expect(await commit()).toBeNull()

    fireEvent.change(screen.getAllByPlaceholderText('Value')[1], {
      target: { value: '0' },
    })
    expect(await commit()).toMatchObject({
      requestRuleExpr:
        '(has(header("anthropic-beta"), "fast-mode") && hour("Asia/Shanghai") >= 0 ? 6 : 1)',
    })
  })

  it('blocks an equal-endpoint time range and keeps the last complete rule expression', async () => {
    const nightRule =
      '(hour("Asia/Shanghai") >= 21 || hour("Asia/Shanghai") < 6 ? 0.5 : 1)'
    const requestRuleExpr = `${HEADER_RULE} * ${nightRule}`
    const { commit, expression } = renderPricing(requestRuleExpr)
    fireEvent.change(screen.getByLabelText('End'), {
      target: { value: '21' },
    })

    expect(await commit()).toBeNull()
    expect(expression()).toBe(`(${BASE_EXPRESSION}) * ${requestRuleExpr}`)
  })

  it('blocks a new rule group with missing fields until it is filled or removed', async () => {
    const { user, commit, expression } = renderPricing()
    await user.click(screen.getByRole('button', { name: 'Add rule group' }))

    expect(await commit()).toBeNull()
    expect(expression()).toBe(`(${BASE_EXPRESSION}) * ${HEADER_RULE}`)

    await user.click(
      screen.getAllByRole('button', { name: 'Remove rule group' })[1]
    )
    expect(await commit()).toMatchObject({ requestRuleExpr: HEADER_RULE })
  })

  it('keeps the request path field focused while its value changes', async () => {
    const { user } = renderPricing()
    const path = screen.getByPlaceholderText<HTMLInputElement>('X-Header-Name')
    await user.type(path, '-preview')

    expect(document.activeElement).toBe(path)
    expect(path.value).toBe('anthropic-beta-preview')
  })
})

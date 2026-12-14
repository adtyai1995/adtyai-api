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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ModelPricingEntry } from '@/features/model-pricing/api'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelPricingPanel } from '../model-pricing-panel'

const { requestVerification } = vi.hoisted(() => ({
  requestVerification: vi.fn(),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification,
    isActive: false,
    dialogProps: {},
  }),
  SecureVerificationDialog: () => null,
}))

const MODEL_EXPRESSION = 'tier("base", u("duration") * 0.2)'
const ZERO_EXPRESSION = 'tier("base", p * 0 + c * 0)'

function sharedTaskEntry(): ModelPricingEntry {
  return {
    model_name: 'review-shared-video',
    version: 'v1',
    configured: {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': MODEL_EXPRESSION,
    },
    effective: {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': MODEL_EXPRESSION,
    },
    usage_schema: { duration: { type: 'number', unit: 'second' } },
    plugin_variants: [
      {
        plugin_key: 'review-a',
        plugin_name: 'Review A',
        usage_schema: { duration: { type: 'number', unit: 'second' } },
        configured: '',
        effective: MODEL_EXPRESSION,
        compatible: true,
      },
      {
        plugin_key: 'review-b',
        plugin_name: 'Review B',
        usage_schema: { seconds: { type: 'number', unit: 'second' } },
        configured: '',
        effective: MODEL_EXPRESSION,
        compatible: false,
      },
    ],
  }
}

describe('ModelPricingPanel price configuration before saving', () => {
  let entry: ModelPricingEntry
  let patchSpy: ReturnType<typeof vi.spyOn>
  let queryClient: QueryClient

  beforeEach(() => {
    vi.clearAllMocks()
    requestVerification.mockResolvedValue({ proof_token: 'pricing-proof' })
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
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
        accessToken: 'test-token',
      },
    }))
    entry = {
      model_name: 'review-unpriced-chat',
      version: 'v1',
      configured: {},
      effective: {},
    }
    queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/option/model_pricing') {
        return {
          data: {
            success: true,
            data: { entries: [entry], options: {}, empty_version: 'empty' },
          },
        } as never
      }
      if (url === '/api/pricing') {
        return {
          data: {
            success: true,
            data: [],
            vendors: [],
            group_ratio: {},
            usable_group: {},
            supported_endpoint: {},
            auto_groups: [],
          },
        } as never
      }
      return { data: { success: true, data: {} } } as never
    })
    patchSpy = vi.spyOn(api, 'patch').mockResolvedValue({
      data: { success: true, data: { updated_count: 1 } },
    } as never)
  })

  afterEach(() => {
    cleanup()
    queryClient.clear()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    useAuthStore.getState().auth.reset()
  })

  async function renderPanel() {
    render(
      <QueryClientProvider client={queryClient}>
        <ModelPricingPanel modelName={entry.model_name} />
      </QueryClientProvider>
    )
    await screen.findByRole('button', { name: 'Save model prices' })
    return userEvent.setup()
  }

  async function save() {
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Save model prices' }))
    })
  }

  async function enableSeparate(
    user: ReturnType<typeof userEvent.setup>,
    name: string
  ) {
    await user.click(screen.getByRole('tab', { name }))
    await user.click(
      screen.getByRole('switch', { name: 'Set separately for this provider' })
    )
  }

  it('does not publish an automatic zero price for an unpriced ordinary model', async () => {
    await renderPanel()
    await save()

    expect(patchSpy).not.toHaveBeenCalled()
    expect(requestVerification).not.toHaveBeenCalled()
  })

  it('saves an explicitly entered zero expression for an unpriced ordinary model', async () => {
    await renderPanel()
    fireEvent.change(
      screen.getByRole('textbox', { name: 'Billing expression' }),
      {
        target: { value: 'tier("base", fixed(0))' },
      }
    )
    await save()

    await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
    expect(patchSpy.mock.calls[0][1]).toEqual({
      changes: [
        {
          model_name: 'review-unpriced-chat',
          expected_version: 'v1',
          pricing: {
            'billing_setting.billing_mode': 'tiered_expr',
            'billing_setting.billing_expr': 'tier("base", fixed(0))',
          },
          reset: false,
        },
      ],
    })
    expect(requestVerification).toHaveBeenCalledTimes(1)
  })

  it('preserves a saved explicit zero expression even when it matches the former placeholder', async () => {
    entry.configured = {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': ZERO_EXPRESSION,
    }
    entry.effective = { ...entry.configured }
    await renderPanel()
    await save()

    await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
    expect(patchSpy.mock.calls[0][1].changes[0].pricing).toEqual({
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': ZERO_EXPRESSION,
    })
  })

  it.each([false, true])(
    'does not publish an automatic zero override for an incompatible provider (matrix: %s)',
    async (matrix) => {
      entry = sharedTaskEntry()
      if (matrix && entry.plugin_variants?.[1]) {
        entry.plugin_variants[1].usage_schema.quality = {
          enum: ['standard'],
        }
      }
      const user = await renderPanel()
      await enableSeparate(user, 'Review B')
      await save()

      expect(patchSpy).not.toHaveBeenCalled()
      expect(requestVerification).not.toHaveBeenCalled()
    }
  )

  it.each([false, true])(
    'saves an explicitly entered zero unit price for an incompatible provider (matrix: %s)',
    async (matrix) => {
      entry = sharedTaskEntry()
      if (matrix && entry.plugin_variants?.[1]) {
        entry.plugin_variants[1].usage_schema.quality = {
          enum: ['standard'],
        }
      }
      const user = await renderPanel()
      await enableSeparate(user, 'Review B')
      const price = screen.getByRole('textbox', {
        name: matrix ? /^Unit price:/ : 'seconds',
      })
      await user.clear(price)
      await user.type(price, '0')
      await save()

      await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
      expect(patchSpy.mock.calls[0][1].changes[0].pricing).toEqual({
        'billing_setting.billing_mode': 'tiered_expr',
        'billing_setting.billing_expr': MODEL_EXPRESSION,
        'billing_setting.plugin_billing_expr': {
          'review-b': 'tier("base", u("seconds") * 0)',
        },
      })
    }
  )

  it('copies a compatible provider price when separate pricing is enabled', async () => {
    entry = sharedTaskEntry()
    const user = await renderPanel()
    await enableSeparate(user, 'Review A')
    await save()

    await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
    expect(patchSpy.mock.calls[0][1].changes[0].pricing).toEqual({
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': MODEL_EXPRESSION,
      'billing_setting.plugin_billing_expr': { 'review-a': MODEL_EXPRESSION },
    })
  })

  it('keeps an unpriced matrix row unset until its unit price is explicitly entered', async () => {
    entry = sharedTaskEntry()
    if (entry.plugin_variants?.[1]) {
      entry.plugin_variants[1].usage_schema.quality = {
        enum: ['standard', 'premium'],
      }
    }
    const user = await renderPanel()
    await enableSeparate(user, 'Review B')
    const standardPrice = screen.getByRole('textbox', {
      name: /^Unit price:.*quality: standard$/,
    })
    await user.type(standardPrice, '0.2')
    await save()

    expect(patchSpy).not.toHaveBeenCalled()
    expect(requestVerification).not.toHaveBeenCalled()

    const premiumPrice = screen.getByRole('textbox', {
      name: /^Unit price:.*quality: premium$/,
    })
    await user.clear(premiumPrice)
    await user.type(premiumPrice, '0')
    await save()

    await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
    expect(patchSpy.mock.calls[0][1].changes[0].pricing).toEqual({
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': MODEL_EXPRESSION,
      'billing_setting.plugin_billing_expr': {
        'review-b':
          'u("quality") == "standard" ? tier("standard", u("seconds") * 0.2) : tier("premium", u("seconds") * 0)',
      },
    })
    expect(requestVerification).toHaveBeenCalledTimes(1)
  })

  it('keeps every numeric usage price unset until it is explicitly entered', async () => {
    entry = sharedTaskEntry()
    if (entry.plugin_variants?.[1]) {
      entry.plugin_variants[1].usage_schema.count = {
        type: 'number',
        unit: 'count',
      }
    }
    const user = await renderPanel()
    await enableSeparate(user, 'Review B')
    await user.type(screen.getByRole('textbox', { name: 'seconds' }), '0.2')
    await save()

    expect(patchSpy).not.toHaveBeenCalled()
    expect(requestVerification).not.toHaveBeenCalled()

    const countPrice = screen.getByRole('textbox', { name: 'count' })
    await user.clear(countPrice)
    await user.type(countPrice, '0')
    await save()

    await waitFor(() => expect(patchSpy).toHaveBeenCalledTimes(1))
    expect(patchSpy.mock.calls[0][1].changes[0].pricing).toEqual({
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': MODEL_EXPRESSION,
      'billing_setting.plugin_billing_expr': {
        'review-b': 'tier("base", u("count") * 0 + u("seconds") * 0.2)',
      },
    })
    expect(requestVerification).toHaveBeenCalledTimes(1)
  })
})

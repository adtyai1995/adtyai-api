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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

import { DEFAULT_SYSTEM_NAME, DEFAULT_LOGO } from '@/lib/constants'
import { subsiteDocument } from '@/lib/subsite-document'

/** Fixed ADTY financial scale: 1 USD = 500,000 quota units. */
export const FIXED_QUOTA_PER_UNIT = 500000

/** CNY is accepted only for compatibility with old status responses and caches. */
export type CurrencyDisplayType = 'USD' | 'CNY'

export interface CurrencyConfig {
  /** Whether to render quota values as currency */
  displayInCurrency: boolean
  /** Currency presentation is normalized to USD, including legacy preferences. */
  quotaDisplayType: CurrencyDisplayType
  /** Fixed quota scale: 500,000 units per USD */
  quotaPerUnit: number
  /** Exchange rate from USD to CNY */
  usdExchangeRate: number
}

export interface SystemConfig {
  systemName: string
  logo: string
  siteTitle?: string
  favicon?: string
  themeColor?: string
  footerHtml?: string
  demoSiteEnabled?: boolean
  displayTokenStatEnabled?: boolean
  currency: CurrencyConfig
}

export const DEFAULT_CURRENCY_CONFIG: CurrencyConfig = {
  displayInCurrency: true,
  quotaDisplayType: 'USD',
  quotaPerUnit: FIXED_QUOTA_PER_UNIT,
  usdExchangeRate: 1,
}

function normalizeCurrencyConfig(
  currency: Partial<CurrencyConfig>
): CurrencyConfig {
  return {
    ...DEFAULT_CURRENCY_CONFIG,
    ...currency,
    displayInCurrency: true,
    quotaDisplayType: 'USD',
    quotaPerUnit: FIXED_QUOTA_PER_UNIT,
  }
}

function sameSystemConfig(current: SystemConfig, next: SystemConfig): boolean {
  return (
    current.systemName === next.systemName &&
    current.logo === next.logo &&
    current.siteTitle === next.siteTitle &&
    current.favicon === next.favicon &&
    current.themeColor === next.themeColor &&
    current.footerHtml === next.footerHtml &&
    current.demoSiteEnabled === next.demoSiteEnabled &&
    current.displayTokenStatEnabled === next.displayTokenStatEnabled &&
    current.currency.displayInCurrency === next.currency.displayInCurrency &&
    current.currency.quotaDisplayType === next.currency.quotaDisplayType &&
    current.currency.quotaPerUnit === next.currency.quotaPerUnit &&
    current.currency.usdExchangeRate === next.currency.usdExchangeRate
  )
}

interface SystemConfigState {
  config: SystemConfig
  loading: boolean
  loadedLogoUrl: string
  setConfig: (config: Partial<SystemConfig>) => void
  setLoadedLogoUrl: (url: string) => void
  setLoading: (loading: boolean) => void
}

/**
 * System configuration store with automatic persistence
 * Manages system name, logo, footer HTML and loading states
 */
export const useSystemConfigStore = create<SystemConfigState>()(
  persist(
    (set) => ({
      config: {
        systemName: subsiteDocument()?.name ?? DEFAULT_SYSTEM_NAME,
        logo: subsiteDocument()?.logo ?? DEFAULT_LOGO,
        siteTitle: subsiteDocument()?.title,
        favicon: subsiteDocument()?.icon,
        currency: { ...DEFAULT_CURRENCY_CONFIG },
      },
      loading: true,
      loadedLogoUrl: DEFAULT_LOGO,
      setConfig: (newConfig) =>
        set((state) => {
          const currency = normalizeCurrencyConfig({
            ...state.config.currency,
            ...newConfig.currency,
          })
          const next = {
            ...state.config,
            ...newConfig,
            currency,
          }
          if (sameSystemConfig(state.config, next)) return state
          return { config: next }
        }),
      setLoadedLogoUrl: (url) => set({ loadedLogoUrl: url }),
      setLoading: (loading) => set({ loading }),
    }),
    {
      name: 'system-config-storage',
      skipHydration: Boolean(subsiteDocument()),
      partialize: (state) => ({
        config: state.config,
        loadedLogoUrl: state.loadedLogoUrl,
      }),
      merge: (persistedState, currentState) => {
        const persisted = persistedState as
          | Partial<SystemConfigState>
          | undefined
        const cachedConfig = persisted?.config
        return {
          ...currentState,
          ...persisted,
          config: {
            ...currentState.config,
            ...cachedConfig,
            currency: normalizeCurrencyConfig({
              ...currentState.config.currency,
              ...cachedConfig?.currency,
            }),
          },
        }
      },
    }
  )
)

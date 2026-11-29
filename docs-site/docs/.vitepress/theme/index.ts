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

import { useRoute } from 'vitepress'
import type { Theme } from 'vitepress'
import DefaultTheme from 'vitepress/theme'
import { nextTick, onMounted, onUnmounted, watch } from 'vue'

import {
  applyBrandChrome,
  resolveSiteBrand,
  useSiteBrand,
  type SiteBrand,
} from './brand'
import MainSiteOnly from './components/MainSiteOnly.vue'
import PaymentMethodsList from './components/PaymentMethodsList.vue'
import ReferralSummary from './components/ReferralSummary.vue'
import SetupWizard from './components/SetupWizard.vue'
import './style.css'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    app.component('SetupWizard', SetupWizard)
    app.component('ReferralSummary', ReferralSummary)
    app.component('PaymentMethodsList', PaymentMethodsList)
    app.component('MainSiteOnly', MainSiteOnly)
  },
  setup() {
    const route = useRoute()
    const brandState = useSiteBrand()
    let unmounted = false
    let retryTimer: number | null = null

    const clearRetryTimer = () => {
      if (retryTimer !== null && typeof window !== 'undefined') {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
    }

    const syncChrome = (brand: SiteBrand) => {
      if (unmounted) return
      void nextTick(() => {
        if (!unmounted) applyBrandChrome(brand)
      })
    }

    const refreshBrand = async (force = false): Promise<SiteBrand> => {
      const resolved = await resolveSiteBrand({ force })
      if (!unmounted) {
        syncChrome(resolved)
      }
      return resolved
    }

    const handleOnline = () => {
      if (!unmounted && !brandState.value.loaded) {
        clearRetryTimer()
        void refreshBrand(true)
      }
    }

    onMounted(async () => {
      if (typeof window !== 'undefined') {
        window.addEventListener('online', handleOnline)
      }
      syncChrome(brandState.value)
      const resolved = await refreshBrand()
      if (!unmounted && resolved.loadFailed && typeof window !== 'undefined') {
        clearRetryTimer()
        retryTimer = window.setTimeout(() => {
          retryTimer = null
          if (!unmounted && !brandState.value.loaded) {
            void refreshBrand(true)
          }
        }, 5000)
      }
    })

    onUnmounted(() => {
      unmounted = true
      clearRetryTimer()
      if (typeof window !== 'undefined') {
        window.removeEventListener('online', handleOnline)
      }
    })

    watch(
      () => route.path,
      () => {
        syncChrome(brandState.value)
        if (!brandState.value.loaded) {
          void refreshBrand()
        }
      }
    )
  },
} satisfies Theme

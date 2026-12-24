<!--
Copyright (C) 2023-2026 QuantumNous
-->
<script setup lang="ts">
import { useData } from 'vitepress'
import { computed } from 'vue'

import { useSiteBrand } from '../brand'

const { lang } = useData()
const brand = useSiteBrand()
const isZh = computed(() => lang.value.toLowerCase().startsWith('zh'))

const LABELS: Record<string, { zh: string; en: string }> = {
  alipay: { zh: '支付宝（Alipay）', en: 'Alipay' },
  wxpay: { zh: '微信支付（WeChat Pay）', en: 'WeChat Pay' },
  usdt: {
    zh: 'USDT（TRC20 / ERC20 / BEP20 / Polygon / X Layer）',
    en: 'USDT (TRC20 / ERC20 / BEP20 / Polygon / X Layer)',
  },
  bepusdt: {
    zh: 'USDT（TRC20 / ERC20 / BEP20 / Polygon / X Layer）',
    en: 'USDT (TRC20 / ERC20 / BEP20 / Polygon / X Layer)',
  },
  'usdt.trc20': { zh: 'USDT（TRC20）', en: 'USDT (TRC20)' },
  'usdt.erc20': { zh: 'USDT（ERC20）', en: 'USDT (ERC20)' },
  'usdt.bep20': { zh: 'USDT（BEP20）', en: 'USDT (BEP20)' },
  'usdt.polygon': { zh: 'USDT（Polygon）', en: 'USDT (Polygon)' },
  'usdt.xlayer': { zh: 'USDT（X Layer）', en: 'USDT (X Layer)' },
}

function formatMethodLabel(id: string, zh: boolean): string {
  const trimmed = id.trim()
  const key = trimmed.toLowerCase()
  const mapped = LABELS[key]
  if (mapped) {
    return zh ? mapped.zh : mapped.en
  }
  if (key.startsWith('usdt.') && key.length > 5) {
    const chain = trimmed.slice(5).toUpperCase()
    return zh ? `USDT（${chain}）` : `USDT (${chain})`
  }
  return trimmed
}

const activeMethods = computed(() => {
  const raw = brand.value.paymentMethods
  const seen = new Set<string>()
  const out: string[] = []
  for (const id of raw) {
    const label = formatMethodLabel(id, isZh.value)
    if (!label) continue
    if (!seen.has(label)) {
      seen.add(label)
      out.push(label)
    }
  }
  return out
})
</script>

<template>
  <div v-if="brand.loadFailed" class="adty-card">
    <p class="adty-muted" style="margin: 0">
      {{
        isZh
          ? '暂时无法获取支付方式。请刷新页面重试，或在控制台「钱包」中查看可用方式。'
          : 'Could not load payment methods. Refresh this page or check Wallet in the console.'
      }}
    </p>
  </div>
  <div v-else-if="!brand.loaded" class="adty-card" aria-busy="true">
    <p class="adty-muted" style="margin: 0">
      {{ isZh ? '正在加载支付方式…' : 'Loading payment methods…' }}
    </p>
  </div>
  <div v-else class="adty-card">
    <div class="adty-card-header" style="margin-bottom: 8px">
      <h3 class="adty-card-title">
        {{
          isZh
            ? `${brand.name} 当前已启用的在线支付方式`
            : `Active Online Payment Methods on ${brand.name}`
        }}
      </h3>
      <span class="adty-badge">
        {{ isZh ? '实时同步' : 'Live' }}
      </span>
    </div>

    <div v-if="activeMethods.length > 0" class="adty-chip-list">
      <span v-for="m in activeMethods" :key="m" class="adty-chip">
        {{ m }}
      </span>
    </div>
    <p v-else class="adty-muted" style="margin: 6px 0 0">
      {{
        isZh
          ? '以控制台「钱包」页面当前实际展示的在线充值通道（如支付宝、微信支付、USDT 多链）或额度兑换码为准。'
          : 'Check the Wallet page in the console for currently available online payment channels (such as Alipay, WeChat Pay, or multi-chain USDT) and quota voucher redemption.'
      }}
    </p>
  </div>
</template>

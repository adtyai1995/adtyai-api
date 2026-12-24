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
const refInfo = computed(() => brand.value.referral)

const termsDisplay = computed(() => {
  if (brand.value.isSubsite) {
    return isZh.value
      ? '返佣比例和冻结期在受理请求时锁定。'
      : 'The rate and freeze period are locked in when the site accepts the request.'
  }
  return isZh.value
    ? '返佣比例在首次结算时锁定。'
    : 'The rate is locked in at the first settlement.'
})

const rateDisplay = computed(() => {
  if (refInfo.value.defaultRatePercent) {
    return `${refInfo.value.defaultRatePercent}%`
  }
  return isZh.value ? '按推广员配置' : 'Per-affiliate rate'
})

const freezeDays = computed(() => {
  const days = refInfo.value.freezeDays
  return Number.isInteger(days) && days >= 0 ? days : 7
})

const settlementDisplay = computed(() => {
  const days = freezeDays.value
  if (days > 0) {
    return isZh.value
      ? `每小时整点 · 冻结 ${days} 天`
      : `Hourly · ${days}-day freeze`
  }
  return isZh.value ? '每小时整点 · 0 冻结直结' : 'Hourly · Instant unlock'
})

const settlementSub = computed(() => {
  const days = freezeDays.value
  if (days > 0) {
    return isZh.value
      ? `每小时整点批量结算（实时展示当小时预估），冻结 ${days} 天后自动释放入账（冻结期内退款优先冲减），扣除待抵扣负额后可转余额或提现`
      : `Settled in hourly batches (with live current-hour estimates) and frozen for ${days} ${days === 1 ? 'day' : 'days'} before auto-releasing (refunds during the freeze offset pending commissions first); available for balance transfer or withdrawal after deducting any pending negative offsets`
  }
  return isZh.value
    ? '每小时整点批量结算入账（实时展示当小时预估），无冻结期，扣除待抵扣负额后即可转余额或提现'
    : 'Settled in hourly batches (with live current-hour estimates) with no freeze period; immediately available for balance transfer or withdrawal after deducting any pending negative offsets'
})

const transferSub = computed(() => {
  if (freezeDays.value > 0) {
    return isZh.value
      ? '冻结期满释放入账、扣除待抵扣负额后免手续费即时转入（无最低门槛、免人工审核）'
      : 'Fee-free instant transfer once released after the freeze period and net of any pending negative offsets (no minimum amount or manual approval)'
  }
  return isZh.value
    ? '整点结算入账、扣除待抵扣负额后免手续费即时转入（无最低门槛、免人工审核）'
    : 'Fee-free instant transfer after hourly settlement and net of any pending negative offsets (no minimum amount or manual approval)'
})

const cashMethodsDisplay = computed(() => {
  const methods = refInfo.value.withdrawMethods
  if (!methods || methods.length === 0) {
    return isZh.value ? '仅支持转入账户余额' : 'Account balance only'
  }
  const labels: string[] = []
  if (methods.includes('usdt')) {
    const nets = refInfo.value.withdrawUSDTNetworks
    labels.push(nets.length > 0 ? `USDT (${nets.join(' / ')})` : 'USDT')
  }
  if (methods.includes('alipay')) {
    labels.push(isZh.value ? '支付宝' : 'Alipay')
  }
  return labels.join(isZh.value ? '、' : ', ')
})

const cashThresholdSub = computed(() => {
  const parts: string[] = []
  if (refInfo.value.minWithdrawUSD) {
    parts.push(
      isZh.value
        ? `最低提现 $${refInfo.value.minWithdrawUSD}`
        : `Min $${refInfo.value.minWithdrawUSD}`
    )
  }
  if (refInfo.value.withdrawMethods.includes('usdt')) {
    for (const network of refInfo.value.withdrawUSDTNetworks) {
      const fee = refInfo.value.usdtNetworkFees[network] ?? '0'
      parts.push(isZh.value ? `${network} 手续费 ${fee} USDT` : `${network} fee ${fee} USDT`)
    }
  }
  if (parts.length === 0) {
    return isZh.value
      ? '具体门槛与手续费以控制台推广页展示为准'
      : 'See the Referral page in console for live thresholds'
  }
  return parts.join(' · ')
})
</script>

<template>
  <div class="adty-card">
    <p v-if="brand.loadFailed" class="adty-muted" style="margin: 0">
      {{
        isZh
          ? '暂时无法获取返佣规则。请刷新页面重试，或在控制台查看「推广返佣」。'
          : 'Could not load referral settings. Refresh this page or check Referral in the console.'
      }}
    </p>
    <p v-else-if="!brand.loaded" class="adty-muted" style="margin: 0" aria-busy="true">
      {{ isZh ? '正在加载返佣规则…' : 'Loading referral settings…' }}
    </p>
    <template v-else-if="!refInfo.enabled">
      <div class="adty-card-header">
        <h3 class="adty-card-title">
          {{ isZh ? '当前站点暂未开启推广返佣' : 'Referral Program Not Enabled' }}
        </h3>
      </div>
      <p class="adty-muted" style="margin: 0">
        {{
          isZh
            ? `${brand.name} 当前未开启推广返佣计划。如有合作意向，请通过支持中心联系站点客服。`
            : `${brand.name} does not currently have the referral program enabled. Contact site support if you have partnership questions.`
        }}
      </p>
    </template>

    <template v-else>
      <div class="adty-card-header">
        <h3 class="adty-card-title">
          {{
            isZh
              ? `${brand.name} 当前实时推广返佣规则`
              : `${brand.name} Live Referral Rules`
          }}
        </h3>
        <span class="adty-badge">
          {{ isZh ? '已与当前站点配置自动同步' : 'Synced live from site settings' }}
        </span>
      </div>

      <div class="adty-grid">
        <div class="adty-stat-box">
          <div class="adty-stat-label">
            {{ isZh ? '默认返佣比例' : 'Default Commission Rate' }}
          </div>
          <div class="adty-stat-value">{{ rateDisplay }}</div>
          <div class="adty-stat-sub">{{ termsDisplay }}</div>
        </div>

        <div class="adty-stat-box">
          <div class="adty-stat-label">
            {{ isZh ? '结算周期与解锁' : 'Settlement Schedule' }}
          </div>
          <div class="adty-stat-value">{{ settlementDisplay }}</div>
          <div class="adty-stat-sub">{{ settlementSub }}</div>
        </div>

        <div class="adty-stat-box">
          <div class="adty-stat-label">
            {{ isZh ? '转入账户余额' : 'Transfer to Balance' }}
          </div>
          <div class="adty-stat-value">
            {{ isZh ? '0 手续费 · 即时到账' : '0% Fee · Instant' }}
          </div>
          <div class="adty-stat-sub">{{ transferSub }}</div>
        </div>

        <div class="adty-stat-box">
          <div class="adty-stat-label">
            {{ isZh ? '外部现金提现方式' : 'Cash Withdrawal Methods' }}
          </div>
          <div class="adty-stat-value" style="font-size: 15px">
            {{ cashMethodsDisplay }}
          </div>
          <div class="adty-stat-sub">{{ cashThresholdSub }}</div>
        </div>
      </div>
    </template>
  </div>
</template>

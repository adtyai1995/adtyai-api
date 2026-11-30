# Referral Program

Invite developers and teams to ADTY AI and earn ongoing first-tier commission whenever your referred users consume paid online top-up principal. Commissions settle automatically in **hourly top-of-hour batches** and unlock per entry after a **24-hour maturity buffer**. Live program terms for the current site are displayed directly below.

<ReferralSummary />

## How Invite Links & Attribution Work

1. Open the **Referral** section in the console at [https://www.adtyai.com](https://www.adtyai.com).
2. Copy your unique referral link (and your invite code, if displayed on your **Referral** page) and share it with colleagues, readers, or community members.
3. **Registration attribution**:
   - **Referral link (recommended)**: When an invitee opens your referral link, a signed referral cookie is stored in their browser so attribution is bound automatically when they register in the same browser session.
   - **Invite code (when supported)**: If the registration form displays an invite code field, invitees may also enter your invite code directly during sign-up.
4. Once bound at registration, the referral relationship is permanent. Whenever your referred users spend their **paid personal online top-up principal** on finalized API calls, you earn direct first-tier commission at your active referral rate at the time of settlement.

::: info Attribution Integrity
Always ask invitees to open your referral link and complete sign-up in the same browser session so the signed referral cookie is captured (unless they enter an invite code on a registration page that supports manual entry). Attribution cannot be retroactively attached after an account has already registered without a referrer.
:::

## Hourly Settlement, 24-Hour Maturity & Commission Basis

- **Paid-principal consumption basis (finalized usage only)**: Commission is calculated strictly on net USD spent from referred users' paid personal online top-up principal once requests reach an irreversible finalized state (completed synchronous settlements or succeeded asynchronous tasks). Recharge bonuses, quota vouchers, commission-to-balance transfers, manual admin adjustments, and shared team balances do not generate commission.
- **Hourly batch settlement & 24-hour per-entry maturity**: Commissions settle automatically at the top of each hour and record a per-entry maturity timestamp (`available_at = settled_at + 24h`). Both balance transfers and external cash withdrawals can only use matured entries (`available_at <= now`) after deducting any outstanding negative offsets. Meanwhile, the console **Referral** page displays live current-hour estimated earnings.
- **Active-rate pricing**: Each hourly settlement uses the referral rate in effect at settlement time.
- **Refunds, chargebacks & negative offsets**: Top-ups themselves do not generate commission, and **refunds of unconsumed principal do not claw back consumption-based commissions**. Failed asynchronous tasks do not generate commissions, and cross-hour consumption refunds carry forward as negative offsets against subsequent positive commissions. If an order incurs a **manual refund of already-consumed principal or an external payment chargeback**, the corresponding referral commission is clawed back proportionally based on the order's consumed-principal allocation and recorded as a negative offset (auto-cleared by future commissions without taking your wallet negative or deducting your own top-up balance).
- **Risk review hold**: If an affiliate account is paused for risk review (such as suspected batch registration), hourly commissions are still recorded as pending review (`risk_held`) until an administrator releases or voids them after inspection.

## Redeeming Your Commission

Matured commission (24 hours after hourly settlement, net of any pending negative offsets) can be redeemed in two ways, depending on site settings:

### 1. Transfer to Account Balance (Always Available)

- **Fee**: **0%**
- **Minimum amount**: **$0** (no minimum threshold for matured commission)
- **Processing time**: **Instant**, with no manual approval required

Converted funds enter your USD wallet balance immediately and can be spent on any model API request right away.

### 2. External Cash Withdrawal (When Enabled)

When the current site has external cash withdrawals enabled (see the **Cash Withdrawal Methods** card at the top of this page):

- Supported payout rails (such as USDT on configured networks or Alipay), minimum withdrawal amount, and any fixed network/processing fees follow the live rules shown above and in your console.
- External withdrawal requests go through risk and manual review before payout dispatch.
- Where offline payout protection applies, once the site operator marks a payout as sent with proof, the request enters a **72-hour affiliate dispute cooling window**: you may click **Confirm Receipt** early once funds arrive, or file a dispute with supporting evidence within 72 hours if you have not received the funds so the platform can arbitrate.
- Double-check your payout address and selected blockchain network carefully—on-chain transfers sent to an incorrect address or mismatched network cannot be reversed.

## Anti-Fraud & Fair Play Rules

To keep the referral program sustainable for genuine advocates, the following behaviors are strictly prohibited:

- **No self-invites**: Creating secondary accounts to invite yourself and collect rebates on your own usage.
- **No circular invites**: Coordinating mutual or ring-shaped referral loops across linked accounts or teams.
- **No abusive traffic**: Automated sign-up farming, fake order or consumption cycling, misleading claims, or deceptive brand impersonation.

::: danger Compliance Enforcement
Accounts detected engaging in self-referral, circular invite rings, or fraudulent billing activity will have held and unpaid commissions forfeited and may lose referral eligibility or account access.
:::

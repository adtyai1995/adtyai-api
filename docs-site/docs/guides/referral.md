# Referral Program

Invite developers and community members to ADTY AI and earn ongoing first-tier commission whenever your referred users consume paid online top-up principal. Commissions settle automatically in **hourly top-of-hour batches** with a **configurable settlement freeze period** (default **7 days**, configurable from **0–90 days**; when set to `0`, settled commissions unlock immediately). Live program terms and the active freeze window for the current site are displayed directly below.

<ReferralSummary />

Personal referrals are available to individual customers. Team leaders and members cannot refer others or earn commission for their referrers. Team accounts can settle earlier earnings under **My Team → Historical commissions**. Independent team employees can withdraw earlier earnings using the available external payout methods. Their personal balance cannot be used for team spending.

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

## Hourly Settlement & Commission Basis

- **Paid-principal consumption basis (finalized usage only)**: Commission is calculated strictly on net USD spent from referred users' paid personal online top-up principal once requests reach an irreversible finalized state (completed synchronous settlements or succeeded asynchronous tasks). Recharge bonuses, quota vouchers, commission-to-balance transfers, manual admin adjustments, and shared team balances do not generate commission.
- **Hourly batch settlement & configurable freeze period**: Commissions settle automatically at the top of each hour (while the console **Referral** page displays live current-hour estimated earnings). Settled commissions enter the site's configured freeze period (default **7 days**, configurable from **0–90 days**; when set to **0 days**, commissions unlock immediately upon hourly settlement) and auto-release once the freeze expires. Refunds or reversals during the freeze period offset unreleased frozen commissions first, with any remaining balance carried as pending negative offsets. Once released and net of any pending negative offsets, commissions become available for balance transfers or external cash withdrawals.
- **Active-rate pricing**: Each hourly settlement uses the referral rate in effect at settlement time.
- **Commission eligibility**: Top-ups and failed asynchronous tasks do not generate commissions.
- **Risk review hold**: If an affiliate account is paused for risk review (such as suspected batch registration), hourly commissions are still recorded as pending review (`risk_held`) until an administrator releases or voids them after inspection.

## Redeeming Your Commission

Released commission—after the configured freeze period completes (or immediately upon hourly settlement when freeze days are set to `0`) and net of any pending negative offsets—can be redeemed in two ways, depending on site settings:

### 1. Transfer to Account Balance (Always Available)

- **Fee**: **0%**
- **Minimum amount**: **$0** (no minimum threshold for released available commission)
- **Processing time**: **Instant**, with no manual approval required (applies to released available commission net of any pending negative offsets)

Converted funds enter your USD wallet balance immediately and can be spent on any model API request right away.

### 2. External Cash Withdrawal (When Enabled)

When the current site has external cash withdrawals enabled (see the **Cash Withdrawal Methods** card at the top of this page):

- The site sets a fee per USDT withdrawal for each enabled network. A blank or zero fee means the withdrawal is free. Confirm the network, fee and payout amount before submitting.
- External withdrawal requests go through risk and manual review before payout dispatch.
- Once the site operator records offline payout proof and marks the withdrawal as paid, the payout freeze is released; if funds have not arrived, open a ticket in the **Support Center** with your order details and supporting evidence for platform arbitration.
- Double-check your payout address and selected blockchain network carefully—on-chain transfers sent to an incorrect address or mismatched network cannot be reversed.

## Anti-Fraud & Fair Play Rules

To keep the referral program sustainable for genuine advocates, the following behaviors are strictly prohibited:

- **No self-invites**: Creating secondary accounts to invite yourself and collect rebates on your own usage.
- **No circular invites**: Coordinating mutual or ring-shaped referral loops across linked accounts or teams.
- **No abusive traffic**: Automated sign-up farming, fake order or consumption cycling, misleading claims, or deceptive brand impersonation.

::: danger Compliance Enforcement
Accounts detected engaging in self-referral, circular invite rings, or fraudulent billing activity will have held and unpaid commissions forfeited and may lose referral eligibility or account access.
:::

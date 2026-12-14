---
outline: false
title: Documentation
---

<MainSiteOnly page-title="Subsite Partnership">

# Subsite Partnership

Launch your own independent, white-label AI API platform powered by ADTY AI infrastructure—without building gateway routing, upstream billing, or console software from scratch.

## What a Subsite Includes

ADTY AI Subsite Partnership gives resellers, studios, developer communities, and regional operators a turnkey branded deployment with full commercial autonomy:

### Independent White-Label Identity

- **Custom branding**: Configure your own site name, logo, favicon, announcements, and optional custom homepage content.
- **Branded legal pages**: Publish your own User Agreement and Privacy Policy on your domain.
- **Auto-branded documentation**: The `/docs/` portal mounted on your subsite dynamically inherits your brand name, logo, console URL, dedicated API domain, live payment channels, and referral rules automatically.

### Custom Dual-Domain Architecture

- **Dedicated dual-domain setup**: Bind both your custom console domain (for example, `www.example.com`) and dedicated API gateway domain (for example, `api.example.com`) with TLS managed cleanly.
- **Clean traffic separation**: Your website domain serves the branded console and documentation portal while your dedicated API domain handles high-concurrency model relay traffic without interference.

### Independent Retail Commercial Controls

- **Retail pricing multiplier**: Set your own retail pricing multiplier and commercial margin independently of upstream supply settlement.
- **Recharge Bonus campaigns**: Configure USDT Recharge Bonus rates directly from your site admin panel.
- **Built-in Referral Program**: Toggle referrals on or off for your subsite and configure your commission rate (up to 30%), settlement freeze period (default **7 days**, configurable from **0–90 days**; instant unlock when set to `0`), and supported withdrawal methods—settled in hourly batches on finalized paid-principal consumption and auto-released upon freeze expiry (net of pending negative offsets) for balance transfer or withdrawal; offline affiliate cash payouts release the payout freeze once proof is recorded, with non-receipt disputes handled through Support Center tickets.

### Complete Operational Suite

- **Team & staff sub-account management**: Assign dedicated staff operators with scoped admin permissions to handle daily operations safely.
- **Integrated support ticket center**: Manage customer tickets, screenshots, and replies directly inside your branded console.
- **Custom email delivery**: Connect your own branded email/SMTP settings for verification codes and transactional notifications.
- **Hourly batch settlement & daily settlement sheets**: Subsite retail spread earnings settle automatically in hourly batches once consumption reaches a finalized state (with live current-hour estimates) into your earnings wallet, while partner referral rewards settle hourly under the platform's configurable freeze period (default **7 days**, configurable **0–90 days**; instant unlock when set to `0`) before auto-releasing to your earnings wallet. Released earnings (net of pending negative offsets and subject to active-site margin requirements) can fund customer voucher issuance or earnings-to-margin transfers. Each net retail-spread credit becomes eligible for owner USDT withdrawal 24 hours after its actual posting; it can fund operations before that time, and a transfer to margin preserves its original maturity time. Daily reconciliation sheets track gross revenue, supply cost, bonuses, referral payouts, and net settlement.

## Subsite Referral Program (Tiered Permanent Commission)

Active subsite owners can refer new partners to open their own subsites using an opaque referral link (`/partner?ref=<code>`) from **Site Owner Center → Partner Referral**:

- **Tiered permanent supply-cost commission**: Earn ongoing commission on each referred subsite's finalized hourly **net platform supply cost** (covering personal and team consumption, excluding free platform compensation credits), funded directly by the main site without reducing the referred subsite's earnings. Commission rates follow a tiered structure based on the referred subsite's current tier, with priority order **per-site override > referred site's current tier rate > global default rate**, and remain **permanently active with no expiration** for as long as both sites remain active.
- **Hourly settlement & configurable freeze period**: Rewards settle automatically at the top of each hour and enter the platform's configurable freeze period (default **7 days**, configurable from **0–90 days**; when set to `0`, rewards unlock immediately upon hourly settlement). **Refunds or reversals during the freeze period offset unreleased frozen rewards first** (with any remaining deficit deducted from available earnings or carried as a pending negative offset); once the freeze expires without reversal, rewards automatically release into the referrer's **Earnings Wallet**.
- **Single-tier & privacy-preserving**: One-level attribution only (no multi-level chaining), independent tier evaluation for each site, and anonymized reporting (`Site #ID` and earnings only—never exposing the referred site's domain, customers, orders, or retail pricing).

## Reseller Tiers & Dual-Condition Auto-Evaluation

Subsite tiers determine your supply discount and the corresponding partner referral rate applied when your site is referred. Automatic tier upgrades and downgrades evaluate **both** of the following criteria simultaneously:

1. **Cumulative valid customer net top-up principal** reaching the tier threshold; and
2. **Margin Wallet balance** meeting the tier's margin deposit requirement.

- **Real-time re-evaluation on fund changes**: Whenever valid customer principal top-ups/refunds or your Margin Wallet balance change (including margin top-ups, earnings-to-margin transfers, platform margin deductions, or margin refunds), auto-tier sites are re-evaluated in real time and immediately transition to the highest tier for which both conditions are satisfied.
- **Zero-threshold entry tier on day one**: Any starting tier whose principal and margin thresholds are both `0` (such as the **Diamond** starter tier) takes effect automatically as soon as your subsite is approved and launched—no upfront deposit threshold is required to start operating.
- **Live dual-condition progress & quick margin top-up**: The **Site Owner Center → Overview** dashboard displays your current tier, live **dual-condition upgrade progress** toward the next tier (both customer net top-up principal and margin balance), and a direct **Top Up Margin** entry.

Current public tier parameters are shown on the [Subsite Partnership page](https://www.adtyai.com/partner). For bespoke volume arrangements or regional policies, contact our partnership team via customer support.

## Margin Deposit & Withdrawal Rules

A subsite's **Margin Wallet** holds your operational compliance deposit and serves as one of the two criteria for higher reseller tiers, while supporting continuous settlement and end-user protection.

- **Active-site withdrawal margin requirement**: Before an **active** subsite owner submits an Earnings Wallet USDT withdrawal, the system verifies that the subsite's **Margin Wallet balance meets the current tier's margin requirement** (if below the requirement, top up margin first before withdrawing).
  - **Zero-margin tiers exempt**: Tiers with a `0` margin requirement are not blocked by this withdrawal pre-check.
  - **Site closure exempt**: Subsites undergoing site closure settlement or already closed are not subject to this active-site margin floor during final earnings withdrawal and margin refund.
- **Platform deductions with transparent ledger records**: In the event of policy violations, abusive arbitrage, or required user/platform compensation, the platform reserves the right to **directly deduct from the subsite's unfrozen available margin balance with a stated reason**. Every deduction is **publicly recorded in the site owner's wallet ledger** (showing the exact amount, before/after balances, and deduction reason), triggers a system notification, and immediately re-evaluates automatic tier eligibility.

## Cross-Site Anti-Arbitrage & Risk Controls

To protect genuine resellers and keep partner incentives fair, automated cross-site anti-arbitrage controls operate continuously:

- **Same-origin application checks**: Partner applications submitted via referral links are checked against IP, device fingerprint, and related signals to prevent self-referred subsite creation aimed at harvesting partner commissions.
- **Cross-site customer overlap detection (`partner_overlap`)**: The platform monitors customer, payment, device, and network overlap between referring and referred subsites. Detected cross-site customer overlap (`partner_overlap`) triggers automated risk blocks or alerts and may result in holding or voiding affected commissions.
- **Shared payout account detection**: If a referring subsite and its referred subsite submit earnings withdrawals or margin refunds using the same payout address or withdrawal account, the system raises a shared-payout risk alert for manual review.

::: danger Compliance Enforcement
Where investigation confirms self-referred subsite onboarding, cross-site wash consumption, or coordinated arbitrage, the platform may void unreleased partner commissions, sever referral bindings, deduct applicable margin, and restrict or close involved subsites.
:::

## Self-Serve Application & Onboarding Flow

1. **Apply via the Partnership Page or a Partner Invite Link**: Open the public [Subsite Partnership page](https://www.adtyai.com/partner) on the main site, or visit an existing site owner's invite link (`/partner?ref=<code>`) so partner referral attribution is recorded automatically.
2. **Create Dedicated Site Owner Credentials & Submit Inquiry**: Fill out your **standalone site-owner-only account credentials** (username, strong password, email address, and optional display name), planned subsite name/subdomain, contact channel (such as Telegram/WeChat/Email), and estimated volume.
   - *Email verification*: When email verification is enabled on the main site, you must request and enter the 6-digit **email verification code** sent to your owner email before submitting.
3. **Pending Review & One-Click Root Provisioning**: Submitted applications enter **pending review** (official onboarding contact details are also displayed for follow-up). Once a Root administrator approves the application in one click, the platform automatically:
   - Creates your dedicated standalone site-owner-only account;
   - Provisions your subsite with its starting tier (zero-threshold starter tier active immediately) and wallets; and
   - Binds the partner referral relationship automatically if you applied via a partner invite link.
4. **Receive Bilingual Result Email & Sign In**: Upon approval (or rejection), the system sends a **bilingual (Chinese/English) review result email** to your owner email address—including your site domain, API domain guidance, and owner username, **never containing your plaintext password**. Sign in to your subsite console with the password you set during application, enable two-factor authentication (2FA) immediately, and configure your branding and dual domains.

</MainSiteOnly>

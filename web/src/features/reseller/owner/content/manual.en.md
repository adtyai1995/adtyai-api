# Site Owner Operations Manual & Guidelines

> **Audience**: Authorized subsite owners and subsite operations managers  
> **Visibility**: This manual is only available inside the authenticated console for site owners and platform administrators. Exact limits, supply discounts, tier thresholds, and deposit rules follow the live settings shown in your Site Owner Center and platform policy.

---

## 1. Account Scope & Workspace Overview

- **Pure Management Account & Login-Domain Isolation**: Subsites can be provisioned manually by platform administrators or via self-serve applications on the main-site partner page / an existing owner's exclusive referral link (`/partner?ref=<code>`), where applicants enter their dedicated owner login credentials (username, strong password, email, optional display name) and site details (an email verification code is required when main-site email verification is enabled). Upon Root approval, the system automatically creates the standalone pure-owner account, opens an active subsite, binds the referral relationship, and emails the review result (plaintext passwords are never emailed). Pure site owners only see the **Site Management** and **Account** sidebar groups—no personal API keys, no personal consumption wallet, no direct model relay calls, and no personal referral participation. While a subsite is `active` or in the closure notice period (`closing`), the standalone owner account **may sign in only through its own subsite domain** (signing in or initiating password reset from the main site domain is blocked; contact platform Root for emergency password or 2FA recovery). Once formally closed (`closed`), the owner signs in through the main site domain in permanent read-only archive management mode.
- **Strict Tenant Isolation**: You can only view and manage customers, teams, orders, tickets, earnings, and ledgers belonging to your own subsite. Upstream model channels, platform internal wallets, and other subsites are never exposed.
- **Sidebar Overview**:
  - **Site Management**: `Site Overview`, `Customers`, `Team management`, `Order management`, `Pricing & Multiplier`, `Recharge Bonus`, `Promotion Management`, `Partner Referrals`, `Earnings Details`, `Earnings Withdrawals`, `Settlement Sheets`, `Owner Wallets`, `Redemption Codes`, `Notifications`, `Staff accounts`, `Ticket management`, `Basic Authentication`, `Email configuration`, `Site settings`, `Site Owner Manual`.
  - **Account**: `Historical site accounts` (shown only when you own a closed historical subsite), `Security & Access`.

---

## 2. Quick Launch Checklist for a New Subsite

After receiving your approval email or admin-provisioned owner account and default domains, complete these steps in order:

1. **Enable Two-Factor Authentication (2FA)** (`Security & Access`): Bind a TOTP authenticator app and store recovery codes offline. Sensitive actions (pricing changes, recharge bonuses, basic auth, email configuration, domain deletion, voucher actions, withdrawals, customer password resets, and staff management) require step-up verification and **all prohibit PAT access** (interactive browser sessions only).
2. **Configure Branding & Support** (`Site settings → Brand`): Set your site name, page title, announcement, wallet notice, support contact, upload PNG/JPEG/WebP Logo & Favicon (≤ 200 KB), and click **Save brand**. For live chat, complete the setup and checks in §3.18 before enabling it.
3. **Bind Custom Dual Domains (Optional)** (`Site settings → Custom domains`): Prepare two **distinct subdomains** (such as `www.yourdomain.com` for the website and `api.yourdomain.com` for API requests—**apex/root domains are prohibited**), submit them together in the console **before** adding DNS records (to prevent pre-provisioning hijacking by another subsite), add the **2 default-line `CNAME` records** shown on each card at your DNS provider (no TXT needed for normal binding; a TXT record is only required when reclaiming a domain previously bound to another subsite), and click **Check DNS now** to verify immediately within 72 hours. If you want faster Mainland China homepage loading, optionally expand **Mainland China acceleration (optional)** on your custom website domain card, add the `_acme-challenge` CNAME, click **Check certificate**, and configure Step 2 once both the domain and edge certificate are ready.
4. **Publish Legal Documents** (`Site settings → Multilingual legal pages`): Subsites **never inherit** the main site's legal documents. Fill in `zh-CN` and `en` versions of your User Agreement and Privacy Policy as needed; publishing a User Agreement or Privacy Policy automatically enables the sign-up consent checkbox and footer links.
5. **Configure Outbound Email & Test** (`Email configuration`): Subsites do not use a platform default mail transport. Configure **Custom SMTP** or your own **Resend API**, click **Save**, and then send a test email to confirm delivery. Until configured, subsite operational emails return an error prompting configuration.
6. **Configure Basic Authentication** (`Basic Authentication`): Password login remains permanently enabled (cannot be disabled to prevent site-wide lockouts). Independently manage new user sign-up, password registration, email verification (**disabled by default** and requires Step 5 outbound email first), email domain/alias restrictions, and the domain whitelist—completely isolated from main site settings.
7. **Review Supply Cost Factor & Set Retail Multiplier** (`Site Overview` → `Pricing & Multiplier`): Verify your `cost_factor` and set the default retail multiplier and any group overrides (`1.0x – 10.0x`, default `1.0x` with zero markup).
8. **Configure Marketing Tools (Optional)** (`Recharge Bonus` / `Promotion Management`): Check operating-available earnings and the Root-authorized 90% margin cycle allowance first. Insufficient bonus backing can still block a USDT top-up order. Referral commissions instead reserve backing when a request is accepted; a funding shortage pauses new referral commitments without interrupting normal paid model calls (see §3.7).

---

## 3. Feature-by-Feature Operations Guide

### 3.1 Site Overview

- Top summary cards display **pending earnings, settled earnings awaiting release, withdrawable earnings, withdrawn earnings, and Margin Wallet balance**, alongside key date-range metrics: new customers, paying customers, active customers, customer spend, platform supply cost, owner spread earnings, bonus spend, and daily trends.
- Displays current site status (`active` or `closing` countdown) and active supply cost factor (`cost_factor`); default website URL and API URL are available to view and copy under **Site settings → Custom domains**.
- **Site level & upgrade progress card**: Displays your current site level, supply discount, Margin Wallet balance (and current level requirement), and current level's partner referral rate. For the next level, it shows dual-condition qualification status, progress bars, remaining gaps for both **Cumulative customer net top-up principal** and **Margin wallet balance**, a **Top up margin** shortcut, and the **All enabled site levels** policy table (dual-zero tiers are default starter tiers granted immediately on open). When a site's level is manually locked by the platform, the card displays a **Pinned by platform** badge and notice indicating that dual-condition progress is shown for reference only.
- Any `skipped_usd` figure indicates usage temporarily flagged for platform risk review (such as self-use or migration), not missing funds.

### 3.2 Customers

- **Customer List**: Paginated by sign-up time (20 per page), automatically excluding subsite staff accounts and standalone team staff sub-accounts.
- **Visibility Controls**: Visibility of email addresses (masked by default, e.g. `a***@example.com`), balances, top-ups, usage, request logs, and API key lists is governed by platform policy. Request logs strip customer IPs and internal channel IDs; full plaintext API keys are **never shown**.
- **Exact Lookup**: Accepts only an **exact username or exact email** (no fuzzy search) and records each lookup in the audit log.
- **Reset Customer Password**: Allowed only for regular customers of your subsite who do **not** have 2FA enabled (**strictly prohibited for 2FA-enabled customers, any team leader, team staff, or owner account**). Set manually (8–128 chars) or generate a random password (12 / 16 / 20 / 24 chars, **shown once only**), with a mandatory reset reason and **interactive browser step-up verification (PAT prohibited)**. Immediately revokes all active sessions and PATs for that customer and sends a security alert (does **not** set `must_change_password` and does not block existing API key calls); disabled while closing.
- **Report Customer**: Submit suspected abuse or policy violations (≤ 1000 chars) to platform risk control.
- **Important**: Direct manual balance credits by site owners are retired. Always issue customer quota via **Redemption Codes** (`vouchers`).

### 3.3 Team Management

Provides three tabs (`Teams`, `Create team`, `Team registration links`) matching the main site's team management capabilities:

1. **Teams & Details (`Teams`)**: View your subsite's active/closed teams, members, bound API keys, and shared balance ledger.
2. **Create Team (`Create team`)**: Appoint an enabled customer of your subsite as team leader with a team name (1–64 chars) and default supply-price multiplier (`1.0` – `10.0`, up to 4 decimal places; blank defaults to `1.0`). Cross-site customers are rejected; disabled while closing.
3. **Team Registration Links (`Team registration links`)**: Issue one-time registration links (1–168 hours validity, shown once, bound to your subsite's public domain) and **revoke** unused links.
4. **Set team pricing**: The default and per-billing-group multipliers each range from **`1.0` to `10.0`** (up to 4 decimals). A blank group override inherits the team's default; clearing an override restores inheritance. Preview each group's effective price before saving. The formula is `max(Main Group Price × d, Main Group Price × d × t)`; team pricing does not stack the ordinary customer's retail multiplier. Changes affect new requests only.
5. **Boundary**: Manual team balance top-ups remain permanently disabled; team leaders recharge online.

### 3.4 Orders

- Filter unified subsite orders by `trade_no`, username, `tx_hash`, order type, status, and payment method.

### 3.5 Pricing & Multiplier

- **Site default and group overrides**: Set a default retail multiplier `k` and, optionally, a separate override for each active billing group. Both range from **`1.0` to `10.0`** (up to 4 decimals). Leave a group blank to inherit the default. Clearing an override restores inheritance; `1.0` means no retail markup. The page previews the unsaved default and effective multiplier for every group.
- **Check the key type**: The API key determines the billing group. Personal keys charge the personal balance; team keys charge the shared balance. Regular members can compare both quotes in Model Square. Independent employees see only team pricing. Switching the view never changes who pays. The key list and editor show the rate for each key. My Team lists effective rates by group. Regular members can still see personal prices when a team quote is unavailable.
- **Check the preview**: Multiply the main-site group price by the supply factor. At $1 and a factor of 0.8, supply costs $0.80. A retail multiplier of 1.5 gives a personal price of $1.20 and a spread of $0.40. A team multiplier of 1.2 gives a team price of $0.96, without the retail markup.
- **Check for increases**: Clearing a 1.2× override to inherit a 2× default is a price increase. Configure site email first. The system emails customers after the change. Site email is also required when a group migration raises prices for personal keys moving to the destination or already there. If another edit is detected, note your draft, reload, and compare the latest prices before saving.
- **When prices change**: Save after step-up verification in a live browser session (PATs are prohibited). New prices apply immediately to newly accepted requests. Existing requests and tasks keep their original price.

### 3.6 Recharge Bonus

- Configure the **USDT** recharge bonus rate (shared across all enabled USDT deposit chains: TRC20 / ERC20 / BEP20 / Polygon / X Layer; Alipay and WeChat Pay do not support recharge bonuses) from `0%` to `100%` when USDT is enabled on the main site. Applies only to regular customer online USDT wallet top-ups (not team top-ups or owner margin top-ups). Requires **step-up verification (live browser session only; PAT prohibited)**.
- **Funding Pre-Freeze Warning**:
  - The bonus amount is pre-frozen the instant a customer creates an online USDT top-up order—first from **available earnings**, and then from your **90% margin cycle allowance** only if platform admins authorized margin bonus coverage.
  - **If available funds cannot cover the bonus, customer USDT checkout fails immediately.**
  - The system releases the bonus reservation when the order is successfully canceled or confirmed unpaid after expiry. If a payment callback or status check is under review, the reservation stays in place past the payment deadline until the review is complete.

### 3.7 Promotion Management

> **Cutover & compatibility note**: Once enabled, the system records the funding-reservation cutover timestamp and applies reservation rules to new requests; existing commissions, historical pending coverage, and requests accepted before activation keep their original settlement contract.

The interface shows available referral funds, reserved backing, the active funding mode (pre-cutover legacy vs. funded mode with its cutover time), and the program state: enabled, manually disabled, or paused for insufficient funds. It keeps 5 tabs (`Withdrawals`, `Affiliates`, `Commissions`, `Audit Logs`, `Settings`). Historical pending coverage retains its amount and funding action while a backlog exists.

- **Prerequisites**:
  1. `Default commission rate`: **`0% – 30%`** (hard cap 30%).
  2. Available referral funds must be **greater than zero**: operating-available earnings plus the genuinely available Root-authorized margin cycle allowance. The ordinary settings page no longer asks for a pending coverage cap. Existing freezes, reserves, negative offsets, the 90% cycle limit and the 10% reserve floor still apply; unauthorized margin does not count. Posted spread earnings remain available for operations before their 24-hour withdrawal maturity.
  3. `Freeze period (observation_days)`: defaults to **`7` days**, configurable from **`0 – 90` days** (`0` releases immediately upon coverage; `1 – 90` freezes covered commissions until maturity).
- **Hourly Finalized-Consumption Settlement & Configurable Freeze Period**:
  - **Commission Basis**: Calculated strictly on referred customers' net **paid personal online top-up principal** consumed once requests reach an irreversible finalized state (completed synchronous settlements or succeeded asynchronous tasks). Top-ups themselves, recharge bonuses, quota vouchers, commission-to-balance transfers, manual admin adjustments, and team top-ups/consumption never generate commission.
  - **Attribution & Rate**: Single-tier direct invites only; self-invites, circular invites, and cross-site bindings are blocked; invitees must bind during registration or before their first paid order. After activation, each new request records its referral attribution, eligibility conditions and rate/version at acceptance. Final settlement still applies the existing team cutoff and successful-delivery rules, rather than recalculating at the current hourly rate. Later rate changes, disabling or pauses cannot cancel conditional entitlements already accepted with backing. Rate reductions, affiliate suspensions and manual disabling continue to notify affected affiliates.
  - **Freeze Period & Automatic Release**: After hourly settlement and funding coverage complete, if `observation_days` is set to **`0`**, commissions become immediately withdrawable; if set to **`1 – 90` days** (default **7 days**), covered rows enter the freeze period—displayed as **In freeze period** (`covered`) with an **Expected release** timestamp—and automatically release to withdrawable status at maturity (unless the affiliate's settlement is frozen; live current-hour estimates are also shown in the UI). Both **Transfer to Balance** and **External Cash Withdrawal** apply to released withdrawable commissions net of any pending negative offsets.
  - Failed asynchronous tasks generate no commission.
- **Reserve before committing**: At acceptance, the system reserves enough to cover commission on the verified maximum possible charge. It uses available earnings first, then available Root-authorized margin cycle funds. An estimated precharge is not a maximum. If the maximum cannot be established, the call can proceed and bill normally; the system records why it made no commission commitment for that request. Once delivery succeeds and billing is final, only actual qualifying paid personal principal earns commission. The system keeps the required backing and releases the excess to its original source. Reserves stay in place while a task is in progress, its outcome is unknown, or final billing is unconfirmed. They are released if the task reaches a failed terminal state or final billing confirms there was no qualifying principal. No commission is issued early or backed twice. A `risk_held` entry keeps its backing; release requires checking that backing, without freezing it again or allowing an unbacked release.
- **Funding pause and manual resume**: If a new request cannot be fully backed, it receives no new referral commitment and the program enters a separate insufficient-funds pause. Normal paid model calls are not rejected or interrupted by this pause. Keep this state separate from manual disabling, affiliate risk holds and site settlement holds. Replenishment, new earnings or released reserves do not automatically resume new commitments: select **Resume new commissions** in Promotion Management and complete identity verification. The system checks available funds again, while any other holds remain in effect. Customers see that new commissions are paused and can still manage existing commissions under the original rules.
- **Keep historical and in-flight entitlements**: The system records the activation cutoff and the rules version for each new request. A new request accepted without a commission commitment does not earn one later when funds are added. Existing commissions, historical `pending_coverage`, risk-held entries and requests already accepted before that cutoff retain their original eligibility, rates, freeze periods and funding sources. Current switches, the new policy or batch timing cannot erase them. Historical pending coverage continues in FIFO order; an original empty cap still means unlimited historical coverage, not zero. The new mechanism creates no additional unbacked pending-coverage debt.
- **Affiliate Payouts & Proof-Based Freeze Release**:
  - **Verify USDT on the original network**: USDT requires its on-chain transaction ID; Alipay may use transfer proof. Before marking a payout paid, verify the designated USDT contract, recipient, exact net payout, successful execution and required confirmations on the withdrawal's saved network. The system prevents receipt reuse on that network across financial domains; it does not query blockchain receipts. An identical hash on another network is not proof of this payout. Independently verified transfers on different networks remain separate receipts.
  - **Transfer to Balance**: Available anytime for released withdrawable commissions at 0% fee, no minimum, instant, and no manual review (atomically deducts the corresponding owner freeze, transfers the equivalent amount to the site operating wallet, and grants a `comm-cvt` consumption principal batch that does not accrue secondary commission).
  - **External Cash Withdrawal**: Optionally enable **USDT** (`TRC20 / BEP20 / POLYGON / XLAYER`) and/or **Alipay** (with CNY rate; QR code optional; WeChat Pay is not supported). For an active subsite, after **you approve and transfer funds offline**, record the `TxID` or upload payout proof (≤ 5 MB), and mark the withdrawal paid, **the corresponding frozen backing is released immediately back to your earnings or margin wallet**. Submitting, rejecting, canceling, or failing a payout never releases the backing freeze early. If an affiliate reports non-receipt, they may submit a support ticket for manual platform review of payout proof; verified unpaid owner violations are enforced by main-site Root against the subsite's margin wallet. For withdrawals taken over and paid by main-site finance after subsite closure, the corresponding freeze is permanently deducted to reimburse the platform.
- **Automatic Docs Sync**: Changes to your referral switch, default commission rate, freeze period, and cash withdrawal methods automatically sync to your subsite's `/docs/` Referral Program guide (and hide the sidebar entry when disabled).

### 3.7.1 Partner Referrals

- **Self-Serve Subsite Applications & Automatic Provisioning**:
  - Active (`active`) subsite owners can obtain their random exclusive partner code and main-site invitation link (`/partner?ref=<code>`; subsite storefronts never expose `/partner` to preserve white-label privacy). If the main site address is not yet configured, the page shows a clear notice advising you to contact platform administrators for the full link.
  - Prospective owners visiting your referral link can directly enter their dedicated owner account credentials (username 3–20 chars with no `@`, strong password 8–128 chars, email, optional display name) and preferred site/contact details; if main-site email verification is enabled, an email verification code is required.
  - Upon Root approval, the system automatically creates the standalone pure-owner account, opens an active subsite, binds the single-tier partner referral relationship (one level only, no multi-tier pass-through), and sends an approval notification email containing the site domain, API domain, and login username (**plaintext passwords are never emailed**).
- **Tiered Permanent Commission Rate (No Expiration)**:
  - Funded directly by the **platform** (never reducing the referred owner's earnings or supply discount). The effective rate follows the **referred subsite's current level**, with precedence: **site override > referred subsite's level `partner_referral_rate` > global default rate** (for example, 4% for Diamond, 4% for Starlight and 5% for King, subject to live platform tier policy).
  - Partner referral relationships are **permanent with no expiration**, lasting until either subsite formally closes or platform admins stop payouts with a recorded reason (entering `closing` immediately pauses your referral link for new applications while existing referred subsites continue accruing until formal closure).
- **Hourly Settlement, Configurable Freeze Period & Refund Offsets**:
  - Calculated hourly on the hour from each referred subsite's **net platform supply cost** (covering personal and team consumption as well as owner-funded voucher/USDT bonus consumption, while excluding platform free credits/trial grants and risk-flagged consumption).
  - Subject to the platform-configurable freeze period (default **`7` days**, configurable **`0 – 90` days**; setting `0` credits your Earnings Wallet directly on the hour). During the freeze period, settled commissions remain under **Frozen commission** instead of entering the Earnings Wallet; refunds on the referred subsite offset unreleased frozen rows first (any remaining deficit offsets available earnings or carries forward as negative offset); matured rows automatically release to your Earnings Wallet on the hour.
  - In suspected abuse cases, platform Root may void individual frozen partner commissions with an explicit reason or void all unreleased frozen rows when stopping a referral relationship.
- **Dashboard & Tenant Privacy**: Displays your partner code, share link (or unconfigured main-site address notice), referred subsites count, **pending applications**, current-hour estimate, **frozen commission**, total partner earnings, active freeze period, anonymized referred subsites table, and hourly commission records including status and **release time**—without ever exposing the referred subsite's customers, retail prices, or orders.
- **Cross-Site Anti-Arbitrage Red Lines**:
  1. **No self-referrals**: Applications sharing an IP, device, email, or contact handle with the referring owner are automatically flagged red as **`Suspected self-referral`** in Root review and risk rejection, payout termination, or voiding of frozen commissions.
  2. **No cross-site traffic routing**: Routing the referring site's owner or existing paying customers to a referred subsite to double-dip on spread and partner referral commission automatically flags the customer with **`partner_overlap`** for platform review; confirmed violations may result in voiding unreleased partner commissions, terminating the referral relationship, or deducting margin.
  3. **No shared payout accounts**: Reusing the same USDT withdrawal address between upstream and downstream referred subsites triggers a **`partner_payout_overlap`** anomaly alert for platform enforcement.

### 3.8 Earnings Details & Exports

- Inspect per-request model, group, customer ID, request ID, customer spend, and owner spread earnings (50 rows/page; finalized spread earnings batch-settle into the earnings wallet at the top of each hour).
- Export CSV reports (`Earnings Ledger`, `Operations Report`, `Customer Summary`) up to 100,000 rows per export with CSV-formula sanitization and masked customer emails.

### 3.9 Earnings Withdrawals

- **USDT Only (4 Networks)**: `TRC20` (starts with `T`) and `BEP20 / POLYGON / XLAYER` (starts with `0x`). Alipay and WeChat Pay are not supported for owner withdrawals.
- **Minimum and payout**: The platform sets the minimum withdrawal and the fee per withdrawal for each enabled network. A blank or zero fee means the withdrawal is free. Each USD after fees pays 1 USDT. Check the address and payout amount, then complete step-up verification in your browser.
- **Active-Site Margin Floor Check**: Active (`active`) subsites must maintain a **Margin Wallet balance ≥ their current site level's margin requirement** to submit an earnings withdrawal (0-deposit starter levels pass automatically; `closing` and `closed` subsites follow closure/refund flows without this block). Reusing the same USDT payout address across upstream and downstream referred subsites triggers a `partner_payout_overlap` anomaly alert.
- **Settlement and availability**: Site spread earnings settle hourly. Each net credit becomes eligible for a USDT withdrawal **24 hours after it is posted**. The overview and withdrawal pages show the amount awaiting release and the next release time. Posted earnings can fund site vouchers, bonuses, referral commissions and transfers to margin immediately. Partner commissions become withdrawable upon release under the separate partner freeze policy. Contact platform support if an operating-wallet shortfall places settlement on hold.
- **Canceling a withdrawal**: You can cancel only while the request is pending review (`pending`) and no payout is awaiting verification (`attempt_open = false`). You cannot cancel during payment (`paying`). If the platform returns the request to `pending` but the last payout is still unconfirmed (`attempt_open = true`), cancellation remains unavailable.

### 3.10 Settlement Sheets

- Generated daily for the previous business day in fixed `Asia/Shanghai` (Beijing time). Post-settlement adjustments create versioned revisions you can compare side by side.
- Supports one-click **Export CSV** and clean A4 **Save as PDF**.

### 3.11 Owner Wallets, Margin Pools & Site Tiers

**Owner Wallets** shows your **Earnings Wallet (`earnings`)**, **Margin Wallet (`margin`)**, and their ledgers. Each wallet’s holds already include its share of bonus reservations for pending top-ups. The portion funded by margin counts toward cycle holds. Do not subtract the same reservations again when checking available funds.

#### How active sites can use margin

| Margin source           | When it applies                                                                      | Platform authorization           | Limits                                                                                                                                                            |
| ----------------------- | ------------------------------------------------------------------------------------ | -------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **90% cycle allowance** | When available earnings cannot cover customer top-up bonuses or referral commissions | Required separately for each use | Keep 10% of the cycle margin target in reserve. Both the remaining cycle allowance and available cash limit new commitments.                                      |
| **Excess margin**       | When available earnings cannot cover customer redemption codes                       | No additional authorization      | Does not use the 90% allowance. After holds and uncovered negative offsets, retain the higher of the cycle margin target and the current tier’s required deposit. |

**How much is available this cycle?** Use the lower of these two amounts, with a minimum of zero:

- Remaining cycle allowance = 90% of the cycle margin target − cycle usage − cycle holds.
- Available cash = margin balance − cycle holds − excess margin held for redemption codes − 10% of the cycle margin target − any pending negative offsets not covered by available earnings.

**How much must you add to reset the cycle?** When qualifying top-ups this cycle total at least **10% of the reset basis**, the next cycle starts with zero usage. Outstanding holds still count against the new allowance. The reset basis is the largest of three amounts:

1. The cycle margin target.
2. The target tier’s required deposit.
3. The greater of cycle usage and carried holds (including holds carried over after a downgrade), divided by 0.9.

For example, after a downgrade, both targets are USD 500, cycle usage is USD 360 and carried holds are USD 720. The reset basis is 720 ÷ 0.9 = USD 800. Qualifying top-ups must total **USD 80**, not USD 50.

- **Qualifying top-ups**: Add margin online using enabled Epay or USDT payment channels (Epay shows the amount due in USD), transfer available earnings to margin with browser step-up verification, or redeem a platform-issued `site_margin` code. Direct credits from Root also count.
- **First cycle**: If you have never opened a cycle and the target tier requires a positive deposit, there is a second way to qualify. A qualifying top-up opens the first cycle if the resulting balance after cycle and excess margin holds covers the target deposit. A tier upgrade alone does not start the cycle.
- **Earnings withdrawal floor**: An active site (`active`) needs a margin balance at least equal to its current tier’s required deposit to withdraw earnings. This restriction does not apply to zero-deposit tiers or sites that are `closing` or `closed`.
- **Root Direct Margin Debit (`margin_root_debit`)**: Platform administrators (Root) may directly deduct **available (unfrozen) margin** with an explicit recorded reason for policy violations, dispute compensation, or verified unpaid affiliate payouts (**never breaching frozen collateral**). Both the deduction ledger entry (`margin_root_debit` / **Root direct margin debit**) and the full reason appear in your wallet ledger and an in-app notification; if the remaining balance falls below your current automatic tier's margin threshold, your site automatically downgrades in real time.
- **Dual-Condition Real-Time Automatic Site Tiers**:
  - Automatic (`auto`) subsites must meet **both** conditions to upgrade (and maintain their tier): (1) **cumulative net valid customer recharge principal ≥ threshold**—explicitly including regular customer and team external online top-ups plus net principal from `site_customer` vouchers issued by your subsite and redeemed by non-owner customers (including any Root manual tier-principal adjustments), while strictly excluding all owner top-ups, margin deposits (`site_margin`), earnings-to-margin transfers, and recharge bonuses; and (2) **Margin Wallet balance ≥ threshold**.
  - Once both conditions are met, the site **upgrades automatically in real time**, and if margin balance falls below the threshold it **downgrades automatically in real time**—re-evaluated immediately after customer top-ups, earnings-to-margin transfers, online margin top-ups, `site_margin` voucher redemptions, and Root margin credits/debits or adjustments (plus periodic background evaluation as a backstop; falling below the lowest enabled tier never auto-closes the site).
  - A **dual-zero tier** (0 net top-up threshold, 0 margin requirement) serves as the default starter tier granted immediately on open. Track your exact dual-condition progress, remaining gaps, and full enabled tier table on **Site Overview → Site level & upgrade progress** (shows a **Pinned by platform** notice when manually locked).

### 3.12 Redemption Codes

- Issue customer quota vouchers (`site_customer`): denomination `> 0` and `≤ $100,000` (up to 2 decimals), batch size `1 – 100`, with a required reason.
- Funded by **available earnings first, then excess margin**.
- **Two Critical Rules**:
  1. **Plaintext codes are shown once only**: Copy or export `.txt` / `.csv` immediately before closing the modal.
  2. **Freeze is irreversible (no Unfreeze button)**: Freezing blocks redemption without returning funds. To reclaim locked funds, you must **Cancel (Invalidate)** the voucher.
- Issue, freeze, and cancel all require **step-up verification (live browser session only; PAT prohibited)**.

### 3.13 Notifications & Announcements

- Publish targeted announcements to your subsite's regular users and/or team users (title ≤ 120 chars, Markdown/rich text sanitized up to 2000 plain-text chars).
- Published announcements **cannot return to draft**; they can only be recalled (archived read-only).

### 3.14 Staff Accounts

- **Browser-Only Security**: Strictly requires a live browser session (**PAT access is prohibited**). Create, edit, password reset, and delete all require **digest-bound step-up verification**.
- Username ≤ 20 chars (no `@`, globally unique); **staff passwords must be 15–128 characters**.
- Assign least-privilege presets (`support`, `operations`, `finance`) or granular permissions (6 total): `tickets.manage`, `customers.read`, `customers.balance`, `customers.topups`, `customers.usage`, `customers.disable`.
- Staff never see owner wallets/earnings/withdrawals, unmasked customer emails, or API keys, and cannot reset customer passwords or adjust customer balances.
- Editing, resetting password, disabling, or deleting staff **immediately revokes their active sessions**; disabling or removing `tickets.manage` automatically unassigns their open tickets.

### 3.15 Ticket Management

- Handle tickets assigned to your site with queue/status/priority/assignee filters, JSON export, public replies, internal staff notes, and assignment to owner or eligible staff.
- Image attachments: ≤ 5 MB each, ≤ 6 per ticket, ≤ 20 MB total; API-key-like strings are automatically redacted.
- Use personal tickets for personal orders and shared team tickets for team business. For usage disputes, the payer at the time of the request determines who can see the ticket. **Report this site to the platform** goes directly to platform support. Owners and subsite staff cannot view the complaint, messages or images and receive no notifications or badges.

### 3.16 Basic Authentication

Independently configure registration and email validation rules for your subsite customers (fully isolated from the main site's global switches). Saving requires **step-up verification (live browser session only; PAT prohibited)**:

- **Password login remains permanently enabled** (cannot be disabled to prevent account lockouts); independently toggle **Allow new user registration** (default on) and **Allow password registration** (default on).
- **Enable email verification** (**disabled by default** on subsites): Requires valid Custom SMTP or Resend credentials saved under **Email configuration** first; disabled in the UI and rejected by the server until outbound mail is configured.
- **Enable email domain restriction** (default off) & **Email domain whitelist** (up to 200 domains; cannot be empty when domain restriction is enabled), and **Enable email alias restriction** (default off; blocks both `+` and `.` in the email local part).

### 3.17 Email Configuration

Choose one of two mutually exclusive outbound mail modes (secrets are stored encrypted and never displayed back). Saving requires **step-up verification (live browser session only; PAT prohibited)**:

1. **Custom SMTP (`smtp`)**: Configure host, port, encryption (`None` / `SSL/TLS` / `STARTTLS`), credentials, and sender address. `localhost` and private/internal IPs are blocked (SSRF protection).
2. **Own Resend API (`resend`)**: Use your own Resend API key and verified sender domain.

- **Unconfigured Policy**: There is no platform default transport for subsites. Until valid SMTP or Resend credentials are saved, subsite operational mail sends return an error asking you to configure SMTP or Resend first (official site-closure migration emails continue to be delivered by the platform).
- Always click **Save** before clicking **Send test email**.

### 3.18 Site Settings

1. **Brand**: Name, website title, announcement, wallet notice, support contact, optional custom external docs URL (leave blank to use the built-in white-label `/docs/`), live chat provider and IDs, and Logo / Favicon (PNG/JPEG/WebP ≤ 200 KB; **click Save brand after uploading**).
2. **Custom Homepage**: Supports Markdown, safely isolated HTML (Shadow DOM + DOMPurify), or **cross-origin `https://` URLs only** (both server validation on save and frontend checks before render reject `http://`, same-origin URLs, and any platform, main-site, subsite, or API domain to prevent same-origin escape). Valid cross-origin HTTPS landing pages keep the platform header above an `iframe` strictly restricted to `sandbox="allow-scripts allow-forms allow-popups"` and `referrerpolicy="no-referrer"` (never granting `allow-same-origin` or `allow-top-navigation*`), with an external-link fallback button whenever the target blocks framing via `frame-ancestors`; leave blank to restore the default homepage.
3. **Multilingual Legal Pages**: Independent `en` and `zh-CN` User Agreement and Privacy Policy (never inherited from main site).
4. **Custom Domains**:
   - Submit two **distinct subdomains** (`Website Domain` + `API Domain`, **never an apex/root domain**) together—**submit them in the console before configuring DNS** to prevent pre-provisioning hijacking—and add the **2 default-line `CNAME` records** shown on the pending cards within **72 hours** (for normal bindings, **no TXT record is required**—Cloudflare validates ownership and issues HTTPS automatically over HTTP once your CNAME points to the target; if using Cloudflare DNS, turn off the orange proxy cloud so it stays DNS only; an ownership TXT record is only required when reclaiming a domain previously bound to another subsite to prevent dangling-CNAME takeover). Deleting an active or archived custom domain requires **step-up verification (live browser session only; PAT prohibited)**.
   - **DNS Host Record Tip**: Most DNS providers (such as Aliyun DNS and Cloudflare) automatically append your root domain. Omit the trailing root domain when entering host names (for example, enter `api` for `api.yourdomain.com` and `www` for `www.yourdomain.com`) to avoid duplicated suffixes that prevent verification.
   - **Automatic Check Schedule & "Check DNS now"**: While CNAME resolution is pending, background checks retry with exponential backoff (starting at 30 seconds up to 1 hour max); once verified and entering SSL issuance, status polling adapts automatically (**~every 15 seconds during initialization, ~every 30 seconds during certificate validation/issuance, and every 5 minutes once steady/active**). After adding DNS records, click **Check DNS now** on any pending custom domain card to verify immediately and refresh status right away (no step-up required).
   - **Dual-Domain Boundary**: Website domain serves pages/console only (calling `/v1` returns HTTP 403); API domain serves model requests (and console access) with `noindex`.
   - **Mainland China Homepage Acceleration (Optional, collapsed by default)**: Applies to custom **Website Domains** only. Expand **Mainland China acceleration (optional)** on your website domain card if you want faster Mainland China page loads: Step 1 adds the `_acme-challenge` CNAME delegation (which you can add alongside your initial CNAME even while the domain is still pending, and trigger immediately via **Check certificate**); Step 2 (the Mainland China split-line CNAME) unlocks automatically once **both the domain is active and the edge certificate is ready** (requires split-line DNS such as Aliyun DNS or DNSPod). **Never configure Mainland DNS routing on an API domain.**
5. **Search Engine Indexing**: Toggle indexing for your website domain (API domain is always `noindex`).
6. **Request Site Closure**: Submit a reason for platform review and scheduled notice period.

#### Set up live chat

Choose a provider under **Site settings → Brand**. Turning chat off keeps support tickets available. Switching providers retains both configurations. Your site never inherits another site’s chat settings. Before a rollback, ask the operator to check that the old version cannot re-enable chat using saved Tawk.to IDs. During the closure notice period, owners and administrators cannot change the provider or backup contact. Only Root can turn chat off in an emergency, with a reason and step-up verification.

**Set up SaleSmartly**

1. Ask the platform operator to allow your site to embed the dedicated chat page. Do not use the chat host as a website or API domain. Create a separate project for your site. Set up branding, Chinese and English greetings, and agent handoff. Allow customers to type right away and update your privacy notice.
2. Find the file name starting with `project_` in the installation code. Copy only the ID without `.js`, for example `project_123_456_789`. Never paste a script or secret. On an isolated test site, select SaleSmartly, enter the ID and click **Save brand**. To save the ID for later, switch back to **Off** or Tawk.to before saving.
3. Use the real project to send and receive text and images as a visitor and as a signed-in customer. **Keep the same browser data.** Leave a reply unread for customer A, sign out, then sign in as B. Repeat across tabs, with a new sign-in session, and when switching sites. Closing the window does not prove that the provider keeps chat histories separate. Do not go live if you have not verified isolation, messages fail, or another customer's history or unread count appears. If already live, turn chat off or switch back to your verified Tawk.to property and contact the platform operator.

**Where customers can chat.** Visitors can chat even on the sign-in and sign-up pages. Signed-in customers, including team leaders, members and independent employees, also chat anonymously. Site owners, subsite staff and platform administrators do not see the launcher by default. Test with a customer account. Chat stays hidden during payment and step-up verification and on sensitive pages such as account security, OTP verification and password recovery or reset. The Support Center shows only an inline **Live chat** button in the list and ticket details. It opens the same conversation as the bottom-right button on other pages.

**Order reviews and appeals.** The site does not send account, order or other business data to the plugin. Remind customers not to share passwords, verification codes or full API keys. Signed-in customers choose **Submit ticket** to open the form once in the Support Center. Visitors choose **Sign in to submit a ticket**. They can register first and return to the same form after signing in and completing any required OTP verification. Customers fill in and submit the form themselves. Chat text and images are not copied. If chat fails, customers can retry, use your backup contact or file a ticket.

**Tawk.to**. Select Tawk.to under **Site settings → Brand**.

1. In Tawk.to, select the property that should receive chats from your site's visitors. Open **Administration → Overview** and copy the **Property ID** beneath the property image. Paste it into **Tawk.to property ID** under **Site settings → Brand** in your site console.
2. Open **Administration → Chat Widget** in Tawk.to and select your widget. Copy the **Widget ID** below **Widget Status** and paste it into **Tawk.to widget ID** in your site console.
3. Check the **Direct Chat Link** on the same page. In `https://tawk.to/chat/PROPERTY_ID/WIDGET_ID?layout=modern`, the first segment after `/chat/` is the property ID and the second is the widget ID. Copy each ID separately, leaving out the question mark and everything after it.
4. Confirm the widget status is **Active** and click **Save brand** in your site console. Open your site's home page in a private browser window and check that the chat launcher appears for visitors. Tawk.to embeds the widget only on signed-out public pages. The sign-in and sign-up pages and eligible customer console pages use a direct chat link. In the Support Center, this link appears inline only.

### 3.19 Historical Site Accounts

When you own a closed (`closed`) historical subsite, your standalone owner account signs in via the main site domain and remains **permanently in read-only archive management mode**, with access strictly limited to the following **5 allowlisted capabilities** (personal consumption, personal wallet, API keys, teams, and referral participation remain permanently prohibited):

1. **Read-Only Historical Ledgers**: Inspect historical earnings, wallet ledgers, and export past settlement sheets under `Historical site accounts`;
2. **Security Settings**: Access `Security & Access` to change password, manage 2FA, and review active sessions;
3. **Withdraw Remaining Available Earnings**: Submit and track remaining USDT withdrawals for available earnings;
4. **One-time full margin withdrawal**: Spread earnings transferred to margin unlock 24 hours after their original posting time. Wait for those earnings to unlock, for all cycle, voucher and post-closure payout holds to clear, and for all outstanding transactions and closing negative offsets to settle. **All bonus reservations for pending top-ups must also clear**, even if they draw only on earnings and the margin wallet shows no holds. You can then request the full balance on one of the four USDT networks. Root reviews the request with step-up verification and pays offline. The 10% reserve and normal minimum withdrawal do not apply;
5. **Unbind Custom Domains**: Remove archived custom website domains.

**Archived Owner Self-Deletion**: Once earnings balance, margin balance, and all open transactions are zeroed out—and all custom domains have been unbound—the archived owner may self-delete their account under `Security & Access`.

### 3.20 Security & Access

Manage password, email binding, active sessions, 2FA, and scoped Personal Access Tokens (select matching `site_owner_*` scopes for permitted site management endpoints; for site-owner ticket endpoints `/api/adty/tickets*`, select **both** `profile:read` + `site_owner_customer:read` for read requests or **both** `profile:write` + `site_owner_customer:write` for write actions). **All step-up protected write operations and staff management endpoints strictly reject PATs and require an interactive browser session.**

---

## 4. Step-Up Verification & PAT Matrix

> **Platform Security Rule**: `/api/verify*` and every write endpoint protected by step-up verification **reject Personal Access Tokens (`AccessToken`) at the middleware boundary** and require an interactive live browser session with step-up verification.

| Action                                                                                                                       | Step-Up Required | Digest-Bound |                                                            PAT Allowed                                                             |
| ---------------------------------------------------------------------------------------------------------------------------- | :--------------: | :----------: | :--------------------------------------------------------------------------------------------------------------------------------: |
| Save default and group multipliers (`Pricing & Multiplier`)                                                                  |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Save USDT recharge bonus (`Recharge Bonus`)                                                                                  |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Save basic authentication (`Basic Authentication`)                                                                           |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Save email configuration (`Email configuration`)                                                                             |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Delete active or archived custom domain                                                                                      |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Freeze / cancel customer vouchers                                                                                            |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Reset customer password                                                                                                      |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Issue customer vouchers                                                                                                      |       Yes        |   **Yes**    |                                            **No (live browser session + step-up only)**                                            |
| Submit USDT earnings withdrawal / archived full margin withdrawal                                                            |       Yes        |   **Yes**    |                                            **No (live browser session + step-up only)**                                            |
| Earnings-to-margin, referral settings & risk release/void, invite withdrawal review/payout, team multiplier, closure request |       Yes        |      No      |                                            **No (live browser session + step-up only)**                                            |
| Create / edit / reset / delete staff account                                                                                 |       Yes        |   **Yes**    |                                            **No (live browser session + step-up only)**                                            |
| Brand, homepage, legal, SEO, Check DNS now, notices                                                                          |      **No**      |      —       |                                                Yes (matching `site_owner_*` scope)                                                 |
| Ticket management (`/api/adty/tickets*`)                                                                                     |      **No**      |      —       | Yes (both `profile:read` + `site_owner_customer:read` for reads, or both `profile:write` + `site_owner_customer:write` for writes) |

---

## 5. Site Closure Notice Period & Asset Handling

- **Login-Domain Isolation & Notice Period (`status = closing`)**:
  - While the subsite is `active` or in the closure notice period (`closing`), the standalone owner **may sign in only via the subsite domain** (main-site login and main-site password reset are blocked; contact Root for emergency recovery).
  - Once platform admins schedule closure, new sign-ups stop, customers receive migration notices with an in-app countdown banner, and partner referral links deactivate immediately. Write actions for pricing, bonuses, vouchers, site settings, password resets, notices, and adding/expanding staff are locked; you may continue withdrawing available owner earnings, reviewing existing affiliate withdrawals, closing tickets, disabling/deleting staff, and removing custom domains.
  - When scheduled closure executes (or Root triggers immediate closure), the system verifies there are no unresolved anomalies or pending payment orphans, flushes the closing tail ledger, and executes single-transaction immediate atomic migration directly into `closed` with no separate drain window.
- **After Scheduled Closure (`closed`)**:
  1. **Single-Transaction Atomic Migration**: Customers and active teams migrate automatically to the main site with full balances and order history (subsite team overrides are removed and the default resets to `1.0x`; all legacy personal and team API keys expire and must be re-created on the main site; subsite staff accounts are independently disabled and never migrated as customers).
  2. **Closing Tail Flush & Negative-Offset Deduction from Margin**: Closure immediately flushes the final partial-hour ledger. Owners can withdraw available earnings under `Historical site accounts`. New spread credits from the final settlement become withdrawable 24 hours after posting. **If any unresolved negative earnings or partner-reward offset remains after the final flush, it is offset against available earnings first and any remaining shortfall is deducted directly from the subsite's margin wallet.**
  3. **Full margin withdrawal and post-closure payouts**: The main site’s referral finance team takes over outstanding affiliate withdrawals and pays them offline. The platform deducts the corresponding held funds from the former owner’s wallet to cover each payout. Once all holds and pending top-up bonus reservations clear, transferred spread earnings mature, and outstanding transactions and closing negative offsets settle, follow §3.19 to request a **one-time full margin withdrawal**.
  4. **Permanent Archive Mode & Self-Deletion**: After formal closure, the standalone owner signs in via the main site domain and remains **permanently in read-only archive management mode** with only the 5 allowlisted capabilities in `§3.19` (personal consumption, API keys, teams, and referrals remain permanently blocked). Once earnings, margin, and all open transactions are zeroed out and all custom domains are unbound, the archived owner may self-delete their account.
  5. **Vouchers, Tickets & Domains**: Unredeemed `site_customer` vouchers carry over for migrated customers only; unused `site_margin` codes are canceled and released; open ordinary tickets transfer to the main site, while platform complaints keep their assigned agent; custom website domains switch to redirect mode and API domains unbind automatically.

---

## 6. Key Operational Pitfalls to Avoid

1. **Check available funds before enabling USDT Recharge Bonus**: Recharge bonuses apply to USDT only; insufficient earnings without authorized margin coverage will cause customer USDT top-up creation to fail.
2. **Check the funding source and reset threshold**: The 90% cycle allowance backs authorized bonuses and commissions. Excess margin backs customer redemption codes. To reset the cycle, qualifying top-ups must total at least 10% of the reset basis in §3.11. Check carried holds after a downgrade. Active sites must meet the current tier’s margin requirement to withdraw earnings, unless the deposit is zero. Root can debit available margin with a recorded reason (`margin_root_debit`), but cannot draw on frozen collateral. Find the reason in the wallet ledger and your notifications.
3. **Customers receive email when effective retail prices rise**: Check each group's rate before saving, especially when clearing an override restores a higher default.
4. **Voucher codes are shown once; Freeze has no Unfreeze**: Export codes immediately; use Cancel to return locked funds.
5. **Use vouchers for offline quota grants**: Direct manual credits to customers or teams are permanently retired.
6. **Automatic site tiers enforce BOTH net customer recharge principal AND Margin Wallet balance in real time**: Upgrades require meeting both cumulative net valid customer top-up principal (regular/team online top-ups + non-owner `site_customer` voucher redemptions; excluding owner top-ups, margin deposits/`site_margin`, earnings-to-margin transfers, and bonuses) and Margin Wallet balance thresholds. Dual-zero tiers are default starter tiers on open; customer top-ups, margin top-ups/transfers/vouchers, and Root debits/adjustments re-evaluate immediately, and falling below a tier's margin floor triggers real-time downgrade.
7. **Earnings withdrawals**: Each site spread credit is withdrawable after 24 hours. Partner commissions are withdrawable when their own freeze period ends. Active sites must meet the margin requirement for their tier. Root pays 1 USDT per USD after fees. Check the network and address prefix (`T` for TRC20 or `0x` for the three EVM networks).
8. **Customer referral commissions settle hourly on finalized paid-principal consumption with a configurable freeze period**: Configure `observation_days` in **Promotion Management → Settings** (default 7 days, range 0–90 days; `0` releases immediately upon coverage, `1–90` places covered commissions in **In freeze period** until auto-release). Released balance transfers are always 0% fee and instant—account for the up to 30% cap when pricing.
9. **Active-subsite affiliate cash withdrawals are paid offline by the owner and release the freeze upon uploading payout proof**: Supports USDT/Alipay (no WeChat Pay). Recording `TxID` or uploading payout proof releases the corresponding freeze—never mark false payouts; if an affiliate reports non-receipt via support ticket and platform review confirms unpaid violation, main-site Root will enforce recovery from your margin wallet.
10. **Never bind apex domains, submit domains before adding CNAMEs, and always share your API Domain with customers**: Normal bindings only need 2 default-line CNAME records (disable Cloudflare proxy orange cloud if using Cloudflare DNS, and avoid duplicating the root suffix) and can be verified immediately with **Check DNS now**; website domains reject `/v1` calls with 403; Mainland acceleration is optional for custom website domains only and Step 2 must wait until both domain activation and `_acme-challenge` edge certificate issuance complete.
11. **Subsite legal pages never fall back to main site text**: Fill both `en` and `zh-CN` where needed.
12. **Custom SMTP blocks internal IPs—save before testing**; always click **Save brand** after uploading logos; **custom homepage embeds allow cross-origin `https://` URLs only**.
13. **Use the full username or email to look up a customer.**
14. **Staff passwords require at least 15 characters**, and any password/permission/status edit immediately logs them out; never attempt to reset passwords for 2FA-enabled customers, team accounts, or owner accounts.
15. **Every step-up protected write action prohibits PATs**: Pricing, recharge bonuses, basic auth, email configuration, domain deletion, voucher actions, customer password resets, withdrawals, and staff management all require an interactive browser session; active/closing standalone owners can sign in only on their subsite domain.
16. **Respect all three cross-site anti-arbitrage red lines**: Never self-refer a new subsite (shared IP, device, email, or contact flags **`Suspected self-referral`** in Root review), never route a referring site's owner or paying customers to a referred subsite to double-dip on spread and partner commission (automatically flagged **`partner_overlap`** for platform review; confirmed violations may result in voiding unreleased partner commissions, terminating the referral relationship, or deducting margin), and never share the same USDT withdrawal address across upstream and downstream referred subsites (triggers a **`partner_payout_overlap`** anomaly alert).

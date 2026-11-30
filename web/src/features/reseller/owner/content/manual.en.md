# Site Owner Operations Manual & Guidelines

> **Audience**: Authorized subsite owners and subsite operations managers  
> **Visibility**: This manual is only available inside the authenticated console for site owners and platform administrators. Exact limits, supply discounts, tier thresholds, and deposit rules follow the live settings shown in your Site Owner Center and platform policy.

---

## 1. Account Scope & Workspace Overview

- **Pure Management Account & Login-Domain Isolation**: Subsites are provisioned by platform administrators with a dedicated management-only owner account. Pure site owners only see the **Site Management** and **Account** sidebar groups—no personal API keys, no personal consumption wallet, no direct model relay calls, and no personal referral participation. While a subsite is `active` or in the pre-drain closure notice period (`closing`), the standalone owner account **may sign in only through its own subsite domain** (signing in or initiating password reset from the main site domain is blocked; contact platform Root for emergency password or 2FA recovery). Once formally closed (`closed`), the owner signs in through the main site domain in permanent read-only archive management mode.
- **Strict Tenant Isolation**: You can only view and manage customers, teams, orders, tickets, earnings, and ledgers belonging to your own subsite. Upstream model channels, platform internal wallets, and other subsites are never exposed.
- **Sidebar Overview**:
  - **Site Management**: `Site Overview`, `Customers`, `Team management`, `Order management`, `Pricing & Multiplier`, `Recharge Bonus`, `Promotion Management`, `Earnings Details`, `Earnings Withdrawals`, `Settlement Sheets`, `Owner Wallets`, `Redemption Codes`, `Notifications`, `Staff accounts`, `Ticket management`, `Basic Authentication`, `Email configuration`, `Site settings`, `Site Owner Manual`.
  - **Account**: `Historical site accounts` (shown only when you own a closed historical subsite), `Security & Access`.

---

## 2. Quick Launch Checklist for a New Subsite

After receiving your owner account and default domains, complete these steps in order:

1. **Enable Two-Factor Authentication (2FA)** (`Security & Access`): Bind a TOTP authenticator app and store recovery codes offline. Sensitive actions (pricing changes, recharge bonuses, basic auth, email configuration, domain deletion, voucher actions, withdrawals, manual refunds, customer password resets, and staff management) require step-up verification and **all prohibit PAT access** (interactive browser sessions only).
2. **Configure Branding & Support** (`Site settings → Brand`): Set your site name, page title, announcement, wallet notice, support contact, upload PNG/JPEG/WebP Logo & Favicon (≤ 200 KB), and click **Save brand**. If using Tawk.to live chat, fill in both `property_id` and `widget_id`.
3. **Bind Custom Dual Domains (Optional)** (`Site settings → Custom domains`): Prepare two **distinct subdomains** (such as `www.yourdomain.com` for the website and `api.yourdomain.com` for API requests—**apex/root domains are prohibited**), submit them together in the console **before** adding DNS records (to prevent pre-provisioning hijacking by another subsite), add the **2 default-line `CNAME` records** shown on each card at your DNS provider (no TXT needed for normal binding; a TXT record is only required when reclaiming a domain previously bound to another subsite), and click **Check DNS now** to verify immediately within 72 hours. If you want faster Mainland China homepage loading, optionally expand **Mainland China acceleration (optional)** on your custom website domain card, add the `_acme-challenge` CNAME, click **Check certificate**, and configure Step 2 once both the domain and edge certificate are ready.
4. **Publish Legal Documents** (`Site settings → Multilingual legal pages`): Subsites **never inherit** the main site's legal documents. Fill in `zh-CN` and `en` versions of your User Agreement, Privacy Policy, and Refund Policy as needed; publishing a User Agreement or Privacy Policy automatically enables the sign-up consent checkbox and footer links.
5. **Configure Outbound Email & Test** (`Email configuration`): Subsites do not use a platform default mail transport. Configure **Custom SMTP** or your own **Resend API**, click **Save**, and then send a test email to confirm delivery. Until configured, subsite operational emails return an error prompting configuration.
6. **Configure Basic Authentication** (`Basic Authentication`): Password login remains permanently enabled (cannot be disabled to prevent site-wide lockouts). Independently manage new user sign-up, password registration, email verification (**disabled by default** and requires Step 5 outbound email first), email domain/alias restrictions, and the domain whitelist—completely isolated from main site settings.
7. **Review Supply Cost Factor & Set Retail Multiplier** (`Site Overview` → `Pricing & Multiplier`): Verify your `cost_factor` and configure a unified site retail multiplier (`1.0x – 10.0x`, default `1.0x` with zero markup).
8. **Configure Marketing Tools (Optional)** (`Recharge Bonus` / `Promotion Management`): Before enabling bonuses or referrals, ensure your **Earnings Wallet available balance** (or authorized 90% margin cycle allowance) is sufficient so customer checkouts are never blocked and commissions do not stall in pending coverage.

---

## 3. Feature-by-Feature Operations Guide

### 3.1 Site Overview

- Track key date-range metrics: new customers, paying customers, active customers, customer spend, platform supply cost, owner spread earnings, bonus spend, refunds, and daily trends.
- Displays current site status (`active` or `closing` countdown), website URL, API URL, and active supply cost factor (`cost_factor`).
- Any `skipped_usd` figure indicates usage temporarily flagged for platform risk review, not missing funds.

### 3.2 Customers

- **Customer List**: Paginated by sign-up time (20 per page), automatically excluding subsite staff accounts and standalone team staff sub-accounts.
- **Visibility Controls**: Visibility of email addresses (masked by default, e.g. `a***@example.com`), balances, top-ups, usage, request logs, and API key lists is governed by platform policy. Request logs strip customer IPs and internal channel IDs; full plaintext API keys are **never shown**.
- **Exact Lookup**: Accepts only an **exact username or exact email** (no fuzzy search), rate-limited per hour (default **20 lookups/hour**, **counting misses too**) with audit logging.
- **Reset Customer Password**: Allowed only for regular customers of your subsite who do **not** have 2FA enabled (**strictly prohibited for 2FA-enabled customers, any team leader, team staff, or owner account**). Set manually (8–128 chars) or generate a random password (12 / 16 / 20 / 24 chars, **shown once only**), with a mandatory reset reason and **interactive browser step-up verification (PAT prohibited)**. Immediately revokes all active sessions and PATs for that customer, sends a security alert, and enforces a password change on next web login (without blocking existing API key calls); disabled while closing.
- **Report Customer**: Submit suspected abuse or policy violations (≤ 1000 chars) to platform risk control.
- **Important**: Direct manual balance credits by site owners are retired. Always issue customer quota via **Redemption Codes** (`vouchers`).

### 3.3 Team Management

Provides three tabs (`Teams`, `Create team`, `Team registration links`) matching the main site's team management capabilities:

1. **Teams & Details (`Teams`)**: View your subsite's active/closed teams, members, bound API keys, and shared balance ledger.
2. **Create Team (`Create team`)**: Appoint an enabled customer of your subsite as team leader with a team name (1–64 chars) and supply price multiplier (`1.0` – `10.0`, blank defaults to `1.0`). Cross-site customers are rejected; disabled while closing.
3. **Team Registration Links (`Team registration links`)**: Issue one-time registration links (1–168 hours validity, shown once, bound to your subsite's public domain) and **revoke** unused links.
4. **Adjust Active Team Supply Multiplier**: Valid range **`1.0` – `10.0`** (up to 4 decimals). Billing formula: `Team Price = Subsite Supply Cost × Team Multiplier` (cannot go below `1.0x`). Changes affect only future requests.
5. **Boundary**: Manual team balance top-ups remain permanently disabled; team leaders recharge online.

### 3.4 Orders & Customer Refunds

- Filter unified subsite orders by `trade_no`, username, `tx_hash`, order type, status, and payment method.
- **Manual Refunds**: Initiate partial or full refunds on your **customer online top-up orders** through the 7-step state machine: `Initiate → Approve → Reclaim Quota → Handle Bonus → Clawback Commission → Record Payout Proof → Complete` (or `Terminate`). Redeemed `site_customer` voucher orders cannot use the online cash refund flow.
- **Refund & Three-Party Clawback Boundary**: Refunds of unconsumed principal do not claw back consumption commissions. Manual refunds of **already-consumed principal** or external payment chargebacks trigger proportional three-party clawbacks across subsite owner earnings (falling back to margin if earnings are insufficient), referring partner rewards, and affiliate commissions based on the original order's consumed-principal allocation.
- Every step requires **digest-bound step-up verification (live browser session only; PAT prohibited)**. You cannot refund owner margin top-up orders.

### 3.5 Pricing & Multiplier

- **Single Unified Retail Multiplier**: Configure one site-wide multiplier `M` between **`1.0` and `10.0`** (up to 4 decimals; default `1.0`).
- **Profit Formula**:
  - `Subsite Supply Cost = Main Group Price × Supply Cost Factor (d)`
  - `Customer Price = Subsite Supply Cost × Retail Multiplier (M) = Main Group Price × d × M`
  - `Owner Spread Earnings = Customer Charge − Supply Cost = Supply Cost × (M − 1)`
- **Immediate Effect & Price-Increase Email**:
  - Changes take effect **immediately** after **step-up verification (live browser session only; PAT prohibited)**.
  - **Every time you increase `M`, the system automatically emails all customers with verified emails on your subsite.** Double-check decimal digits before saving to avoid frequent price-hike notices.

### 3.6 Recharge Bonus

- Configure the **USDT** recharge bonus rate (shared across all enabled USDT deposit chains: TRC20 / ERC20 / BEP20 / Polygon / X Layer; Alipay and WeChat Pay do not support recharge bonuses) from `0%` to `100%` when USDT is enabled on the main site. Applies only to regular customer online USDT wallet top-ups (not team top-ups or owner margin top-ups). Requires **step-up verification (live browser session only; PAT prohibited)**.
- **Funding Pre-Freeze Warning**:
  - The bonus amount is pre-frozen the instant a customer creates an online USDT top-up order—first from **available earnings**, and then from your **90% margin cycle allowance** only if platform admins authorized margin bonus coverage.
  - **If available funds cannot cover the bonus, customer USDT checkout fails immediately.**
  - Canceled/expired orders release the pre-freeze; refunds only claw back the unconsumed bonus proportion, as consumed bonuses are atomically settled during billing and are non-refundable.

### 3.7 Promotion Management

Includes summary KPIs, a **Cover Pending Commissions** button, and 5 tabs (`Withdrawals`, `Affiliates`, `Commissions`, `Audit Logs`, `Settings`).

- **Prerequisites**:
  1. `Default commission rate`: **`0% – 30%`** (hard cap 30%).
  2. `Pending coverage cap (USD)`: must be **`> 0`**.
- **Hourly Finalized-Consumption Settlement & 24-Hour Per-Entry Maturity**:
  - **Commission Basis**: Calculated strictly on referred customers' net **paid personal online top-up principal** consumed once requests reach an irreversible finalized state (completed synchronous settlements or succeeded asynchronous tasks). Top-ups themselves, recharge bonuses, quota vouchers, commission-to-balance transfers, manual admin adjustments, and team top-ups/consumption never generate commission.
  - **Attribution & Rate**: Single-tier direct invites only; self-invites, circular invites, and cross-site bindings are blocked; invitees must bind during registration or before their first paid order. Hourly batches use the active rate at settlement time (rate reductions, affiliate suspensions, or disabling the program automatically notify affected affiliates via in-app notice and email).
  - **24-Hour Per-Entry Maturity (`available_at`)**: Each settled commission entry records **`available_at = settled_at + 24h`** (with live current-hour estimates displayed in the UI). Both **Transfer to Balance** and **External Cash Withdrawal** can only use matured entries (`available_at <= now`) net of any pending negative offsets.
  - **Refunds & Chargebacks**: Refunds of unconsumed principal do not claw back consumption commissions; failed async tasks generate no commission; cross-hour consumption refunds, manual refunds of consumed principal, or external chargebacks record proportional negative offsets for the affiliate (automatically cleared against future positive commissions without taking balances negative).
- **Coverage & Risk Release**: Each hourly run settles subsite spread earnings first, then covers subsite referral commissions—freezing available earnings first, then authorized 90% margin cycle allowance; uncovered entries wait in `pending_coverage` and fill in FIFO order once funds are replenished. Releasing a `risk_held` entry after inspection must likewise enter this funding coverage queue rather than bypassing backing checks.
- **Affiliate Payouts & 72-Hour Affiliate Dispute Cooling Protection**:
  - **Transfer to Balance**: Available for matured (24h+) commission at 0% fee, no minimum, instant, and no manual review (atomically deducts the corresponding freeze).
  - **External Cash Withdrawal (72-Hour Dispute Cooling Window)**: Optionally enable **USDT** (`TRC20 / BEP20 / POLYGON / XLAYER`) and/or **Alipay** (with CNY rate; QR code optional; WeChat Pay is not supported). For an active subsite, after **you transfer funds offline**, record the `TxID` or upload payout proof (≤ 5 MB), and mark the withdrawal paid, the frozen backing is **not released immediately**—the withdrawal enters **`paid_cooling` (72-hour affiliate dispute cooling window)**. Once 72 hours pass with no dispute, or if the affiliate clicks **Confirm Receipt** early, the request transitions to `settled_released` and releases the freeze back to your earnings or margin wallet. If the affiliate did not receive funds, they may upload evidence and open a dispute within 72 hours (`disputed`), blocking auto-release and escalating to main-site Root arbitration: if rejected, your freeze is released; if upheld, the platform pays the affiliate and permanently deducts the corresponding freeze from your earnings/margin wallet. For withdrawals taken over and paid by main-site finance after subsite closure, the corresponding freeze is likewise permanently deducted to reimburse the platform.
- **Automatic Docs Sync**: Changes to your referral switch, default commission rate, and cash withdrawal methods automatically sync to your subsite's `/docs/` Referral Program guide (and hide the sidebar entry when disabled).

### 3.8 Earnings Details & Exports

- Inspect per-request model, group, customer ID, request ID, customer spend, and owner spread earnings (50 rows/page; finalized spread earnings batch-settle into the earnings wallet at the top of each hour).
- Export CSV reports (`Earnings Ledger`, `Operations Report`, `Customer Summary`) up to 100,000 rows per export with CSV-formula sanitization and masked customer emails.

### 3.9 Earnings Withdrawals

- **USDT Only (4 Networks)**: `TRC20` (starts with `T`) and `BEP20 / POLYGON / XLAYER` (starts with `0x`). Alipay and WeChat Pay are not supported for owner withdrawals.
- **Thresholds, Fees & Locked Exchange Rate**: Live minimum amount, fixed fee, and exchange-rate snapshot are shown on the form; **the owner USDT withdrawal rate defaults to `1.0000` and is strictly bounded to `[0.95, 1.05]`**. Submission requires **digest-bound step-up verification (live browser session only; PAT prohibited)**.
- **Hourly Batch Settlement & 24-Hour Per-Entry Maturity**: Finalized spread earnings and 5% partner referral rewards batch-settle into your earnings wallet at the top of each hour (with live current-hour estimates shown in the console) and record per-entry maturity **`available_at = settled_at + 24h`**. Unmatured earnings may cover subsite bonuses and referral commissions, while **owner USDT withdrawals, `site_customer` voucher issuance, and earnings-to-margin transfers require matured (24h+) earnings** under the split-freeze protection formula. **Owner earnings withdrawals are not subject to the 72-hour affiliate dispute cooling window.** If an operating-wallet shortfall triggers a `SettleHoldReason` hold, positive earnings credits, withdrawals, voucher issuance, and earnings-to-margin transfers pause until resolved with platform support.
- Pending requests can be self-canceled until platform admins mark them `paying`.

### 3.10 Settlement Sheets

- Generated daily for the previous business day (default `Asia/Shanghai`). Post-settlement refunds or adjustments create versioned revisions you can compare side by side.
- Supports one-click **Export CSV** and clean A4 **Save as PDF**.

### 3.11 Owner Wallets, Margin Pools & Site Tiers

Displays your **Earnings Wallet (`earnings`)** and **Margin Wallet (`margin`)** alongside full transaction ledgers (margin holds are tracked in three separate, non-overlapping buckets: cycle business freeze, excess voucher freeze, and pending recharge-bonus reservation).

#### Two Separate Margin Pools

| Pool | Used For | Platform Authorization | Notes |
|---|---|---|---|
| **90% Cycle Allowance** (10% reserve floor) | Customer recharge bonus coverage & referral commission coverage | **Required** (independent switches) | Once exhausted, **cumulative qualifying deposits** within the cycle (online margin top-up, matured 24h+ earnings-to-margin transfer, `site_margin` code redemption, or direct Root credit) must reach **10% of the tier target (`>= 0.1T`)** to open a new cycle, reset cycle usage, and resume backlogged items |
| **Excess Margin** (above 100% tier floor) | Customer quota voucher issuance when matured earnings are insufficient | **Not required** (automatic) | Does not consume the 90% cycle pool and never breaches your tier's 100% deposit floor; after a tier downgrade, excess unlocks smoothly once cycle usage/holds drop within 90% of the new tier target; check this page or platform policy for exact deposit requirements |

- **Funding Margin**: Online margin top-up (via enabled Epay or USDT deposit chains; Epay checkout displays the USD amount due), instant transfer from **matured (24h+) available earnings** to margin (unmatured earnings cannot bypass the 24h buffer via margin transfer; no step-up needed; opens a new cycle once cumulative qualifying deposits reach `0.1T`), or redeeming a platform-issued `site_margin` recharge code.
- **Site Tiers**: Evaluated automatically based on cumulative net valid customer recharge principal—**explicitly including** regular customer and team external online top-ups plus **net principal from `site_customer` vouchers issued by your subsite and redeemed by non-owner customers** (net of completed refunds, plus any main-site Root manual tier-principal adjustments). All owner top-ups, margin deposits (including `site_margin` codes), earnings-to-margin transfers, and recharge bonuses are strictly excluded. Refer to your Site Owner Center or contact platform support for tier and supply discount details.

### 3.12 Redemption Codes

- Issue customer quota vouchers (`site_customer`): denomination `> 0` and `≤ $100,000` (up to 2 decimals), batch size `1 – 100`, with a required reason.
- Funded by **available matured (24h+) earnings first, then excess margin**.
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

- Handle subsite customer tickets with queue/status/priority/assignee filters, JSON export, public replies, internal staff notes, and assignment to owner or eligible staff.
- Image attachments: ≤ 5 MB each, ≤ 6 per ticket, ≤ 20 MB total; API-key-like strings are automatically redacted.

### 3.16 Basic Authentication

Independently configure registration and email validation rules for your subsite customers (fully isolated from the main site's global switches). Saving requires **step-up verification (live browser session only; PAT prohibited)**:

- **Password login remains permanently enabled** (cannot be disabled to prevent account lockouts); independently toggle **Allow new user registration** (default on) and **Allow password registration** (default on).
- **Enable email verification** (**disabled by default** on subsites): Requires valid Custom SMTP or Resend credentials saved under **Email configuration** first; disabled in the UI and rejected by the server until outbound mail is configured.
- **Enable email domain restriction** (default off) & **Email domain whitelist** (up to 200 domains; cannot be empty when domain restriction is enabled), and **Enable email alias restriction** (default off; blocks `+` aliases).

### 3.17 Email Configuration

Choose one of two mutually exclusive outbound mail modes (secrets are stored encrypted and never displayed back). Saving requires **step-up verification (live browser session only; PAT prohibited)**:
1. **Custom SMTP (`smtp`)**: Configure host, port, encryption (`None` / `SSL/TLS` / `STARTTLS`), credentials, and sender address. `localhost` and private/internal IPs are blocked (SSRF protection).
2. **Own Resend API (`resend`)**: Use your own Resend API key and verified sender domain.

- **Unconfigured Policy**: There is no platform default transport for subsites. Until valid SMTP or Resend credentials are saved, subsite operational mail sends return an error asking you to configure SMTP or Resend first (official site-closure migration emails continue to be delivered by the platform).
- Always click **Save** before clicking **Send test email**.

### 3.18 Site Settings

1. **Brand**: Name, website title, announcement, wallet notice, support contact, optional custom external docs URL (leave blank to use the built-in white-label `/docs/`), Tawk.to IDs, and Logo / Favicon (PNG/JPEG/WebP ≤ 200 KB; **click Save brand after uploading**).
2. **Custom Homepage**: Supports Markdown, safely isolated HTML (Shadow DOM + DOMPurify), or **cross-origin `https://` URLs only** (both server validation on save and frontend checks before render reject `http://`, same-origin URLs, and any platform, main-site, subsite, or API domain to prevent same-origin escape). Valid cross-origin HTTPS landing pages keep the platform header above an `iframe` strictly restricted to `sandbox="allow-scripts allow-forms allow-popups"` and `referrerpolicy="no-referrer"` (never granting `allow-same-origin` or `allow-top-navigation*`), with an external-link fallback button whenever the target blocks framing via `frame-ancestors`; leave blank to restore the default homepage.
3. **Multilingual Legal Pages**: Independent `en` and `zh-CN` User Agreement, Privacy Policy, and Refund Policy (never inherited from main site).
4. **Custom Domains**:
   - Submit two **distinct subdomains** (`Website Domain` + `API Domain`, **never an apex/root domain**) together—**submit them in the console before configuring DNS** to prevent pre-provisioning hijacking—and add the **2 default-line `CNAME` records** shown on the pending cards within **72 hours** (for normal bindings, **no TXT record is required**—Cloudflare validates ownership and issues HTTPS automatically over HTTP once your CNAME points to the target; if using Cloudflare DNS, turn off the orange proxy cloud so it stays DNS only; an ownership TXT record is only required when reclaiming a domain previously bound to another subsite to prevent dangling-CNAME takeover). Deleting an active or archived custom domain requires **step-up verification (live browser session only; PAT prohibited)**.
   - **DNS Host Record Tip**: Most DNS providers (such as Aliyun DNS and Cloudflare) automatically append your root domain. Omit the trailing root domain when entering host names (for example, enter `api` for `api.yourdomain.com` and `www` for `www.yourdomain.com`) to avoid duplicated suffixes that prevent verification.
   - **Automatic Check Schedule & "Check DNS now"**: While CNAME resolution is pending, background checks retry with exponential backoff (starting at 30 seconds up to 1 hour max); once verified, status checks run every 5 minutes until SSL activates. After adding DNS records, click **Check DNS now** on any pending custom domain card to verify immediately and refresh status right away (10-second cooldown per domain; no step-up required).
   - **Dual-Domain Boundary**: Website domain serves pages/console only (calling `/v1` returns HTTP 403); API domain serves model requests (and console access) with `noindex`.
   - **Mainland China Homepage Acceleration (Optional, collapsed by default)**: Applies to custom **Website Domains** only. Expand **Mainland China acceleration (optional)** on your website domain card if you want faster Mainland China page loads: Step 1 adds the `_acme-challenge` CNAME delegation (which you can add alongside your initial CNAME even while the domain is still pending, and trigger immediately via **Check certificate**); Step 2 (the Mainland China split-line CNAME) unlocks automatically once **both the domain is active and the edge certificate is ready** (requires split-line DNS such as Aliyun DNS or DNSPod). **Never configure Mainland DNS routing on an API domain.**
5. **Search Engine Indexing**: Toggle indexing for your website domain (API domain is always `noindex`).
6. **Request Site Closure**: Submit a reason for platform review and scheduled notice period.

#### Set up Tawk.to live chat

1. In Tawk.to, select the property that should receive chats from your site's visitors. Open **Administration → Overview** and copy the **Property ID** beneath the property image. Paste it into **Tawk.to property ID** under **Site settings → Brand** in your site console.
2. Open **Administration → Chat Widget** in Tawk.to and select your widget. Copy the **Widget ID** below **Widget Status** and paste it into **Tawk.to widget ID** in your site console.
3. Check the **Direct Chat Link** on the same page. In `https://tawk.to/chat/PROPERTY_ID/WIDGET_ID?layout=modern`, the first segment after `/chat/` is the property ID and the second is the widget ID. Copy each ID separately, leaving out the question mark and everything after it.
4. Confirm the widget status is **Active** and click **Save brand** in your site console. Open your site's home page in a private browser window and check that the chat launcher appears for visitors.

### 3.19 Historical Site Accounts

When you own a closed (`closed`) historical subsite, your standalone owner account signs in via the main site domain and remains **permanently in read-only archive management mode**, with access strictly limited to the following **5 allowlisted capabilities** (personal consumption, personal wallet, API keys, teams, and referral participation remain permanently prohibited):

1. **Read-Only Historical Ledgers**: Inspect historical earnings, wallet ledgers, and export past settlement sheets under `Historical site accounts`;
2. **Security Settings**: Access `Security & Access` to change password, manage 2FA, and review active sessions;
3. **Withdraw Remaining Matured Earnings**: Submit and track remaining USDT withdrawals for matured earnings;
4. **One-Time Full Margin Refund**: Once all cycle freezes, voucher freezes, pending bonus reservations, in-flight 72-hour cooling/disputed withdrawals, post-closure payout freezes, open refunds, and closing negative offsets reach zero, submit a one-time full margin refund request via the 4 USDT networks (reviewed by Root with step-up verification; waives the 10% floor and normal minimum withdrawal threshold; not subject to the 72-hour cooling window);
5. **Unbind Custom Domains**: Remove archived custom website domains.

**Archived Owner Self-Deletion**: Once earnings balance, margin balance, in-flight `paid_cooling`/`disputed` records, and all open orders/refunds are zeroed out—and all custom domains have been unbound—the archived owner may self-delete their account under `Security & Access`.

### 3.20 Security & Access

Manage password, email binding, active sessions, 2FA, and scoped Personal Access Tokens (select matching `site_owner_*` scopes for permitted site management endpoints; for site-owner ticket endpoints `/api/adty/tickets*`, select **both** `profile:read` + `site_owner_customer:read` for read requests or **both** `profile:write` + `site_owner_customer:write` for write actions). **All step-up protected write operations and staff management endpoints strictly reject PATs and require an interactive browser session.**

---

## 4. Step-Up Verification & PAT Matrix

> **Platform Security Rule**: `/api/verify*` and every write endpoint protected by step-up verification **reject Personal Access Tokens (`AccessToken`) at the middleware boundary** and require an interactive live browser session with step-up verification.

| Action | Step-Up Required | Digest-Bound | PAT Allowed |
|---|:---:|:---:|:---:|
| Save retail multiplier (`Pricing & Multiplier`) | Yes | No | **No (live browser session + step-up only)** |
| Save USDT recharge bonus (`Recharge Bonus`) | Yes | No | **No (live browser session + step-up only)** |
| Save basic authentication (`Basic Authentication`) | Yes | No | **No (live browser session + step-up only)** |
| Save email configuration (`Email configuration`) | Yes | No | **No (live browser session + step-up only)** |
| Delete active or archived custom domain | Yes | No | **No (live browser session + step-up only)** |
| Freeze / cancel customer vouchers | Yes | No | **No (live browser session + step-up only)** |
| Reset customer password | Yes | No | **No (live browser session + step-up only)** |
| Issue customer vouchers | Yes | **Yes** | **No (live browser session + step-up only)** |
| Submit USDT earnings withdrawal | Yes | **Yes** | **No (live browser session + step-up only)** |
| Initiate / advance customer manual refund | Yes | **Yes** | **No (live browser session + step-up only)** |
| Create / edit / reset / delete staff account | Yes | **Yes** | **No (live browser session + step-up only)** |
| Brand, homepage, legal, SEO, Check DNS now, referral settings, team multiplier, earnings-to-margin, notices, closure request | **No** | — | Yes (matching `site_owner_*` scope) |
| Ticket management (`/api/adty/tickets*`) | **No** | — | Yes (both `profile:read` + `site_owner_customer:read` for reads, or both `profile:write` + `site_owner_customer:write` for writes) |

---

## 5. Site Closure Notice Period & Asset Handling

- **Login-Domain Isolation & Notice Period (`status = closing`)**:
  - While the subsite is `active` or in the pre-drain notice period (`closing`), the standalone owner **may sign in only via the subsite domain** (main-site login and main-site password reset are blocked; contact Root for emergency recovery).
  - Once platform admins schedule closure, new sign-ups stop, customers receive migration notices with an in-app countdown banner, and partner referral links deactivate immediately. Write actions for pricing, bonuses, vouchers, site settings, password resets, notices, and adding/expanding staff are locked; you may continue withdrawing matured owner earnings, reviewing existing affiliate withdrawals, closing tickets, disabling/deleting staff, and removing custom domains.
  - Once the scheduled drain window starts, the subsite immediately rejects all new business requests until single-transaction atomic migration completes and marks the site `closed`.
- **After Scheduled Closure (`closed`)**:
  1. **Single-Transaction Atomic Migration**: Customers and active teams migrate automatically to the main site with full balances and order history (subsite team multipliers normalize to `1.0x`; all legacy personal and team API keys expire and must be re-created on the main site; subsite staff accounts are independently disabled and never migrated as customers).
  2. **Closing Tail Flush & Negative-Offset Deduction from Margin**: Closure immediately flushes the final partial-hour ledger. Confirmed positive owner earnings remain withdrawable via USDT under `Historical site accounts`. **If any unresolved negative earnings or partner-reward offset remains after the final flush, it is offset against available earnings first and any remaining shortfall is deducted directly from the subsite's margin wallet.**
  3. **One-Time Full Margin Refund & In-Flight Cooling Protection**: Unfinished affiliate external withdrawals transfer to main-site finance for offline payout, permanently deducting the corresponding freeze from the former owner's wallet to reimburse the platform. Existing 72-hour cooling or disputed affiliate withdrawals retain their dispute portal on the main site. Once all cycle freezes, voucher freezes, pending reservations, in-flight 72-hour cooling/disputed withdrawals, post-closure payout freezes, open refunds, and closing negative offsets **reach zero**, the owner may submit a **one-time full margin refund** via USDT (Root step-up approval; no 72-hour cooling).
  4. **Permanent Archive Mode & Self-Deletion**: After formal closure, the standalone owner signs in via the main site domain and remains **permanently in read-only archive management mode** with only the 5 allowlisted capabilities in `§3.19` (personal consumption, API keys, teams, and referrals remain permanently blocked). Once earnings, margin, in-flight `paid_cooling`/`disputed` records, and all open orders/refunds are zeroed out and all custom domains are unbound, the archived owner may self-delete their account.
  5. **Vouchers, Tickets & Domains**: Unredeemed `site_customer` vouchers carry over for migrated customers only; unused `site_margin` codes are canceled and released; open tickets transfer to the main site; custom website domains switch to redirect mode and API domains unbind automatically.

---

## 6. Key Operational Pitfalls to Avoid

1. **Check available funds before enabling USDT Recharge Bonus**: Recharge bonuses apply to USDT only; insufficient earnings without authorized margin coverage will cause customer USDT top-up creation to fail.
2. **Keep the two margin pools and 24-hour maturity distinct**: The 90% cycle pool backs authorized bonus/commission coverage (and requires cumulative qualifying deposits `>= 0.1T` to open a new cycle); excess margin backs voucher issuance. Only **matured (24h+) earnings** can be withdrawn or used for voucher issuance or earnings-to-margin transfers.
3. **Increasing the retail multiplier takes effect immediately and emails customers**: Verify decimals carefully before saving.
4. **Voucher codes are shown once; Freeze has no Unfreeze**: Export codes immediately; use Cancel to return locked funds.
5. **Use vouchers for offline quota grants**: Direct manual credits to customers or teams are permanently retired.
6. **Site tier progress counts net valid customer online top-ups AND redeemed `site_customer` voucher principal**: Regular customer/team external online top-ups and non-owner redemptions of `site_customer` vouchers both count (net of refunds); all owner top-ups, margin deposits (`site_margin`), earnings-to-margin transfers, and recharge bonuses are excluded.
7. **Owner withdrawals are USDT-only across 4 networks with 24-hour per-entry maturity**: The owner USDT exchange rate is locked within `[0.95, 1.05]` and not subject to 72-hour cooling; double-check network and address prefix (`T...` for TRC20, `0x...` for EVM chains).
8. **Referral commissions settle hourly on finalized paid-principal consumption and unlock after 24 hours**: Matured balance transfers are always 0% fee and instant—account for the up to 30% cap when pricing. Refunds of unconsumed principal do not claw back consumption commissions, while manual refunds of consumed principal or chargebacks trigger proportional three-party clawbacks.
9. **Active-subsite affiliate cash withdrawals are paid offline by the owner under a 72-hour dispute cooling window**: Supports USDT/Alipay (no WeChat Pay). After uploading payout proof, the freeze is released only after 72 hours with no dispute or upon affiliate receipt confirmation—never mark false payouts (upheld disputes deduct your freeze and log a violation).
10. **Never bind apex domains, submit domains before adding CNAMEs, and always share your API Domain with customers**: Normal bindings only need 2 default-line CNAME records (disable Cloudflare proxy orange cloud if using Cloudflare DNS, and avoid duplicating the root suffix) and can be verified immediately with **Check DNS now**; website domains reject `/v1` calls with 403; Mainland acceleration is optional for custom website domains only and Step 2 must wait until both domain activation and `_acme-challenge` edge certificate issuance complete.
11. **Subsite legal pages never fall back to main site text**: Fill both `en` and `zh-CN` where needed.
12. **Custom SMTP blocks internal IPs—save before testing**; always click **Save brand** after uploading logos; **custom homepage embeds allow cross-origin `https://` URLs only**.
13. **Exact customer lookup consumes hourly quota even on misses** (default 20/hour).
14. **Staff passwords require at least 15 characters**, and any password/permission/status edit immediately logs them out; never attempt to reset passwords for 2FA-enabled customers, team accounts, or owner accounts.
15. **Every step-up protected write action prohibits PATs**: Pricing, recharge bonuses, basic auth, email configuration, domain deletion, voucher actions, customer password resets, withdrawals, manual refunds, and staff management all require an interactive browser session; active/closing standalone owners can sign in only on their subsite domain.

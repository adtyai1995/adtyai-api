<div align="center">

# ADTY AI

A self-hosted AI API gateway with a unified console for the main site, reseller subsites, teams, fund ledgers, and support operations.

<p>
  <a href="./README.md">简体中文</a> |
  <strong>English</strong>
</p>

<p>
  <a href="https://github.com/adtyai1995/adtyai-api">github.com/adtyai1995/adtyai-api</a><br>
  Image <code>ghcr.io/adtyai1995/adtyai-api</code><br>
  Creator <a href="https://github.com/adtyai1995">adtyai1995</a><br>
  License <a href="./LICENSE">GNU AGPL v3</a>
</p>

</div>

The product interface and repository documentation support **Simplified Chinese** and **English** only: this file and [README.md](./README.md) (Simplified Chinese default).

---

## Overview

ADTY AI unifies multiple upstream AI model providers behind a single API gateway and provides one web console to manage account authentication, model pricing, multi-channel payments, zero-overdraft fund ledgers, reseller subsites, shared team balances, delegated subsite staff, ticket management, announcements, and transactional auditing.

- **Delivered product**: Web console and API service.
- **Database and cache**: **PostgreSQL 18.x** for both the primary database and any separate log database, paired with **Redis** for caching.
- **Accounting scale**: Fixed integer quota scale of **1 USD = 500,000 quota** to prevent floating-point drift.

| Item | Value |
| --- | --- |
| Repository | https://github.com/adtyai1995/adtyai-api |
| Container image | `ghcr.io/adtyai1995/adtyai-api` |
| Creator | [adtyai1995](https://github.com/adtyai1995) |
| Issues & Security | Repository Issues and Security Advisories |

Container images are tested and built for `linux/amd64` and `linux/arm64` by [`.github/workflows/adty-ghcr.yml`](./.github/workflows/adty-ghcr.yml) and published to `ghcr.io/adtyai1995/adtyai-api`. Production deployments must pin an immutable commit tag (for example `ghcr.io/adtyai1995/adtyai-api:sha-1a2b3c4`) rather than a floating tag. Backend and frontend share the build-time `VERSION` (`main-<short SHA>`, release tag, `<branch>-<short SHA>`, or `pr-<number>-<short SHA>`). The short SHA is the first seven characters of the build commit.

---

## Languages and Bilingual Operations

All UI screens, docs, order and ledger copy, forms, error messages, announcements, tickets, and fixed notice templates are delivered in Simplified Chinese and English only:

- **Simplified Chinese (`zh-CN`)**: Default for Chinese browser preferences; formal landing route `/zh-cn`.
- **English (`en`)**: Default for all other preferences; formal landing route `/` (`x-default`).
- **Explicit user choice wins**; fixed notice templates maintain both languages in the admin console.
- **Dynamic translation**: Root can configure a system translation job to translate dynamic Chinese notices into English. Failures keep the Chinese source and mark English as pending, never charging customers, teams, or site owners and never calling this gateway recursively.

---

## Roles and Authorization

| Role | Scope & Boundaries |
| --- | --- |
| **Root (Super Admin)** | Platform-wide settings, upstream channels and models, payment channels and scenes, opening/closing subsites, site levels and withdrawal review, main-site team creation, granular admin delegation, and full audit trails. |
| **Ordinary Admin** | Zero console permissions by default; Root enables or revokes individual `area · action` grants at any time. Unauthorized requests return `403`. |
| **Subsite Owner** | Dedicated management-only account created by Root when opening a site and permanently fixed (no replacement, transfer, or consumer/API access); manages that site's branding, domains, default and per-group retail multipliers, customers, site teams, site tickets, one-level invite commissions, earnings/margin wallets, and staff grants. |
| **Subsite Staff** | Dedicated staff account created by the site owner, scoped exclusively to `/site-staff`; support, operations, and finance roles are read-only by default, with explicit opt-in for sensitive actions. Any permission change, disablement, or deletion invalidates active sessions immediately. |
| **Team Leader** | Manages shared team balance, one-time member registration links, dedicated team employees, and team API keys; fixed and non-transferable. |
| **Customer** | Sign up, sign in, top up or redeem redemption codes, manage personal API keys, view model pricing and personal usage logs, and open support tickets. Non-team accounts never see team menus or team metadata. |

---

## Core Capabilities

### 1. Unified Multi-Model API Gateway & Billing Guardrails

- **Broad protocol support**: Compatible with OpenAI (Chat Completions / Responses), Claude, Gemini (native model list and detail requests honor group and token permissions), Embeddings, Rerank, image, audio, Realtime, and asynchronous task workflows; JavaScript task plugins extend async task billing and polling. For tasks with a recorded plugin version, queries and polling keep using that version.
- **Streaming keep-alive**: Sends keep-alive frames prior to the first token across streaming protocols to avoid proxy timeouts during long reasoning calls.
- **Zero-overdraft pre-debit & settlement**: Paid requests reserve estimated quota upfront and reject immediately if funds are insufficient without calling upstream. Settlement refunds unused reserves or books shortfalls on the originating account and logs without pausing subsequent paid calls when balance is available. Free models still record the paying account for downstream compliance accounting.
- **Channel Status**: Administrators choose a provider feed or real traffic for each group. Neither mode sends extra model requests. Channel Status (`/model-status`) and the console overview show each group's price multiplier, monitored model, status, and measured success rate. A dash indicates an unavailable measurement. Model Square (`/pricing`) omits connectivity. Each API key binds to a specific group.
- **Group pricing**: Root sets base multipliers under System Settings → Billing → Group Pricing. Setting a multiplier to `0` requires confirmation and makes new requests free for both personal and team keys in that group. Saves check the price version. Settlement and refunds use the quote captured when the request was accepted.
- **Privacy & Model Square**: Customer logs hide upstream channels, secrets, and internal ratios. Model Square (`/pricing`) shows selling prices, billing modes, cache prices, and available groups. Regular team members can compare personal and team prices. Dedicated employees see only team prices. Switching views never changes which account a key charges.

### 2. Accounts, Step-Up Verification & Console Usability

- **First-party authentication, no business rate limits & brute-force guards**: Password login with optional email verification and TOTP (2FA). Application-layer business rate limits (QPS/RPM/TPM/concurrency limits) are removed site-wide; authentication protection retains password-failure login lockout, Turnstile verification, and per-challenge failed-attempt limits for email OTP codes and 2FA TOTP. Issuing a personal access token requires an active sign-in session. Password reset codes are bound to the account and site that requested them. When accounts share an email address, the recovery email lists every eligible username on that site. Registration verification codes avoid mailbox enumeration; no Passkeys or third-party OAuth sign-in are included.
- **Step-up verification**: Sensitive financial writes, secret updates, security-boundary settings, and owner actions require single-use step-up proof (password, email code, or 2FA, with Root exemption removed; **once a Root account has 2FA enabled, high-risk control-plane operations accept live 2FA TOTP only and prohibit falling back to password or backup recovery codes**, and all step-up protected control-plane endpoints reject PATs) bound to the exact action and target.
- **Copy-friendly UI**: Page headings, section titles, form labels, table headers, tabs, and navigation labels are selectable and copyable site-wide.

### 3. Multi-Channel Top-Up, Payment Scenes & Fund Ledgers

- **Versioned payment scenes**: Wallet options follow server-authorized scenes across three active scenes: user top-up (`wallet_topup`), owner margin online top-up (`owner_margin_topup`), and team top-up (`team_topup`, inheriting wallet rules by default with optional per-scene overrides).
- **Multi-channel Epay (Alipay / WeChat Pay)**: Epay channel management (gateway URL, merchant ID/key, display name, limits, priority, and live order test) is embedded directly at the top of **Billing & Payment → Payment Gateway → Epay**. Customers choose explicit per-channel buttons and are prompted to pick another channel on failure without silent failover.
- **BEpusdt USDT settlement**: Supports TRC20, ERC20, BEP20, Polygon, and X Layer with an in-site checkout showing address, exact amount, and QR code, with signed payment notifications and active polling for recovery. If a signed notification omits the network, the service checks the order, network, currency, address, and amounts with the original gateway before crediting the order.
- **USDT recharge bonuses & redemption codes**: Recharge bonuses on both the main site and subsites support USDT only (all USDT networks share one rate snapshot; once USDT is enabled on the main site, subsites can configure their own USDT bonus rate directly without per-site Root authorization, backed by frozen earnings or authorized margin; Alipay and WeChat Pay do not offer recharge bonuses). If an order expires while a payment notification or gateway query is under review, funds reserved for the bonus stay on hold. Intentional customer quota grants use one-time redemption codes (full code shown once at creation).
- **Wallet and billing support**: Personal wallets spend principal before permanent bonuses. In-site customer top-up refunds are fully retired; customers can contact support or open a ticket regarding a top-up, while external payment-provider chargebacks or reversals are verified offline by Root with proof. Historical ledger entries remain read-only for reconciliation.
- **End-to-end traceability**: Manual balance adjustments are restricted strictly to Root (Super Admin) and require a reason and idempotency key. Orders, redemptions, adjustments, fund batches, and payment anomalies are auditable by permission.

### 4. Reseller Subsites

- **Structured site opening**: Root verifies readiness checks (reseller switch, at least one enabled site level with a positive supply discount, and platform root domain) at the top of Reseller Sites and opens sites through a dedicated modal that creates a standalone management-only owner account, with `Idempotency-Key` protection, auto/custom subdomains, and a post-open handoff summary. No separate site opening agreement is required.
- **Domains & branding**: Supports subdomains, verified custom domains, split web/API hostnames, optional Cloudflare for SaaS and AliDNS automation, and custom branding, logo, and notices.
- **Level-driven supply pricing**:
  - Supply discounts come from **enabled site levels** unless a site has its own override. Each level requires a positive supply factor and can specify a margin target.
  - Automatic upgrades require both **cumulative net customer top-up principal and the subsite margin balance** to meet the tier thresholds. Principal includes eligible customer and team online top-ups, non-owner `site_customer` voucher redemptions, and Root adjustments. External provider chargebacks are reconciled after verification. Opening a site or switching back to automatic evaluation assigns the matching level and synchronizes its margin target immediately.
  - Supply price changes take effect immediately and notify the owner. Owners set a default retail multiplier and optional group overrides (`1.0x–10.0x`, up to 4 decimals). Personal keys pay `group supply price × retail multiplier`. Groups without overrides inherit the default. Changes apply immediately to new requests. Only an actual retail price increase for an available group requires email configuration and triggers customer notifications after saving.
- **Owner wallets & margin funding**: The Site Owner Center exposes earnings and margin wallets (keeping operating ledgers admin-only; owner accounts are management-only without self-use top-up or personal spending transfers). Owners can transfer available earnings into the site margin wallet. Active subsites qualify for USDT earnings withdrawals on their booked margin balance. Voucher previews deduct frozen funds and outstanding offsets and reserve the cycle’s margin floor. Margin can be funded by Root direct top-up, Root-issued margin recharge codes (`site_margin`), owner online top-up (`owner_margin_topup`), or available-earnings transfer.
- **Hourly unified settlement, referrals & subsite partner referrals**:
  - All four fund lines settle **at the top of every hour**, with live estimates for the current hour. Each batch of subsite spread earnings can fund operations when posted and becomes eligible for external withdrawal 24 hours later. Transfers to margin retain the original unlock time. Partner referrals, main-site referrals, and subsite customer invites each have a configurable hold of **0–90 days**, with a default of **7 days**.
  - Main-site referrals and subsite one-level invites (`?site_invite=`) both accrue on referred users' **actual paid-principal API consumption**. Async tasks earn commission after successful delivery and final billing. Small charges accumulate within the hour. For subsite invites, the hold starts when funding is secured. Each hour, refunds reverse the commission originally recorded for the charge before matured amounts are released. Confirmed refunds can settle while refunds with an uncertain source await review. Risk-held entries await review, and reversals from failed tasks or prior hours carry forward as offsets. Subsite invite payouts draw on reserved earnings first, then Root-authorized margin. While the subsite is active, the owner pays offline and uploads proof to release the reserve. After closure, main-site referral finance operators (including Root) handle remaining withdrawals and reimburse the platform from the former owner’s reserve.
  - The main site exposes a public `/partner` Subsite Partnership page (strictly hidden and HTTP 404 on subsites). Active site owners can refer new subsites via `/partner?ref=<code>` and earn commission on each directly referred subsite's hourly net platform supply cost until either site closes. The rate comes from the site override, then the referred site’s tier, then the global setting (default **5%**). The main site funds the commission. Eligible amounts enter the referring owner’s earnings wallet when the hold ends. Owners see only an anonymized `Site #ID`.
- **USDT withdrawals**: Main-site affiliates and subsite customers use the networks enabled by their respective sites. Owner earnings withdrawals and archived margin refunds share the rules configured by Root. Each enabled network has its own fixed fee per withdrawal. A blank or zero fee makes withdrawals on that network free. The form shows the network, fee, and payout amount before submission.
- **Site closure**: Initiated by Root; customers and active teams migrate to the main site, standalone owners transition to permanent archive management mode (5 allowlisted capabilities via main-site login), remaining subsite invite withdrawals are paid by main-site referral finance, and historical orders, tasks, and settlements keep their original financial ownership.

### 5. Team Management & Isolation

- **Standalone workspaces**: Root **Team management** (`/admin-teams`) provides cross-site team listings, read-only detail sheets (members, team keys, shared balance ledger), registration links, and fund anomalies; owners manage site teams at `/site-owner/teams`.
- **Team creation & pricing**: Teams created in the main-site admin console belong to the main site (`site_id = 0`) and pay `main-site group price × team discount` (`0 < discount <= 1`). Subsite owners manage their teams, which pay `group supply price × team multiplier` (`1.0x–10.0x`) without the personal retail markup. Both rules accept up to 4 decimals and use the team default unless a group has its own rate.
- **Strict isolation**: Non-team accounts never see `/my-team` or team UI (`adty_has_team` gates navigation and route access). Existing ordinary accounts cannot join via invite codes; one-time registration links create dedicated team members. Team keys debit only shared team balance; active leaders can reset dedicated employee passwords (revoking old sessions immediately); closing a team preserves shared balance and read-only leader history. Team leaders and members stop participating on either side of personal referrals, and their personal referral menu is hidden. They can settle earlier earnings under My Team → Historical commissions.

### 6. Subsite Staff Workspace

- Site owners manage staff accounts, roles, permissions, password resets, and removal; sensitive grants (such as `customers.disable`) are off by default and require explicit opt-in.
- Staff cannot view full customer keys, reset customer passwords, impersonate customers, request customer balance adjustments, or touch owner wallets. Customer quota grants are issued solely via site redemption codes.

### 7. Ticket Management, Announcements & Telegram Notification Bots (Deferred)

- **Ticket management**: Dedicated platform queue (`/admin-tickets`), site-owner queue (`/site-owner/tickets`), staff workspace (`/site-staff`), and standalone customer support center (`/support`) share one ticket ledger with queue badges, multi-image batch upload (quota preflight, redaction reminders, private access, and crash-safe audited deletion), internal note isolation, and assignment workflows.
- **Announcements & notices**: Targeted to all users, all subsites, or specific subsites with server-stored versioned read receipts and actionable severe notices.
- **Telegram notification bots (deferred in the current phase)**: The dual Telegram bots (User bot and Admin bot) are **deferred for the current release** (frontend entries hidden and routes/outbound delivery disabled by default, non-blocking for launch). The underlying notification-only architecture remains unchanged: Root-only encrypted tokens, one-way notice delivery only, and no commands that modify accounts, funds, or keys.

---

## Deployment

### Production

See [docs/adty/deploy.md](./docs/adty/deploy.md) for full production deployment, Nginx/TLS, Cloudflare, backup, and rollback procedures.

Use [`deploy/adty/docker-compose.yml`](./deploy/adty/docker-compose.yml) and pin an immutable image tag via `ADTY_IMAGE` in `.env` (upgrades and rollbacks change only that tag):

```text
ADTY_IMAGE=ghcr.io/adtyai1995/adtyai-api:sha-1a2b3c4
```

Verify the image digest, PostgreSQL 18, Redis, payment callback URLs, session secrets, and automated backups before going live. Never commit production secrets.

### Local Development Compose

The root [`docker-compose.yml`](./docker-compose.yml) is for local development only (not production). Set the required environment variables `POSTGRES_PASSWORD`, `REDIS_PASSWORD`, `SESSION_SECRET`, `CRYPTO_SECRET`, and `ADTY_FLUSH_TOKEN` (also set a 32+ char `ADTY_SETUP_TOKEN` for initial `/api/setup`, and optionally `DEV_INSECURE_COOKIES=true` + `SESSION_COOKIE_SECURE=false` for local plain-HTTP cookies), then run:

```bash
docker compose up -d --build
```

Open `http://localhost:3000`. It builds `adtyai-api:local` bound to loopback port `3000`, uses default project name `adtyai-api`, and defaults to `Asia/Shanghai` time. If upgrading an existing local stack with a different project name, pass `docker compose -p <previous-project>` to retain its PostgreSQL volume.

---

## Documentation

| Document | Contents |
| --- | --- |
| [docs/adty/features.md](./docs/adty/features.md) | Feature rules, console paths, database tables, and APIs |
| [docs/adty/deploy.md](./docs/adty/deploy.md) | Production deployment, image tags, upgrade, and rollback |
| [docs/adty/conventions.md](./docs/adty/conventions.md) | Engineering conventions and coding standards |
| [docs/authentication.md](./docs/authentication.md) | Sign-in sessions and authentication design |
| [docs/plugin-api/v1.md](./docs/plugin-api/v1.md) | Task plugin v1 API reference |

---

## Explicitly Not Included

- Public platform status page
- Standalone usage-analytics board in the user center
- Model official list price comparisons and historical price snapshot backfill
- Check-in rewards, subscription plans, promo codes, and amount-tier bonuses
- Passkeys and third-party OAuth sign-in (GitHub, Discord, WeChat, OIDC, Telegram login, etc.)
- Model hosting/hardware deployment management or desktop client releases
- Telegram bot commands that alter accounts, funds, payments, or API keys
- Subsite opening agreements and site owner handover

---

## Usage Boundaries & License

This project is intended for authorized AI API gateways, organizational authentication, multi-model routing, usage metering, cost accounting, and private deployments. Callers must obtain upstream credentials lawfully and comply with upstream terms and applicable laws; operators offering public services are responsible for local regulatory filings, content safety, identity verification, log retention, tax, and payment compliance.

Released under [GNU AGPL v3](./LICENSE). Please also review [NOTICE](./NOTICE) and [THIRD-PARTY-LICENSES.md](./THIRD-PARTY-LICENSES.md). Source file license headers are retained as required by the license and do not represent the creator list of ADTY AI; the Go module path `github.com/QuantumNous/new-api` is kept solely for Go compilation and imports. The sole official repository for ADTY AI is https://github.com/adtyai1995/adtyai-api and the sole creator is [adtyai1995](https://github.com/adtyai1995).

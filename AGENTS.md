# AGENTS.md — Project Conventions for ADTY AI (adtyai-api)

DO NOT send optional commentary

## Overview

This is an AI API gateway/proxy built with Go. It aggregates upstream AI providers (23 frontend / 27 backend registered channel types in `constant/channel.go`, including OpenAI, Anthropic, Gemini, AWS, Vertex AI, DeepSeek, VolcEngine, xAI, MiniMax, Moonshot, Zhipu GLM, Codex, vLLM, SGLang, Advanced Custom, Task Plugin, and Midjourney) behind a unified API, with user management, billing, reseller subsites, teams, and an admin dashboard (application-layer business rate limiting has been removed site-wide).

## Tech Stack

- **Backend**: Go 1.26 for the root module (including `pkg/tokenkit/`), Go 1.25.1 for `relaykit/` (see each module’s `go.mod`), Gin web framework, GORM v2 ORM
- **Frontend**: React 19, TypeScript, Rsbuild 2, TanStack Router/Query/Table, Zustand, Base UI, Tailwind CSS 4, Lucide (`lucide-react`)
- **Databases**: PostgreSQL 18.x is the sole formal database for ADTY (both the primary database and any separate log database). MySQL and ClickHouse drivers have been removed; SQLite (`glebarez/sqlite`) is completely stripped from the production binary and retained only for offline in-memory Go unit tests (never acceptance evidence)
- **Cache**: Redis (go-redis) + in-memory cache
- **Auth**: Browser sessions, API tokens, scoped personal access tokens (all PATs enforce fine-grained scopes; legacy unscoped PATs have been removed), JWT, email verification, and TOTP. Authorization in `service/authz/` uses a lock-free immutable atomic policy snapshot (`atomic.Pointer` in `service/authz/enforcer.go`, persisted in `authz_policies`) instead of Casbin (`github.com/casbin/casbin/v2` has been removed). Sensitive Root actions have removed `root_exempt` and unconditionally require step-up verification: once a Root account has TOTP 2FA enabled, high-risk control-plane actions require a live TOTP code only (no downgrade to password or backup recovery codes), and all step-up protected control-plane routes reject PATs (`session-only`). Email OTP verification codes and 2FA TOTP enforce per-challenge failed-attempt limits (decoupled from removed business rate limiting). Passkey / WebAuthn has been completely removed (frontend UI, backend routes/controllers/services/models/settings, and `go-webauthn`). There is no third-party sign-in: the OAuth provider framework was removed. Only email binding keeps its historical `/api/oauth/email/bind*` path
- **Extensions**: JavaScript task plugins (8 built-in plugins under `plugins/tasks/`) executed by moejs
- **Frontend package manager**: Bun (preferred over npm/yarn/pnpm)

## Architecture

- The Go gateway handles management APIs, upstream relay, billing, and background tasks across `router/`, `middleware/`, `controller/`, `service/`, `model/`, and `relay/`.
- `service/adty_init.go` centralizes ADTY hook registration (`InitAdtyHooks`), runtime environment toggles loaded after `.env` (`service.InitAdtyRuntimeEnv()`), and graceful master background task shutdown (`service.StopAdtyBackgroundTasksWithContext`).
- `relay/channel/` supports the active 23 frontend / 27 backend registered channel types (`constant/channel.go`), including Zhipu GLM, xAI, vLLM, SGLang, MiniMax, Moonshot, Codex, Advanced Custom, Task Plugin, and Midjourney (long-tail providers have been pruned).
- `relaykit/` is an independent Go module for protocol DTOs and conversions; transport, authentication, database access, and billing stay in the host.
- `pkg/tokenkit/` is an internal root-module package for text and image token counting and estimation (merged from the former standalone `tokenkit` submodule); request parsing, file loading, and billing stay in the host.
- Built-in default model pricing is consolidated into a single track under `setting/billing_setting/` (`setting/billing_setting/builtin_billing.go`, `setting/billing_setting/builtin_openai.go`, `setting/billing_setting/builtin_claude.go`, `setting/billing_setting/builtin_gemini.go`, `setting/billing_setting/builtin_others.go`, and `setting/billing_setting/tiered_billing.go`).
- Top-up orders are consolidated into the single `payment_orders` table (replacing the legacy dual-table `top_ups` + `adty_topup_orders` split).
- Request correlation headers are standardized on `X-Request-Id` (`common/constants.go` `RequestIdKey = "X-Request-Id"`, with upstream `X-Upstream-Request-Id`); the legacy `X-Oneapi-Request-Id` header has been retired.
- Mainland China edge-acceleration configuration for Hong Kong edge nodes has its sole source of truth in the standalone `adtyai1995/adtyai-edge` repository (`ghcr.io/adtyai1995/adtyai-edge`); `deploy/adty/edge/` keeps only `sysctl-bbr.conf` and the pointer `deploy/adty/edge/README.md` (no `.env` template copy).
- JavaScript task plugins live in `plugins/tasks/`, run through `pkg/jsplugin/`, and integrate with host task polling and settlement. For a task with a recorded plugin version, resolve that version for polling and retrieval. Use platform fallback only for tasks without a pinned version.
- `web/` is the React frontend (see `web/AGENTS.md`).

## ADTY Fork Conventions

- The ADTY-specific behavior and remaining limits are documented in `docs/adty/README.md`, `docs/adty/conventions.md`, and `docs/adty/features.md`. Keep these descriptions aligned with the confirmed rules below. Where an older sentence in those files conflicts, follow this section and `docs/adty/conventions.md` section I.
- `1 USD = 500000` quota. `QuotaPerUnit` accepts only `500000` on save and on load. Financial conversion uses `QuotaPerUnitDecimal` and that integer scale. A mutated `QuotaPerUnit` float does not change it. Do not introduce another scale, and do not mint withdrawable cash from a code, a translation task, a probe, or a health sample.
- New top-up gifts use the payment-method rate snapshot. Amount-tier gift writes are retired. Do not price a new order from `bonus_rates`. When a payment callback or query is pending review, keep the order’s gift reserve on expiry. A settlement shortfall clamps the deduction at zero and records the unpaid difference in logs and on the account without pausing subsequent paid requests when balance is available.
- Root creates a site via `POST /api/adty/admin/sites` (session-only, step-up `adty.admin.site_create` binding all 14 business/pricing/tier/referral/idempotency fields excluding plaintext password, idempotency key) by provisioning a new dedicated admin-only owner account (`owner_username`/`owner_password`) rather than selecting an existing main-site user (`user_id`), and assigns that one owner; Root can also approve a self-serve `/partner` lead via `POST /api/adty/admin/partner-leads/:id/approve` (session-only, step-up `adty.admin.partner_lead_approve` binding 13 fields including `review_note`, idempotency key) to atomically create the standalone owner from its Argon2id password hash (stored on lead submission with optional single-use email OTP `POST /api/adty/partner/send-email-code` when email verification is enabled; password hashes are never returned in lists or responses), open the `active` subsite, bind `referrer_site_id`, optionally credit initial margin, and send a bilingual approval email without plaintext passwords (legacy credential-less leads keep manual site creation). The owner cannot be replaced. Do not add a handover or owner-transfer write path. Closing a site moves customers and surviving teams to the main site, moves legacy customer principal with an unset site only when the original personal top-up identifies the same customer and site, transitions the standalone owner to permanent archive management mode (5 allowlisted capabilities via main-site login), and keeps historical orders, tasks, and settlements frozen on their original financial owner. Customer top-up refunds are fully retired (`db3b74d5`); do not add or restore manual customer top-up refund flows (external provider chargebacks/reversals are reconciled offline by Root, and historical refund records stay read-only).
- The operating wallet stays booked, but site-owner pages and the owner recharge summary must not show it (`GetAdtyOwnerStats` omits `topup_usd`, `GetAdtyOwnerWallets` hides `operating`). Site owners view tier upgrade progress on the overview via `GET /api/adty/site/tier-progress`. Automatic site tiers upgrade/downgrade only when both `net_principal >= min_principal_usd` and `margin_balance >= deposit_usd` are satisfied, with a dual-zero tier serving as the default starting tier on site opening and immediate re-evaluation via `RefreshAdtySiteAutoTier` after top-ups, earning-to-margin transfers, Root margin credit/debit, and margin voucher redemptions. Active subsites must maintain `margin.Balance >= required_balance` before requesting earnings withdrawals (`closing`/`closed` sites are exempt; 0-deposit tiers pass naturally). Root margin debits go through `POST /api/adty/admin/sites/:id/margin/debit` (session-only, step-up `adty.admin.site_margin_debit`, idempotency key, mandatory reason): they never breach frozen collateral, narrow cycle tier ceilings to avoid false anomalies, write `margin_root_debit` ledgers and owner notices (reason visible to owner, operator ID redacted), and trigger `RefreshAdtySiteAutoTier`. A support role does not grant balance, withdrawal, key, or wallet permissions.
- All three commission tracks share a configurable freeze period (default 7 days, configurable 0–90 days; new hourly site-spread credits can fund operations immediately and mature for external withdrawals 24 hours after posting): (1) `main_referral` uses `ReferralSetting.FreezeDays` and releases due rows after the hourly job processes refunds for completed hours; (2) `site_invite` uses `AdtySiteMarketingPolicy.ObservationDays` (entering `covered` after hourly coverage and releasing via `ReleaseAdtySiteInviteCommissions`); (3) `site_partner` uses `ResellerSetting.PartnerReferralFreezeDays` (holding `status=pending` out of the earnings wallet until `ReleaseAdtySitePartnerCommissions`, clawing back pending rows first on refunds, resolving rate precedence as `site override referrer_rate` > `referred site tier partner_referral_rate` (0–50%, no expiry) > `partner_referral_default_rate`, and supporting Root audit queries `GET /api/adty/admin/sites/:id/partner-earnings`, single-row void `POST /api/adty/admin/partner-commissions/:id/void` with `action=partner_commission_void` step-up, and `void_pending: true` when stopping). Anti-arbitrage checks cover lead intake (`SameSourceRisk`: `same_ip`/`same_device`/`same_email`/`same_contact`), customer registration (`AdtySiteRiskPartnerOverlap` / `partner_overlap`), and owner withdrawal (`partner_payout_overlap` anomaly disposition). Site-customer invite commission remains a separate hold from owner earnings and from the main-site referral account, settling at the top of every hour on finalized paid-principal consumption. Coverage freezes site earnings first, then margin only inside the Root-authorized open cycle. It does not deduct at creation. A transfer to balance deducts that hold and credits quota in the same transaction. While the site is active, cash withdrawal is reviewed and paid offline by that site's owner, releasing the freeze back to the original source after payment is marked complete with payout proof; after site closure, authorized main-site referral finance seats (with referral read/review/payout permissions, including Root) take over reviewing and paying remaining subsite invite commission withdrawals, deducting the former owner's corresponding freeze to reimburse the platform. Submitting, rejecting, canceling, or failing a payout does not release the hold. Async consumption earns commission once delivery succeeds and billing is final. Keep the eligible base even when a batch rounds to zero. Usage reversals offset the commission recorded for the original consumption, and Root-verified external chargebacks follow the original attribution; do not copy owner `adty_site_withdraw.*` rates or call `Referral.CreateWithdrawal` for this path. USDT withdrawals require a positive minimum and an enabled network. A blank or zero fee for that network means free. Alipay also requires a positive CNY rate. Team leaders and members cannot participate on either side of personal referrals. Historical commissions use the original eligibility cutoff and finalized delivery time. Confirmed refunds settle before disputed refunds, and unresolved amounts stay pending reconciliation.
- USDT quotes, creation and historical payout lookup use each financial domain's committed per-network fee policy. A conflict requires confirming the current fee and payout again. Existing withdrawals keep their original snapshots and idempotency keys. Track each net site-spread credit's posting time through refunds and earnings-to-margin transfers so its external withdrawal date remains 24 hours after the original posting. See `docs/adty/features.md` for withdrawal and maturity rules.
- There is one recharge-quota voucher (`adty_vouchers`), supporting single or atomic batch issuance (1–100 codes via `IssueAdtyVoucherBatch` with `batch_no` and full audit). Legacy upstream redemption batch tables and promo codes are removed: quotes and orders take no promo code, and old promo tables and rows in upgraded databases stay untouched and are not read.
- A team has one leader. The leader cannot be replaced; deleting or closing the leader closes the team and keeps the shared balance. A bound key spends that shared balance, not the member's personal wallet. Main-site team final price is `main-site live group selling price * team discount` (`0 < discount <= 1`, up to 4 decimals); subsite team final price is `max(supply price, supply price * subsite team multiplier)`, where the subsite team multiplier is bounded to `1.0x–10.0x` and never drops below the supply price; only an invalid team discount/multiplier is refused.
- Telegram notification uses exactly two bots (**deferred in the current phase**: frontend entries are hidden and bot routes/delivery remain disabled by default). Tokens are Root-only, encrypted, and masked. Binding is a one-time website challenge and is not Telegram OAuth, login, password recovery, or step-up. Bots send notices only. Do not add commands, buttons, Mini Apps, or callbacks that read or change accounts, balances, keys, or withdrawals.
- Tickets accept images only. Customer APIs must not return internal notes. A linked order or request carries the investigation fields, not a full key, password, or upstream credential.
- System translation is a platform task for approved dynamic Chinese text. It does not debit a customer, team, or site owner, does not use a customer key, and must not call this relay recursively. Read a valid concurrency limit and daily quota before reserving a call. Check sentence polarity in both directions before publishing. A late result cannot overwrite a newer version or a human edit. Failure keeps the Chinese source and states that English is not ready.
- Legacy group health monitoring (`/group-health*` routes and external Uptime Kuma polling) has been completely removed; availability monitoring is handled by the built-in lightweight model/image probe engine (and `/pricing` does not display connectivity). Preserve the monitoring boundaries: no sample, a new target, or a stopped probe shows no data—never fabricate 100% or green; customer-side refusals are not upstream failures; health/probe data must not change a key's group or expose upstream channel secrets.
- Do not add a public platform status page, a user consumption-analytics product, legacy upstream redemption batch systems, a configuration-history restore button, a desktop-client release, or any Telegram account, payment, or key operation.
- Payment scenes use versioned Root configuration and server-side validation in every checkout path. Top-up orders live in the unified `payment_orders` table (existing orders retain their frozen facts). For Epay callbacks, reject duplicate parameter names across the query string and form before signature verification. Before first credit, verify a signed BEpusdt notification that omits the network against the original HTTPS gateway and the stored order. Site staff use their separate workspace and explicit server-side permissions.
- ADTY formal operation, deployment and database acceptance (including fund tests) use PostgreSQL 18.x for both the primary and any separate log database. Read `server_version_num` on each connection and require `180000 <= server_version_num < 190000` by default; PostgreSQL 19+ (`>= 190000`) is rejected unless the controlled forward-evolution escape hatch `ADTY_ALLOW_PG_NEWER=true` is explicitly set. Use an isolated 18.x instance for acceptance. A major upgrade of an existing data directory must use a new directory, migrate, and reconcile accounts. Do not start that directory by swapping the image. SQLite is completely stripped from the production binary and retained only for offline Go unit tests (never ADTY acceptance evidence).
- Request tracing uses `X-Request-Id` (`common/constants.go`); sensitive Root operations never use `root_exempt` and always enforce step-up verification (Root with 2FA enabled requires live TOTP only—no downgrade to password or backup recovery codes—and high-risk control-plane step-up routes reject PATs); edge-node Nginx/sync templates are maintained exclusively in `adtyai1995/adtyai-edge` (see `deploy/adty/edge/README.md`).
- The repository root `docker-compose.yml` is the local stack. Keep its project-scoped containers and bridge network, its default project name `adtyai-api`, and the `Asia/Shanghai` default for the API, Redis, and PostgreSQL. For existing stacks, reuse the previous project name to keep its PostgreSQL volume.
- `.github/workflows/adty-ghcr.yml` writes `VERSION` during image builds. It uses `main-<short SHA>` on `main`, the tag name on tag builds, and `<ref>-<short SHA>` on other branches. For pull requests, `.github/workflows/ci.yml` writes `pr-<number>-<short SHA>`. Each short SHA is the first seven characters of the build commit. The checked-in `VERSION` file stays empty; the web `package.json` version stays independent package metadata and is not the image version.

## Internationalization (i18n)

### Backend (`i18n/`)
- Library: zero-dependency standard-library `text/template` + `atomic.Pointer` embedded locale catalog (`i18n/i18n.go`; `nicksnyder/go-i18n/v2` has been removed)
- Languages: the formal product languages are `zh-CN` and `en`. Only those two locale packs exist. The zh-TW, fr, ru, ja, ko, and vi packs were removed; do not restore them or offer them as supported product languages. A request in any other language is answered in `zh-CN` for a Chinese variant and in `en` otherwise.
- Scope: text with no web console in between (errors returned to AI clients, emails, notifications). Built-in transactional emails are bilingual (`zh-CN` and `en` templates selected per recipient language preference, with formal site-closure migration notices carrying both Chinese and English in the same email); preserve tenant names and business data. Other fixed notification templates remain bilingual Chinese then English. Dynamic Chinese text uses the system translator; do not send passwords, codes, keys, internal notes, or raw model output.
- Web console API messages are English source text built with `common.NewMessage` / `common.ApiErrorT` / `common.ApiSuccessT`; the frontend translates them, so add each formal key to `en.json` and `zh.json` (public pages, <= 80 KiB) or `zh-console.json` (console lazy bundle) and verify with `node web/scripts/adty/i18n-check.mjs`.
- Stored log content is `[]*common.Message`; a fail reason written by the gateway is a fixed English sentence that is also a key in the frontend locale files
- Server log lines are English text passed through `common.LogText`; `DEFAULT_LANGUAGE=zh-CN` prints the Chinese text of the lines that have one in `common/log_text.zh-CN.json`, and is the language of backend messages for a reader who states none

### Frontend (`web/src/i18n/`)
- Library: `i18next` + `react-i18next`; interface-language detection is owned by `web/src/i18n/languages.ts`
- Languages: en (base) and zh (fallback) are the formal interface languages. They are also the only locale files: the zh-TW, fr, ru, ja, ko, and vi JSON files were removed, and `LOADABLE_INTERFACE_LANGUAGE_CODES` in `web/src/i18n/languages.ts` lists only `zhCN` and `en`. The formal selector offers simplified Chinese and English only. First visit uses Chinese for a Chinese browser preference and English otherwise.
- Translation files: `web/src/i18n/locales/en.json`, `web/src/i18n/locales/zh.json` (public landing/auth keys, <= 80 KiB), and `web/src/i18n/locales/zh-console.json` (console keys loaded on demand) — flat JSON, keys are English source strings
- Load one interface language at a time. `whenInterfaceLanguageReady()` loads the stored or browser language before the first paint; `changeLanguage` loads that pack before switching and writes `i18nextLng`. Do not import every locale file into the first bundle; only the two loadable packs can ever render.
- Usage: `useTranslation()` hook, call `t('English key')` in components
- CLI tools: `bun run i18n:sync` (from `web/`)

## Rules

### Common Code Quality

- New code should stay direct and readable. Prefer early returns, clear branches, and well-named local variables to deep nesting or layered control flow.
- Minimize nested function definitions. Use them only when required by a callback API or when keeping the closure local is clearly simpler than adding another symbol.
- Avoid adding package-level or module-level helper functions that have only one caller and do not express a stable business concept. Inline that logic at the call site instead.
- A separate function is appropriate when it represents reusable behavior, a required interface/framework callback, an exported API, a test fixture, or complex business logic that deserves direct tests.
- If a single-use helper is kept, its name must describe a durable domain concept rather than a mechanical step extracted only to shorten the caller.

### Authentication Security (OWASP Mandatory)

- Any implementation, modification, or review involving authentication-related flows MUST comply with the applicable requirements of the latest stable [OWASP Application Security Verification Standard (ASVS)](https://owasp.org/www-project-application-security-verification-standard/) and the relevant [OWASP Cheat Sheet Series](https://cheatsheetseries.owasp.org/). This applies to both backend and frontend changes, including registration, login/logout, password changes and recovery, email verification, MFA (TOTP), account linking/unlinking, sessions, JWTs, API credentials, scoped PATs (legacy unscoped PATs have been removed), and re-authentication for sensitive actions (including Root accounts, where `root_exempt` is permanently disabled, Root with 2FA enabled must verify with live TOTP only without falling back to password or backup recovery codes, high-risk control-plane step-up routes reject PATs, and email OTP / 2FA TOTP enforce per-challenge failed-attempt limits; note: Passkey / WebAuthn and third-party OAuth sign-in have been completely removed).
- Before changing these flows, read the applicable OWASP guidance, starting with the [Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) and [Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html). Consult the password storage, forgot password, MFA, and CSRF guidance when those mechanisms are involved. Identify the applicable controls before implementation; existing code is not a justification for retaining or introducing an insecure pattern.
- Enforce security controls on the server. Apply the relevant requirements for credential storage and transport, resistance to account enumeration and brute force, CSRF and replay protection, token/challenge expiry and single use where required, protocol-specific verification, session rotation and invalidation, and re-authentication for sensitive account changes. Frontend checks MUST NOT substitute for server-side enforcement, and recovery or alternative login paths MUST NOT bypass the required authentication assurance.
- Validate the issuing browser session in the same transaction that creates a PAT. When resetting a password, match the current account to the identity bound to the consumed code. Count failed TOTP enrollment attempts even when the code is rejected.
- Authentication audit events MUST exclude passwords, verification codes, recovery codes, private keys, and usable session or authentication tokens. Record enough non-secret context to investigate authentication failures and sensitive account changes.
- Verify affected security controls with focused regression tests, including applicable failure, expiry, replay, and bypass cases, following the existing backend/frontend test conventions. Record the OWASP references (including the ASVS version and requirement IDs when used), validation performed, and any unresolved gaps in the change summary or PR description. Do not claim compliance or completion while an applicable security requirement remains unmet or unverified.

### Backend Rules

**Modern Go conventions:** Apply these conventions to new or modified Go code, including tests and `relaykit/`, when they preserve behavior and improve readability. Use the Go version declared in the relevant module's `go.mod` as the compatibility baseline.

- Use `any` instead of `interface{}`, including map values, slice elements, parameters, and return types.
- For fixed-count loops, prefer `for i := range n`, or `for range n` when the index is unused. For slice indices, prefer `for i := range items`. Keep conventional loops when the bound changes during iteration or the loop needs a different start or step.
- When split results are only traversed once without indexing or reuse, prefer `strings.SplitSeq` or `bytes.SplitSeq` over allocating a slice with `Split`.
- Use `strings.Cut` when splitting at the first separator, and `strings.CutPrefix` / `strings.CutSuffix` when checking and removing a prefix or suffix. Avoid separate searches and manual slicing for the same operation.
- Use `slices.Contains` / `slices.ContainsFunc` for membership checks and `slices.Sort` for natural ordering of ordered element types instead of equivalent hand-written loops or sort callbacks.
- Use `maps.Copy` for shallow map copies and merges. Initialize the destination as needed, and preserve nil-versus-empty behavior and the order in which later values overwrite earlier ones. It does not replace a deep copy.
- Use built-in `min` / `max` for simple bounds instead of equivalent conditional assignments. Preserve numeric semantics; these functions do not prevent overflow in their arguments or replace billing validation and safe quota conversion.
- Use `strings.Builder` for repeated string concatenation in loops; retain direct concatenation for simple fixed expressions.
- Use `reflect.TypeFor[T]()` when the type is known statically, and `reflect.Pointer` instead of `reflect.Ptr`. Keep `reflect.TypeOf` when the dynamic type of a value is required.
- Prefer `sync.WaitGroup.Go` for the standard `Add(1)` / goroutine / deferred `Done()` pattern when its lifecycle and panic contract apply. Preserve existing recovery behavior; the function passed to `Go` must not panic.
- Remove redundant loop-variable copies such as `tc := tc` when they exist only for pre-Go-1.22 closure capture. Retain copies needed for actual snapshot semantics or variables assigned outside the loop.
- Remove ineffective `omitempty` tags on non-pointer struct fields only after confirming the active JSON encoder preserves the same output. Do not change field types or omission behavior as part of a style cleanup; optional relay scalar fields must still follow the pointer rules below.
- Format modified Go files with `gofmt` and remove unused imports after these changes.

**relaykit module independence:** The `relaykit/` Go module MUST remain independently buildable.

- Code under `relaykit/` MUST NOT import or depend on packages from the root `new-api` module, or rely on root-only configuration, generated files, or workspace wiring.
- Any change affecting `relaykit/` or its public APIs MUST be verified with `GOWORK=off go build ./...` and `GOWORK=off go test -count=1 ./...` inside `relaykit/`; a successful root-module build is not sufficient.
- `pkg/tokenkit/` lives inside the root module and MUST stay focused on text/image token counting and estimation without importing `relay/`, `model/`, `service/`, or `controller/`.

**JSON package:** In the root Go module, all JSON marshal/unmarshal operations MUST use the wrapper functions in `common/json.go`:

- `common.Marshal(v any) ([]byte, error)`
- `common.Unmarshal(data []byte, v any) error`
- `common.UnmarshalJsonStr(data string, v any) error`
- `common.DecodeJson(reader io.Reader, v any) error`
- `common.GetJsonType(data json.RawMessage) string`

Do NOT directly import or call `encoding/json` in business code. `json.RawMessage`, `json.Number`, and other type definitions from `encoding/json` may still be referenced as types, but actual marshal/unmarshal calls must go through `common.*`.

Inside `relaykit/`, use `kitutil.*` from `relaykit/relayconvert/kitutil/json.go`, never host `common`. Direct encoder calls belong only in codec implementations.

**Database compatibility:** ADTY formal operation, deployment, and database acceptance (including fund tests) use PostgreSQL 18.x exclusively for both the primary and any separate log database. Read `server_version_num` on each connection and require `180000 <= server_version_num < 190000` by default (`>= 190000` is rejected unless `ADTY_ALLOW_PG_NEWER=true` is explicitly set as the forward-evolution escape hatch). Use an isolated 18.x instance for acceptance. MySQL and ClickHouse drivers have been removed; SQLite (`glebarez/sqlite`) is completely stripped from the production binary and retained only for offline Go unit tests (never ADTY acceptance evidence).

- ADTY database verification uses a real PostgreSQL 18 connection. Record `server_version_num` from that connection. Unit tests, mocks, SQLite runs, a successful build, or code inspection are not substitutes for that PostgreSQL run.
- A major upgrade of an existing PostgreSQL data directory must use a new directory, migrate, and reconcile accounts. Do not start that directory by swapping the image.
- Treat GORM core and its PostgreSQL driver package as a compatible version set when changing those dependencies.
- Schema or migration changes for ADTY acceptance MUST be tested on PostgreSQL 18, including a fresh database and a repeated startup/migration. Verify that existing data, indexes, constraints, and uniqueness guarantees are preserved. Cover the separately configured log database when the affected path is shared with or used by it.
- Record the PostgreSQL `server_version_num`, commands, and results in the final handoff or pull request. If the PostgreSQL run cannot be completed, report that blocker and do not claim ADTY acceptance.
- Prefer GORM methods (`Create`, `Find`, `Where`, `Updates`, etc.) over raw SQL.
- Let GORM handle primary key generation; do not use `AUTO_INCREMENT` or `SERIAL` directly.
- Standard `SELECT ... FOR UPDATE` row locks built with GORM query methods in `model/` MUST use `lockForUpdate(tx)`. Do not use the legacy GORM v1 pattern `tx.Set("gorm:query_option", "FOR UPDATE")`, because GORM v2 silently ignores it and no lock is acquired. Do not duplicate `clause.Locking{Strength: "UPDATE"}` at call sites; the shared helper emits `FOR UPDATE` for PostgreSQL and skips it for offline SQLite unit tests, where the syntax is unsupported.
- When raw SQL is unavoidable, keep PostgreSQL as the primary target while staying safe for offline SQLite unit tests:
  - PostgreSQL uses `"column"` quoting (SQLite also accepts double-quoted identifiers).
  - SQLite rejects bound parameters in a partial index `WHERE` clause. Write constant values such as a role number into the SQL text; do not pass them as `?`.
  - Use `commonGroupCol`, `commonKeyCol` from `model/main.go` for reserved-word columns like `group` and `key`.
  - Use `commonTrueVal`/`commonFalseVal` for boolean values.
  - Use `common.UsingMainDatabase(...)` / `common.UsingLogDatabase(...)` only when distinguishing PostgreSQL production behavior from offline SQLite unit-test fixtures (MySQL and ClickHouse constants/drivers have been removed).
- Avoid GORM boolean default tags such as `gorm:"default:true"` when the default is a business rule already enforced by code, so GORM `AutoMigrate` does not repeatedly issue `ALTER TABLE` on restart. Prefer setting these defaults in request/model normalization, hooks, constructors, or service logic.

**Relay and provider behavior:**

- When implementing a new channel, confirm whether the provider supports `StreamOptions`; if supported, add the channel to `streamSupportedChannels`.
- For request structs parsed from client JSON and re-marshaled to upstream providers, optional scalar fields MUST use pointer types with `omitempty` (for example, `*int`, `*uint`, `*float64`, `*bool`).
- Preserve explicit zero values in upstream relay request DTOs: absent client JSON fields must become `nil` and be omitted, while explicit `0`, `0.0`, or `false` values must remain non-`nil` and be sent upstream.
- Avoid non-pointer scalars with `omitempty` for optional request parameters, because zero values will be silently dropped during marshal.

**JavaScript task plugins (mandatory):**

- Before implementing, modifying, or reviewing JavaScript task plugins or their host API/runtime, MUST read [Task Plugin API v1](docs/plugin-api/v1.md), including its description writing and translation conventions. Reuse the host-provided frozen `utils.protocol` helpers (`pkg/jsplugin/helper_*.go`: `pkg/jsplugin/helper_media.go`, `pkg/jsplugin/helper_multipart.go`, `pkg/jsplugin/helper_responses.go`, `pkg/jsplugin/helper_sanitize.go`) instead of duplicating multipart/Responses/artifact boilerplate across plugins. When changing the plugin contract, also check `docs/plugin-api/v1.schema.json` and `docs/plugin-api/v1.d.ts` for consistency.
- For numeric billing fields in `usageSchema` and `usageProfiles[].schema`, `description` MUST name the **billing subject + unit price**, because it labels the price input in the UI. For example, `image_count` uses `Image generation unit price` / `图片生成单价`, not `Generated image count` / `生成图片张数`; `seconds` uses `Video generation unit price` / `视频生成单价`. The field value remains a usage quantity, not a price.
- Put units in `unit`. Keep protocol limits, usage sources, defaults, estimation, and settlement details in code comments or technical documentation. Descriptions must be short, equivalent across languages, and free of numeric prices and trailing punctuation. Follow the API document's separate wording rules for actions, booleans, and other enum conditions.
- Review metadata wording explicitly before completing plugin work. These are authoring requirements; successful compilation, schema validation, or tests do not verify that descriptions follow them.

**Billing rules (mandatory read gate):** `.agents/rules/billing.md` holds the billing conventions (expression system, single-track built-in default pricing consolidated under `setting/billing_setting/`, safety invariants, deriving billable quantities from upstream responses). If a task touches billing as defined below, you MUST read that file in full with your file-read tool — not a grep, a partial skim, memory, or a summary — before planning, coding, or reviewing, and then follow every rule in it. A task touches billing when it meets any of these:

- Edits `pkg/billingexpr/`, `setting/billing_setting/`, `common/quota_math.go`, `types/price_data.go`, `relay/request_billing.go`, `relay/image_handler.go`, `relay/relay_task.go`, `relay/helper/price.go`, `relay/helper/billing_expr_request.go`, `relay/helper/valid_request.go`, `service/quota.go`, `service/text_quota.go`, `service/image_billing.go`, `service/tiered_settle.go`, `service/task_billing.go`, `service/responses_usage.go`, the billing part of `service/log_info_generate.go`, the `model/pricing*.go` / `model/model_pricing*.go` files, or the billing fields and methods of `relay/common/relay_info.go` (`PriceData`, `TieredBillingSnapshot`, `BillingImageCount`, `UpdateImageCount`).
- Reads or writes `PriceData` / `OtherRatios`, quota pre-consume, settlement, refund, or consume-log billing fields anywhere else.
- Derives a billable quantity or `Usage` from an upstream response or stream (image counts, seconds, tokens, task deductions) in any channel adaptor, response handler, or task plugin.
- Validates, bounds, or forwards a request field that becomes a billing multiplier (`n`, `max_tokens`-family fields, duration, resolution or quality, batch counts), including passthrough and multipart paths.
- Adds or changes model prices, or numeric `usageSchema` / `usageProfiles[].schema` fields in a task plugin.

Tasks that touch none of these (for example unrelated frontend work, authentication, database migrations, or protocol conversion that leaves usage untouched) do not need to read it.

**Backend test quality:** Backend tests must protect real behavior, API contracts, billing/accounting invariants, data compatibility, or regression paths.

- **Do not scatter tests for a small change:** For a focused feature or fix, extend an existing suitable test file first. If a new test file is necessary, add at most one and consolidate the key regression cases there. MUST NOT create separate test files for the same small feature across `controller/`, `service/`, `setting/`, or other layers merely because its call chain crosses those layers. Do not repeat fixtures and assertions at each layer. Keep the cases compact and focused on observable behavior; the number of production files touched is not a reason to add more test files.
- Do not add tests that only improve coverage numbers, prove that code happens to run, or lock in implementation details without a user-visible or cross-module contract.
- Avoid fake fuzz/stress/smoke/performance tests built from random inputs, large loop counts, sleeps, timing comparisons, or log-only assertions.
- Avoid duplicate tests that exercise the same branch with different names but no new invariant.
- Avoid tests that force incorrect provider/protocol semantics into production code.
- Avoid tests that assert private constants, select-field lists, helper internals, or file layout when observable behavior is already covered elsewhere.
- Prefer deterministic table tests with explicit inputs and exact expected outputs.
- When tests need database, request context, user group, settings, or cache state, initialize that state explicitly inside the test fixture.
- New or substantially rewritten Go backend tests MUST use `github.com/stretchr/testify/require` for setup and fatal assertions, and `github.com/stretchr/testify/assert` for non-fatal value checks.
- Avoid hand-written assertion helpers unless they encode a reusable project-specific invariant.
- When cleaning tests, preserve meaningful regression coverage. If a deleted test covered a real contract indirectly, replace it with a smaller test that asserts that contract directly.

**Documentation files:**

- Do NOT add new files under `docs/` or any of its subdirectories unless the user explicitly requests it.
- Do NOT create or generate documentation files in this repository's plugin directories under `plugins/`, including `plugins/tasks/<plugin>/` and their subdirectories. This includes README files, changelogs, usage guides, and other documentation files, regardless of format.

### Frontend Rules

- **Reuse existing UI components first (mandatory):** Before implementing or changing frontend UI, read `web/AGENTS.md` and the project `shadcn-ui` skill, search `web/src/components/` and the relevant feature for existing components, and read matching implementations and call sites. Do not start from custom markup or registry installation without checking the repository first.
- Prefer the project's shared business components over lower-level UI primitives when they cover the use case. Evaluate existing props, composition, and a compatible extension before introducing a replacement. Importing `Button` or `AlertDialog` does not satisfy this rule if the same behavior is already provided by a shared component such as `CopyButton` or `ConfirmDialog`.
- New implementations of common UI behavior require a concrete capability gap: identify the existing candidates and explain why reuse, composition, or a compatible extension is unsuitable in the change summary or PR description. Different text, dimensions, colors, or feature location alone do not justify duplication. Feature components may compose shared components with business data and actions. Follow the reuse workflow and component entry points in `web/AGENTS.md`; generic library or registry guidance does not override this project-specific priority.
- Use `bun` as the preferred package manager and script runner for the frontend (`web/`):
  - `bun install` for dependency installation
  - `bun run dev` for development server
  - `bun run build` for production build
  - `bun run i18n:*` for i18n tooling
- Frontend UI text must support i18n with `i18next`/`react-i18next`. Use flat JSON locale files in `web/src/i18n/locales/` (`en.json`, public `zh.json`, and lazy `zh-console.json`), with English source strings as keys, and verify with `node web/scripts/adty/i18n-check.mjs`.
- In React components, use `useTranslation()` and call `t('English key')` for user-facing text.
- **Number formatting and Intl locales (mandatory):** Reuse `@/lib/format` for ordinary number/compact-number display and `@/lib/currency` for monetary values; preserve each formatter's precision and unit semantics. Interface language codes such as `zhCN` (or legacy stored preferences) are NOT valid Intl locales. Any interface language passed to `Intl.*`, `toLocaleString` / `toLocaleDateString` / `toLocaleTimeString`, or a locale-aware formatting helper MUST first pass through `toIntlLocale` from `@/i18n/languages`. Do not duplicate language mappings or pass raw language codes through aliases. Follow `web/AGENTS.md` for the lint rule and regression requirements.
- Follow `web/AGENTS.md` for detailed frontend conventions, including TypeScript, component structure, styling, accessibility, testing, and build checks.

### Project Governance

**Product identity (user decision, 2026-11-21):** The public product identity is fixed as follows. Do not restore an older repository, mirror, image name, or creator credit.

- Repository: https://github.com/adtyai1995/adtyai-api
- Container image: `ghcr.io/adtyai1995/adtyai-api`
- Creator: adtyai1995 only. Do not present any other person or organization as a creator or co-creator of ADTY AI.
- Introductions: `README.md` is Simplified Chinese and `README.en.md` is English. Do not restore `README.zh_CN.md`, `README.zh_TW.md`, `README.fr.md`, or `README.ja.md`. Formal interface languages remain `zh-CN` and `en` only.
- Do not point this product's repository, release check, issue tracker, security advisories, or container image at Calcium-Ion/new-api, QuantumNous/new-api, AtomGit, Docker Hub, HelloGitHub, or Trendshift.

Keep these build and license identifiers. They are not creator credits and they are not this product's repository address:

- `LICENSE`, `NOTICE`, `THIRD-PARTY-LICENSES.md`, and source copyright headers
- Go module path and import paths (`github.com/QuantumNous/new-api/...`)
- Third-party dependency URLs, including the plugin package host and BEpusdt's own source URL

For this commercially licensed project, omit the upstream frontend credit and upstream repository link from main-site and subsite pages, admin screens, and API responses.

**Issues & Pull requests:**

- Keep issue and PR descriptions concise, factual, and grounded in observed behavior and actually executed verification commands (`scripts/adty/check.sh`, Go tests, Vitest, PostgreSQL 18 checks where applicable).
- Do not file out-of-scope requests (reverse-engineered channels, third-party wrappers, pass-through-only forwarding, or unsupported third-party hosts). Answer usage or configuration questions directly from `README.md`, `docs/adty/`, and the codebase first.
- Never claim tests or builds passed without observing the real command output.

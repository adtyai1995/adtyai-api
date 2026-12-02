# 全局约定（每个任务都遵守）

本文汇总 ADTY AI（`adtyai-api`）的核心工程约定与产品红线，供开发与自动化代理共同遵循。所有路径引用均使用仓库相对路径与稳定符号名，避免硬编码易漂移行号。

**约定 A：代码放哪、怎么命名**
- 后端新文件以 `adty_` 开头（`model/adty_*.go`、`service/adty_*.go`、`controller/adty_*.go`、`middleware/adty_*.go`），配置放 `setting/adty_setting/`。历史沿用名称的文件（如 `service/bepusdt.go`、`model/referral.go`）保持原名。
- 后端 ADTY 钩子、支付服务注册、二次验证作用域与主节点后台定时任务统一在 `service/adty_init.go` 的 `InitAdtyHooks()` 中按确定顺序集中注册；依赖 `.env` 加载后生效的运行期开关（如 `ADTY_TELEGRAM_ALLOW_NETWORK`）通过 `service.InitAdtyRuntimeEnv()` 应用，优雅停机通过 `service.StopAdtyBackgroundTasksWithContext` 统一收敛。不要再向零散业务文件分散新增 `init()` 副作用。
- 新表名 `adty_*`；返佣表沿用 `referral_*`。所有新表在 `model/adty_migrate.go` 的 `MigrateAdtyTables` / `MigrateAdtyTablesOn` 中登记，仅在主节点执行（`model/main.go` 的 `InitDB` 调用它，并通过 `common.IsMasterNode` 控制主节点迁移）。
- 新接口一律在 `router/adty-router.go` 的 `SetAdtyRouter`（router 包，可直接用未导出的 `handlePermissionRoute`）里注册。全新接口用 `/api/adty/...`；既有路径沿用 `/api/user/bepusdt/*`、`/api/user/referral/*`、`/api/user/admin/referral/*`、`/api/user/admin/finance/*`、`/api/referral-assets/*path`；易支付回调用 `/api/user/epay/notify/:channelId`（gin 静态路由优先，不与旧路径冲突）。
- 每个面板接口都必须登记访问令牌（PAT）规则；删除接口时同步删除 `middleware/access_token_routes.go` 里的对应规则。
- `pkg/tokenkit/` 为根模块内的文本/图片 Token 估算包（原独立 `tokenkit` 子模块已合并）；`relaykit/` 保持独立 Go 模块，不得反向依赖根模块。
- 前端功能模块收敛在 `web/src/features/`（核心 ADTY 深模块为 `marketing/`、`reseller/`、`referral/`、`teams/`、`payment-admin/`、`notifications/`、`vouchers/`、`tickets/`、`groups/`、`model-status/`），钱包在线充值组件放 `web/src/features/wallet/adty/`。
- 脚本放 `scripts/adty/`，工程文档放 `docs/adty/`，用户文档站源码放 `docs-site/`。设计稿与临时调研材料不进仓库。

**约定 B：模块边界与结构维护**
- 保持核心入口与公共挂载点清晰可控：`router/api-router.go`（`SetApiRouter` 末尾调用 `SetAdtyRouter`）、`main.go`（`model.InitDB()` 前检查 PostgreSQL，加载 `.env` 后调用 `service.InitAdtyRuntimeEnv()`，`authz.Init` 开启后台权限快照，`service.StartAdty()` 启动后台任务并在停机时调用 `service.StopAdtyBackgroundTasksWithContext`）、`model/main.go`（调用 `MigrateAdtyTables`）、`middleware/auth.go`（后台权限检查）、`controller/user.go`（用户生命周期钩子）、`controller/option.go`（分组与密钥校验）、`model/log.go`（日志投影）、`model/payment_order.go`、`i18n/i18n.go`（加载 `i18n/locales/zh-CN.json`、`i18n/locales/en.json` 并归一非正式语言）、`web/src/styles/theme.css`（主题）。
- 正式语言仅保留简体中文与英文（与 `AGENTS.md` 一致）：前端仅保留 `en.json`、`zh.json`（公开页高频键，`<= 80 KiB`）及按需加载的 `zh-console.json`，后端仅保留 `i18n/locales/zh-CN.json` 与 `i18n/locales/en.json`；`zh-TW`、`fr`、`ja`、`ko`、`ru`、`vi` 语言包已彻底移除，不得恢复。
- 前端架构护栏：禁止跨 `web/src/features/*` 形成循环依赖，禁止 `web/src/components/layout/` 或 `web/src/routes/` 反向导入重型 feature 注册表（系统设置元数据统一收口在 `web/src/lib/system-settings-sections.ts`）；图表统一通过 `web/src/lib/vchart-core.tsx` 按需注册，密码加密统一走 WebCrypto，仅保留官方 Light/Dark 双主题，禁止回流 `@visactor/react-vchart`、`motion`、`node-forge`、`clsx`、`@fontsource-variable/lora`、`react-top-loading-bar`、`yace`、`@codemirror/lang-markdown`、`yaml`。
- `web/src/routeTree.gen.ts` 由构建生成并入库。增删路由后先跑 `bun run build` 重新生成，确认无残留旧路由后再提交，禁止手工拼接修改。

**约定 C：钱**
- 计算一律用 `github.com/shopspring/decimal`，禁止用 float 直接加减和比较。新表金额列写 `type:decimal(20,8);not null;default:0`；decimal 读到 NULL 会报错，LEFT JOIN 查询必须 COALESCE。
- 余额沿用整数额度：1 USD = 500000 额度。`QuotaPerUnit` 只接受 500000；保存其他值必须拒绝，已存的其他值加载时不生效，也不能在内存里改成另一个比例。入账额度 = (面额 + 加赠) × 500000，先 `.Floor()` 再转成整数。客户站内充值退款已全面退役（`db3b74d5`），不调用支付商退款 API 且不再新增人工充值退款写入口；外部支付商已发生的拒付/撤回由 Root 凭凭证线下核实并记录异常审核。
- 余额不能变负：每个钱包请求都要先预扣，余额不够直接拒绝；结算补扣最多扣到 0，没扣到的差额记入日志和账户短差记录，不暂停后续有余额时的新付费请求（见 [features.md](features.md) 的「余额下限」）。新写的扣费代码要走「预扣分摊 → `model.ApplyBillingSettlement` 结算」路径，不得直接改余额或绕过余额下限准入调用 `model.DecreaseUserQuota`。
- 显示：美元、人民币保留 2 位；USDT 按网关返回的位数原样显示。
- 支付商名：`bepusdt`、`adty_epay`。支付方式：`usdt.trc20`、`usdt.erc20`、`usdt.bep20`、`usdt.polygon`、`usdt.xlayer`、`alipay`、`wxpay`。
- 订单表已收口为单一权威表 `payment_orders`（`model/payment_order.go`），现行状态包含 `pending`、`success`、`expired`、`failed`、`canceled`（历史已落库的 `refunded` 状态仅只读兼容，不再由站内充值退款写入；常量见 `common/constants.go` 的 `TopUpStatus*` 与 `model/payment_order.go` 的 `AdtyTopupOrderStatus*`）。
- 后台「货币显示」设为 USD。TOKENS 显示模式会改变金额含义，报价接口直接拒绝（`service/adty_topup_quote.go` 中的 `adtyQuoteForSite`）。

**约定 D：权限和密钥**
- 后台接口一律用 `handlePermissionRoute(adminGroup, 方法, 路径, authz.AdtyXxx, 处理函数)` 注册，`adminGroup` 挂 `middleware.AdminAuth()`。只有超级管理员能做的（系统设置、易支付通道新增/编辑/更换/撤销/删除、管理员任免、分组管理）使用 `middleware.RootAuth()`（`middleware/auth.go` 中的 `RootAuth`），访问令牌规则登记为 `option:read` 或 `option:write`。
- 存进 options 的密钥，键名必须以 `secret`、`Secret`、`Key`、`Token` 或 `api_key` 结尾，`GET /api/option/` 才会过滤掉（`controller/option.go` 中的 `GetOptions` 与密钥过滤逻辑）。易支付通道的商户密钥存在通道表的 `merchant_key` 列，字段带 `json:"-"`。
- 任何密钥、私钥、生产 `.env` 均禁止提交进仓库（`.gitignore` 已忽略 `.env` 与 `.env.*`）。
- AGPL：严禁删除 `LICENSE`、`NOTICE`、`THIRD-PARTY-LICENSES.md` 和源文件版权头（`bun run copyright:check` 会校验）；依据 AGPLv3 §7(b) 与 `NOTICE`，主站与分站界面醒目的法律、关于、页脚或署名位置须合规保留 `"Frontend design and development by New API contributors."` 与原项目链接 `https://github.com/QuantumNous/new-api`（不将旧创作者名单或旧发行身份冒充为 ADTY AI 创作者，页脚亦不放客服邮箱）。

**约定 E：文案和语言**
- 正式语言只有简体中文 `zh-CN` 和英文 `en`。用户端、后台、站长和员工工作区、团队页、订单、资金说明、表单、错误、文档和站内通知均需双语齐备。内置事务邮件同步支持中英双语（普通事务邮件维护 `zh-CN` 与 `en` 两套模板按收件人语言偏好择一发送；正式关站迁移通知同封包含中英双语）。语言不改变美元记账、支付币种、站点或价格。
- `zh-TW`、`fr`、`ja`、`ko`、`ru`、`vi` 的语言包已彻底移除，选择器、首页、文档和验收不得出现这六种语言。浏览器偏好是中文时用简体中文，否则用英文；用户手动选择优先。
- 内容语言键和界面语言码不要混用。前端 i18next 正式界面语言码为 `zhCN`、`en`（`web/src/i18n/languages.ts`），内容键用 `zh-CN`、`en`。需要转换时统一调用 `toContentLang()` / `toIntlLocale()`。
- 控制台接口的提示用 `common.ApiErrorT(c, "英文原文")`，译文放前端语言包，键就是英文原文。新的正式文案必须写入 `en.json` 和 `zh.json`（或 `zh-console.json`），并通过 `node scripts/adty/i18n-check.mjs` 验证。
- 固定界面、订单状态和机器人通知沿用中英模板。获准的动态中文在保存时生成英文；失败时保留中文并标明英文未就绪。邮件不翻译站长填写的站名、用户名和业务数据；金额、订单号、模型名、URL 和占位符由程序插入。
- 中转接口（`/v1`）的报错用 `i18n.T` / `i18n.Translate`，键常量写 `i18n/keys.go`（`MsgAdtyXxx = "adty.xxx"`），正式译文写中文和英文。邮件复用翻译键时按目标语言（`zh-CN` 或 `en`）渲染。
- 站名写 `ADTY AI`，正式语言均不翻译。代码里引用 `common.AdtyBrandName` 和前端的 `ADTY_BRAND_NAME`，不要另写字面量。
- 对外名字：访客、调用 API 的人、上游服务商和浏览器开发者工具能看到的名字是 `ADTY AI` 或 `adtyai`（后端常量 `common.AdtyBrandName`、`AdtyBrandSlug`、`AdtyBrandURL`）。仓库地址为 https://github.com/adtyai1995/adtyai-api ，容器镜像为 `ghcr.io/adtyai1995/adtyai-api`，创作者为 `adtyai1995`。以下技术/许可标识保持不变：
  - Go 模块路径和 import 路径（`github.com/QuantumNous/new-api/...`）；
  - 镜像里的二进制文件名 `/new-api`（`Dockerfile`）；
  - Redis 键和锁的前缀（如 `new-api:wsmanager:...`、`new-api:channel_affinity:...`）；
  - 渠道类型「New API」（type 60，指另一种上游）；
  - 源码版权头、`LICENSE`、`NOTICE`、`THIRD-PARTY-LICENSES.md`。

**约定 F：测试与质量门禁**
- 先写复现测试确认失败，再实现并确认通过。后端测试优先使用 `github.com/stretchr/testify/require` 与 `assert`。
- **数据库与离线单测边界**：
  - ADTY 正式运行、部署与资金/迁移验收只使用 **PostgreSQL 18.x**（主库与独立日志库均校验 `180000 <= server_version_num < 190000`）。MySQL 与 ClickHouse 驱动已从后端彻底移除。
  - SQLite（`glebarez/sqlite`）仅保留用于无外部服务依赖的离线内存单元测试，**绝不作为 ADTY 数据库验收证据**。
  - 需要真实 PostgreSQL 18 的测试通过环境变量 `ADTY_TEST_PG_DSN` 注入连接串，每个测试创建随机隔离 schema（通过 `search_path` 绑定并在清理阶段 `DROP SCHEMA ... CASCADE`），避免并发干扰。
- **CI 与本地门禁**：
  - GitHub Actions 共享工作流 `.github/workflows/reusable-checks.yml`（由 `.github/workflows/ci.yml` 与 `.github/workflows/adty-ghcr.yml` 共用）与本地脚本 `scripts/adty/check.sh` 统一执行全量验证：
    - 后端：根模块（含 `pkg/tokenkit`）与 `relaykit` 的 `go vet`、`go build` 与全量 Go 单元测试（`go test -count=1`），并在 CI 中通过 `postgres:18.1` service container 运行 `ADTY_TEST_PG_DSN` 集成验证；
    - 前端：`bun install --frozen-lockfile`、`make check-plugins`、直跑 `bun run lint`、直跑 `bun run copyright:check`、`bun run typecheck`、`bun run build`、全量 Vitest（`bun --bun vitest run`）及 `node scripts/adty/i18n-check.mjs`；
    - 文档站与引用：`docs-site` VitePress 生产构建及 `node scripts/adty/doc-refs.mjs --strict`。
- 前端测试放模块内的 `__tests__/`；新源文件需带 AGPL 文件头（`bun run copyright`）。断言文件存在与否使用 `node:fs`（`readFileSync` / `existsSync`）配合 `import.meta.dirname`，不使用 `import.meta.glob`。

**约定 G：提交**
- 提交信息：`feat(范围): …`、`fix`、`test`、`docs`、`ci`、`chore`。每次提交聚焦单一变更。

**约定 H：开发环境（仓库在 Windows，WSL 用于 Linux 构建与测试）**
- 仓库在 Windows 目录中维护，WSL2（Debian）经 `/mnt/c/` 同步到 Linux 本地副本 `~/adtyai/mirror/adtyai-api` 进行依赖安装、构建与测试；`scripts/adty/check.sh` 默认拒绝在 `/mnt` 下运行（避免向 Windows 盘写入 Linux 依赖，确需覆盖可设 `ADTY_ALLOW_MNT=1`）。
- 换行：克隆时设 `core.autocrlf=false`、`core.eol=lf`，全部文本文件严格保持纯 **LF**（`.gitattributes` 已声明所有代码、脚本与配置类型为 `text eol=lf`）。不要用 PowerShell 的 `Out-File`/`Set-Content` 写仓库文件。
- 仓库局部提交身份固定为 `adtyai1995 <358059270+adtyai1995@users.noreply.github.com>`。
- 只用 Linux 版工具：`check.sh` 开头校验 `git go bun node make` 均位于 Linux PATH 而非 `/mnt/c`。
- 单独执行测试：`make test` 运行根模块 Go 单测、`relaykit` 单测与前端 Vitest；也可按需执行 `bash scripts/adty/check.sh --backend|--frontend|--docs|--test`。
- 私有仓库部署与文档域名口径：`deploy/adty/`、`.github/`、`scripts/` 与 `docs-site/docs/` 保留自有真实部署与文档域名开箱即用，不要求纯域名脱敏；但仍严禁提交任何密钥、密码、Token 或私钥。

**约定 I：已确认产品边界**

本节记录全平台审查方案中已确认的硬性红线；如与任何历史文字冲突，一律以本节为准。

- 站长不可更换。Root 开站时通过直接开站（`POST /api/adty/admin/sites`，`owner_username`/`owner_password`，`session-only` + `adty.admin.site_create` 全参数二次验证不含明文密码 + 幂等键）或一键审批 `/partner` 自助开站申请（`POST /api/adty/admin/partner-leads/:id/approve`，`session-only` + `adty.admin.partner_lead_approve` 二次验证绑定 13 个字段含 `review_note` + 幂等键，复用申请时服务端 Argon2id 哈希且列表/响应绝不回传哈希，双语邮件不含明文密码；历史无凭据意向单兼容手动开站）创建全新独立纯管理端站长账号并固定唯一站长，转让/交接写接口和前端入口必须拒绝。关站时客户和存续团队迁入主站；负责人已退出而关闭的团队不复活。
- 站长界面只显示收益和保证金（`GetAdtyOwnerWallets` 隐藏 `operating` 钱包，`GetAdtyOwnerStats` 不返回 `topup_usd`），概览页通过 `GET /api/adty/site/tier-progress` 查看当前等级与双条件升级进度。经营钱包继续记账，但不出现在站长页面，站长充值汇总接口返回 403。分站等级自动升降级须同时满足 `net_principal >= min_principal_usd` 与 `margin_balance >= deposit_usd`（双 0 档位为开站默认起始档位），关键资金变更后实时调用 `RefreshAdtySiteAutoTier` 重评。活跃分站申请收益提现前必须满足 `margin.Balance >= required_balance`（`closing`/`closed` 放行，0 保证金档位自然免卡）；Root 带理由扣减保证金（`POST /api/adty/admin/sites/:id/margin/debit`，`session-only` + `adty.admin.site_margin_debit` 二次验证 + 幂等键）不得扣穿冻结担保，须收敛周转额防误报，站长流水与通知可见理由但隐藏操作人 ID。
- 三条返佣链路统一支持可配置冻结期（默认 7 天，可配 0–90 天；分站自身每小时供货差价仍为 0 冻结）：主站推广使用 `ReferralSetting.FreezeDays`（到期经整点 `RunReferralSettlementOnce` 释放）；老站长推荐开站使用 `ResellerSetting.PartnerReferralFreezeDays`（冻结期间 `status=pending` 暂不入收益钱包、退款优先冲减冻结行、到期经 `ReleaseAdtySitePartnerCommissions` 释放，比例优先级为 `site override referrer_rate` > 被推荐分站等级 `adty_site_tiers.partner_referral_rate` > 全局默认 `partner_referral_default_rate`，无有效期，Root 支持查流水、单笔作废与停发时 `void_pending: true`）；分站客户的一级邀请佣金单独记账，不进主站 `referral_*`，也不进站长收益提现，整点结算覆盖成立时先冻结本站收益，收益不够时只在 Root 已授权的保证金周期额度内冻结，两边都不够保持 `pending_coverage` 待覆盖（不能转余额或提现），覆盖完成后按 `AdtySiteMarketingPolicy.ObservationDays`（默认 7 天，0–90 天）进入 `covered` 冻结期，到期经 `ReleaseAdtySiteInviteCommissions` 释放为可用（0 天时覆盖后即刻可用）。转到站内余额时扣掉对应冻结并在同一事务加可消费额度。站点营业期间现金提现由该站站长审核；站点关闭后存量分站客户邀请佣金提现由具备主站推广读取、审核与打款权限的主站推广财务席位（含 Root）承接；外部打款仅为支付宝或 USDT。提交、驳回、撤销或打款失败均不释放冻结；仅标记打款完成后退回原来源。最低额、手续费和人民币汇率未保存时拒绝现金方式，不抄 `adty_site_withdraw.*`，也不调用 `Referral.CreateWithdrawal`。跨站防套利风控覆盖申请 `SameSourceRisk`（`same_ip`/`same_device`/`same_email`/`same_contact`）、客户注册 `partner_overlap`（`AdtySiteRiskPartnerOverlap`）与站长提现 `partner_payout_overlap` 异常告警。
- ADTY 的正式运行、部署、资金测试和验收只使用 PostgreSQL 18.x（主库和独立日志库均核对服务端版本 `180000 <= server_version_num < 190000`，仅支持 `ADTY_ALLOW_PG_NEWER=true` 作为向前演进逃生开关）。SQLite 仅用于离线单元测试，不作为验收证据。
- 全平台只有一种充值额度兑换码（`adty_vouchers`）。优惠码已整条删除，报价和下单不再接受优惠码；兑换码不是优惠加赠，也不产生渠道赠金或邀请佣金。
- 团队只有一个负责人，不能转让。负责人退出或注销时关闭团队，共享余额保留，不自动分给成员。绑定的 Key 只扣团队共享余额。主站团队最终价 = 主站当前分组售价 × 主站团队折扣（`0 < discount <= 1`，最多 4 位小数）；分站团队定价基准为供货价，最终价 = `max(供货价, 供货价 × 分站团队倍率)`，分站团队倍率限定为 `1.0x–10.0x`（最多 4 位小数），低于下限时直接拒绝（`ErrAdtySubsiteTeamDiscountBelowFloor`）。
- Telegram 只有两个通知机器人：用户通知、管理通知（**本期暂缓**：前端入口隐藏、路由与外发默认关闭）。Token 仅 Root 配置，加密保存、脱敏展示，变更走二次验证。绑定不复用 Telegram OAuth，也不能登录、找回密码或充当二次验证。机器人不能查询或修改账户、余额、Key 或提现。
- 工单附件只允许图片。客户接口不能返回内部备注。客户站内充值退款已全面退役；客服身份不授予调额、提现、Key 或钱包权限。
- 系统翻译是平台任务。不扣客户、团队或站长余额，不用客户 Key，不递归调用本站中转。旧任务晚返回不能覆盖新版本，人工修改不能被普通重试覆盖。
- 原分组健康监控及 `/group-health*` 路由已彻底下线移除（返回 404），现由主节点内置轻量模型/图片探活引擎替代（不再轮询外部 Uptime Kuma，且模型广场 `/pricing` 不展示连通性）。无样本、新建项或探活停止时显示暂无数据，不伪造 100% 或绿色；客户侧拒绝不计为上游故障；探活数据不能自动改 Key 分组，也不能暴露上游渠道密钥或凭据。
- 不建设公开平台服务状态页、用户消费分析报表、旧版上游兑换码批次系统、配置一键恢复、桌面客户端发布，以及 Telegram 内充值、登录、Mini App 或 Key 管理。

# adtyai-api 工程文档

adtyai-api 的公开仓库是 [adtyai1995/adtyai-api](https://github.com/adtyai1995/adtyai-api)，容器镜像是 `ghcr.io/adtyai1995/adtyai-api`，唯一创作者为 `adtyai1995`。对外产品说明仅保留简体中文（根目录 `README.md`）与英文（`README.en.md`）。工程上仍将 ADTY 核心业务收敛在 `adty_*` 独立文件与集中初始化入口 `service/adty_init.go` 中（见 [conventions.md](conventions.md)）。

## 当前产品能力与改造摘要

下列说明覆盖当前已落地的产品能力与核心边界。详细规则、后台入口、数据表与算例见 [features.md](features.md)。

- **精简与架构收敛**：已移除上游订阅、旧版兑换码与 TopUpLink、旧版邀请奖励、Playground、模型部署管理、独立营销中心、第三方 OAuth 登录（GitHub、Discord、LinuxDO、微信、OIDC、自定义 OAuth、Telegram 登录）、Stripe/Creem/Waffo/旧版单通道易支付、签到、优惠码、金额档位赠金、客户站内充值退款（`db3b74d5`）、全站业务限流（`d4fc6658`）、公开状态页、六种非正式语言包，以及 MySQL/ClickHouse 驱动、WebAuthn/Pyroscope/NTLM 等退役依赖；原独立 `tokenkit` 模块已合并为根模块 `pkg/tokenkit/`；渠道目录涵盖现行 23 前端 / 27 后端注册渠道类型（`constant/channel.go`，包含 OpenAI、Anthropic、Gemini、AWS、Vertex AI、DeepSeek、VolcEngine、xAI、MiniMax、Moonshot、Zhipu GLM、Codex、vLLM、SGLang、Advanced Custom、Task Plugin、Midjourney 等）；内置 JS 插件保留 8 个；钩子与后台任务初始化集中于 `service/adty_init.go`（配合 `service.InitAdtyRuntimeEnv()` 与 `service.StopAdtyBackgroundTasksWithContext`）。
- **CI 与发布工作流**：共享验证工作流 `.github/workflows/reusable-checks.yml` 同时为 PR 门禁（`.github/workflows/ci.yml`）与推送/发布流水线（`.github/workflows/adty-ghcr.yml`）执行后端根模块全量 Go 单测、`relaykit` 单测、PostgreSQL 18.1 迁移/账本检查、前端直跑 `lint`/`copyright:check`/`typecheck`/`build`/全量 Vitest/`i18n-check`/`check-plugins`，以及 `docs-site` 构建与 `doc-refs.mjs --strict`。双架构镜像（`linux/amd64`、`linux/arm64`）测试全绿后推送至 `ghcr.io/adtyai1995/adtyai-api`，前后端共用构建期写入的 `VERSION`（`main-<短 SHA>`、标签名、`<分支名>-<短 SHA>` 或 `pr-<编号>-<短 SHA>`）。
- **渠道选路与故障转移**：渠道来源必须填写为 `official_pool`（官方 / 自有号池）或 `upstream_relay`（上游中转站），所有渠道都需人工填写供货成本倍率，不自动默认或回填。先选官方 / 自有号池，再选上游中转站；各类内部按成本倍率升序，同倍率顺序每个请求随机固定一次。上游同步请求失败后最多重试 3 轮：首轮跳过最初失败渠道，后两轮包含它；已禁用或自动停用的渠道会跳过且不计尝试次数。余额不足且非 HTTP 429 停止，HTTP 429 继续。请求内失败冷却不阻挡轮换，异步付费任务不盲目重提；渠道选路不再使用权重或优先级。
- **多通道支付与场景**：统一接入易支付多通道（后台「计费与支付 → 支付网关 → Epay」顶部直接内嵌通道管理，客户端按通道平铺显示且失败不自动切通道）与 BEpusdt USDT（TRC20、ERC20、BEP20、Polygon、X Layer）。Root 配置版本化支付场景，现行覆盖普通充值（`wallet_topup`）、站长保证金在线充值（`owner_margin_topup`）与主站团队充值（`team_topup`）；原站长自用在线充值（`owner_self_use_topup`）已退役移除（返回 404），仅保留历史只读兼容。易支付回调统一检查查询串和表单，拒绝重复参数。订单冻结场景、通道、显示名称（`method_label`）及网关事实，支持有效期内可信晚到回调入账与主动补查；已过期订单永久禁止非人工自动入账，统一转入异常支付队列由 Root 人工核实处理。
- **零透支账本与售后边界**：内部固定 `1 USD = 500,000` 整数额度，钱包按「本金 → 永久赠金」顺序扣费（已退役的限时赠金按历史批次保存的到期时间处理，精确到秒）。付费请求严格预扣、拒绝透支，结算少扣记入短差额记录与日志，不暂停后续有余额时的付费请求。客户站内充值退款已全面退役（`db3b74d5`）；客户可通过普通工单或客服个案协商，外部支付商发生的拒付或撤回由 Root 凭凭证线下核实并记录异常审核，历史订单与资金流水只读保留用于对账。
- **分站经营、小时结算、自助申请与老站长推荐开站**：仅 Root 可通过前置就绪检查卡片与独立「开设分站」弹窗填写 `owner_username`/`owner_password` 创建全新独立纯管理端站长账号（不再从主站已有用户挑选 `user_id`，站长账号不具备自用消费/API 功能）并一键建站（`POST /api/adty/admin/sites`，`session-only` + `adty.admin.site_create` 全参数二次验证不含明文密码 + `Idempotency-Key` 幂等防重），支持自动/自定义子域名及可选关联老站长推荐关系；主站首页顶栏与页脚提供公开「分站合作」入口（`/partner`，分站域名下严格隐藏并返回 HTTP 404），访客可直接提交意向站长账密（服务端即时以 Argon2id 哈希存储，列表/响应绝不回传哈希）与意向分站资料（主站开启邮箱验证时校验单次邮箱 OTP `POST /api/adty/partner/send-email-code`，防枚举），提交后展示官方招商 Telegram 并通知 Root。Root 在「开站申请」可查看同源风控提示（`SameSourceRisk`）并执行**一键审核自动开站** `POST /api/adty/admin/partner-leads/:id/approve`（`session-only` + `adty.admin.partner_lead_approve` 二次验证，绑定 13 个字段含 `review_note` + 幂等键）：单事务创建独立纯站长账号、开通 `active` 分站、绑定 `referrer_site_id`、可选入账初始保证金并发送双语审核邮件（不含明文密码）；历史无凭据意向单仍兼容旧手动开站流程，同时支持直开手填及 7 天内一次性补绑。老站长推荐新分站永久按被推荐分站「净平台供货成本（含个人与团队消费，仅排除主站免费补偿/体验额度）」结算推荐返佣（由主站出资、任一方正式关站自动停止），支持按被推荐分站等级配置 `adty_site_tiers.partner_referral_rate`（0–50%，无有效期），结算优先级为「单站覆写 `referrer_rate` > 被推荐分站等级 `partner_referral_rate` > 全局默认 `partner_referral_default_rate`（默认 5%）」，且单级不穿透、独立考核等级，推荐人仅见脱敏分站名（`Site #ID`）与收益。全平台统一按**每小时整点自动批量结算**（外加当小时实时预估）：① 分站供货与差价聚合入账，每批消费差价自实际入账满 24 小时可提现（入账即可用于经营，转入保证金保留原到期时间，差价本身不再随实时 API 请求逐笔锁定站长钱包）；② 老站长推荐（`ResellerSetting.PartnerReferralFreezeDays`）、③ 主站推广按实付本金消费（`ReferralSetting.FreezeDays`）、④ 分站客户一级邀请按实付本金消费（`AdtySiteMarketingPolicy.ObservationDays`）**三条返佣链路统一支持可配置冻结期（默认 7 天，可配 0–90 天）**——`main_referral` 在整点按原消费实记佣金先冲减退款，再释放到期佣金（风控停结期间落库 `risk_held` 待管理员释放/作废）；旧机制的 `site_invite` 在整点补足资金后（收益优先，再用 Root 授权的保证金可用周期额度）进入 `covered` 冻结期，到期经 `ReleaseAdtySiteInviteCommissions` 释放（在营站长上传打款凭证后释放冻结，无 72 小时异议冷却，关站后存量提现由主站推广财务代付并实扣原站长冻结）；`site_partner` 冻结期间以 `status=pending` 暂不入收益钱包，退款优先冲减冻结行，到期经 `ReleaseAdtySitePartnerCommissions` 释放，Root 新增流水查询（`GET /api/adty/admin/sites/:id/partner-earnings`）、单笔作废（`POST /api/adty/admin/partner-commissions/:id/void`）与停发时可选 `void_pending: true`。主站推广和分站一级邀请均在异步任务成功且账务确认后才计佣，同小时的小额消费拆批后仍累计。跨小时冲正按原消费实记佣金抵扣，同批明确退款先结算、争议退款待核查。正式关站瞬间立即结清当小时未结流水并完成客户/存续团队单事务迁入主站（归档站长转由主站登录并开放 5 项白名单能力）。分站等级采用「累计净有效充值本金 ≥ `min_principal_usd` 且保证金余额 ≥ `deposit_usd`」双条件自动升降级，双 0 档位为开站默认起始档位，在充值、转保证金、Root 保证金调账及保证金充值码核销后实时调用 `RefreshAdtySiteAutoTier` 重评，站长概览页通过 `GET /api/adty/site/tier-progress` 展示升级进度（继续保持 `GetAdtyOwnerStats` 不返回 `topup_usd`、`GetAdtyOwnerWallets` 隐藏 `operating` 钱包）；活跃分站申请 USDT 收益提现须满足 `margin.Balance >= required_balance`（`closing`/`closed` 放行，0 保证金档位自然免卡），Root 支持带理由扣减保证金（`POST /api/adty/admin/sites/:id/margin/debit`，不扣穿冻结担保、收敛周转额并实时重评等级，站长可见理由但隐藏操作人 ID）；全链路覆盖申请 `SameSourceRisk`、客户注册 `partner_overlap` 与站长提现 `partner_payout_overlap` 跨站防套利风控。站长固定不可移交，开站无需签署开站协议；分站充值赠送仅支持 USDT，站长收益提现仅支持 USDT，发放客户额度统一通过签发 `site_customer` 兑换码。
- **分站个人返佣资金保障**：可用返佣资金为收益经营可用额加 Root 已授权的保证金真实周期可用额，为零不得开启/恢复；未满 24 小时已入账净差价可经营，既有冻结、负额、90% 周期及 10% 保留额不变，未授权保证金不计入。切换后新请求在受理预扣事务中固化邀请归属、资格条件及比例/版本，并按可证明的消费上限足额预留；估算预扣不是消费上限。无法证明上限时，明确记录未承诺原因，调用照常计费但不产生返佣承诺。成功交付且最终计费后，按实际合格个人实付本金保留所需保障并释放余量，整点按原承诺过账，不重复冻结。任务在途、结果未知或最终计费待确认时保留预留，终态失败或最终没有合格本金时释放。团队资格截止与最终交付守卫不变。不能保障新请求时只暂停新增返佣承诺，不中断正常付费模型调用；与主动关闭和其他暂停独立；补资后须由站长通过既有二次验证手动恢复并重新验资。普通设置已移除待覆盖阈值输入，展示可用资金、保障预留、模式（`pre_cutover`/`funded` 与切换时间）及状态；客户侧提示新增返佣暂停，已有佣金照常按原规则管理。实际启用时持久化切换时点（`invite_funding_started_at_us`）、机制版本及新请求的承诺状态，历史待覆盖、已有佣金和已受理在途权益按原资格、比例、冻结期及来源清账，不被新开关或新规则抹除；客户主动充值退款不恢复，不增加自动对外出款。
- **USDT 提现**：主站推广员和分站客户分别遵循所属站点的提现设置，站长收益提现和归档保证金清退共用 Root 规则。每条启用链按笔设定固定手续费，留空或填 `0` 免费。新单按确认的链、手续费与到账额提交，已受理的订单按原单快照处理。
- **分组定价与报价**：按 API Key 的实际分组计费。Root 保存 `GroupRatio` 时须将同次读取的 `GroupRatioVersion` 作为 `expected_version` 提交；版本冲突返回 HTTP 409。基础倍率改为 `0` 须确认，该组个人和团队 Key 的新请求都将免费。分站零售与团队定价各自支持默认值和分组覆盖，清除覆盖后恢复继承。分站个人价为该组供货价 × 零售倍率（`1.0x–10.0x`），仅实际涨价时校验邮件配置并在提交后通知客户。结算与退款沿用受理时的报价快照。
- **团队与非团队隔离**：Root「团队管理」（`/admin-teams`）与站长「团队管理」（`/site-owner/teams`）为独立入口；主站手动创建团队固定归属主站（`site_id = 0`），按主站分组售价 × **主站团队折扣**（`0 < discount <= 1`）计费；分站团队按该组供货价 × 分站团队倍率（`1.0x–10.0x`）计费，不叠加零售倍率。两者均支持最多 4 位小数。服务端下发 `adty_has_team`，非团队账号隐藏侧边栏「我的团队」入口及全部团队信息并拦截直达 `/my-team`。活跃团队负责人可重置独立员工密码并立即吊销旧会话；关团后保留共享余额与负责人只读回显。团队负责人及成员均不能担任个人邀请人或被邀请人，控制台和首页隐藏个人邀请入口。入团前已有的佣金在「我的团队 → 历史佣金」结清。
- **分站员工与权限**：员工登录进入 `/site-staff`，客服、运营、财务三类默认角色均只读，客户停用（`customers.disable`）等安全操作默认关闭且须显式授权；原员工调额申请（`customers.balance_request`）已退役移除（返回 404），改权、停用或删除立即失效旧会话；禁止员工查看完整客户 Key、重置客户密码、代登录、发起客户余额调整或直接操作资金。
- **工单管理、通知与 Telegram 机器人（本期暂缓）**：平台「工单管理」（`/admin-tickets`）、站长「工单管理」（`/site-owner/tickets`）、员工工作区与客户支持中心（`/support`）共用同一工单数据流，支持多图批量上传、额度预检、私有鉴权与崩溃安全审计删图。Telegram 双 Bot（用户机器人与管理机器人）**本期暂缓**（前端入口隐藏、相关路由与外发默认关闭，不阻塞上线）。
- **数据库与本地编排**：正式运行、部署、资金测试与验收仅使用 **PostgreSQL 18.x**（主业务库与独立日志库）和 **Redis**（SQLite 仅保留离线单测用途）。根目录 `docker-compose.yml` 默认项目名 `adtyai-api`、服务默认中国标准时间 `Asia/Shanghai`；生产部署见 [deploy.md](deploy.md)。
- **控制台与双语体验**：正式语言仅简体中文（`/zh-cn`）与英文（`/`，`x-default`）；全站标题、表单标签、表头、页签与导航名称均支持选中复制；系统设置页按内容自然滚动且仅模型计价区采用视口分栏滚动。

## 与 AGENTS.md 的补充约定

根目录 `AGENTS.md` 保留仓库通用工程规范，下列四项为 ADTY 明确执行的口径：

1. **数据库**：正式运行、部署、资金测试与验收统一使用 PostgreSQL 18.x 与 Redis；MySQL/ClickHouse 驱动已移除，SQLite 仅保留离线单元测试内存库用途，不作为验收依据。
2. **对外身份**：公开仓库固定为 https://github.com/adtyai1995/adtyai-api ，容器镜像固定为 `ghcr.io/adtyai1995/adtyai-api`，唯一创作者为 `adtyai1995`。`LICENSE`、`NOTICE`、`THIRD-PARTY-LICENSES.md`、源码版权头及 Go 模块路径 `github.com/QuantumNous/new-api` 仅按许可证和编译要求保留。
3. **`docs/adty/` 文档**：工程文档统一放在 `docs/adty/`，随功能变更同步更新并通过 `node scripts/adty/doc-refs.mjs --strict` 校验。
4. **语言范围**：仅简体中文与英文，所有新增正式界面文案与固定模板均需齐备中英文。

## 文档索引

- `README.md`：本文件，概括产品改造现状与文档索引。
- [features.md](features.md)：功能规格、后台入口、数据表、接口与算例。
- [conventions.md](conventions.md)：工程约定 A–I（代码边界、资金安全、权限、双语、测试、提交身份与产品边界）。
- [deploy.md](deploy.md)：生产部署、镜像标签、Nginx/Cloudflare、备份与回滚指南。
- [live-chat.md](live-chat.md)：独立聊天域在线客服（SaleSmartly / Tawk.to）隔离架构与部署说明。
- [launch-checklist.md](launch-checklist.md)：上线前核查清单。
- [sidebar-badge-inventory.md](sidebar-badge-inventory.md)：侧边栏待办角标口径与清零规则登记表。

`docs/` 目录通过 `.dockerignore` 排除在生产镜像之外。

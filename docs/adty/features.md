# 功能说明

给运营人员和以后接手的开发看：每个功能做什么、规则、后台在哪里设置或操作、默认开还是关、相关的表和接口、已知的限制。内容按代码写（main，2026-12-02），每节末尾是对应的实施方案任务号；代码和方案不一致的地方单独写出来。

站长从首页待办进入本站工单与客户佣金提现（原员工调额申请已退役移除）。团队注册和协议价集中在团队管理，团队成员从「我的团队」办理。Root 开站可通过直接开站填写 `owner_username`/`owner_password` 或一键审核 `/partner` 自助开站申请（`POST /api/adty/admin/partner-leads/:id/approve`）创建全新独立纯管理端站长账号（不再从主站已有用户挑选 `user_id`），开站后进入该站详情；关站确认列出域名去向，关站扣回收益为零。

几个通用的说明：

- **额度和美元**：余额沿用上游的额度整数，1 美元 = 500000 额度。这个尺度固定，后台保存 `QuotaPerUnit` 时只接受 500000，已存的其他值加载时不生效。下文的算例都用美元写，括号里是额度。
- **以约定 I 为准**：站长不可更换。优惠码已整条删除（报价和下单不再接受优惠码，新库不建优惠码表）。正式语言只有简体中文和英文。下文若仍写交接、优惠码可用或八种正式语言，那是旧说明，不能当成当前开发规则。当前边界见 [conventions.md](conventions.md) 的约定 I。
- **后台设置**：我们的设置都存在 options 表里，键是「模块名.键」，例如 `adty_topup_setting.method_bonus`。和钱有关的参数没有内置默认值，没设之前对应功能不开（约定 I）。
- **后台权限**：后台接口按「区域·动作」授权，见「分组和后台权限」一节。下文写「需要 财务·手动补单」之类，指这个权限。
- **密钥**：存进 options 的密钥，键名以 `Token`、`Key`、`Secret` 等结尾，`GET /api/option/` 不会返回它们；后台只能填新值，不显示旧值。
- **主节点**：定时任务（结算、补查、同步、关站执行等）只在主节点跑。
- **菜单折叠**：有子项的父菜单默认折叠，当前路由不会自动展开；点击文字、箭头或键盘操作切换，子项继续标记当前页。复用现有 Sidebar/Collapsible；真实组件回归覆盖通用菜单，生产浏览器覆盖桌面与移动对话预设及无业务写请求。
- **签到已删除**：签到接口、签到设置和前端入口都已删除（2026-11-16）；旧签到设置书签回到额度设置。历史签到额度、记录及退款来源保护保留。
- **公告已读角标（N-02）**：登录账号的 Notice 与 announcements 回执保存在服务端，按账号和当前 Host 隔离，同账号其他设备或标签页可在重新读取后同步；按公告内容版本计算，编辑同 ID 公告会重新计为未读。匿名访客仍用本地回执，历史匿名数据不会迁入登录账号。此项只补已读链，不包含 N-01 定向发布或 N-04 业务待办。
- **定向通知（N-01，部分范围）**：Root 在系统设置→内容→公告的“定向通知”发布平台公告、系统通知、维护通知和经营规则调整；接收范围为全部用户、全部分站、指定单个分站。站长在站长中心→公告管理自己站点的客户公告和经营说明，不能修改 Root 的通知。指定/全部分站的收件同时校验当前 Host 与 SQL 账号归属或站长身份；“全部用户”是 Root 明确授权全平台可见的范围。通知中心 Timeline 展示标题、发布人、类型、接收对象、时间及可选关联业务说明；每页 20 条，支持加载更多，角标包含后续页面未读数。登录账号可以在通知中心把单条公告「隐藏」（`POST /api/adty/notifications/hide`，PAT `profile:write`），只影响自己；隐藏前先记为已读，不会留下未读角标。登录账号才能收到新发布通知，匿名旧公告配置保持原有行为，旧公告开关不控制新发布通知。编辑会产生新的未读版本；版本冲突须重新读取，撤回后不再展示但保留发布及已读历史。表为 `adty_notification_publications`，管理接口分别为 `/api/adty/admin/notifications`（Root，PAT `option:read/write`）与 `/api/adty/site/notifications`（当前站长，PAT `site_owner_setting:read/write`）。指定业务范围的收件规则仍待确认，关联说明不构成收件筛选。已发布且判定为严重的指定用户或指定分站通知，会给该用户或该站站长产生真实待办；全部用户和全部分站不在发布时扇出。登录用户在通知中心看到自己未完成的严重待办，可标为进行中或完成（`GET /api/adty/notifications/todos`，PAT `profile:read`；`POST /api/adty/notifications/todo/in-progress` 与 `/todo/complete`，PAT `profile:write`）。进行中和完成只改属于当前用户的已有待办，空键、外键和不存在的待办拒绝，已完成不能退回。外部邮件、短信和推送仍未实现，N-01 不因本批关闭。

目录：充值和加赠 · USDT 和易支付多通道 · 充值售后 · 余额下限 · 推广返佣 · 站长分站 · 分组和后台权限 · 营销模块删除与优惠码退役 · 网页客服、状态页、多语言、首页 SEO · 请求限制、脱敏和其他安全 · 官方价、接入文档、条款 · 品牌和 Logo。

## 充值和加赠

- **Root 到期试用赠金（DEC-031，已于 R-44 退役）**：已从用户管理行菜单、手动调额弹窗与钱包余额构成（`wallet-lot-projection.tsx`）中移除全部入口与展示，`POST /api/adty/admin/users/:id/expiring-gifts` 固定返回 `410 Gone` 禁止新发；钱包仅区分「本金」与「永久赠金」；后端保留既有 `adty_fund_batches` 表结构、历史流水标签与历史遗留批次到期清零任务以保证历史财务事实不丢失。
- **钱包易支付应付金额展示（R-44）**：用户钱包（`/wallet`）、站长保证金充值（`/site-owner/wallets`）及团队在线充值（`/my-team`）使用易支付时，应付金额区、易支付付款弹窗与充值记录实付列统一只展示应付美元（`$xx.xx`），不再向前端展示人民币金额与人民币汇率换算；后端易支付网关下单与后台财务对账仍保留原始人民币结算数据。

**做什么**：用户在钱包页（`/wallet`）选面额、选已配置的支付方式充值，支持 BEpusdt 和易支付。充值赠送仅支持 USDT（主站由 Root 设主站 USDT 比例；主站启用 USDT 后，分站由站长在站长中心设本站 USDT 比例，支付宝与微信支付不提供充值赠送；原 Root 逐站授权 `site_method_auth` 已退役移除，返回 404）。优惠码已退役，报价和写入一律拒绝；能主动加额度的只有充值额度兑换码（`adty_voucher`）。

**规则**：

- **面额**：普通自选面额为正整数美元，不低于最低充值额 `MinTopUp`（默认 1）。钱包总额不能超过 2^53 − 1 额度，下单时会检查。易支付还受通道的单笔和每日限额限制。
- **加赠仅支持 USDT（R-45）**：现行配置键为 `adty_topup_setting.method_bonus`（主站规则）和 `adty_topup_setting.site_method_bonus`（分站规则）；历史 `adty_topup_setting.site_method_auth` 已退役仅作历史兼容保留。每条规则是 `{"enabled": bool, "rate": "0.025"}`，`rate` 是 **0–1 的小数比例**（0.025 = 2.5%），不是百分数，也不是金额档位；没有规则或 `enabled=false` 就不送（`setting/adty_setting/bonus_method.go`）。主站与分站充值赠送统一仅支持 `usdt`，USDT 的 TRC20 / ERC20 / BEP20 / Polygon / X Layer **共用一条 `usdt` 规则**（`service/adty_method_bonus.go`）；支付宝（`alipay`）和微信支付（`wxpay`）不再支持配置或发放充值赠送，数据库遗留的旧 `alipay`/`wxpay` 规则会被自动忽略并在保存时清理（已创建历史订单快照与账务不受影响）。
- **金额档位已退役**：`adty_topup_setting.bonus_rates` 和 `adty_reseller_setting.max_site_bonus_extra` 只保留历史读取，不参与现行报价、开站必填项或设置校验。通用配置接口拒绝保存旧档位，分站设置接口拒绝写入旧 extra（包括 null），已有历史值保留。`SaveAdtySiteBonusRates` 一律返回 `ErrAdtyAmountTierRetired`。
- **加赠配置流程**：主站 USDT 比例 Root 用 `PUT /api/adty/admin/bonus-methods {method: "usdt", enabled, rate}`。原分站逐站授权接口 `PUT /api/adty/admin/sites/:id/bonus-methods` 已退役移除（返回 404）；现行只要主站已启用 USDT 支付，站长即可调 `PUT /api/adty/site/bonus-methods {method: "usdt", enabled, rate}` 设本站 USDT 规则，提交非 USDT 方式一律拒绝，主站未启用 USDT 时无法开启分站 USDT 赠金（`setting/adty_setting/bonus_method.go`、`controller/adty_bonus_method.go`）。
- **报价保障**：先按主站支付方式启用状态和本站启用规则计算赠金；未启用则不送。分站加赠为正时，`SiteBonusEarningCovers` 校验收益钱包可用余额（`balance − frozen_usd`）；不足部分只有 Root 授权了保证金补位（`adty_topup_setting.site_bonus_margin_fill`）且保证金本周期允许支取才放行。保障不足拒绝报价。不存在按主站历史金额档位或旧 extra 计算的上限。
- **公式**：
  - 加赠 = 面额 × rate（8 位小数）。
  - 入账额度 = (面额 + 加赠) × QuotaPerUnit，向下取整。
  - USDT 应付 = 面额（8 位，分组充值倍率已退役，固定按 1 计算）；下单后改成网关返回的实际应付。
  - 支付宝、微信应付 = 面额 × 人民币单价 `Price`（默认 7.3，2 位；分组充值倍率已退役，固定按 1 计算）。
  - 推广返佣与分站邀请佣金已按现行规则升级为按实付在线充值本金终态实际消费每小时整点批量结算，并按各自配置冻结期（默认 7 天，可配 0–90 天）到期自动释放（设 0 天时入账/覆盖后即刻可用），充值本身与加赠均不直接产生返佣（详见「推广返佣」与「分站邀请佣金」）。
- **保障冻结与待履约**：下单/入账时按「站长出资的加赠」从收益钱包冻结，不够再用 Root 授权的保证金（流水 `gift_reserve`）；取消、过期、替换时按原路释放（`gift_release`）；客户实际消费赠金时，在结算事务中按原订单出资比例同时扣减原钱包的账面余额和冻结金额（`gift_spend`），未用保障继续冻结；预扣未用部分的释放不产生赠金支出（`service/adty_method_bonus.go`、`service/adty_gift_fulfillment.go`、`model/adty_fund_allocation.go`）。如果未过期订单在本地取消后、仍于有效期内完成付款（且核实付款时间未超有效期）而站长当时保障不足：**本金照常入账，赠金记成「待履约」**（`adty_gift_fulfillments`，状态 `pending`），不可消费（未能核实付款时间的记 `pending_review` 待人工核验）；站长把收益转进保证金（`POST /api/adty/site/wallets/earning-to-margin`）后，系统立即重取保障并补发（`service/adty_gift_fulfillment.go`、`service/adty_site_finance.go`）。若分站已正式关站（`closed`）且原单已无赠金预留，迟到补单仅将实付本金充入主站（`site_id = 0`），赠金直接标为 `canceled` 并记录关站审计原因；已关分站历史残留的 `pending` 赠金单亦允许 Root 携带审计理由驳回终结。外部支付商核实原款撤回时由 Root 线下审核处置并取消未履约 `pending` 赠金。**已过期订单永久禁止一切非人工自动入账**，迟到回调或补查均转入异常支付队列 `adty_payment_orphan_events` 由 Root 人工核实处理（参见下文 `[R-41] #1`）。
- **分站客户**：只用主站已启用支付方式下站长自己启用的本站规则；站长没设或没开就不送，不存在「回落到主站规则」。
- **优惠码**：已整条删除（2026-11-16）：报价和下单不再接受优惠码，订单上没有优惠码字段，管理接口和面板也已删除。要主动加额度只能用充值额度兑换码。

**算例（主站，`method_bonus` = `usdt` 2.5%）**：

- $100 USDT：加赠 $100 × 0.025 = $2.50，入账 $102.50 = 51,250,000 额度；应付 100 USDT。
- $100 支付宝（`Price` 7.3）：不享充值赠送，入账 $100.00 = 50,000,000 额度；网关实付 ¥730.00（钱包前台仅展示 `$100.00`）。
- 自定义 $150 USDT：加赠 $3.75，入账 $153.75 = 76,875,000 额度。

**算例（分站）**：主站已启用 USDT 支付方式，站长将本站 USDT 比例设为 3%，$100 USDT 订单赠金为 $3.00。收益钱包可用余额 ≥ $3.00 时可报价；只有 $2.00 且未授权保证金补位时拒绝报价。旧档位为空或历史 extra 未设置，计算结果一致；比例改为 5% 后按 $5.00 校验真实保障。

**后台**：

- 充值赠送（`/recharge-bonus`，仅超级管理员；旧路径 `/system-settings/billing/recharge-bonus` 重定向至此）：配置主站 USDT 充值赠送开关和比例（`adty_topup_setting.method_bonus`）。人民币单价 `Price`、最低充值 `MinTopUp`、金额按钮和回调地址 `CustomCallbackAddress` 在「系统设置 → 计费 → 支付网关」。
- 站长中心 → 充值赠送（`/site-owner/bonus`）：主站启用 USDT 支付后，配置本站 USDT 充值赠送开关和比例（原站点明细内的逐站授权列表及支付宝/微信赠送入口已移除）。

**默认**：没有任何支付方式规则，不送加赠。「支付合规确认」2026-11-01 取消，相关接口和设置 2026-11-16 删除，支付默认就能用（已彻底移除）。

**表和接口**：

- 表：`payment_orders`（统一充值订单表，合并了历史 `top_ups` 与 `adty_topup_orders`，记录美元面额 `face_usd`、应付金额 `pay_amount`、加赠、入账额度、站点、赠金保障来源与待履约状态）、`adty_gift_fulfillments`；兑换码用 `adty_vouchers`。
- 用户：`GET /api/adty/topup/info`、`POST /api/adty/topup/quote`、`GET /api/adty/topup/orders/:trade_no`、`POST /api/adty/topup/orders/:trade_no/cancel`、`GET /api/adty/topup/pending`、`GET /api/adty/topup/self`。
- 加赠配置：`PUT /api/adty/admin/bonus-methods`（Root，PAT `option:write`）、`PUT /api/adty/site/bonus-methods`（站长，PAT `site_owner_order:write`）；原 `PUT /api/adty/admin/sites/:id/bonus-methods` 已退役移除（返回 404）。

**限制**：

- 主站支付方式启用状态和本站真实资金保障仍由服务端检查；退役配置不能扩大授权或产生资金。
- 待履约赠金在补足保障前不能消费，不会折现；若外部支付商核实原款撤回则取消对应的未履约赠金。
- 站长删掉旧的金额档位不影响新订单：新订单根本不读档位。

任务 3.1、3.3、3.6、12.4。和旧文档不一致：方案 3.1 的内置 13 档和后来的金额档位都已退役，现规则按支付方式计，见 `setting/adty_setting/bonus_method.go`；优惠码整条链路已删除。

## USDT（BEpusdt）和易支付多通道

易支付时限的单键保存锁定 SQL 两键，原子校验 1 ≤ 单通道 ≤ 总时长 ≤ 30，默认仍为 5 秒和 12 秒。实际下单读取 SQL 权威时限，非法配置或读取失败拒绝下单。

**USDT**：

- **链**：TRC20、ERC20、BEP20、Polygon、X Layer（支付方式 `usdt.trc20`、`usdt.erc20`、`usdt.bep20`、`usdt.polygon`、`usdt.xlayer`）。只有勾在 `adty_bepusdt.trade_types` 里的链才显示、才能下单，默认只有 TRC20。
- **站内支付窗**：显示收款地址、应付数量和二维码，不跳出网站。
- **有效期**：`adty_topup_setting.usdt_order_minutes`，默认 15 分钟。下单时固定传 `fiat=USD`、`rate="1"`，应付数量以网关返回的为准。
- **回调** `POST /api/user/bepusdt/notify`：md5 验签；只有 `status=2` 入账；核对金额、实付 ≥ 应付、收款地址、网关订单号。金额不符、订单不存在、超出额度上限这类问题，必须先将「充值对账」的人工审核记录持久化，再回网关 ok；审核记录写入失败或其他临时错误回 500 和 fail，让网关重发。
- **换链**：先取消旧单（调网关的取消接口），网关已经检测到转账时不让取消，提示用户；取消成功后提示「不要再往旧地址转账」，再按新链下单。
- **设置**：系统设置 → 计费 → 支付网关 → USDT 页签（`?tab=usdt`）：`adty_bepusdt.enabled`、`.base_url`、`.secret`（只写）、`.trade_types`、`adty_topup_setting.usdt_order_minutes`。默认关，打开且填了地址和密钥才能用。旧地址 `/system-settings/billing/usdt` 会跳到这个页签。

**支付宝、微信（易支付多通道）**：

- **通道**：每个通道可以开支付宝、微信，每种方式可以设显示名称（比如「支付宝1」，最多 32 个字）和单笔最小、最大、每日限额（人民币，0 表示不限）。新建的通道默认停用，测试下单通过后手动启用；商户密钥与商户私钥不返回给前端。
- **全量编辑、更换、撤销与删除**：超级管理员可以编辑任意易支付通道的全部信息（名称、网关地址、商户 ID、签名方式 MD5/RSA、商户密钥/RSA 密钥、下单模式、探活模式、优先级/权重/阈值及支付方式代码和限额），即使通道已有历史订单或曾被撤销凭据；编辑网关/商户/凭据前会先把旧通道名、商户号和网关快照到历史订单并递增配置版本、重置故障计数，已撤销通道重填有效凭据后恢复为停用。超级管理员也可以在列表直接「更换」通道（新建替换通道或切到已有通道，原子迁移关联支付场景绑定，可选立即启用新通道及停用或删除旧通道），或直接「删除」任意通道（历史订单保留通道名称快照，关联支付场景安全移除引用；若该通道是某场景唯一限定的易支付通道，则从多服务场景移除易支付或停用纯易支付场景，绝不静默放开为全部通道）。「撤销凭据」接口 `POST /api/adty/admin/epay/channels/:id/revoke` 与「更换」接口 `POST /api/adty/admin/epay/channels/:id/replace` 仅 Root 可用；审计只记录操作者、状态、关联场景变更和凭据是否存在，不记录密钥。建单与配置编辑共用通道行锁，并核对选中通道的认证身份与配置版本，避免选中旧配置后写入新配置的订单或复用过期付款链接。
- **钱包按通道平铺（2026-11-16）**：钱包里每个启用的通道、每种启用的方式各一个按钮，按通道优先级排列，名字用显示名称；没填显示名称就显示「支付宝」「微信支付」，同名的自动编号。支付场景限定了通道时只列允许的通道。「我的团队」页面（`/my-team`）的团队充值也用同一排按钮。客户点哪个按钮，报价和下单就只用这个通道（请求带 `channel_id`）；这个通道下不了单（报错、超时、超限额、已停用）就提示「这个支付通道暂时不可用，请换一个支付方式」，不替客户换到别的通道。支付窗里的「换一个支付方式」取消这笔订单、回到钱包重新选。
- **订单记下单时的名字**：订单保存下单那一刻的显示名称（`payment_orders.method_label`），之后后台改名不影响历史订单。用户的充值记录、待支付提醒、后台充值对账和站长订单都优先显示它；充值对账另外显示通道名称，没填显示名称的订单也能分清是哪个商户。
- **挑通道**（不带 `channel_id` 的下单，比如直接调接口）：先只留启用、支持这种方式、金额在单笔范围内、今天到账加这笔不超过每日限额的通道；在里面取优先级最高的一组；电脑端优先挑能返回二维码的；最后按权重随机。
- **无自动切通道（DEC-027）**：下单必须使用客户显式选中的通道，单通道超时 `adty_epay_setting.channel_timeout_seconds`（默认 5 秒），所选通道报错、超时、超限额或不可用时直接提示客户更换支付方式，不静默自动切换到其他通道（`total_timeout_seconds` 仅作历史配置兼容保留）。
- **连续未付转维护**：订单过期或被用户取消，通道的连续未付数加一；达到通道自己的阈值或全局 `unpaid_threshold`（默认 `0`，`0` 表示关闭全局自动转维护）时转维护并通知超级管理员；任何一笔到账清零。
- **补查**：下单超过 `query_after_seconds`（默认 120 秒）的待支付订单，以及过期后仍在 `expired_query_seconds` 配置宽限期内的订单（默认 `0`，`0` 表示过期后不再自动补查），主节点每分钟去 HTTPS 网关补查。自动和手动补查共用身份核验：响应本地订单号、商户号必须与原单及查询商户精确匹配，网关交易号必须非空，原单已保存网关交易号时还须完全相同；再核对支付方式和金额。身份缺失或不符时不入账，自动补查保留人工核查记录，手动补查记录失败事件并返回错误，不能只凭同金额认定付款。
- **探活**：`probe_enabled` 默认关，间隔 `probe_interval_minutes`（默认 5 分钟）；失败转维护，探活转的维护连续 3 次正常就自动恢复，手动设的不会。
- **有效期**：`adty_topup_setting.epay_order_minutes`，默认 10 分钟。电脑端显示二维码，手机跳转支付。
- **回调**：每个通道独立回调 `/api/user/epay/notify/:channelId`（GET、POST 都收），用这个通道自己的密钥验签；停用或维护中的通道照样接收旧单回调。永久性入账错误必须先持久化人工审核记录，再返回 success；写入失败返回 fail，重投复用同一审核事件。易支付没有取消接口，本地取消后用户仍然付了钱，照样入账。
- **设置**：系统设置 → 计费 → 支付网关 → Epay 页签（`?tab=epay`，上面这些参数和通道列表都在这里）。查看要 支付通道·查看，启停和测试要 支付通道·操作，新增、编辑、更换、撤销、删除只有超级管理员。旧地址 `/payment-channels` 和 `/system-settings/billing/epay` 都会跳到这个页签。列表加载失败时显示错误并可以重试，不再显示成空列表。

**晚到的回调与过期边界（两种都一样，`[R-41] #1`）**：未过期的待支付、已失败或已取消订单，收到验签通过、金额一致的成功回调照样入账；已经入账的直接返回成功，不会重复入账。**已过期订单永久禁止一切非人工自动入账**：无论迟到回调还是后台自动/手动补查，均不再自动入账，而是转入 `adty_payment_orphan_events`（`/recharge-audit` 异常支付队列）供人工核实凭证后处理。历史已标记撤销/关闭的异常单再收到回调，同样进人工审核，不再入账。

**充值对账**（`/recharge-audit`）：订单列表、汇总、对不上的回调（可以补入账或标已处理）、手动补单（必须填凭证和备注，不核对金额）。

**支付商与财务动作（M-04、FIN-F-02）**：筛选和订单动作取自后端注册服务能力，包含 BEpusdt 和 Epay。支持的未入账订单可凭证补单。两个服务均可通过 `POST /api/adty/admin/topup/:trade_no/query` 主动补查；该操作可能入账，必须具备「财务·手动补单」权限及对应 PAT scope。查询核对保存的订单事实并复用统一入账事务，重复请求不重复入账；未确认付款和查询失败分别显示，失败可以重试。缺扩展记录、替换或历史终态等不适用订单不显示补单/查单动作。Epay 仅使用 HTTPS 查单，禁止重定向转发商户密钥；接口和审计不暴露原始支付查询错误。

BEpusdt 使用官方 `POST /api/v1/pay/info`，只信任与冻结付款链接同源的 HTTPS 网关，不跟随重定向，也不向公开查询接口发送商户密钥。只有成功状态且本地订单号、网关单号、链、收款地址、USD 面额和应付 USDT 完全匹配才入账；确认中、过期、取消和失败不算成功。缺少原始网关事实或网关更换时保留人工对账，不猜测到账。查询响应没有原始链上 hash，记录来源为 query，不伪造交易 hash。停用新收款后仍能对原订单补查。后台复用每分钟最多20单、创建至少120秒、最近七天及至少60秒查询间隔的恢复任务；并发回调和补查共用唯一入账流水。

**表和接口**：`payment_orders`、`adty_epay_channels`、`adty_epay_channel_methods`、`adty_payment_orphan_events`。下单 `POST /api/user/bepusdt/pay`、`POST /api/adty/epay/pay`；回调 `POST /api/user/bepusdt/notify`、`GET`/`POST /api/user/epay/notify/:channelId`；通道 `GET /api/adty/admin/epay/channels`、`POST /api/adty/admin/epay/channels/:id/status`、`POST /api/adty/admin/epay/channels/:id/test`（新增、编辑、更换、删除 `POST /api/adty/admin/epay/channels`、`PUT`/`DELETE /api/adty/admin/epay/channels/:id`、`POST /api/adty/admin/epay/channels/:id/replace` 只有超级管理员）；对账 `GET /api/user/admin/finance/recharge-audit`、`GET /api/user/admin/finance/payment-orphans`，补单 `POST /api/adty/admin/topup/:trade_no/complete`；付完跳回 `GET /pay/result/:token`。

**补查边界（`[R-41] #1`）**：易支付与 BEpusdt 的自动补查及手动查询均严格遵守过期不自动入账原则——未过期订单核对支付身份、收款地址与金额后调用统一入账事务；已过期订单（含过期宽限期内查到已付款的订单）不再自动入账，而是写入 `adty_payment_orphan_events` 待管理员凭凭证人工核实处理。易支付自动补查发现支付身份或方式不符、或入账失败时，写入人工审核；BEpusdt 对超过 120 秒且在七天恢复窗口内的待付、失败、过期、取消订单自动执行认证查询，每单至少间隔 60 秒，每轮最多 20 单（更早的订单通过支付商重送或有凭证的手动补单处理）。存在尚未排除的撤销或孤儿事件时，查询和成功回调都不能自动补入账。

**外部退款、撤销和拒付审核**：Root 可审核主站和所有分站订单的支付事件，包括 Root 本人的订单。保存审核结果需二次验证，并记录审核人。可信通知进入待核对事件，管理员填写原订单、支付商凭证、备注、累计实际撤销金额和币种。争议打开不等于已发生退款，可以先以 0 金额记录待核对事实。部分撤销保持待核对，保存审核不扣钱包、不自动触发整单退款。全额撤销以原单实际支付金额和币种为准；历史原单已有对应钱包冲回流水时，可按原单、用户和金额核对结案。缺少所需账务凭证的事件保留待核对。审核快照保存实际扣回额度、本金额度、按既定规则可覆盖的现金及未覆盖差额；差额只表示财务暴露，不创建负钱包或客户债务，也不与其他累计通知重复相加。从未入账的订单可在锁内核实后以「从未入账」结案，仍拦截迟到自动入账。忽略事件须说明它属于其他订单或撤销已取消，并提供凭证；该动作会解除此事件的入账拦截。结案事实不可改写，相同请求重放返回原审核，冲突请求被拒绝。

审核记录保存在 `adty_payment_orphan_reviews`，事件通过 `review_id` 关联最新快照；`POST /api/user/admin/finance/payment-orphans/:id/resolve` 需要「财务·手动补单」权限。事件尚未关联原订单时先等待关联，不能任意指定另一笔订单。

任务 3.2–3.5、4.1–4.4、5.1–5.5。

## 充值售后

客户可通过普通客服或工单协商。主站、分站和 Root 均已关闭站内人工退款的申请、审批与执行接口。历史订单和资金流水保留，可用于核对支付渠道已发生的撤销事件。

## 余额下限（不透支）

- **余额以数据库持久化差额为准**：用户活余额为 `users.quota + users.quota_pending`。预扣、消费、返还差额与调额均在用户行锁内判断并提交后才返回成功，Redis 只保留兼容投影，不能决定可花金额。令牌剩余额度为 `remain_quota + quota_pending`，已用额度为 `used_quota - quota_pending`。首次从旧版切换必须按 [deploy.md 第 10 节](deploy.md#10-升级和回滚) 停写并排空全部节点，不能混跑新旧协议。

**做什么**：余额不够的请求直接拒绝，余额永远不会变成负数。之前审查测出：余额 $10 的用户发一个大请求，结算后余额变成 −$215。

**规则**：

- **请求前**：每个钱包请求都先预扣估算的费用（上游原有的估算：提示词 tokens 加上 max_tokens，请求里设了才算；分站请求已经按「分组倍率 × d × k」算好售价）。预扣是带条件的原子扣减（余额 ≥ 预扣额才扣），并发的请求不能一起通过。余额不够就返回上游原有的额度不足错误（HTTP 403，错误码 `insufficient_user_quota`），请求不发给上游。
  - 上游原来余额高于「信任额度」（`quota_setting.trust_quota_usd`，默认 $10）时跳过预扣，这条旁路对钱包请求已经关掉；设置项还在，但对钱包不再生效。
  - 图片张数、任务重试价、阶梯计费切换分组后的补预扣也一样：余额不够就 403。
- **结算时**：实际费用比预扣多，补扣的部分最多扣到 0；没扣到的差额由平台承担。余额到 0 以后，下一个请求在预扣时就被拒绝，所以每个用户最多少收一次请求的差额。实际费用比预扣少时，多扣的退回，和上游一样。
  - 覆盖所有扣费路径：文本结算、没有计费会话的旧路径、Realtime、违规扣费、Midjourney、异步任务的差额结算。
- **差额怎么记**：写进这次请求消费日志的 `other.admin_info.shortfall_quota`（只在 > 0 时写）。普通用户的日志投影去掉了 `admin_info`，只有管理员在后台日志里看得到。任务差额结算的差额写进任务日志的 `admin_info`。
- **站长收益按实扣算**：分站客户有差额的请求，站长按实际扣到的额度分成（日志额度 − 差额），差额不分给站长，也不从站长收益里扣。「客户付 = 平台收 + 站长赚」按实扣成立。
- **任务失败退回按实扣**：异步任务和 Midjourney 的 `quota` 记实际扣到的额度，后续异步任务失败退回预扣额度时不会退还平台未实收的差额。

**算例**：余额 $10，预扣 $10，实际费用 $225：结算补扣 $215，只扣得到 $0（余额已经是 0），差额 $215 由平台承担，记进 `shortfall_quota`；余额停在 0，下一个请求被拒。

**后台**：没有开关，一直生效。差额在后台「使用日志」的详情里看 `admin_info`。

**调额下限**（2026-11-06 选定）：

- 后台手动调额（`model/adty_quota_adjust.go`）：「减少」不能把活余额减到 0 以下；「覆盖」的目标原始额度必须非负，覆盖后的活余额也不能为负。0 可以。这是 2026-11-06 选定的下限。在同一用户行锁内用数据库 `quota + quota_pending` 检查下限和钱包上限，原始 before/after 仍用于审计；算术溢出直接拒绝。「增加」保留减少已有债务的语义。普通用户资料更新不覆盖 `quota_pending` 和已消费的签到赠金。
- 令牌额度（`remain_quota`）结算时仍按全额扣，照上游原样；它不影响钱包余额。

**相关代码**：`model/billing_operation.go`（`ReserveBillingOperation` → `ApplyBillingSettlement`，在数据库用户行锁内按活余额扣减并记短差）、`model/billing_quota.go`、`service/adty_balance_floor.go`、`service/billing_session.go`。新写的扣费代码要走这条预扣分摊 + 结算的路，不要直接改余额，也不要用不执行余额下限准入的 `model.DecreaseUserQuota`。（`model.ChargeUserQuotaUpTo` 已在 `ISS-R4-0054` 删除，见 conventions.md 约定 C。）

2026-11-01 用户要求（提交 5a6cae6de、cc51f530e），方案里没有这一项。

## 推广返佣

**做什么（按终态消费每小时结算 + 可配置冻结期，默认 7 天）**：用户分享推广链接，被邀请人实际消费其**实付在线充值本金**到达不可逆终态后，推广人按当前生效比例拿一级佣金；每小时整点自动批量结算，按 `ReferralSetting.FreezeDays`（默认 7 天，可配 0–90 天）进入冻结期，到期经整点 `RunReferralSettlementOnce` 释放为可提现余额（设为 0 天时入账即刻可用），扣除未结待抵扣负额后可转余额或外部提现，前端同步展示当小时未结实时预估与冻结中余额。

**规则**：

- **谁有推广链接**：主站用户注册时自动成为推广员（8 位邀请码，直接是已通过）。分站客户不能成为推广员：打开推广页也不会建推广员和邀请码（`service/referral.go` 的 `EnsureAffiliate` 直接拒绝），所以主站用户不会通过分站客户的链接给分站客户计佣。
- **比例（选项 A 实时生效）**：全局 `adty_referral_setting.default_rate`（百分数，10 表示 10%，没有默认值）；单个推广员可以单设（由管理员在推广管理后台直接调整，传空就回到全局）。每小时结算时按**结算当时生效的比例**计算（管理员中途改比例后，下一小时结算起立即按新比例生效）。
- **计佣基数与公式**：仅统计被邀请人在主站到达不可逆已结算终态后消耗的**实付个人在线充值本金**（含 `manual_credit` 补单；严格排除充值赠金、过期赠金、兑换码、佣金转余额、管理员手动调额、团队余额与自邀绑定）。每小时佣金 = 当小时净实付本金消费美元 × 生效比例 ÷ 100（8 位小数），永久计佣。客户站内充值退款已退役；异步任务失败不生成返佣，跨小时模型消费结算冲正或 Root 核实的外部支付商拒付按原单消费分摊比例扣回并写入 `adty_commission_offsets` 自动抵扣后续正收益。
- **绑定**：打开 `/r/<邀请码>` 或任意页面带 `?ref=<邀请码>`，写一个签名 cookie `adty_ref`，有效期 `cookie_ttl_days`（默认 30 天），以最后一次点击为准；注册时绑定，绑定后不能改。拒绝自己邀请自己和互相邀请。部署时必须分别固定 `CRYPTO_SECRET` 和 `SESSION_SECRET`，各至少 32 字符且互不相同；保持所有节点一致并按独立密钥包流程备份，否则生产启动会拒绝或旧凭据会失效。
- **每小时结算、冻结期释放与风控暂扣（`risk_held`）**：主节点每小时整点自动运行统一小时结算引擎。当 `ReferralSetting.FreezeDays > 0`（默认 7 天，可配 0–90 天）时，正常结出的佣金先落库为 `pending` 并记入 `pending_usd` 冻结中余额（`settle_at = now + freeze_days * 86400`），冻结期内发生跨小时冲正/退费仍计入扣回抵扣，到期后由整点 `RunReferralSettlementOnce` 自动释放为 `available` 可用余额；当 `FreezeDays = 0` 时整点入账即刻可用（转入余额与外部提现自动扣减未结待抵扣负额）。若推广员处于风控停止结算状态（`settlement_enabled = false`），每小时仍照常落库状态为 `risk_held`（计入待审挂账，不可提现），管理员核查后可在后台「佣金明细」中执行**释放**（`POST /api/user/admin/referral/commissions/:id/release`）或**作废**（`POST .../void`）。
- **提现**（`/referral` 页的提现抽屉；仅支持 `balance`、`usdt`、`alipay` 三种方式，已移除微信提现，外部提现方式与 USDT 链受 `withdraw_methods` / `withdraw_usdt_networks` 配置控制）：
  - **转入余额（`balance`）**：冻结期满释放为可用后（0 天冻结期时入账即可用）免费、免审、立即到账（主站受 `scale=2` 精度约束实际最低 `$0.01`），额度 = 金额 × QuotaPerUnit（向下取整），写余额流水 `commission_transfer`。
  - **USDT（`usdt`）**：在 `withdraw_methods` 启用 `usdt` 且选定 `withdraw_usdt_networks` 中已启用的链（TRC20、BEP20、Polygon、X Layer）后填地址，按链校验地址；TRC20使用T开头的34位base58格式，其余三网使用0x开头的40位十六进制地址。X Layer接口及存储代码为`XLAYER`，选择器、二次确认、本人记录及后台审核显示X Layer。实到 = 金额 − 所选链的 `usdt_network_fees` 手续费（留空或 0 即免费）；要达到 `min_withdraw_usd`；人工审核，打款时填交易哈希。格式校验不代表已确认链上地址归属，不会自动发起转账。
  - **支付宝（`alipay`）**：在 `withdraw_methods` 启用 `alipay` 后填写支付宝账号和收款人真实姓名，支付宝收款码为选填，免手续费，要达到 `min_withdraw_usd`；汇率 `withdraw_cny_rate` 由管理员实时改，提交时直接查库，和用户看到的不一样就让用户确认新汇率，一样就锁进提现单；人工审核（微信提现已移除）。
  - 防并发多提：条件更新 `可提现 ≥ 金额`，加幂等键。提交后 `cancel_window_minutes`（默认 30 分钟）内待审核的单可以撤回。驳回要填原因，会解冻并发邮件。
- **防刷**：被邀请人注册时的 IP 或设备和推广人 `self_invite_window_days`（默认 30 天）内用过的相同，照样绑定但标成自邀、不计佣；同一个推广员 `batch_register_window_hours`（默认 24 小时）内同一个 IP 的绑定达到 `batch_register_threshold`（默认 3）个，停这个推广员的结算（后续小时佣金进入 `risk_held` 待审）。IP 和 UA 只存哈希。
- **合作伙伴申请/审批已退役**：用户端申请入口与后台审批入口均已下线移除（`POST /api/user/referral/apply` 与 `POST /api/user/admin/referral/affiliates/:user_id/partner` 已物理删除返回 404）；推广员单独比例由管理员在推广管理直接调整。
- **站长停止计佣**：用户成为分站站长后不再参与普通主站推广返佣；老站长推荐新分站走独立的推荐开站供货额返佣链路，按「单站覆写 > 被推荐分站等级阶梯比例 `partner_referral_rate`（0–50%）> 全局默认比例（默认 5% 兜底）」结算（见下一节）。

**算例**：被邀请人当小时实际消费实付充值本金 $100（另消耗赠金 $10 不计入）× 10% = $10 佣金，整点自动批量结算后按 `freeze_days`（默认 7 天，设 0 天时即时可用）进入 `pending` 冻结期，期满由整点 `RunReferralSettlementOnce` 释放为可提现余额，可转余额或申请提现。USDT 提现 $150、手续费 2：实到 148 USDT。支付宝提现 $50、汇率 7.1：锁定 ¥355.00。

**后台**：推广管理（`/admin-referral`）：提供「提现审核」（含关站后分站邀请佣金提现）、「推广员」（调比例、停结算、停提现、恢复邀请返佣、查看佣金明细）、「佣金明细」（支持筛选 `risk_held` 并执行释放/作废）、「后台操作记录」、「设置」五个页签，以及「立即结算」按钮。用户侧：`/referral`（推广页含当小时预估、冻结中与提现）、公开页 `/affiliate`、落地 `/r/$code`。

**默认**：总开关 `adty_referral_setting.enabled` 默认关；`freeze_days`（`ReferralSetting.FreezeDays`）默认 `7`（可配 `0–90` 天）。没有内置值的三项：`default_rate`（没设不能打开总开关）、`min_withdraw_usd`、`withdraw_cny_rate`。

**表和接口**：`referral_*` 12 张表 + `adty_principal_consume_events`、`adty_commission_offsets`、`adty_hourly_settlement_runs`、`adty_user_fingerprints`。新增管理员放行/作废接口 `POST /api/user/admin/referral/commissions/:id/release|void`。

## 分站邀请佣金

**做什么（受理时保障、按终态消费每小时结算）**：分站客户邀请本站客户，成功交付且最终计费后的实际合格个人实付本金消费产生一级佣金。返佣账户、规则和提现跟主站 `referral_*`、站长收益提现分开，冻结期默认 7 天、可配 0–90 天。

> **切换与兼容说明**：实际启用资金保障后持久化切换时点（`invite_funding_started_at_us`），新请求按受理预留机制执行；切换前已成立的历史佣金、`pending_coverage` 和已受理在途请求继续按原契约清账。

**规则**：

- **开启与恢复**：设置一级返佣比例（0–30%）和冻结天数 `observation_days`（默认 7 天，可配 0–90 天）；普通设置移除待覆盖阈值输入。服务端核验「收益经营可用额 + Root 已授权的保证金真实周期可用额」大于零。收益先扣既有冻结、保障预留及跨桶待抵负额，未满24小时的已入账差价可经营；保证金须同时满足原90%周期与10%保留额约束，未授权保证金不计入。
- **新请求受理时预留**：固化邀请双方、归属、资格条件及返佣比例/版本，优先预留收益经营可用额，不足再预留已授权的保证金周期可用额。承诺必须足额保障，重试不得重复占用；不得等未来收益到账后再补新请求的资金缺口。最终只按成功交付且计费完成的真实合格个人实付本金及受理比例结算，余量或失败请求的预留按原来源释放；排除赠金、兑换码、手动调额、佣金转余额及团队余额，既有团队截止和最终交付守卫不变。
- **资金不足暂停**：无法足额保障的新请求不新增返佣承诺，但正常付费模型调用继续按原计费守卫运行。独立记录资金不足暂停，与主动关闭、推广员风控及站点结算暂停区分；补资、预留释放或收益到账后不自动恢复，须站长手动恢复并重新核验。后续调率、关闭或暂停不改已受理请求的原条件性权益。
- **冻结期与风控**：整点按真实合格本金把预留转为相应佣金保障，`observation_days = 0` 时转 `available`，大于零时进入 `covered` 并保存 `available_at`，到期经 `ReleaseAdtySiteInviteCommissions` 释放，转余额/提现仍扣待抵负额。`risk_held` 保留原保障；站长通过 `POST /api/adty/site/referral/commissions/:id/release|void` 放行/作废，放行须核验保障且不得重复冻结，作废按原来源释放。
- **切换与历史待覆盖**：实际启用时持久化切换时点和请求归属，不按整点执行时间或当前开关重新归类。切换前已有佣金、`risk_held`、`pending_coverage` 和已受理在途权益保留原资格、比例、冻结期及资金来源。历史队列仍在差价结算后按收益优先、授权保证金补位、FIFO补盖，旧 `cap = nil` 继续表示无上限，不能当零或使队列停滞；旧有限值也不能抹除已成立权益。新机制不再产生无保障待覆盖欠账。
- **转站内余额**：冻结期满释放为可用后（0 天冻结期时覆盖即用），同事务实扣站长对应冻结款、等额转入分站 `operating` 钱包，并按 1 USD = 500000 给邀请人发放 `principal` 批次（来源标记 `comm-cvt`，不参与次生推广返佣）。
- **现金提现（无 72 小时冷却期）**：冻结期满释放后可转入余额或申请外部打款（由站长决定是否开启支付宝或 USDT）。只提交申请不释放冻结；待审驳回、申请人在撤销时限内取消、审核通过后打款失败，站长保障冻结均继续保留。**营业中分站站长线下打款并上传打款凭证（`TxID` 或凭证图）标记已打款后，即按原冻结来源释放对应冻结回站长收益或保证金钱包**（不设 72 小时异议冷却期）；若推广员反馈未到账，通过客服工单由平台人工核查凭证，核实站长违规未付的由 Root 追责并从保证金处理。站点关闭后，存量分站客户邀请佣金提现由具备主站推广读取、审核与打款权限的主站推广财务席位（含 Root）承接审核与线下代付（`/api/user/admin/referral/closed-site-withdrawals`），代付时实扣原站长对应冻结抵偿平台（不退还站长）。
- **拆开用**：转余额的部分实扣冻结，营业中站长线下打款并上传凭证确认的部分释放冻结，关站后主站代付的部分实扣冻结抵偿平台，各路径按金额分别记账。
- **冲正、拒付与待抵扣**：客户站内充值退款已退役；异步任务失败不生成返佣；跨小时模型消费结算冲正或 Root 核实的外部支付商拒付按原单消费分摊比例扣回并计入 `adty_commission_offsets` 自动抵扣该邀请人的后续正佣金。
- **未设参数**：USDT 提现需要最低额和已启用的链，手续费按链设置，留空或填 0 即免费。支付宝另需人民币汇率。

**后台**：站长中心「推广管理」（`/site-owner/commissions`）展示可用返佣资金、保障预留、模式（`pre_cutover`/`funded` 与切换时间）以及开启/主动关闭/资金不足暂停状态，资金不足时提供补资与手动恢复指引；存量待覆盖保留清账入口。站长仍可筛选/放行/作废 `risk_held` 佣金并审核本站客户提现；客户在推广页（`/referral`）查看本人账务、预估并申请提现/转余额。客户主动充值退款仍退役，不增加自动对外出款。

**表和接口**：`adty_site_invite_commissions`、`adty_site_invite_withdrawals`、`adty_site_invite_withdrawal_items`、`adty_principal_consume_events`、`adty_commission_offsets`。新增站长风控释放/作废接口 `POST /api/adty/site/referral/commissions/:id/release|void`。

## 老站长推荐开新分站与统一每小时结算引擎（`[R-49]`）

**做什么**：仅限活跃分站站长（A）可通过专属不透明推荐码（`partner_code`）与主站招商链接（`/partner?ref=<code>`）推荐新分站（B）开站，永久按 B 分站每小时到达终态的「净平台供货成本」结算推荐返佣（由主站出资，无有效期，直至 A 或 B 任一方正式关站）。比例按优先级生效：**单站覆写 `referrer_rate` > 被推荐分站等级 `adty_site_tiers.partner_referral_rate`（0–50%，可选）> 全局默认 `partner_referral_default_rate`（默认 5%）**；返佣冻结期由 `ResellerSetting.PartnerReferralFreezeDays` 控制（默认 7 天，可配 0–90 天）：冻结期间以 `status=pending` 暂不入收益钱包（退款/冲正优先冲减同对站点的未释放 `pending` 冻结行，由新到旧，不足再从收益钱包扣减或结转至 `adty_commission_offsets`），到期经整点任务 `ReleaseAdtySitePartnerCommissions` 自动释放入 A 的收益钱包（设为 0 天时整点即刻入账）。

**白标、自助申请与防套利风控规则**：

- **主站公开入口 + 分站 404 隔离**：仅主站顶部导航栏与页脚展示「分站合作（`/partner`）」入口；任何分站域名访问 `/partner`、`/partner/*` 或 `/api/adty/partner/*` 一律返回 HTTP 404，前端同步拦截隐藏，绝不向分站 C 端客户暴露分站体系。
- **自助提交账密与单次邮箱 OTP**：访客打开 `/partner`（带 `?ref=<code>` 时静默写入 30 天 HMAC 签名 HttpOnly Cookie `adty_partner_ref`，页面不暴露任何推荐分站信息），查看公开分站等级政策后自助填写未来独立站长账号密码（`owner_username`/`owner_password`，服务端即时采用 Argon2id 哈希存入 `adty_partner_leads.owner_password_hash`，字段 `json:"-"`，列表与接口响应绝不回传哈希）、邮箱、显示名、意向站名/子域名、联系方式与预计规模；主站开启邮箱验证（`EmailVerificationEnabled`）时，须先通过 `POST /api/adty/partner/send-email-code` 获取并校验单次邮箱 OTP（防枚举：已注册或已有待审意向邮箱发送提醒信并返回相同成功响应）；通过 Turnstile 校验提交 `adty_partner_leads` 后直接展示配置的官方招商 Telegram（`partner_contact_telegram`），并向 Root 发送站内通知、邮件与管理员 Telegram 机器人告警。
- **Root 一键审核自动开站、同源风控、直开与 7 天补绑**：Root 在「分站管理 → 开站申请」（`/site-admin/partner-leads`）查看申请单、锁定推荐站及自动标注的跨站防套利信号 `SameSourceRisk` / `SameSourceReasons`（`same_ip` / `same_device` / `same_email` / `same_contact`，比对推荐站长指纹、邮箱与联系方式）。对含自助凭据的申请单，Root 可执行**一键审核自动开站** `POST /api/adty/admin/partner-leads/:id/approve`（`session-only` + `adty.admin.partner_lead_approve` 二次验证，绑定 13 个字段含 `review_note` + `Idempotency-Key` 幂等键）：单事务创建独立纯站长账号（复用已存 Argon2id 哈希）、开通 `active` 分站（支持调整子域名/根域名/等级/供货折扣/推荐比例）、绑定 `referrer_site_id`、可选入账初始保证金（`initial_margin_usd`），并异步发送双语审核通过邮件（不含明文密码；驳回亦发送双语驳回通知邮件）。历史无凭据意向单仍兼容旧「通过并手动开站（预填 `OpenSiteDialog`，走 `POST /api/adty/admin/sites` 与 `adty.admin.site_create` 全参数二次验证不含明文密码）」流程；直接开站亦支持手动填推荐码/选推荐站与自定义比例（0–50%）。新站开通 7 天内允许 Root 在分站详情页执行**一次性补绑**（不溯及既往），随时可调整单站比例、查询推荐返佣流水 `GET /api/adty/admin/sites/:id/partner-earnings`（`role=referrer|referred|all`，PAT `option:read`）、对冻结期内单笔 `pending` 佣金附理由作废 `POST /api/adty/admin/partner-commissions/:id/void`（`session-only` + `adty.admin.pricing_policy` `action=partner_commission_void` 二次验证），或在附理由停发推荐返佣时可选 `void_pending: true` 一并作废该站未释放的冻结返佣（均写审计）。
- **计佣基数、单级不穿透与脱敏**：基数 = B 分站每小时个人消费 + 团队消费 + 站长出资兑换码/USDT 赠金消费对应的净平台供货成本，仅排除主站官方免费赠送的补偿/体验额度（`adjust:*` 与 `expiring_bonus`）。仅一级推荐（不嵌套二级分站，不穿透三级），A 与 B 的分站等级考核 100% 独立。A 在「站长中心 → 推荐开站」（`/site-owner/partner`）仅见脱敏标识（`Site #ID`）、状态、生效比例、开站/停止时间、当小时预估、冻结中金额（`frozen_usd`）与累计已入账收益，绝不泄露 B 的域名、客户、订单或加价倍数。
- **统一每小时整点结算顺序、到期释放与关站结清**：主节点每小时整点按序原子结算并带 `adty_hourly_settlement_runs` 幂等与重启补跑：① 分站经营钱包本金与收益钱包差价聚合入账（入账可用于站内经营，每批差价满 24 小时可提现；实时 API 请求不再逐笔行锁 `adty_site_wallets`，改为追加不可变 `adty_operating_principal_events` 与 `adty_site_earning_events`）→ ② 老站长推荐返佣（按 `PartnerReferralFreezeDays` 落库 `pending` 冻结或即时入账，释放入账流水类型 `site_referral_earning`，同步计入日结单 `partner_referral_earning_usd`）→ ③ 主站推广按消费结（按 `FreezeDays` 落库 `pending` 或即时入账）→ ④ 分站客户邀请按消费结（覆盖后按 `ObservationDays` 进入 `covered` 冻结或即时可用）；随后执行三条返佣的到期自动释放（`ReleaseAdtySiteInviteCommissions`、`RunReferralSettlementOnce`、`ReleaseAdtySitePartnerCommissions`）。进入关站公示期（`closing`）立即停用推荐链接但保留已绑定分站继续计佣；正式关站执行瞬间先调用 `FlushAdtySiteBeforeClose` 立即结清当小时未结全部流水，再写入 `referrer_stopped_at` 停止后续计佣（A 关站不影响 B 正常营业，历史已结及到期释放收益仍可正常提现）。

**表和接口**：`adty_partner_leads`、`adty_site_partner_earnings`（存储于 `referral_commissions` `program_kind=site_partner`）、`adty_operating_principal_events`、`adty_principal_consume_events`、`adty_commission_offsets`、`adty_hourly_settlement_runs`。公开主站：`GET /api/adty/partner/public`、`POST /api/adty/partner/click`、`POST /api/adty/partner/send-email-code`、`POST /api/adty/partner/apply`；站长：`GET /api/adty/site/partner/overview|sites|earnings`；Root：`GET /api/adty/admin/partner-leads`、`POST /api/adty/admin/partner-leads/:id/approve`、`POST /api/adty/admin/partner-leads/:id/reject`、`PUT /api/adty/admin/sites/:id/partner-referral`、`GET /api/adty/admin/sites/:id/partner-earnings`、`POST /api/adty/admin/partner-commissions/:id/void`、`POST /api/adty/admin/hourly-settlement/run`。

## 站长分站

**团队请求的付款归属**：受理请求时持久冻结个人钱包或团队共享账户（含原 `team_id`）。增加预扣、Realtime/直接扣款、最终结算、异步任务和 Midjourney 的调整与退款都沿原付款账户执行；退团、Key 撤销、删除、重绑或团队关闭不把在途款项转到新团队或个人。旧记录只根据原扣款流水恢复归属；零预扣等缺少可靠原账户证据的记录保留待核查错误，不按当前绑定猜测。

免费模型也在上游调用前保存零预扣的付款快照，后续违规费沿原账户扣取；保存快照不扣余额，未启用违规费的零余额免费请求仍可受理。

**团队共享余额**：一个启用账号只能有一个活动团队。已登录的普通账号不能加入，接受邀请一律拒绝。一次性邀请只用于注册独立员工。充值只由负责人记入共享额度。绑定到团队的 Key 调用只扣团队余额，不扣个人余额。主站团队协议价 = 主站当前分组售价 × 主站团队折扣（`0 < discount <= 1`，最多 4 位小数）；分站团队定价基准为供货价，最终价 = `max(供货价, 供货价 × 分站团队倍率)`，分站团队倍率限定为 `1.0x–10.0x`（低于下限配置直接拒绝，不低于供货价）。未绑定团队的 Key 不乘折扣。主站团队及主站建团注册链接由 Root 创建；正常营业的分站站长也可在站长中心（`/site-owner/teams`）为所属分站创建团队及签发/撤销一次性建团注册链接（分站团队倍率须在 `1.0x–10.0x` 之间，`[R-41] #11`）。成员在独立「我的团队」页面（`/my-team`）查看共享额度和折扣，负责人可创建独立员工或发一次性注册链接。页面不能自选站点。负责人退出、注销或关闭团队后余额保留，Key 停用。分站关闭后存续团队迁到主站，旧 Key 停用，余额和成员关系不拆。

**优惠码已删除**：报价、下单、钱包和后台都没有优惠码；站长加赠只有支付方式加赠一种。

**充值额度兑换码**：全平台只有一种兑换码。Root 先设置主站发行额度后，才能发主站用户本金码或指定分站站长保证金充值码（`site_margin`）。站长仅签发本站客户码（`site_customer`；原站长本人消费码已退役移除，历史记录保留只读兼容），按「可用收益优先 + 超出当前等级底线的超额保证金自动补足」自动冻结（记录 `frozen_earnings_usd` 与 `frozen_margin_usd`，不再要求 Root 单独开启保证金发码开关）。兑换成功写订单和流水，不加赠、不计邀请佣金。完整码只在生成时返回一次。未兑换码可以冻结，冻结后不能兑换，取消按原拆单金额精准释放各自钱包。关站后未兑换码由主站承接原受众，不变成主站通用码。

**站长不可更换**：正式站长不能更换。原更换站长接口 `POST /api/adty/admin/sites/:id/owner` 已退役移除（物理删除返回 404），分站详情不再提供更换表单。历史 `adty_site_ownerships` 记录保留，不作为新的转让入口。

已有交接记录仍按原财务归属解释：新请求、异步任务和充值冻结实际接受时的财务站长；后续调整、到账、加赠及退款沿原单归属。旧记录未记归属时仅归首份交接记录的原站长，不按秒级时间推断。当前产品不再产生新的站长交接。站长端不返回经营钱包和充值汇总；后台三钱包记账保留。站长收益钱包、结算和独立提现见「收益、冻结、结算、提现」和「新规范实施状态」。

**做什么**：用户可以开一个分站（白标），用自己的站名和 Logo 拉客户。客户付「供货价 × (1 + 加价比例)」，平台按供货价收，站长赚差价，收益按终态消费每小时整点批量结算，每批净收益从实际入账起满 24 小时可提现。客户是平台的用户，钱由平台收。

**设置总则**：模块 `adty_reseller_setting`，只能在「分站管理 → 设置」（`/site-admin/settings`）或 `PUT /api/adty/admin/reseller/settings` 改（通用的 `PUT /api/option/` 拒绝这个前缀，防止绕过校验）。至少配置一个已启用且含正数供货折扣的分站等级和至少一个根域名后即可启用分站。已退役的全局 `cost_factor`、`min_cost_factor`、`cost_factor_tiers`、`invite_code_enabled`、`max_site_bonus_extra` 与旧版 `trial_grant_*` 预算均不再显示且拒绝写入。

### 开站

按最新总方案，只有 Root 能创建分站：

- **Root 直接开 / 一键审核开站**：`POST /api/adty/admin/sites {owner_username, owner_password, subdomain, ...}`（`session-only` + `adty.admin.site_create` 全参数二次验证不含明文密码 + `Idempotency-Key` 幂等键）直接开成 `active` 并同步创建全新独立纯管理端站长账号（不再从主站已有用户挑选 `user_id`；传 `user_id` 拒绝，旧候选用户查询接口已退役移除返回 404）；对主站 `/partner` 自助提交站长账密的合作申请，Root 可通过 `POST /api/adty/admin/partner-leads/:id/approve`（`session-only` + `adty.admin.partner_lead_approve` 二次验证，绑定 13 个字段含 `review_note` + `Idempotency-Key` 幂等键）单事务创建独立纯站长账号（复用申请时服务端 Argon2id 哈希）、开通 `active` 分站、绑定 `referrer_site_id` 并可选入账初始保证金；未显式指定等级时默认分配最低已启用档位（推荐配置双 0 起始档位，`defaultAdtySiteTierTx`）。普通管理员即使有创建权限也不能调用。
- **旧申请处理**：`POST /api/adty/admin/sites/:id/review` 也仅限 Root，PAT 需要 `option:write`，可以同时设置供货倍率 d。驳回后站点直接关闭，子域名不释放。
- **旧版站内自助开站已关闭**：推广页不再显示开站表单，`POST /api/adty/site/apply` 已退役移除（返回 404），带邀请码也不能绕过；现行对外合作申请统一走主站 `/partner`（提交后仍须 Root 审核才建站）。旧邀请码数据和内部兼容服务仍保留，不再提供普通用户免审开站能力。
- **共同条件**：分站总开关打开；新站长账号 `owner_username` 唯一合法且 `owner_password` 满足密码策略（纯管理账号，不具备自用消费/API 功能）；子域名转小写后符合 DNS 规则（1–63 位、不以连字符开头或结尾）、不在保留名单 `reserved_subdomains`（默认 www、api、admin、pay、mail、news、links、status、docs、app）里、全表唯一（关闭或驳回的站也一直占着）。
- **开站协议（已退役）**：开站不再需要签署开站协议，`/api/adty/legal/site-agreement` 与 `adty_legal_setting.site_agreement*` 写入均已下线。
- 开成 active 时停掉这个人的邀请返佣（见「推广返佣」）。

### 定价：供货倍率 d、零售倍率 k 与团队倍率 t

站长零售定价保留持久化默认倍率，并允许按活动计费分组覆盖；默认与覆盖均为 `1.0x–10.0x`、最多四位小数，未设置的分组继承默认值。旧模型/客户级零售覆盖及 `billing_display_multiplier` 不重新启用。团队定价独立保留团队默认值，并允许按计费分组覆盖；主站团队仍为 `0<t≤1`，分站团队为 `1≤t≤10`，最多四位小数。接口使用持久版本和事务内审计；站长定价历史保留操作人与实际前后值。实际生效涨价（包括删除较低覆盖后回到更高默认价）须先通过邮件配置校验，再于事务提交后通知客户。

分站普通客户的供货和零售倍率按以下顺序计算（`service/adty_site_markup.go`）：

```
供货价 = 分组倍率 × d
售价   = 供货价 × (1 + 加价比例) = 分组倍率 × d × k
```

「分组倍率」是上游按分组算出的基础倍率（主站价 = 基础价 × 分组倍率）。存储字段仍叫 k、按**倍率**保存：**1 表示不加价**，1.2 表示加价 20%；计费时加价比例 = k − 1。默认和分组零售倍率均限定为 `1.0x–10.0x`（低于 `1.0` 或高于 `10.0` 均由服务端直接拒绝 `ErrAdtySiteSingleMultiplierOnly`），不再允许低于供货价出售；历史遗留记录中可能保留旧的 `k < 1` 流水。

- **d（供货折扣）**：由已启用分站等级或单站覆写决定，正数即可，**可以大于 1**。取值：单站覆写 d → 站点所属已启用分站等级的供货折扣（已退役的全局 `cost_factor` / `min_cost_factor` / 月度分档不再参与新配置写入）。管理员用 `PUT /api/adty/admin/sites/:id` 改单站 d。
- **k（站长零售倍率）**：站长在站长中心 → 定价页设置默认值，并可按计费分组设置 `1.0x–10.0x` 的分组覆盖（精确到四位小数）；每组未覆盖时继承默认值。客户级与模型级覆盖不再参与定价。
- **历史记录升级**：数据库升级会先单调回填旧行版本，并将此前未明确启用的分组零售行写入事务审计后退役；重复启动不会把这些历史行重新视为覆盖。旧客户/模型零售行继续保留其原始记录，但不参加当前定价。
- **改价**：默认或分组零售倍率提交后，各节点对新请求立即采用新价；已受理的流式请求和异步任务按原快照结算。升级前已通知的待生效调整按原计划执行，重新保存该项会覆盖旧计划。到期任务在站点锁内重新检查生效时间，提交激活审计并更新价格版本，不重复发送已经发过的涨价通知。仅 `active` 站可改价。保存时核对版本，发生冲突时重新加载再提交。
- **团队协议价**：主站团队最终价 = 主站当前分组售价 × 该组团队覆盖或团队默认折扣（`0 < t <= 1`，最多 4 位小数，无供货价下限）；分站团队最终价 = `max(G×d, G×d×t)`，其中 `t` 为该组覆盖或团队默认供货支付倍率（`1.0x–10.0x`）。分站团队不叠加普通客户零售 `k`；低于供货价的设置直接拒绝。
- **扣费与显示**：计费、模型价格、`/api/user/groups` 和 uptime 使用相同的站点/团队定价解析规则。普通成员默认显示个人 Key 价格，可按需比较团队价格；独立团队员工显示并使用团队 Key 价格。团队 Key 的分组由绑定 Token 决定，而非 `users.group`。接受时冻结实际零售倍率、供货倍率、团队默认/覆盖修订号及最终倍率；任务、结算与退款沿用快照。`stored_markup_k` 继续保存原有收益拆分口径，零售 `k` 另行记录。首次预扣在锁定 Key 后核对报价中的 `payer_kind`、`payer_team_id` 和 `billing_group`，发生变化时整笔回滚，重新发起请求后按新的绑定计价。
- **客户报价**：个人与团队的供货倍率均取数据库中的当前值。同一请求内使用相同的供货倍率。团队报价无效时，普通成员仍能看到个人价，接口通过 `team_price_unavailable` 标示团队价不可用。独立员工始终只使用团队报价。密钥列表、编辑器和团队概览显示对应的有效倍率。
- **分组迁移**：分别比较源分组迁入和目标分组原有个人 Key 的有效售价，包含基础分组倍率和零售覆盖变化。涨价时在事务内校验受影响分站的邮件配置，提交后通知客户。

**算例**（主站基础价 $0.40，分组倍率 1）：

- d = 0.7、k = 1.5：供货价 = $0.40 × 0.7 = $0.28；售价 = $0.28 × 1.5 = **$0.42**；平台收 $0.42 ÷ 1.5 = $0.28；站长赚 $0.14。
- d = 1.1、k = 1.2（d > 1）：供货价 = $0.40 × 1.1 = $0.44；售价 = $0.44 × 1.2 = **$0.528**；平台收 $0.528 ÷ 1.2 = $0.44；站长赚 $0.088。

### 充值赠送和试用额度

- **充值赠送**：仅支持 USDT（全链共用一条 `usdt` 规则，支付宝与微信支付不提供充值赠送），不按金额档位。原逐站授权（`PUT /api/adty/admin/sites/:id/bonus-methods` / `site_method_auth`）已退役移除（返回 404），现行只要主站启用 USDT 支付即可放行，站长在站长中心 → 充值赠送（`/site-owner/bonus`）设本站 USDT 比例（`site_method_bonus`，要重新验证身份）。收益保障、赠金冻结和待履约见「充值和加赠」。旧站点金额档位 `adty_sites.bonus_rates` 不再接受新保存（`SaveAdtySiteBonusRates` 返回 `ErrAdtyAmountTierRetired`）。
- **试用额度与手动加余额（均已退役）**：旧版 `POST /api/adty/site/customers/:id/trial` 与站长手动给客户/团队增加余额接口（`POST /api/adty/site/customers/:id/balance`、`POST /api/adty/site/teams/:id/balance`）均已退役移除（返回 404）；站长给客户加额度统一通过「签发站点兑换码（`site_customer`）」完成（优先从可用收益出资，不足部分由超出等级底线的超额保证金补足）。历史已落库的 `site_trial` 与历史手动调额流水保留只读展示。

### 收益、冻结、结算、提现

- **记账**：确认消费与对应收益钱包入账同事务提交，任一步失败均回滚；按原业务操作键幂等，恢复和日结不会再次加钱。完整请求价格快照存在时，平台供货成本按冻结的分组倍率、供货倍率和实际计费倍率从实扣额度拆出，收益为实扣美元减供货成本；团队折扣和供货价下限均保留原供货成本。旧记录无完整快照时沿原 k 拆分，k 小于 1 可产生负收益。退款按原快照冲回。日汇总记录 usage、refund、bonus、bonus_reversal、trial、skipped；关闭消费日志不影响持久化记账。
- **风控**：注册时可按 IP 或设备标记「疑似自用」（`self_use`）、「疑似主站迁移」（`migration`）以及**跨站防套利重叠**（`partner_overlap` / `AdtySiteRiskPartnerOverlap`：被推荐分站新注册客户在指纹窗口内与推荐分站站长共享 IP/设备，或与推荐分站已有付费客户共享设备哈希，见 `service/adty_site_risk.go`）；开关与标记保留用于后台复核，但启发式标记不自动取消已确认消费价差。客户复核不会重复增加已入账收益；可转换历史启发式 skipped 挂账，不能覆盖财务对原任务明确作出的不计收益决定。
- **结算与日结（分站差价每小时入账，满 24 小时可提现；返佣按冻结期释放）**：实时 API 消费不再逐笔行锁 `adty_site_wallets`，而是追加不可变 `adty_operating_principal_events` 与 `adty_site_earning_events`，由主节点统一每小时整点结算引擎聚合入账至本站经营钱包与收益钱包（分站自身供货差价实际入账满 24 小时可申请站长 USDT 提现，入账即可用于发 `site_customer` 兑换码与收益划转保证金，前端同步展示当小时实时预估；老站长推荐、主站推广与分站客户邀请三条返佣链路则按各自可配置冻结期默认 7 天到期释放，详见「老站长推荐开新分站与统一每小时结算引擎（`[R-49]`）」），不再记推广佣金账户 `referral_*`。每日任务继续对账、处理历史 pending 和补做未投影事件，已入账行只校验、不重复加钱；日结单汇总消费、供货成本、老站长推荐佣金和任务冲正。缺少原始事实的历史任务仍由财务填理由、重新验证后按原任务复核；不能用客户风控复核绕过。bonus / bonus_reversal 只更新报表，赠金原来源冻结和实际支出沿独立流水处理。
- **算例**：供货成本 $100、分站团队倍率 1.2x，实扣 $120 → 平台 $100、站长即时 +$20；倍率为 1.0x 时按供货价 $100 实扣，价差为 0（低于 1.0x 的配置直接拒绝）。异步任务失败退回 $60 时沿原快照冲回供货成本 $50、收益 $10，重复恢复和日结不改变净额。

#### 站长收益提现

- **独立链路**：不走 `/referral` 的推广佣金账户，直接从站点收益钱包提（`service/adty_site_withdraw.go`）。
- **配置**：Root 通过 `PUT /api/adty/admin/site-withdrawals/rules` 设置最低提现额 `min_usd`（正数）、启用链 `networks` 和各链手续费 `usdt_network_fees`。收益提现和保证金清退共用此规则，已启用的链留空或填 0 即免费。
- **方式与保证金底线校验**：现行**仅支持 USDT**（按所选链 TRC20/BEP20/Polygon/X Layer 校验地址），分站自身差价收益每小时结算，各批实际入账满 24 小时可提（处于 `SettleHoldReason` 挂起状态时暂停提现）。金额不低于 `min_usd`，且必须大于所选链的手续费。**活跃分站提现保证金底线**：`status = active` 的分站申请收益提现时，事务内锁收益与保证金钱包并要求 `margin.Balance >= required_balance`（不足时拒绝并提示先补足保证金；`closing`/`closed` 站放行，0 保证金档位自然免卡）。**跨站提现防套利检测**：非重放提现提交成功后异步检查同推荐关系的上下游站点（推荐站或被推荐站）是否使用过相同站长提现/退保证金收款账号，命中时自动向 `adty_anomaly_dispositions` 写入 `partner_payout_overlap` 异常告警供 Root 复核。站长支付宝提现已退役，`POST /api/adty/site/withdrawals/qr` 在 `purpose=""` 或 `"withdrawal_qr"` 时返回 `410 Gone`（仅放行 `purpose="payment_proof"` 上传推广员打款凭证），历史支付宝提现单仅保留只读与收尾兼容。
- **实付**：新申请每 1 USD 净额支付 1 USDT，净额为申请金额减所选链手续费；已提交订单按原单快照打款。
- **资金**：申请时先冻结 earnings 钱包的 `hold`（不立即扣减 `balance`），写流水 `earning_withdraw_freeze`，标记 `paid` 时才正式扣减 `balance` 与 `hold`；幂等键重复提交返回原单。
- **状态机**：`pending` →（Root 标记打款中）`paying`（可经 `POST /api/adty/admin/site-withdrawals/:id/recall` 撤回至 `pending`）→（Root 记录打款）`paid`；`pending` 可由站长 `POST /api/adty/site/withdrawals/:id/cancel` 撤销，或由 Root `reject` 驳回，两条都把金额从 `hold` 释放回可用 earnings（`earning_withdraw_release`）。USDT 标记 `paid` 必须填交易哈希（`service/adty_site_withdraw.go`）。
- **算例**：申请 $150、所选链收费 2 USDT：实付 148 USDT。
- **接口**：站长 `GET /api/adty/site/withdrawals`、`GET /api/adty/site/withdrawals/rules`、`POST /api/adty/site/withdrawals`、`POST /api/adty/site/withdrawals/:id/cancel`；Root `GET /api/adty/admin/site-withdrawals`（全部站点，可按 `status` 筛选，带站点子域名）、`POST /api/adty/admin/site-withdrawals/:id/paying|recall|reject|paid`。界面：分站后台「提现」分区（只有 Root 看得到），按状态筛选，标记打款中、撤回至待处理、记录打款（USDT 必须填交易哈希）、驳回（必须填理由）；站长在「收益提现」页（`/site-owner/withdrawals`）看到的状态改成文字。

### 站长中心

**站长自用功能已全面退役（返回 404）**：站长账号为纯管理端账号，不再具备自用消费或 API 能力。原站长自用在线充值（`owner_self_use_topup`）、站长自用 API Key、可用收益转本人自用余额以及站长本人消费兑换码均已退役移除（返回 404，涉及 `/api/adty/site/wallets/self-use`、`/api/adty/site/wallets/earning-to-personal`、`/api/adty/site/self-use/keys|transfers|usage` 等写入口）。历史已产生的自用订单、流水与日结单列项仅保留只读兼容展示。

站长中心（`/site-owner/<分区>`，侧边栏只对站长显示；原合并「收益」页已拆分为独立菜单）：概览（`/site-owner/overview`，展示待结算/可提现/已提现与保证金钱包余额 `79bf8ba2`、近 30 天与趋势，以及当前等级与双条件升级进度卡 `SiteTierProgressCard` / `GET /api/adty/site/tier-progress`；继续保持 `GetAdtyOwnerStats` 不返回 `topup_usd`、`GetAdtyOwnerWallets` 隐藏 `operating` 钱包）；客户（`/site-owner/customers`，列表、精确查找、详情：请求记录、充值、密钥、举报；不再提供按客户单独定价）；团队（`/site-owner/teams`）；订单管理（`/site-owner/orders`）；定价（`/site-owner/pricing`，默认零售倍率、按分组覆盖与继承预览、修订历史）；充值赠送（`/site-owner/bonus`）；推广管理（`/site-owner/commissions`）；推荐开站（`/site-owner/partner`）；收益明细（`/site-owner/earnings`，含 CSV 导出，邮箱一律打码）；收益提现（`/site-owner/withdrawals`，USDT 提现）；日结单（`/site-owner/settlements`）；站长钱包（`/site-owner/wallets`，收益钱包、保证金钱包、保证金充值码核销、收益转保证金、在线充值保证金与钱包流水）；兑换码（`/site-owner/vouchers`，仅签发 `site_customer` 兑换码；仅 Root 签发的 `site_margin` 称为「保证金充值码」）；公告（`/site-owner/notices`）；员工账号（`/site-owner/staff`）；工单管理（`/site-owner/tickets`）；基本身份验证（`/site-owner/auth`，独立配置本站密码登录、注册开关、邮箱验证、域名与别名限制及白名单，存于 `adty_sites.auth_config`，接口 `GET`/`PUT /api/adty/site/auth-config`，默认关闭邮箱验证且须先配置本站 SMTP/Resend 后才可开启，与主站全局配置完全隔离）；邮件配置（`/site-owner/mail`，仅支持自定义 SMTP 与自有 Resend API，未配置前本站业务发信直接报错）；站点设置（`/site-owner/settings`，品牌和 Logo、自定义域名、独立多语言条款、SEO 开关）；站长操作手册（`/site-owner/manual`）；历史站点账号（`/site-owner/history`，有归档站点时显示）。

改默认或分组零售倍率、改充值赠送、签发/冻结/作废兑换码、USDT 提现、修改基本身份验证（`auth.config`）、修改邮件配置、删自定义域名（及清理历史发件域名），都要重新验证身份（二次验证支持 2FA/TOTP、邮箱验证码或密码；Passkey / WebAuthn 前后端及 `go-webauthn` 已彻底移除；验证一次只能用一次，绑定具体操作和对象）。

品牌图片：Logo 和独立 Favicon 均接受 PNG、JPEG、WebP，不超过 200 KB，存在 `/data/uploads/site-assets`；新上传拒绝 SVG。站长可保存站名、最多 80 字符的网站标题、公告、客服联系方式、钱包公告、兑换码购买链接与可选外部文档链接 `docs_url`（按纯文本显示；外链仅接受 `https://` 且禁止指向平台或主站域）；分站仅替换站名、标题、Logo 与 Favicon，不覆盖平台配色或主题色（历史 `theme_color` / `tagline` 字段已退役并由服务端剥离）。标题留空沿用站名；Favicon 留空回退 Logo，再回退平台图标；`docs_url` 留空时分站使用本站同域 `/docs/` 白标文档（支持源站 `ADTY_DOCS_DIR` 宿主机热覆盖与 `docs-site/` 随镜像内置 `/app/docs` 的 VitePress 产物，兼容海外源站与大陆边缘缓存，`ADTY_DOCS_DIR=off` 回退内置 React 文档页），填写 `docs_url` 后分站 `/api/status` 的 `docs_link`、界面文档入口及 `/docs` 访问均覆盖跳转至站长外链（且不泄露主站文档地址）。保存按当前站长归属更新，公开配置按 Host 隔离。

### 站长能看到客户的哪些信息

全局默认在 `adty_reseller_setting.visibility`，单站覆盖存在 `adty_sites.visibility`。在分站管理的站点明细里，有「分站·调整」权限的管理员可逐项选择继承全局或覆盖，并填写调整原因；保存时通过 `PUT /api/adty/admin/sites/:id` 只提交变化项。继承会移除对应的单站覆盖，不改全局设置。保存失败、后台重新取数或关闭明细时，尚未保存的草稿受到保护：

| 键 | 默认 | 打开时站长看到 |
|---|---|---|
| `customer_email` | masked | masked：`a***@域名`；full：完整邮箱 |
| `customer_balance` | on | 客户余额 |
| `customer_topups` | on | 本站订单的面额、加赠、到账额度、支付方式、状态、时间 |
| `customer_usage` | on | 累计用量 |
| `request_logs` | on | 请求时间、模型、令牌名、扣费（客户价）、token 数、耗时、是否流式（走客户自己看到的日志投影） |
| `customer_tokens` | on | 密钥名称、状态、最后使用时间 |

永远看不到：IP、设备、手机号、风控的判断依据（只给类别）、渠道、倍率、密钥本身、请求和回复内容、其他分站和主站的数据。精确查找（`GET /api/adty/site/customers/lookup?q=`）必须是完整的用户名或邮箱，每次查找都写入操作审计。

### 自定义域名和 Turnstile

- 要先打开 `custom_domain_enabled`（默认关），并填好 `cloudflare_apiToken`（密钥）、`cloudflare_zone_id`、`cname_target`，否则打不开。另有 `cloudflare_account_id`、`fallback_origin`（回源主机名）、`turnstile_widgets`（每个 widget 的 `id`、`site_key`）和 `turnstile_widget_secret`（widget id → secret，密钥）。`DefaultResellerSetting()`（`setting/adty_setting/reseller.go`）内置私有仓真实默认基础设施域名（根域名 `adtyai-fz.top`、CNAME 目标 `edge.adtyaicf.top`、回源主机名 `origin.adtyaicf.top`、大陆加速目标 `cn.adtyaicf.top` 与 ACME 别名后缀 `acme.adtyaicf.top`，主站默认 `www.adtyai.com` 与 `api.adtyai.com`），同时由双仓 `IsReservedOrPlaceholderDomain()` 硬拦截 `.invalid` / `.example` / `.test` / `.localhost` 等 RFC 2606 保留占位后缀；Cloudflare Zone/Account ID、各类密钥与开关默认均为空或关闭。
- Cloudflare Token 和 widget secret 在 options 中以 AES-256-GCM 加密；只有部署固定的 `CRYPTO_SECRET` 能解密，数据库备份不包含该 key。历史明文首次读取时在行锁内升级，重复加载保持密文不变。错误 key 或损坏密文会清空本节点此域的运行密钥并记录不含秘密的错误，其余安全设置仍可加载。Root 可替换/清空密钥；空串保存保持旧值，任何角色均不能从接口读到原值或密文。
- **阿里云解析按用途分流（`[R-39]`）**：平台自动化开启后，平台默认网站域名（`role=site`）处于 `pending` 时只写入 `default -> edge.adtyaicf.top` 并清理旧托管 `internal` 记录，通过激活探针成为 `active` 后，下一轮同步才按配置添加 `internal -> cn.adtyaicf.top`；平台默认 API 域名（`role=base_url`）仅写入 `default -> edge.adtyaicf.top`，不走大陆边缘节点；同步时自动清理历史 `oversea` 与多余托管 CNAME，验证 TXT 保持 `default` 线路（见 `service/adty_site_domain_manage.go`、`service/adty_site_domain_reconcile.go`）。
- **中国大陆首页边缘加速与进程内 ACME**：
  - 主站加速域名必须与 `ServerAddress` 的网站主机名一致，换域前先停主站加速。历史冲突域名从清单撤下，不作为分站路由。HTTP 200 或 503 的 `success:false` 错误体带有清单字段时，Edge 撤除旧 TLS；纯错误体仅在本地环境已确认且切换完成时保留原路由等待重试。
  - 正式 `production`、测试 `staging` 按 `(cert_name, environment)` 分别保存最近完整材料，切换不会覆盖备用环境。签发、重试、域名状态及清单只使用当前环境；域名表中不带环境的证书列仅作缓存，查询从当前环境证书投影。删除或撤销域名归属会清理全部环境。清单新增 `certificate_environment` 并纳入版本摘要；Edge 跨环境切换先撤旧证书，目标缺材料时仅使用通过防环校验的 Cloudflare 透传，否则拒绝握手。跨环境失败不能恢复旧环境 TLS，安全配置亦无法加载时停止 Nginx；同环境保留原回滚。升级时固定证书环境，先更新全部 API 并逐台核对完整清单，再逐台更新 Edge。新 Edge 会拒绝无环境字段的旧清单；切回时在源站选择原环境并等待完整清单和握手校验，不手工恢复运行目录。
  - 支持自建香港轻量 VPS 边缘节点（唯一边缘仓库为 `adtyai1995/adtyai-edge`，生产统一锁定不可变容器镜像 `ghcr.io/adtyai1995/adtyai-edge:sha-<7位>`，严禁 `:latest`；容器启用 `read_only: true` + 目录分离——内置只读资产存于 `/etc/nginx/adty-edge-ro`、运行时同步目录独立挂载 `tmpfs /run/adty-edge`、`/var/cache/nginx` 使用非持久磁盘卷而非 `tmpfs`，无 `certbot`、无持久化数据卷，更换机器数分钟即上线；`deploy/adty/edge/` 仅保留部署指引与 `sysctl-bbr.conf`，环境变量模板以 `adtyai-edge` 仓库 `.env.example` 为唯一真相源；Nginx `stream` SNI 代理 + 静态资源缓存 + 每分钟拉取配置并 `nginx -t` 回滚，部署步骤见 `docs/adty/deploy.md` 第 12 节）。仅加速网站域名（主站可选网站域名如 `www.adtyai.com` 与分站 `role=site`），未知 Host 与 API 域名（主站 `api.adtyai.com` 与分站 `role=base_url`）由边缘拒绝并继续走 Cloudflare。
  - 源站主节点进程内通过 ACME DNS-01（`*.acme.adtyaicf.top` 别名委托，复用 Cloudflare API Token 且需补充 `Zone:DNS:Edit` 权限）自动签发与续期平台泛域名证书（`*.adtyai-fz.top`）、可选主站网站域名证书（开启 `edge_main_site_enabled` 并填写 `edge_main_site_host` 如 `www.adtyai.com`，别名 `main.acme.adtyaicf.top`，支持可选 `edge_main_site_origin_sni` 覆盖回源 TLS SNI）及配置了委托的站长自定义网站域名证书；私钥用 `CRYPTO_SECRET` 经 `SealAdtyPurposeSecret` AES-GCM 加密存库（表：`adty_edge_certs` 及 `adty_site_domains` 的 `edge_acme_alias` / `edge_cert_status` / `edge_cert_error` / `edge_cert_not_after` 四列；ACME 账户与低频容灾控制面 `edge_state.probe` / `edge_state.dns_sync` 存放在 `options` 表的 `adty_store.edge_acme_account.*` 与 `adty_store.edge_state.*` 低频 JSON 键中不增新表，高频 `last_manifest_pull` 迁 Redis 或 60s 节流，见 `model/adty_edge_cert.go`、`service/adty_edge_cert.go`、`service/adty_cloudflare_dns.go`）。
  - 站长端（`[R-48]` 精简）：仅当 Root 开启 `edge_mainland_enabled` 时，`GET /api/adty/site/self` 才下发 `domain_mainland_target` 与 `edge_acme_alias_suffix`；自定义网站域名卡片内以**默认折叠**的「中国大陆首页加速（可选）」面板展示两步指引——第 1 步在默认线路添加 `_acme-challenge.<host> CNAME <edge_acme_alias>.<suffix>`（在 `pending` 与 `active` 状态均可提前展开并点击「立即检测证书」并行预签边缘证书，但未 `active` 前不进入边缘清单；未配置时仅静默显示「未配置」，不报红字错误），仅当**域名已 `active` 且 `edge_cert_status == ready`** 后才揭示第 2 步大陆线路 `CNAME` 指向 `domain_mainland_target`。
  - 运维接口：边缘拉取清单 `GET /api/adty/internal/edge/manifest`（`X-Adty-Edge-Token` 校验 `ADTY_EDGE_TOKEN`、拒绝携带 `CF-Ray` 经 Cloudflare 回源的请求、ETag/304，并按节点 IP 独立记录最近拉取时间，见 `controller/adty_edge.go`、`service/adty_edge_manifest.go`）；Root 专属接口 `/api/adty/admin/reseller/edge/{status,failover,sync-dns,probe,cert/retry}`，支持多节点 `edge_node_ips`（兼容单 IP `edge_node_ip`）自动对账大陆加速目标 `cn.adtyaicf.top` 多条灰云 A 记录（TTL 60s）与一键切 Cloudflare 橙云 `CNAME` 代理（指向 `fallback_origin` 即 `origin.adtyaicf.top` 或缺省 `cname_target` 即 `edge.adtyaicf.top`，`proxied=true`；采用安全切换防中间解析空白并先改 CF 再落库防脑裂；**缺失合法回源目标时拒绝切换、保持现态并触发高优告警，绝不退化生成指向已宕机香港节点 IP 的橙云 A 记录**）。主节点每分钟并发 HTTPS SNI 健康探测全部节点，开启 `edge_auto_failover` 后单节点连续 3 次失败自动摘除、全部节点故障时自动切 Cloudflare 橙云 `CNAME` 兜底（不覆盖管理员手动回切锁定）；**节点连续 2 次探活成功后恢复加回，Cloudflare 兜底自动切回也须等待健康节点恢复，且继续遵守管理员手动回切锁定**。连续稳定健康 5–10 分钟、15 分钟切换冷却窗及 Redis 故障只读降级属于上线后演进项，当前未实现，不能据此安排验收或依赖其防抖行为（见 `service/adty_edge_dns.go`、`service/adty_edge_probe.go`）。
- **两种 role 与强制成对绑定（`[R-37] #3`）**：每个自定义域名带 `role`，每站每种 role **最多绑定 1 个自定义域名**（即至多 1 个网站域名 `role=site` + 1 个 API 域名 `role=base_url`；超出同 role 槽位上限拒绝 `ErrAdtyCustomDomainRoleLimit`）。前端通过 `POST /api/adty/site/domains/pair {site_hostname, api_hostname}` 在同一事务内**强制成对同时绑定**网站域名与 API 域名（两者均必填且不可相同，见 `controller/adty_reseller.go`、`service/adty_cloudflare_saas.go`、`model/adty_site_domain.go`）；单域名接口 `POST /api/adty/site/domains {hostname, role}` 保留后端兼容并同样执行每 role 最多 1 个的槽位上限：
  - `role=site`（默认）承接网站、登录、充值、支付返回和账户接口。模型调用在转发与预扣前返回 403。
  - `role=base_url`：API 地址，承接全部模型中转（`/v1`、`/v1beta`、`/mj`）以及本站客户端页面与探活/元信息接口（`/api/status`、`/api/ready`、`/api/uptime/status`、`/api/ratio_config`、`/api/pricing`、`/api/adty/groups/display`、`/api/adty/site`），同时禁止平台管理接口（返回 403）且不参与搜索引擎收录；关站后全部路径返回 403。
- **流程（`[R-48]` 方案 1 极简 CNAME 优先）**：站长在站点设置里成对填写网站子域名与 API 子域名（不能是根域名，两者不能相同，不能在我们的根域名、主站域名、CNAME 目标、回源主机名下）→ 常规新绑定与同站重绑进入 `pending` 后**只需添加 2 条默认线路 `CNAME` 指向 `cname_target`（无需 TXT）**；仅当认领历史上曾被其他分站绑定过的域名时，为防悬空 CNAME 跨站劫持才强制要求额外添加 1 条归属 TXT（`_cf-custom-hostname.<host>`）→ 后台对 CNAME 未生效域名按指数退避（30 秒起至 1 小时封顶）自动重试，进入 Cloudflare SSL 签发阶段采用自适应快速轮询（初始化阶段约每 15 秒、签发验证阶段约每 30 秒、稳态已生效后每 5 分钟，`1cd9b654`），站长也可随时点击**「立即检测 DNS」**（或网站域名边缘加速区的**「立即检测证书」**，统一调用 `POST /api/adty/site/domains/:id/check`，同一域名的检测使用租约避免重复执行）即时触发核验并刷新状态 → 归属核验通过后，后端调 Cloudflare 建自定义主机名（`ssl.method = "http"`，Cloudflare 靠 CNAME + HTTP 自动完成所有权与 DV 证书签发，不再向站长透出可选的 Cloudflare `ownership_verification` TXT），主机名和证书均为 `active` 且 HTTPS 探活通过即启用；72 小时还不通标失败，站长删除或重新提交即可重试。
- **Turnstile**：域名启用后，按 `turnstile_widgets` 的顺序登记进第一个还有空位的 widget（每个 widget 最多 10 个域名）；名额满了域名照常能用，之后每 5 分钟重试登记。`/api/status` 按当前站点返回对应的 site key，校验时用对应的 secret，并核对 Cloudflare 返回的主机名。
- `/api/status` 的 `server_address` 优先使用本站已激活的 `role=base_url` 域名，否则使用 `api-s<site_id>.<root_domain>`。原有主机名发生冲突时以站长后台返回的地址为准。同站 Key 换入口后继续按原个人或团队账户计费（原站长自用 Key 已退役移除）。
- 分站首份 HTML 根据请求主机名提供站名、标题与图标。未配置 Logo 时使用站名。外部客服使用本站联系方式，缺省时通过支持中心（`/support`）联系本站。
- 切换前在现有版本先绑定独立 API 自定义域名并验证 DNS、TLS、模型列表、流式调用及在途任务查询，再向客户公布 Base URL 和切换日期。使用新默认域名的部署可先将专用主机引流到新版节点，迁移完成后升级网站入口。CDN 保留原始 Host，仅缓存静态资源，账户、支付及模型调用绕过共享缓存，流式接口支持 SSE/WebSocket。
- 表：`adty_site_domains`（`role` 列）。接口：`GET /api/adty/site/domains`、`POST /api/adty/site/domains/pair`（推荐成对绑定）、`POST /api/adty/site/domains`（兼容单槽位接口，受每 role 上限 1 约束）、`POST /api/adty/site/domains/:id/check`（站长立即检测待验证自定义域名 DNS）、`DELETE /api/adty/site/domains/:id`（要重新验证）。
- 2026-11-01 还没用真实的 Cloudflare 账号测过，代码按官方 API 文档写，上线前按任务 11.0 实测。

### 分站发件配置

分站注册、已注册提醒、密码找回、绑定及换绑邮箱、重要操作、账号注销和账号安全变更邮件，均展示本站名称；图片选用本站上传的 PNG、JPEG 或 WebP Logo。未设置可用 Logo 时只展示站名。找回密码链接优先使用已激活的 `role=site` 网站域名，缺省时使用本站默认网站。团队成员使用本人账号的邮箱，团队建队邀请沿用一次性链接。

- **现行发件方式（`[R-41] #8`）**：站长在「站长中心 → 邮件配置」（`/site-owner/mail`）配置本站发件设置（`GET`/`PUT /api/adty/site/mail-config`，测试发送 `POST /api/adty/site/mail-config/test`），仅支持分站自有 **Resend API Key**（配置发件地址与发件人名称）或 **自定义 SMTP**（服务器、端口、账号、密钥、发件地址与 SSL/STARTTLS 选项）；原「使用平台默认发件」模式已退役，分站客户验证码与找回密码等邮件不再回退平台默认发件（关站迁移通知与平台发往站长的系统邮件仍由平台发件通道发送）。密钥仅加密存储、不回显明文。
- **托管 Resend 发件域名已退役**：原平台托管的 Resend 发件域名配置（`sender_domain_enabled` / `POST /api/adty/site/sender-domain`）及对应接口已退役移除（返回 404）；营销发送任务已删除。历史遗留记录仅作只读留档，不再提供新建或托管发件域名能力。

### 关站和暂停

- **Root 关站**：站点明细里的「关站」（`PUT /api/adty/admin/sites/:id/status`，`status=closed`）仅 Root 可执行，普通管理员获授「分站·调整」也不能安排或立即关站。客户固定由主站继承，可以立即执行。站点先变成关站中，`close_notice_days`（默认 7）天后由主节点执行。前端同步隐藏普通管理员入口；弹窗打开或请求排队后 Root 身份失效，也不发送关站请求。
- **执行时与尾账闭环**：自动关站前先校验是否存在未核销孤儿支付或未核清资金异常（存在时阻断自动关站并告警）；放行后先调用 `FlushAdtySiteBeforeClose` 冲刷当小时未结流水，再在单事务内原子将普通客户（含本金/赠金批次、余额、历史订单与工单）与存续团队（折扣归一为 `1.0x`）迁入主站，客户改按主站价计费，未兑 `site_customer` 码由主站继承（仅原分站迁入客户可兑），未兑 `site_margin` 码自动作废释放，分站员工独立禁用不迁入主站；事务提交后跨节点清缓存并调用 `FlushAdtySiteAfterClose` 立即冲刷结清关站尾账与未填平负额（依次抵可用收益、实扣未冻结保证金或落高优异常）；关站不倒扣合法已结正收益，站长转由主站登录进入永久 5 项白名单归档态（只读历史账单、账户安全、USDT 提现剩余可用收益、全冻结与负额归零后一次性全额清退保证金、解绑自定义域名；全清零且解绑后可自助注销），关站后未完结分站推广提现由主站推广财务代付并实扣原站长对应冻结；已激活平台/自定义网站域名切为跳转主站，API 域名停用并异步清理。
- **迁移凭证**：客户归属变更与原分站全部个人/团队模型 API Key 软删除在同一事务内提交，同时递增受影响客户与禁用员工的 `auth_version` 并同事务调用 `DeleteUserAccessTokensWithTx` 删除旧 PAT（双重吊销），事务提交后跨节点清缓存（重放不撤销迁入后新签发凭据）；历史 Key 行、额度和消费日志保留，客户登录主站后重新创建 Key 与 PAT。
- **关站闭环保障**：前置异常阻断、当小时尾账冲刷、负额核销、存量推广提现主站代付及归档保证金全额清退共同构成端到端关站资金闭环（见 `service/adty_site_close.go` 与 `service/adty_hourly_settlement_step1.go`）。
- 关站中：客户照常使用，不能注册新用户，站长不能改价。
- **暂停已退役**：暂停/恢复写入口及原一次性修复接口 `POST /api/adty/admin/sites/:id/paused-repair` 均已退役移除（物理删除返回 404）。历史遗留 `status=paused` 行运行时按 `active` 处理：客户照常使用、收益照常结算、站长可改价和提现，Root 如需关站统一走 `PUT /api/adty/admin/sites/:id/status`（`status=closed`）（`service/adty_site_close.go`、`service/adty_site_query.go`、`service/adty_site_settlement_task.go`）。
- 站长申请关站有接口 `POST /api/adty/site/close`，只记下申请时间，站点状态不变。

### 按域名识别站点、注册和登录

- 每个请求按实际 Host 头识别主站、已启用自定义域名或「子域名.根域名」；未知 Host 的页面和 API 都返回 404，不受旧 `unknown_host_mode` 配置影响。关闭分站的 API 返回 403，页面继续跳到客户的新归属。分站总开关关闭时，所有非主站 Host 都返回 404。
- 在分站注册的用户归这个站（`users.site_id`），以后不能改；分站客户不走推广绑定。
- `site_login_only`（默认开）：分站客户只能在自己的分站登录，主站用户只能在主站登录；不符时的提示和密码错一样，不暴露账号存在。API Key 独立按所属站点绑定实际 Host：主站 Key 只用于主站，分站 Key 只用于所属站的有效域名，跨站返回 403，未知 Host 返回 404；只读用量、日志和模型接口也执行，不能用 `X-Forwarded-Host` 绕过。
- 分站的 `/api/status` 返回分站的站名、Logo、`site_title`、独立 `favicon`、地址和 Turnstile site key（不再返回 `theme_color` 覆盖），并把历史第三方登录字段（GitHub、Discord、LinuxDO、Telegram、微信、OIDC 等）清成关闭、关掉 Passkey。前端统一应用分站标题与图标，界面配色沿用平台官方明暗（Light/Dark）主题。
- 邮件链接、站名、支付跳回地址只从站点表取，不读请求的 Host 头。找回密码按用户所属站点生成链接。
- **支付跳回**：易支付付完回到主站的 `/pay/result/<订单号>.<签名>`，签名对就 302 到订单所属站点的钱包，不对就去主站钱包。
- **SEO**：分站首页默认 noindex，站长可以在站点设置里打开收录（`adty_sites.seo_index`），打开后 canonical 指向分站自己的地址；分站的 `/robots.txt` 没开收录时整站 Disallow。

### 主站的分站管理

分站管理（`/site-admin/<分区>`），权限按「分站」的 read、create、review、adjust、delete、settings_read、settings 细分：

- 站点列表和明细（状态、站长、域名、供货倍率、客户），通过或驳回旧申请，改供货倍率，关站，一键下线公告（`DELETE /api/adty/admin/sites/:id/notice`，只清空公告，写审计）。
- 设置：`adty_reseller_setting` 的全部填写项（Cloudflare Token 只写不读；没填时显示「未配置」，依赖它的开关打不开；内含 Root 专属「中国大陆首页加速」配置、边缘节点状态卡片、一键回切 Cloudflare、DNS 同步、HTTPS 探活与证书重试），用量卡片（每个 Turnstile widget 已登记的域名数 / 10，第一个 widget 含主站域名和根域名，剩余少于 5 个时提醒；原托管 Resend 发件域名已退役）。
- 邀请码开站已退役；后台邀请码接口已删除，`adty_site_invite_codes` 历史行保留只读。
- 分站等级：在「设置」页的「分站等级」分区配置等级（最低客户累计净充值本金门槛、供货折扣、保证金要求及可选等级推荐返佣比例 `partner_referral_rate` 0–50%、无有效期；双 0 档位为开站默认起始档位），在分站详情里把站点固定到某个已启用等级或交回自动考核（`PUT /api/adty/admin/sites/:id/tier`），并可针对私下大额转账手动调整该分站等级考核累计充值总额（`GET/POST /api/adty/admin/sites/:id/tier-principal`，绝不改钱包余额，自动模式下立即重算等级）；在分站详情资金区同时支持 Root 补缴保证金（`POST /api/adty/admin/sites/:id/margin`）与带理由扣减保证金（`POST /api/adty/admin/sites/:id/margin/debit`）。
- 提现：在「提现」分区审核站长收益提现（「打款中」状态可由 Root 撤回为「待审核」），列表由 `GET /api/adty/admin/site-withdrawals` 提供。
- 兑换码：在「兑换码」分区管理主站发行额度、签发主站用户码、冻结或取消任何兑换码；站长发码自动按「可用收益优先 + 超额保证金自动补足」冻结，不再需要单独授权开关。
- 每个写操作都写审计（`adty_site_audits`）。

### 当前实现与边界

- 推广中心已移除旧版站内申请开站表单；公开分站合作入口（`/partner`）仅提交意向与站长账密，分站管理的直接创建表单、合作申请一键审核开站与旧申请审批动作仅 Root 可见，提交前再次检查当前角色，后端独立强制 Root 权限。
- 当前正式运行与验收基线为 **PostgreSQL 18.x** 与 **简体中文 / 英文双语**。
- 直接开站已与佣金转余额统一为先锁推广员、再锁用户的顺序；开站失败回滚站长标记和新账户；并发推广页创建记录仍补齐站长标记，重开保留首次时间且阻止并行恢复返佣清零（现行后端已移除 MySQL/ClickHouse 驱动与生产 SQLite 分支，正式运行统一使用 PostgreSQL 18.x）。
- 团队、站内通知、员工权限、三钱包与收益提现均已落地实现（详见本文件各对应章节）；上线前仍须在真实生产环境完成外部 DNS、Cloudflare、SSL 及支付供应商联调验证。
- 关站前客户通知、涨价前客户通知、改 d 后站长通知已接入站点系统邮件；营销发送任务已删除。发送结果及失败可重试状态按邮件任务记录。
- 旧版每月业绩档位任务已退役，分站等级由「客户累计净有效充值本金 + 保证金余额」双条件自动升降级（定时 + 关键资金事件 `RefreshAdtySiteAutoTier` 实时重评）或 Root 手动钉住模式统一驱动。
- 总览、风控复核和举报、经营数据均已接入实际接口；站点列表显示本月充值、营业额和收益，排序由后端执行。
- 站点明细提供自定义域名停用/删除操作。域名生命周期使用数据库锁，并在恢复外部创建操作时核验站点、域名和 generation 所有权。
- 站长可以申请关站，后台和站长中心展示关站中状态；关站中的站点仍可进入站长中心处理已有业务。
- 正式关闭且收益、保证金均扣尽后，Root 可在站点资金页凭真实线下偿付凭证、原因和幂等编号逐笔清偿原尾账（`GET/POST /api/adty/admin/sites/:id/debt-repayments`，仅浏览器会话，写入须二次验证）。清偿保留原欠款累计和流水，不向钱包加额、不清结算暂停；全部欠款清零后才解决对应关站负额异常。结果未知时按原编号查询或重试，浏览器仅保存编号与请求摘要，凭证和原因不落本地存储。
- 平台级分站客户条款（`site_customer_terms`）已退役：分站不再强制校验平台级客户条款版本，`POST /api/adty/site/terms/accept` 固定返回 410。
- `customer_usage` 客户列表字段是累计用量；请求记录按客户查询，经营数据另按模型和日期统计。

任务 11.1–11.11。和方案不一致的还有：方案的键名 `cloudflare_api_token` 在代码里是 `cloudflare_apiToken`；分站设置已按方案收口为仅超级管理员（Root）可改；推广佣金的首次提现人工审核已经去掉（a75c8b3da，用户 2026-11-01）；站长收益不走推广佣金，改走独立的收益提现，每笔经 Root 审核后打款（见「站长收益提现」）；退款时站长加赠按收回比例还（历史订单）。

### 新规范实施状态：等级和三钱包（2026-11-09 起）

工作区《ADTYAI_分站系统开发规范》是新的业务基线，旧 P11 说明描述的兼容流程已被下面的现行实现替换。

- **等级双条件自动升降级与实时重评已实现**：动态等级定义存在 `adty_site_tiers`，Root 用 `GET/POST/PATCH /api/adty/admin/reseller/tiers` 管理代码、名称、最低客户累计净充值本金门槛（`min_principal_usd`）、供货折扣（`cost_factor`）、保证金要求（`deposit_usd`）及可选等级推荐返佣比例（`partner_referral_rate`，0–50%，无有效期；推荐返佣优先级为单站覆写 `referrer_rate` > 被推荐分站等级 `partner_referral_rate` > 全局默认 `partner_referral_default_rate`），不硬编码等级数值；双 0 档位（`min_principal_usd = 0` 且 `deposit_usd = 0`）作为开站未指定等级时的默认起始档位（`defaultAdtySiteTierTx`）。自动升降级严格采用**双条件判定**：须同时满足「累计净有效客户充值本金（含普通客户与团队在线充值本金、非站长客户核销的 `site_customer` 兑换码本金；外部核实拒付按异常核对折减 + Root 手动调整的阶梯考核本金 `adty_site_tier_principal_adjustments`）`>= min_principal_usd`」与「当前保证金余额 `margin_balance >= deposit_usd`」，取所有已启用等级里同时达标的最高档；任一条件回落时自动降级至同时达标的最高档（均不满足时回落最低已启用档位并预警、不关站）。除主节点每小时定时考核（按业务时区日期做周期 ID 幂等）外，在线充值完成（`model.AdtyAfterTopUpCompleted`）、收益转保证金（`TransferAdtyEarningToMargin`）、Root 保证金调增/扣减（`CreditAdtySiteMarginByRootWithAudit` / `DebitAdtySiteMarginByRootWithAudit`）、保证金充值码核销（`RedeemAdtyVoucherWithScope`）及阶梯本金调整后均实时调用 `RefreshAdtySiteAutoTier` 立即重评自动模式分站等级。手动钉住的站（`tier_mode=manual`）不会被自动升降级考核或实时重评更改档位，但 Root 编辑该等级定义时，仍会同步刷新所有命中该等级（含 `manual` 锁档）站点的 `tier_cost_factor` 与保证金钱包 `required_balance`。站长端新增升级进度查询接口 `GET /api/adty/site/tier-progress`（PAT `site_owner_setting:read`），在站长概览页（`/site-owner/overview`）展示当前等级、双条件进度、全量已启用等级与下一档差额（同时继续保持 `GetAdtyOwnerStats` 不返回 `topup_usd`、`GetAdtyOwnerWallets` 隐藏 `operating` 钱包）。界面：Root 在分站后台「设置」页的「分站等级」里新增、编辑、停用等级，按代码保存，不能删除；分站详情的「分站等级」可以把站点固定到某个已启用等级，或改回自动考核（`PUT /api/adty/admin/sites/:id/tier`，Root，PAT `option:write`）。
- **等级落地与 Root 带理由扣减保证金**：切换等级会在同一事务更新站点的 `tier_cost_factor` 和保证金钱包的 `required_balance`（并按需收敛 `cycle_tier_usd`）；保证金要求变更只改应缴额，不会凭空增加余额（`service/adty_site_finance.go`）。手动等级模式不受旧月度业绩档位和旧延迟生效任务覆盖。活跃分站申请收益提现前要求 `margin.Balance >= required_balance`（`closing`/`closed` 放行，0 保证金档位自然免卡）。Root 可通过 `POST /api/adty/admin/sites/:id/margin/debit`（仅 Root，`session-only` + `adty.admin.site_margin_debit` 二次验证 + `Idempotency-Key` 幂等键）带理由扣减保证金：扣减理由必填（<= 200 字）；严格校验扣减金额不超过可用保证金 `balance - frozen_usd - excess_frozen_usd`（绝不扣穿冻结担保）；扣减后若余额低于 `cycle_tier_usd`，立即调用 `downgradeMarginCycleTierTx` 收敛周转额并保留合法历史占用防止误报 `margin_anomaly`；写 `margin_root_debit` 钱包流水、`margin.root_debit` 审计与定向站内通知（站长在钱包流水与通知中可见扣减理由、隐藏操作人 ID），并在事务提交后实时调用 `RefreshAdtySiteAutoTier` 重评等级。
- **三钱包已实现**：`adty_site_wallets`（经营 / 收益 / 保证金）和 `adty_site_wallet_ledgers`。钱包唯一绑定站点和类型，变动在事务内锁钱包并追加含前后余额、业务来源和幂等键的流水；流水禁止通过模型更新或删除，重复幂等键返回原流水。站点查询 `GET /api/adty/site/wallets`、`GET /api/adty/site/wallet-ledgers`（PAT `site_owner_order:read`）；Root 查询 `GET /api/adty/admin/sites/:id/wallets`、`GET /api/adty/admin/sites/:id/wallet-ledgers`（PAT `option:read`），普通管理员不能使用。界面：Root 在分站详情的资金区看三个钱包的余额和流水；站长在「站长钱包」页（`/site-owner/wallets`）看收益钱包、保证金钱包的余额（含冻结）和流水，看不到经营钱包；两边都能按钱包筛选、分页。
- **保证金补充周期**：Root 指定保证金充值码（`site_margin`）核销、本站收益划转保证金，每次真实入账都在原资金事务内开启新周期，使用归零，目标取锁定钱包时当前档位；小额补充不要求补满整档，业务重放不再次重置。调档只改当前应缴目标，不能直接扩大原周期。钱包保存周期编号、起点和初始余额；不可变流水保存带版本的周期前后公式快照，旧流水的空快照表示历史未知。旧冻结及订单预留继续承担原来源责任；现有 `frozen_usd` 包含两者，公式快照明确记录其合计，不另造零预留，也不重复扣减。新周期同时受真实资金和周期90%限制，已开启周期的最低保留额取原周期档位的10%，不随当前应缴目标变化；冻结转支出时冻结与余额等额减少，实际使用只增加一次。
- **经营钱包本金已联动**：客户充值成功时按面额把本金记进经营钱包（`principal_credit`），整点批量结算时按「站点本金净耗用」扣经营钱包（`principal_consume`）。经营钱包严禁透支（内部 `AllowOverdraft` 不生效）：若整点扣减时经营钱包可用余额不足（`operating_shortfall`），系统执行**截断扣款至 0**（绝不产生负余额），在 `adty_anomaly_dispositions` 落库高优资金异常告警，并配合写入 **`SettleHoldReason`** 暂停该站正收益入账及站长资金出口（收益提现、发码、收益划转保证金）待平台人工核实处理（不影响既有客户正常消费其合法余额，见 `service/adty_hourly_settlement_step1.go`、`service/adty_operating_principal.go`、`service/adty_site_finance.go`）。
- **分站日结单**按业务时区封存，默认每天北京时间零点切日。主节点每 10 分钟按站点游标补历史缺口，并生成昨日账单。已封存的金额变化追加修订，旧版佣金覆盖额调整保留调整前后金额和记录时间。站长和 Root 可按账期分页查摘要，选择账单后查看明细及修订。日结单用于核对，钱包入账由原业务负责。
- **旧站兼容**：查询旧站时缺失的钱包显示零余额，不创建余额或历史流水；收益钱包只投影功能启用后的新结算，不回填旧推广佣金账户。
- **记账口径**：所有钱包、收益和结算金额按 USD 记账；规范里的人民币保证金示例没有写成美元默认值。`AllowOverdraft` 仍是内部流水选项，不是面向客户的 Root 授权透支产品，且对经营钱包不生效。

## 分组和后台权限

**分组**：

- 每个分组有系统生成的固定 ID（`g` 加 4 位随机字符）。正式显示名和说明只有简体中文和英文，稳定 ID 不翻译。旧的其他语言字段可以留存，但不作为正式语言。用户、密钥、渠道里存的都是 ID，后台改显示名不影响他们；前台到处只显示显示名，不露 ID。
- **分组排序（`e4dcf4d7` / `ee7c3fb5`）**：后台分组管理列表按创建时间由新到旧展示；各类选组控件（渠道、密钥、定价、探活等）按当前语言下的分组显示名执行自然排序（例如「分组 2」排在「分组 10」之前）。
- 在「系统设置 → 计费 → 分组定价」修改基础倍率。倍率不能为空，改为 `0` 会让该分组的个人和团队 Key 免费，保存前需确认。分组 ID 不能含首尾空格、重复或指向未知分组，倍率表必须包含所有活动分组。
- 调用管理接口时，从同一次 `GET /api/option/` 读取 `GroupRatio` 和 `GroupRatioVersion`。向 `PUT /api/option/` 提交 `key: "GroupRatio"`、完整倍率表的 JSON 字符串 `value` 和 `expected_version`（读取的 `GroupRatioVersion`）。成功响应的 `version` 是新版本。缺少版本或版本过期时返回 HTTP 409。先核对草稿，再重新加载最新配置并应用改动，不要直接用新版本重发旧表。
- 迁移和删除：可以把一个分组的用户、密钥、渠道整体迁到另一个分组（`POST /api/adty/admin/groups/:id/migrate`）；也可直接删除任意未删除分组（含 `default`，`DELETE /api/adty/admin/groups/:id`），只要系统里还剩下至少 1 个其他未删除分组。
- 接口：公开 `GET /api/adty/groups/display`（已删除分组的名字也返回给登录用户）；后台 `GET`、`POST /api/adty/admin/groups`、`PUT /api/adty/admin/groups/:id`，都只有超级管理员。

任务 2.1–2.5。

**后台权限**：

- **超级管理员**（root）什么都能做。**普通管理员默认没有任何后台权限**，由超级管理员在「用户 → 编辑」里逐项打开，随时可以关。系统设置里的所有页面、易支付通道的新增和密钥、管理员任免、分组只有超级管理员能做。
- 权限按「区域·动作」分，我们加的区域：

| 资源（权限项前缀） | 动作 |
|---|---|
| 用户 `adty_user` | `read` 查看（列表、详情、余额流水）、`create` 新建账号、`write` 编辑（资料、启停、重置 2FA、解绑、改密码）、`group` 改分组、`delete` 删除（注：调整用户余额仅限 Root 执行，普通管理员不可获授） |
| 日志和统计 `adty_log` | `read` 查看所有人的日志、任务和全站统计；`export` 导出所有人的用量日志 |
| 模型 `adty_model` | `read` 查看；`create` 新建模型、厂商、预填分组（含上游同步新增）；`write` 编辑；`delete` 删除模型、厂商、预填分组 |
| 充值财务 `adty_finance` | `read` 查看订单和充值对账；`manual_credit` 手动补单 |
| 推广返佣 `adty_referral` | `read` 查看；`review` 审核推广提现；`payout` 标记已打款；`adjust` 调整佣金、冻结结算、比例、停用推广员；`settings_read` 查看设置；`settings` 修改设置（含提现汇率） |
| 支付通道 `adty_payment` | `read` 查看状态；`operate` 启停和测试 |
| 分站 `adty_site` | `read` 查看站点、客户、统计；`create` 建站；`review` 审核旧申请、复核风控客户、处理举报；`adjust` 调整可见范围与允许分组；`delete` 删除站点附属记录（自定义域名、公告）；`settings_read` 查看分站设置；`settings` 修改分站设置 |

开站、旧申请激活、修改或清空供货倍率（`cost_factor`）与关站迁移仍只对 Root 开放，拥有 `adty_site:create` 或 `adty_site:adjust` 的普通管理员也不能调用。

上游原有的「渠道管理」「审计日志」「任务插件」三个区域照旧。

- **预设**：编辑管理员时可以一键套用「客服」（用户·查看、日志·查看、充值财务·查看、推广·查看）、「运营」（客服加上 用户·编辑、渠道·查看和操作、模型·查看和编辑、支付通道·查看和操作）、「财务」（用户·查看、充值财务两项、推广的查看、审核、打款、调整；人工调额仅 Root 可执行）。套用会替换整张权限矩阵，套用后还能逐项改。
- 侧边栏和页面按权限显示；没权限调到的接口返回 403，错误码 `ADTY_PERMISSION_DENIED`。

**权限引擎与动作目录**：后台权限引擎已移除 Casbin 运行时依赖，改由 `service/authz/enforcer.go` 维护不可变原子策略快照，策略行持久化在 `authz_policies`（`model/authz_policy.go`）；变更时串行刷新快照并通过 Redis 跨节点广播生效，彻底消除并发乱序复活已撤回权限的风险。

## 登录方式

本人改密已提交后，若缓存发布或会话轮换失败，接口明确返回 `committed=true` 和 `relogin_required=true`；页面提示使用新密码重新登录并清除本地认证。通知邮件失败单独作为警告。

Telegram 通知解绑分别用 `DELETE /api/adty/telegram/me` 和 `DELETE /api/adty/site/telegram`，网站入口只撤销本人对应用途，保留历史并使未用挑战和待发通知失效；解绑与审计同事务，重复解绑安全。

- **账号密码**是唯一的登录凭据（`POST /api/user/login`），没有第三方账号登录。
- **邮箱验证**用于注册和绑定/改绑邮箱：开启 `EmailVerificationEnabled` 时，注册必须提交邮箱和验证码；绑定邮箱走 `/api/oauth/email/bind/*`。它不是独立的登录方式。
- **Passkey（已彻底移除）**：Passkey / WebAuthn 前后端代码（含前端 UI、后端路由、控制器、服务、模型、系统设置与 `go-webauthn` 依赖）均已彻底移除；正式登录与二次验证方式为账号密码、邮箱验证与 TOTP。
- **TOTP**：登录第二因子（`POST /api/user/login/2fa`、`POST /api/user/login/verify`），也用于敏感操作的二次验证。
- **没有第三方登录**：GitHub、Discord、LinuxDO、微信、OIDC、自定义 OAuth 和 Telegram 登录都已删除，OAuth 框架（`oauth/` 包、`/api/oauth/state`、`/api/oauth/:provider`、Telegram 旧路由）也已删除。面向用户的二次验证方式为密码、邮箱验证码和 TOTP，不再提供“已绑定的第三方账号”和 Passkey 入口。
- **Telegram 只做账号绑定和通知**：用户 `/api/adty/telegram/bind/start|confirm`，站长 `/api/adty/site/telegram/bind/start|confirm`。不做登录、找回密码或二次验证。
- 历史 OAuth 身份行保留，升级不删除；新登录不再使用。分站 `/api/status` 会把历史第三方登录字段统一置 false（`service/adty_site_resolve.go`）。

## 营销模块删除与优惠码退役

完整主库迁移遇到兑换码非空订单号或活动团队成员的历史碰撞时，保留原行并返回约束错误，阻止缺失唯一保证的启动。重复迁移仍明确失败，不自动合并、删除或改写历史事实。

按最新产品范围，独立营销中心、营销群发和自动邮件、注册营销同意、个人营销偏好、注册来源采集及统计已删除。`/marketing` 无页面，旧 `/api/adty/marketing` 与 `/api/adty/admin/marketing` 命名空间返回 JSON 404；插件及外置前端不能接管这些入口。旧营销权限不再列入权限目录。

**付费充值优惠码已删除**：管理接口和面板、开关 `adty_marketing_setting.promo_enabled`、站长二次验证动作 `promo` 先删（2026-11-16）；随后报价和下单的优惠码参数、只对带码请求限速的中间件、订单上的优惠码字段、入账时的核销、站长收益和赠金预留里的站长出资优惠码、订单详情的「历史优惠码赠金」分区也一并删除。新库不再创建 `adty_promo_codes`、`adty_promo_redemptions`；升级库里的旧表和旧行原样留着，代码不再读写。历史优惠码审计事件标识保留。

**充值额度兑换码（原站长手动加余额与员工调额申请已退役）**：原站长手动给本站客户/团队增加余额接口（`POST /api/adty/site/customers/:id/balance`、`POST /api/adty/site/teams/:id/balance`）与员工调额申请（`customers.balance_request`）均已退役移除（返回 404）；站长向客户发放额度统一通过发行站点充值额度兑换码（`adty_voucher`，仅 `site_customer`；原站长本人消费码亦已退役移除）完成。站长发码出资统一走「可用收益优先 + 超出当前分站等级要求保证金底线的超额保证金自动补足」（不消耗赠金/返佣 90% 周期额度）。Root 设主站发行额度后，发主站用户本金码或指定分站的保证金码。兑换成功写正式订单、余额流水（`voucher`）和资金批次，**不加赠、不计邀请佣金**；完整码只在生成时返回一次，未兑换的可以冻结或取消，取消按原拆单精准释放各自钱包。关站后未兑换的客户码由主站承接原受众，不会变成主站通用码。详见下面的「充值额度兑换码」。

新库不再创建营销联系人、群发、发送、收件人、webhook、触发记录和注册来源七张表。升级不删除或改写这些旧表及历史行；优惠码与核销表也不再新建，升级库里的旧表同样原样保留。正式运行与迁移已统一收敛为 **PostgreSQL 18.x**（MySQL 与 ClickHouse 驱动栈及生产 SQLite 建库分支已彻底移除；`glebarez/sqlite` 仅保留离线单元测试夹具），条件唯一约束统一使用部分索引，并在 `model/adty_pg_indexes.go` 通过 `adty_schema_migrations` 版本化门控维护 PostgreSQL 热路径索引。

系统通知、公告、验证码、找回密码、充值到账、额度提醒、站点经营通知及分站发件配置（自有 Resend API Key / 自定义 SMTP）保留。外部 Resend 与正式支付供应商仍需独立联调验收。

## 网页客服、状态页、多语言、首页 SEO

**网页客服 V2**。主站和各分站独立选择关闭、Tawk.to 或 SaleSmartly。分站不继承主站配置。切换保留另一家的标识；旧站仅在服务商为空且本站 Tawk 双 ID 均合法时按 Tawk 启用。Tawk 只在未登录公开页嵌入，登录、注册页和允许咨询的客户控制台用直聊链接，支持中心仅行内直聊。主站保存校验版本，分站校验客服组原值及所改联系方式。站长一次请求同时修改客服、品牌、SEO、首页及法律条款时，所改字段与审计意图同事务提交或回滚。提交成功但详情回读失败时仅刷新详情。PG18 拒绝旧版整包回写丢失已配置的服务商或项目字段；回退前仍须核对旧程序是否会重新开启 Tawk。关站公示期保留原客服和备用联系方式，仅 Root 可带理由、经二次验证单独关闭聊天。

- **SaleSmartly 匿名咨询**：访客（含登录、注册页）和登录客户（含团队负责人、成员及独立员工）均可咨询。两家服务商均对平台管理员、Root、站长（含归档）和分站员工默认隐藏；在管理、初始化、账号安全、OTP、忘记或重置密码等敏感页不加载插件。支持中心列表和详情仅用行内入口，其他适用页从右下角打开同一会话。收起保留会话，支付或二次验证期间隐藏，恢复前重新核对。
- **数据边界**：点击后才加载独立 HTTPS 客服页。父页只发送公开 `project` 和窗口命令，不传平台身份、SID、业务信息或所在页面 URL。仅接收窗口状态和未读数。登录、退出、换账号、SID 变化或切站时销毁旧窗口。销毁不证明第三方匿名历史隔离。用真实插件独立核验换账号、跨标签和跨站的历史及未读数，串话不得上线。详见[在线客服部署和切换](live-chat.md)。
- **跨节点停用**：公开 `GET /api/adty/site` 单次超时 10 秒，展开复核与 SDK 确认共限 15 秒。窗口保留时（含收起）和 Tawk 挂件或直聊生效期间每 15 秒复核。明确关闭、换站、解绑或 403/404 立即撤销旧聊天。网络错误和 503 不视为关站，不用旧配置新开或恢复。距上次成功复核满 5 分钟仍未成功则撤下聊天和面板中的过期联系方式，每 15 秒继续复核，恢复后只展示新配置允许的入口。

站内工单独立于聊天，关闭聊天不影响工单。客户主动转工单后自行填写，登录、注册及 OTP 跳转只打开一次表单。同一标签页内切页可恢复草稿和待传图片，刷新或退出后清空。失败图片在原单补传。请求按受理时付款方关联，站长举报不占客户建单额度。Telegram 只做绑定和通知，不做登录。

**服务状态页**：不建设公开平台服务状态页。前端原有的 `/status` 页面已删除（2026-11-16），维护页也不再链接它；`/api/uptime/status` 按分组读取官方服务、本站请求或显式启用的主动探活数据，供控制台概览与渠道状态页（`/model-status`）展示（模型广场 `/pricing` 不展示连通性），不作为公开平台状态页承诺。

**多语言**：正式语言只有简体中文和英文。浏览器偏好为中文时用简体中文，否则用英文；手动选择优先。`zh-TW`、`fr`、`ja`、`ko`、`ru`、`vi` 的语言包和文档站内容已删除，仓库只保留两种正式语言；带这些语言码的请求和旧偏好按中文变体归简体中文、其余归英文处理。固定通知使用中文在前、英文在后的同一条模板。

**首页 SEO**：

- 2 个正式语言首页网址：`/`（英文，另有 x-default 指向它）与 `/zh-cn`（简体中文）。用户选过语言、或者已登录且界面不是英文时，打开 `/` 跳到对应语言的首页，原来的查询参数保留；跳转用路由目标，不再把查询参数拼进路径，避免预加载反复请求 `/`。搜索引擎和第一次来的访客看到英文。
- Go 返回首页时写进标题、描述、canonical（不带查询参数）、2 个正式语言的 hreflang（含 x-default）、Open Graph、Twitter 卡片，只在 `/` 写 WebSite 结构化数据；正文在构建时预渲染进 `web/dist/` 下的 `adty-home.json`，插在 `#root` 前面。
- 首页启动：默认落地页不请求模型价格或官方价，也不计算价格表、折扣排行。启动前根据首页网址和已记住的选择加载一个正式语言包；其他页面继续使用界面语言规则。服务在创建首页路由时核实数据库中的 Root、安装记录及两项运行模式配置，确认已安装才在 HTML 中附带完成标记，前端据此省去首页的安装状态请求；未确认、旧页面和非首页入口保留 API 检查。新安装完成后直到服务重启仍使用 API 检查。
- 分站首屏：构建同时在 `web/dist/` 下生成 `adty-site-home.json` 的中英文完整落地页模板；Go 根据当前分站填入转义后的名称、Logo 和专用 API 地址，没有 Logo 时显示站名。分站 HTML 保持 `private, no-store`，模板缺失时退回站名首屏，不使用主站 Logo。
- 后台「系统设置 → 站点 → Home Page SEO」：`adty_seo_setting.home_title`、`home_description`（按语言，没填用英文的，英文也没填时标题用 ADTY AI）、`og_image`（默认 `/adty-og.png`）。说明写明作用于 2 个正式语言首页网址（英文 `/` 与简体中文 `/zh-cn`）。一次保存多个字段时，不会因为中途刷新设置把还没保存的草稿覆盖掉；站点设置页也一样。
- 其余页面一律 noindex。服务器地址（`ServerAddress`）没设或还是 `http://localhost:3000` 时，不写 canonical、hreflang 和结构化数据；请求的域名和服务器地址不同时首页加 noindex。分站见「站长分站」。
- 落地页保持白底（Logo 蓝强调）。页面按顺序渲染 8 段（见 `web/src/features/marketing/home/index.tsx`）：`Hero`（首屏，点阵世界地图飞线与协议胶囊，「Read the docs」指向 `/docs`，`web/src/features/marketing/home/components/hero.tsx`）、`ModelWall`（32 家模型厂商 Logo 滚动墙，链接至 `/pricing`，`web/src/features/marketing/home/components/model-wall.tsx`）、`FeatureCards`（01–04 卖点卡，`web/src/features/marketing/home/components/feature-cards.tsx`）、`BillingSection`（计费规则说明，`web/src/features/marketing/home/components/billing-section.tsx`）、`CapabilityBento`（能力便当格，`web/src/features/marketing/home/components/capability-bento.tsx`）、`FaqSection`（双栏常见问题，`web/src/features/marketing/home/components/faq-section.tsx`）、`AffiliateBanner`（推广返佣卡，开启推广计划时显示，`web/src/features/marketing/home/components/affiliate-banner.tsx`）、`QuickStart`（收尾深色快速开始卡，标题「Change one base URL, / keep everything else.」，提供四种协议 Base URL/鉴权表与客户端配置片段切换，地址为空时以 `<BASE_URL>` 占位，`web/src/features/marketing/home/components/quick-start.tsx`）。
- `/robots.txt` 和 `/sitemap.xml` 都由 Go 返回。主站 robots 屏蔽 `/api/`、`/v1/`、`/pay/`，sitemap 只列允许索引的首页语言网址并附 hreflang；没开 SEO 的分站整站 `Disallow: /`，不列入 sitemap。
- 方案第八节原先要求在 Nginx 配置 robots 和 sitemap；当前由应用按主站、分站和 SEO 设置生成，反代无需复制固定文件。

任务 9.3。

## 请求限制、脱敏和其他安全

网关已停用项目级网页与 API 限流、模型分组限流、用户与 Key 的 RPM、TPM 和并发限制。旧配置字段供数据兼容，网关路由不读取这些配置。

**客户接口脱敏**：客户自己看到的日志去掉渠道 ID、渠道名、上游请求 ID，`other` 按白名单只留用量和状态（去掉倍率、模型价、上游模型名、`admin_info`）；任务列表不露渠道和上游模型名；任务提交不再返回 `X-New-Api-Other-Ratios` 头。作用于 `GET /api/log/self`、`/api/log/self/export`、`/api/log/token`、`/api/task/self`、`/api/mj/self`、站长看客户请求的接口。管理员的 `/api/log/`、`/api/task` 照常显示渠道。按接口脱敏，不按角色：管理员调 `/api/log/self` 看到的也是脱敏后的。任务 7.1。

**人工调额留痕**：后台「用户 → 编辑 → 调余额」仅限 Root（超级管理员）执行，普通管理员不可调整任何用户余额；原因必填（最多 200 字），带幂等键；写审计（带原因）、用户自己的日志（不带原因）和余额流水 `adty_balance_ledgers`（带原因，只给后台看，`GET /api/adty/admin/users/:id/ledger`）。「减少」不能减到 0 以下，「覆盖」不能写成负数（见「余额下限」）。任务 7.2。

**防邮箱枚举**：邮箱已注册时，发注册验证码不发码、改发一封提醒信（10 分钟最多一封），接口照样返回成功；注册时邮箱已占用返回和「验证码错误」一样的提示；找回密码不管邮箱存不存在都返回成功；三封信都异步发。开了 Redis 但客户端没接上时，两个发码接口都返回 HTTP 503，不发信。验证码或重置码写不进共享存储时不发信；已注册邮箱和未知邮箱都返回同一个空成功，不用 503 区分。限制：用户名仍可以被枚举；登录后绑定邮箱仍会提示邮箱已被占用；提醒信的频率限制在进程内存里。任务 7.3。

**密码重置链接**：新邮件把邮箱和重置凭证放在 `/user/reset` 的 URL fragment，首次文档请求不携带它们。页面在加载资源和分析脚本前捕获新 fragment 或历史 query 链接并清除地址栏，只在当前页面内存中保留表单所需值，不写浏览器持久存储或历史状态；刷新清洁后的网址需重新打开邮件链接。Go 和随仓 Nginx 配置对重置入口及尾斜杠入口返回 `no-referrer`，Nginx 访问日志移除历史重置 query 并遮蔽来自重置页的 Referer。旧邮件首次请求仍会经过外部代理，已有日志及仓外 CDN 的处理需单独核实。

**登录失败锁定**：同一用户名密码错误累计 8 次后，15 分钟内照常返回用户名或密码错误，不再校验密码。开了 Redis 就用 Redis 共享计数；客户端没接上或读写出错时按已锁定处理，不退回进程内存。没开 Redis 时用进程内存。

**流式保活**：上游的 ping（`general_setting.ping_interval_enabled` 默认关、`ping_interval_seconds` 默认 60，后台在「系统设置 → 模型 → Global Model Configuration」的「Keep-alive Ping」）现在对所有流式格式（Realtime 除外）在请求上游之前就开始发 `: PING`，一直到第一次写出数据，最长 120 分钟，避免推理模型首字超过 125 秒被 Cloudflare 以 524 断开。上线时打开，间隔设 30 秒。限制：原生 Gemini 流式（`/v1beta`）上游本来关掉了 ping，现在首字前也会收到 ping（提前保活不看这个开关，对 Gemini 客户端的影响没有核实）；第一次 ping 发出后状态码固定为 200，之后上游再出错只能在流里返回错误事件。任务 7.5。

**Realtime 连接与用量**：双向 WebSocket 消息遵守 `MAX_REQUEST_BODY_MB` 上限（未设或非正时为 128 MiB）。客户端输入与上游输出的共享计量、工具和音频配置受同一锁保护；请求取消直接关闭连接并等待两读协程停止后结算。任一方向结束或客户端写失败时，先通知对端关闭，最多收敛 2 秒；写入上限为 30 秒。无 `response` 的 `response.done` 使用本地计量回退；预扣失败也只向最终结算累计一次该段用量。这些连接回归不代表全部协议或全平台资金验收已经通过。

**渠道配置生效、无缝故障转移、供货成本倍率与智谱 GLM（`f88fec2b` / `d5bf38c2` / `e4dcf4d7` / `b2fbeeac`）**：
- **配置失效与热重载**：删除、禁用、模型或凭据变更提交后，旧渠道快照立即失效；重载失败时，路由、指定渠道、轮询信息和高级配置改查数据库，读取失败则拒绝使用该渠道。普通定时同步失败仍保留未被撤销的有效快照。并发中的旧重载不能覆盖后来提交的配置；多 Key 轮询在回退及恢复后继续推进。插件批量解绑、上游模型批量应用、凭据自动刷新只完成部分写入后失败时，已提交的部分也会刷新。数据库写入已成功的删除操作不会因缓存重载失败误报为未提交。
- **渠道来源、供货成本选路与三轮故障转移**：每个渠道必须明确填写来源 `official_pool`（官方 / 自有号池）或 `upstream_relay`（上游中转站），并由管理员手工填写供货成本倍率 `supply_cost_multiplier`（非负、最多 3 位小数）；不按来源免填，也不自动默认或回填成本；旧渠道缺少来源或成本时暂停选路，管理员补录后恢复。成本倍率不改变客户售价、分站供货价或分润。选路先调用 `official_pool`，再调用 `upstream_relay`；每类内部按成本倍率升序，同倍率渠道仅在请求开始时随机打散一次并在该请求的重试中保持顺序。上游同步请求失败后最多进行 3 轮重试：第 1 轮跳过最初失败的渠道，第 2、3 轮重新包含该渠道；已手动禁用、自动停用或在请求过程中变为禁用的渠道会跳过，且不计为实际上游尝试。余额不足且状态码不是 HTTP 429 时停止重试，HTTP 429 仍继续。请求内轮换不受此前尝试形成的短期冷却阻挡；客户端取消、本地/计费前置错误、固定渠道、严格会话亲和和已向客户端输出响应内容时仍不切换渠道。异步付费任务仍禁止对不确定是否已受理的提交盲目重提。渠道选路不再使用权重和优先级。支持后台可配的 **30 秒**短期失败冷却（`failure_cooldown_seconds`，设 `0` 关闭；本地拒绝、客户端主动取消与上游 `400 Bad Request` 不触发冷却，候选全冷却时新请求兜底放行，任一成功响应立即清除冷却）。
- **渠道初始化与异步重试边界**：选中后没有可用密钥等渠道自身初始化错误，也按策略切换备用渠道；该渠道从本请求候选与剩余队列删除并进入失败冷却，重建队列也不会恢复它。控制器沿用分发阶段最后选中的渠道和队列游标。异步任务提交只遍历首轮剩余候选，同一渠道不重复提交，即使分发阶段已部分消费同步三轮队列也不进入后两轮；实际提交仍受全局 `RetryTimes`、已受理和歧义超时等停止条件约束，初始化失败不消耗实际提交的重试预算。
- **移除定时自动测活（`d5bf38c2`）**：全面移除后台定时自动渠道测活任务，仅保留管理员手动触发的批量测活（并发 `1–32`），且探活目标严格限定为本分组实际分配的模型。
- **智谱 GLM 渠道接入（`e4dcf4d7` / `b2fbeeac`）**：新增 `ChannelTypeZhipu`（type `64`，默认地址 `https://open.bigmodel.cn/api/paas/v4`），完整支持默认/自定义地址中转、Coding Plan 预设（`ChannelSpecialBases`：`glm-coding-plan`、`glm-coding-plan-international`、`kimi-coding-plan`、`doubao-coding-plan`）及渠道管理页上游模型自动发现；现行渠道目录共 23 前端 / 27 后端注册类型（`constant/channel.go`）。

## 统一用户查询

Root 和获授用户读取权限的管理员在统一用户列表、搜索及详情中可查看站点名称和 Site ID；站点单选筛选支持主站 `0`，可与关键词、状态、角色、排序和分页组合，刷新后从 URL 恢复。未指定站点表示全部可见用户，筛选不扩大调用者原有角色权限。站点选项只含可见用户涉及的 ID 和名称，归档用户涉及的站点也保留；主站取系统名称，分站取品牌名，空品牌名回退子域名，已不存在的历史站点仍展示 ID。

接口 `GET /api/user/sites` 复用用户读取权限（ADTY 模式 PAT 使用 `adty_user:read`）；列表和搜索接受非负整数 `site_id`。空值、负数、重复及非法参数拒绝，不默默回退全部用户。站长仍使用本站客户接口；本批未实现员工主体、团队隔离或管理员订单聚合。

## 官方价、接入文档、条款

**官方价（已退役）**：模型官方价同步、模型广场「省 X%」对比展示、公开接口与后台官方价及历史价格快照回填入口均已下线；升级库中的旧 `adty_official_prices` 表不自动删表，但不再参与 `AutoMigrate` 或业务读写。

**接入文档**（`/docs/`，公开）：由仓库 `docs-site/`（VitePress 静态文档站，正式维护简体中文与英文双语 92 篇 Markdown，覆盖平台指南、CLI 交互向导、主流客户端/SDK 接入、CC Switch、图像生成、API 参考与 FAQ）构建并内置于镜像 `/app/docs`，支持通过宿主机 `ADTY_DOCS_DIR`（默认 `/data/docs`）热覆盖，详见 [deploy.md](deploy.md)。源站 `router/adty_docs.go` 服务端按请求 `Host` 缓存渲染并加注 `Vary: Host`：对分站严格拦截 `/docs/guides/partner*` 及对应 `guides_partner*.js` 分包，过滤 `@localSearchIndex*.js` 搜索索引并替换为当前分站名称、站点域名与专用 API 地址，绝不向分站客户暴露主站信息；分站站长也可在品牌设置中配置外部 `docs_url` 跳转至自有文档站。示例密钥均使用占位符。

**条款（含 `[R-37] #4` 独立分站多语言条款）**：主站在后台「系统设置 → 内容 → 多语言条款」仅编辑主站的用户协议（`user_agreement`）和隐私政策（`privacy_policy`）。开站协议与平台级分站客户条款（`site_customer_terms`）均已退役（后者随 `R-32 (#9)` 退役）：`/api/adty/legal/site-agreement` 与 `adty_legal_setting.site_agreement*` 写入均拒绝，`POST /api/adty/site/terms/accept` 固定返回 410。正式文本是简体中文和英文，旧的其他语言字段可以保留，但不作为正式语言。主站保存仅提交当前文档，其他文档的未保存内容继续保留，离开页面时会提示。主站 `GET /api/adty/legal/:doc?lang=` 按「本语言 → 英文 → 上游的 `legal.*`」回退。各分站在「站长中心 → 站点设置」的独立多语言条款卡片（`SiteLegalCard`，`web/src/features/reseller/owner/components/site-legal-card.tsx`）中独立维护本站的 `user_agreement` 和 `privacy_policy`（写入 `adty_sites.legal_docs`，见 `service/adty_site_legal.go`）；分站 Host 读取条款按「请求语言 → `en` → `zh-CN` → 首个非空」回退，并**严格按分站隔离、绝不回退主站条款**（分站留空即隐藏且注册不要求勾选，填写后自动启用分站注册勾选与页脚链接）。主站或分站发布用户协议或隐私政策后，对应站点注册必须带 `agreement_accepted: true`，否则拒绝并不建账号；接受后写系统日志。任务 8.6、11.1。

## 品牌和 Logo

**站名**：ADTY AI，正式语言和保留语言包都不翻译；程序对外的技术名字是 adtyai。代码里只在 `common/adty_brand.go`（`AdtyBrandName`、`AdtyBrandSlug`、`AdtyBrandURL`）和 `web/src/lib/adty-brand.ts`（`ADTY_BRAND_NAME` 等）两处写字面量。后台的系统名称默认就是 ADTY AI。

**Logo**：方案 H「层叠网关」。矢量原稿与导出脚本由独立设计资源仓库维护（生成全部位图后同步至 `web/public`）。`web/public` 里的文件：

| 文件 | 尺寸 / 格式 | 用途 |
|---|---|---|
| `favicon.ico` | 内含 16、32、48 | 浏览器标签图标（`web/index.html` 第一个 icon） |
| `favicon-16x16.png`、`favicon-32x32.png`、`favicon-48x48.png` | 16×16、32×32、48×48 | PNG 标签图标 |
| `favicon-128x128.png`、`favicon-256x256.png` | 128×128、256×256 | 高分辨率标签图标 / PWA |
| `adty-apple-touch-icon.png` | 180×180 | iOS 添加到主屏幕 |
| `site.webmanifest` | JSON | 安卓主屏和 PWA 清单，引用下面三个图标 |
| `android-chrome-192x192.png`、`android-chrome-512x512.png` | 192×192、512×512 | 安卓主屏图标（manifest 引用） |
| `maskable-512x512.png` | 512×512 | 安卓自适应图标（manifest 引用） |
| `mstile-150x150.png` | 150×150 | Windows 开始菜单磁贴 |
| `logo.png` | 522×128 | 默认 Logo（字标）：后台 Logo 没填时顶栏、侧边栏、页脚用它 |
| `logo-dark.png` | 522×128 | 深色底用的默认字标 |
| `adty-logo.png` | 1383×339 | 高分辨率字标（浅色底），后台 Logo 可填 `/adty-logo.png` |
| `adty-logo-dark.png` | 1383×339 | 高分辨率字标（深色底） |
| `adty-logo-480.png`、`adty-logo-960.png` | 480×118、960×235 | 按宽度缩放的导出 |
| `adty-mark.png` | 364×256 | 单独的图形标记（不带字标） |
| `adty-og.png` | 1200×630 | 社交分享图，SEO 设置 `og_image` 的默认值 |

2026-11-15 的 `2df2e4c` 删掉了 `favicon.svg`、`safari-pinned-tab.svg`、`adty-logo.svg`，`index.html` 也不再引用它们。现有 PNG 是从新字标导出的位图，不再提供 SVG。

`.webmanifest` 在 Go 里登记成 `application/manifest+json`（`middleware/adty_static_types.go`），否则镜像里会被当成纯文本返回。

**限制**：

- 主站后台 Logo 仍作为标签图标的兼容回退。分站可以独立设置 Favicon；延迟完成的 Logo 预加载不覆盖它，移除独立图标后回退 Logo，两者均空时使用 `/favicon.ico`。
- 公开页脚按站点配置显示用户协议与隐私政策，没有产品、客服或源码列。错误页反馈按钮读取 `adty_site_setting.support_email`。
- 系统事务邮件采用统一的 React Email 版式并支持中英双语（普通事务邮件维护 `zh-CN` 与 `en` 两套模板按收件人语言偏好择一发送；正式关站迁移通知同封包含中英双语），站名和业务数据保留原文。模板源在 `scripts/mail/export.tsx`，修改后在该目录运行 `bun install --frozen-lockfile` 和 `bun run generate`；导出的 HTML 随 Go 程序嵌入，线上发信不需要 Node 或 Bun。分站使用本站已上传的有效 Logo，缺图仍显示站名。

任务 8.1、8.2、8.9；新 Logo 2026-11-01（提交 b87c3bff8）。公开页脚和首页接入说明 2026-11-02。

## 统一订单查询

订单管理沿用 `/recharge-audit` 书签与财务读取权限，统一展示充值、API 消费、兑换码、提现、佣金和历史员工调额（新员工调额申请已退役移除），支持站点（含主站 0）、类型与适用筛选组合。归属取原业务的站点快照，用户迁站不改写历史；无快照的旧订单显示“归属未知”。站长中心的本站订单按当前 SQL 站长身份和原业务 site_id 隔离，不加载全局异常支付面板，PAT 需 `site_owner_order:read`。员工通过客户行的订单入口查询获授权的充值、兑换码或消费；权限与平台可见性取交集，只返回订单号、类型、状态、金额和创建/完成时间六个字段，详情不扩展财务追溯权限。

点击订单号按类型打开详情：充值与兑换码展示原单及赠金快照，其他类型读取相应的消费、提现、佣金或历史调额业务单。支付记录、消费余额流水、分站钱包流水、对账事件和财务审核独立分页；后台另有该订单的推广佣金与佣金钱包流水。每个分区提供真实总数，仅按明确的原业务关联读取，不把同用户其他流水或分站日汇总收益算进本单。

后台详情为 `GET /api/user/admin/finance/recharge-audit/:trade_no`，站长详情为 `GET /api/adty/site/orders/:trade_no`，支持 `section`、`p`、`page_size`。站长隐藏人工付款凭证、后台原因与操作人、用户跨站余额前后值及主站推广佣金；当前账号或权限变更后立即关闭原详情。

支付事件追加到 `adty_order_payment_events`：各支付服务验签后的通知接收、可信查询的未付款/失败/核对拒绝、成功入账和重放。成功及重放与入账共享事务，记录失败则整单回滚；重复通知只入账一次。不保存原始载荷、商户密钥、供应商错误文本或人工凭证。新增记录以前的回调历史不能还原，页面明确提示历史记录可能不完整；现有赠金来源分配及其他资金规则仍按各自未闭事项实施，不用订单追溯替代。

## 资金与运维补充

系统配置审计保存 SQL 事务内读取的变更前值及提交后的业务值；普通配置、请求策略与模型价格沿用各自写入锁并同事务保存审计意图。秘密键和 JSON 内的秘密只记脱敏配置状态，不记录明文。

### 日结单

每个站每个营业日一张核对单，存 `adty_site_settlement_sheets`。主节点每 10 分钟补齐到昨天，重复跑只刷新数字、不加钱也不扣钱（`service/adty_site_settlement_sheet.go`）。营业日时区固定锁定为 `Asia/Shanghai`（北京时间零点切日，原 `business_timezone` 可写入口已下线）；单子保留首次生成时的时区和窗口。内容有充值面额/实付、消费、供货成本、价差、老站长推荐开站佣金（`partner_referral_earning_usd`）、赠金冻结/出资/释放、试用、邀请佣金、待覆盖、钱包增减、提现、财务调整和异常数（前端顶部 5 项 KPI 与打印 PDF 同步展示）。站长 `GET /api/adty/site/settlement-sheets`，Root 可查全部。

### 资金异常与处置

定期与手动对账检测涵盖余额与流水对不上、未结的短差占用、保证金异常、重复入账、重复退款、成功订单未记账、赠金保障不足、站点收益与供货成本不匹配、退款金额不匹配（`service/adty_fund_anomalies.go`）；此外，运行时业务还会自动登记 `operating_shortfall`（整点扣减经营钱包本金短缺）与 `partner_payout_overlap`（跨站推荐关系的上下游站点站长提交提现时命中相同收款账号，见 `service/adty_site_withdraw.go`），统一写入 `adty_anomaly_dispositions` 并驱动 Root 侧边栏 `fund_anomalies_open` 角标。Root 用 `GET /api/adty/admin/fund-anomalies?site_id=` 触发一次检测，结果写进 `adty_anomaly_dispositions`；`GET /api/adty/admin/fund-anomalies/dispositions` 看列表，`POST .../dispositions/:id/review` 把状态从 `open` 改成 `reviewing` 或 `closed`。`reviewing` 会限制该账号/订单/站点的相关资金写入，`closed` 解除；复核动作本身不动钱包和客户额度（`service/adty_site_finance.go`）。

### 财务调额凭据

用户管理的直接调额必须提供原因、本人真实成功原单和资金来源。分站加额明确选择本站可用收益或授权保证金，主站纠错使用平台来源；减额明确指定原站点可用批次及本金/赠金类型，不能扣在途占用或过期赠金。`adty_financial_adjustments` 保存方向、金额、实时前后余额、原单、来源、审批引用、批准人、执行人和关联流水。批准与执行由经过鉴权的操作者承担，不能由请求伪造；Root 可兼任。业务单、客户余额、批次、钱包出资、流水和持久审计同事务提交，幂等重放返回原结果，变更请求内容则拒绝。

### 充值额度兑换码

全平台只有一种兑换码。现行有效用途有三种：主站用户本金码、分站保证金充值码（`site_margin`，Root 发）、本站客户码（`site_customer`，站长发）；原站长本人消费码已退役移除，历史已签发/核销记录保留只读兼容。发行来源是平台发行额度或站点自动组合出资（可用收益优先 + 超出当前等级要求保证金底线的超额保证金自动补足，记录 `frozen_earnings_usd` 与 `frozen_margin_usd`，不消耗 90% 赠金/返佣周期）；平台额度通过 `options` 表中的 `adty_store.voucher_liability.*` 键值记录控制上限。兑换写正式订单（`payment_orders`，provider=`voucher`）、余额流水 `voucher` 和资金批次。站长出资的客户码（及历史本人消费码）在核销的同一事务中把原冻结转为实际出资，并等额增加券上原站点的经营钱包本金；重放不重复入账，关站承接后仍记原站点，不按兑换人当前站点记账。主站本金码与分站保证金充值码不增加经营本金；**不加赠、不计邀请佣金**。完整码只在生成时返回一次，库里只存 hash 和后四位；未兑换的可以冻结或取消，取消按原拆单金额精准释放各自钱包；同一用户 15 分钟内最多试 8 次（`service/adty_voucher.go`）。

接口与界面：

- Root：`GET /api/adty/admin/vouchers`（按 `status`、`purpose` 筛选）、`GET`/`PUT /api/adty/admin/vouchers/limit`（读取时返回额度、未兑换占用、已兑换）、`POST /api/adty/admin/vouchers`、`POST /api/adty/admin/vouchers/:id/freeze`、`POST /api/adty/admin/vouchers/:id/cancel`。分站后台「兑换码」分区（只有 Root 看得到）管发行额度、签发主站用户码、查看全部兑换码并冻结或取消；分站详情的资金区签发保证金充值码（`site_margin`）并支持直接补缴保证金。
- 站长：`GET /api/adty/site/vouchers` 列出本人从本站钱包签发的码；签发、冻结、取消都要重新验证身份（`site.owner.manage`，动作 `voucher.issue` 绑定站点、`voucher.freeze`/`voucher.cancel` 绑定兑换码）。站长中心「兑换码」页签（`/site-owner/vouchers`）实时预览「可用收益 + 超额保证金」自动拆分明细、查看已签发的码并冻结或取消。

### 资金批次与分摊

`adty_fund_batches` 按 `(user_id, source, kind)` 记录每一笔入账的本金批次和赠金批次，字段 `original` / `remaining`，`site_id` 可以为 NULL（证不出站点时不猜）。消费按 FIFO 先扣本金、再扣赠金；升级前没有批次的历史余额会补一条 `legacy` 本金批次，否则老用户一笔都扣不出去。批次扣不动时返回 `ErrAdtyFundBatchShortfall`，外层钱包事务整笔回滚；退款按 `source` 回收对应批次。正常预扣分摊、超出预扣的补记及旧记录直接扣费均在同一事务触发经营钱包本金扣减和原来源赠金保障支出；同一来源的多段消费合并结算，重放不重复扣减（`model/adty_fund_allocation.go`、`model/adty_fund_batch.go`）。

### 数据保留与清理

Root 在「数据保留」页按分类设保留期和动作：用户资料、登录/安全记录、API 调用日志、订单及支付事件、资金流水、客服工单、通知历史、操作审计、任务产物。主节点每 24 小时跑一次系统任务，按已设策略删除过期数据；**没设的分类不自动删**，订单、支付事件、资金流水和任务产物**永远不自动删**，通知历史按永久保留处理。API 日志和工单有 90 天安全下限；用户资料只清理已注销账号的剩余 PII，不删账号行（`service/adty_data_retention.go`）。接口 `GET/PUT /api/adty/admin/data-retention`、`GET /api/adty/admin/data-retention/runs`，仅 Root，PAT 需 `option:read/write`。「数据保留」页下方列出最近 10 次清理：执行时间、定时或手动，以及每类删除、去标识化、失败的条数。

## 动态支付场景（FIN-F-01）

Root 在支付设置的 General 页新增、编辑、停用或删除支付场景，按版本整体保存。每个场景配置名称/标识、真实业务、支付商、方式、易支付通道、币种、站点/用户类型及美元面额范围；现行活跃业务包含普通钱包充值 `wallet_topup`、站长保证金充值 `owner_margin_topup` 与主站团队充值 `team_topup`。`owner_margin_topup` 仅允许正常营业分站的固定站长本人；没有专用场景时不可用，不回退普通充值。

原「站长自用在线充值（`owner_self_use_topup`）」已退役移除（返回 404），不再允许新建该业务场景或发起新下单；已有历史 `owner_self_use_topup` 场景配置与历史自用订单仅保留只读展示，历史自用订单的迟到付款仍由主站授权财务核查。

钱包按服务端实际可用配置显示场景和方式，报价与下单均携带场景标识。各支付商的原生入口和统一入口在生产建单事务汇合，读取最新配置及 SQL 用户身份，验证金额、币种、归属和通道后冻结场景名称、标识、版本及不含密钥的策略快照。省略标识仅指默认 wallet_topup，默认场景删除或停用后不能绕过。易支付报价、选通道与降级均限定在场景允许范围。

配置变更与持久审计共享 CAS 事务；版本冲突返回 409，前端保留草稿。停用/删除约束新订单，可信旧订单回调仍按原快照幂等入账。订单历史和财务详情显示已冻结的场景名称、标识、版本，接口不公开完整策略快照。迁移只在首次建立兼容默认场景，重复启动不覆盖 Root 配置；旧订单保留未记录场景的历史事实。

## 分站员工（O-01，授权工作区）

站长中心的员工页签支持独立账号创建、姓名/角色/自定义权限、启停、改密和删除，以及带员工/客户编号的分页操作记录。客服（`support`）、运营（`operations`）、财务（`finance`）三种角色默认均只读，客户安全操作必须独立勾选；明确的空权限数组不授予任何客户权限。创建不走注册赠金，不生成客户归属关系。员工管理需站长本人、单次且绑定操作与目标的安全证明和当前版本，事务内重新验证当前站长身份与站点状态。

员工使用现有登录进入 `/site-staff`，逐请求从 SQL 检查成员、用户状态/授权版本、本站当前站长和站点状态。客户列表/余额/充值/消费权限分别控制，且与平台可见性取交集；邮箱始终遮罩，客户 Key 不返回。充值和消费只读取加入本站之后的安全投影，消费不含请求体、Key/Token 名、IP、渠道或原始附加数据。读取须成功写入脱敏审计后才返回数据。

修改权限、禁用、恢复、改密和删除均在同一审计事务内递增授权版本，旧 JWT 和 refresh 不能恢复；删除保留员工身份墓碑。管理及员工端点只接受会话，PAT 不可替代；员工默认拒绝白名单外的后台接口，钱包、提现、调额、客户 Key、站长/全局管理和跨站访问始终禁止。缓存 schema 5 包含员工标记，局部更新遇旧 schema 会丢弃旧缓存并重新从 SQL 读取。

站长可授予 `customers.disable`，员工逐次以 `site.staff.customer.manage` 验证本人，单次证明绑定动作与客户编号。员工不能替客户重置密码、取得客户凭据或代登（原 `POST /api/adty/staff/customers/:id/password-reset` 已退役移除，物理删除返回 404）；客户密码恢复由客户本人通过已验证的自助渠道完成。`POST /api/adty/staff/customers/:id/disable` 禁用客户并递增授权版本，旧会话失效；员工不能恢复客户。事务内重新核对授权、站点状态、客户归属并原子记录脱敏审计，不能修改站长、历史站长、管理员、员工或跨站客户，关闭中的站点拒绝客户写操作。

**员工调额申请已退役（返回 404）**：原员工调额权限 `customers.balance_request` 及员工调额申请/审批写接口均已退役移除（返回 404）。分站员工仅在授权范围内处理本站客户与工单，禁止直接退款或发起客户余额调整；向客户发放额度统一由站长签发站点兑换码（`site_customer`）完成。历史已落库的 `adty_staff_balance_requests` 记录保留只读审计查询。

## 已排除的模型部署管理

平台不提供 io.net 模型部署、硬件资源报价、实例和容器管理。模型页保留元数据和厂商分类，渠道页保留中转配置与云供应商区域；旧部署 API 返回 JSON 404，旧页面和设置书签回退保留的模型设置。历史配置、渠道数据和审计保留，旧部署配置不再对外返回或接受写入，旧 PAT 权限不能恢复功能。

## 团队页面、通知机器人、工单、翻译和内置模型探活

**团队页面**：独立「我的团队」页面（`/my-team`）展示当前团队的名称、共享额度、折扣、角色、成员和已绑定的团队 Key。负责人可创建独立员工、发一次性限时注册链接、禁用、启用或删除本团队员工，并绑定或撤销自己的团队 Key、关闭团队。禁用及删除立即撤销员工会话和团队 Key；启用不恢复已撤销 Key，也不能覆盖管理员另行封禁。员工身份不兼任分站员工，退出后不能转入第二团队；删除保留历史。已登录普通账号不能凭邀请码加入。建团注册遇到已有用户名时拒绝，不核验该账号密码，也不把已有普通账号收成负责人。独立员工只能绑定和撤销自己的团队 Key，可以退出；退出后成员状态为禁用，并禁用该员工账号。不能更换负责人。负责人退出按关团处理，保留共享额度、成员和订单历史并停用团队 Key。绑定接口同时核对路径团队和本人活动成员关系。站点由服务端按当前账号确定，页面不提供站点选择，也不提供凭空加额度的按钮。

团队充值幂等键按团队隔离。同团队同键的支付商、方式、金额或指定通道不同会拒绝，不因易支付、BEpusdt 或空方式切换再次建单；旧订单保留原事实。

主站团队及主站建团注册链接由 Root 创建；按 `[R-41] #11`，正常营业的分站站长也可在所属分站内创建团队并签发/撤销一次性建团注册链接（倍率锁定 `1.0x–10.0x` 且仅归属本站）。团队 Key 每次鉴权核对当前成员和团队状态，撤权后不能靠普通启用操作恢复调用或改扣个人余额。追加预扣以请求累计目标区分流水，保留受理时付款账户；迁移期间已受理请求仍可完成额度记账。团队充值在报价前排除个人赠金保障条件；关团前已下单、关团后收到的真实付款仍记入原团队共享本金并生成核查记录，不恢复团队 Key。

**Telegram（本期暂缓）**：平台架构仅规划两个单向通知机器人（用户通知与管理通知），**本期暂缓上线**（前端配置与绑定入口隐藏、相关路由与外发默认关闭，不阻塞本期上线）。既有边界保留：Token 仅由 Root 加密存储、脱敏展示；绑定用短时一次性挑战确认 Telegram 数字 ID，拒绝转发、过期、重放、跨账号和跨站；机器人不执行任何账户、余额或密钥操作。

**固定通知模板**：Root 在系统设置 → 运营 → Fixed notice templates 维护固定系统通知的中文和英文（`GET /api/adty/admin/notice-templates`，PAT `option:read`；`PUT /api/adty/admin/notice-templates/:key`，PAT `option:write`）。四段正文都不能空，中英文占位符必须一致，否则拒绝保存。没有自定义行时，发送仍用内置模板。发出的固定通知中文在前、英文在后。非 Root 不能保存。

**工单**：独立支持中心（`/support`；旧 `/profile#tickets` 锚点重定向至 `/support`）可创建、回复和上传图片。客户主动从聊天转工单才进入 `/support#new-ticket`。访客经登录或注册、必要的 OTP 验证后回到同一目标。取消 OTP 返回登录页，保留目标。认证成功后个人新建表单只打开一次，随后清除锚点；不自动建单或复制聊天文字、图片及关联信息。

个人充值、兑换记录和个人流水关联的工单只对本人及授权客服可见，团队业务关联团队共享工单，请求记录按请求发生时的付款方确定范围。个人、团队和不同业务记录的草稿与图片分开保存。分站客户可选择「向平台投诉」，在个人工单内跟踪处理结果。投诉保留原站点编号，由平台专办，不进入站长和员工的列表、通知或角标。站长使用个人范围或重放幂等请求也不能取得投诉、消息或图片。关站移交不重置平台投诉的经办人。

附件只收图片，校验类型、大小和像素，并去掉 JPEG/PNG 的附加元数据。图片先用原登录身份申请绑定本人、工单和图片的五分钟凭据，再由统一 API 客户端携带身份和凭据读取；不把凭据写进链接、Cookie 或浏览器持久存储。每次读取仍实时核对工单权限，审计写入失败不返回文件。客服内部备注不出现在客户接口。客服角色不增加调额、提现或 Key 权限。被移除的员工即使持有未到期凭据也不能再打开旧附件。预览关闭后释放本地图片地址。充值记录可带订单号提交工单，不带完整 Key。

**翻译**：正式动态译文由 Root 配置。相同内容复用；旧任务晚返回不能覆盖新版本；人工修改不被普通重试覆盖。失败时保留中文并标明英文未就绪。不扣客户或团队余额，不用客户 Key，不把翻译请求发回本站中转。Root 在系统设置 → 运维 → System translation 配置：平台模型或独立接口（OpenAI Chat Completions / Anthropic Messages，https 地址和密钥），模型、备用模型、超时、并发（`>= 1`）、单次字符上限（`1–2500`）、每日调用次数（`>= 1`）、备用模型重试次数（`0–2`）和是否启用。表单从已保存的配置读出来，保存只改动过的项；保存和「测试连接」各要一次重新验证。页面显示今天（`Asia/Shanghai`，北京时间 00:00 切日）的调用次数、失败次数和平均耗时。

**渠道状态监控**：在「系统设置 → 内容 → 渠道状态监控」中，Root 为每个分组选择监控模型和数据来源。单个或批量添加时按表单当前设置选择来源。官方同步开启时，首次加载和保存官方源后都要等推荐更新才能新增分组，其他设置仍可编辑。有可信、可直接绑定且无需指定区域的推荐源时默认选「官方来源」，否则选「真实请求」。官方同步关闭时可直接添加，默认选「真实请求」。推荐加载失败仍可手选。选择已暂停的来源时会提示管理员，不自动开启采集。两种模式都不额外调用模型。新增启用或重新启用的分组必须选择本组实际分配的模型。已启用的旧配置缺少模型时可保留，补齐前卡片的监控模型显示 `—`。

- **官方来源**（`official`）：绑定匹配的厂商服务组件，按同步结果显示状态和每小时的记录。即使没有用户请求也能积累记录。此模式不采集本站请求，平均延迟和成功率显示 `—`。
- **真实请求**（`traffic`）：按所选模型或整个分组统计本站请求。当前状态取自服务端对近期请求的判断，不从 24 小时成功率推断。样本不足时不报正常，但仍可报告连续失败。该判定到期后，未刷新的卡片显示「数据已过期」。
- **高级设置**：保留已有的混合监控（`hybrid`）和主动探活（`active`）。混合组的状态和上次检测时间取自官方采样，实测指标取自本站请求，每小时优先展示符合条件的本站请求记录。主动探活会消耗上游额度，只有打开 `console_setting.active_probe_enabled` 且分组设为 `active` 才会执行。分组状态取自有效的探活记录。原 `/group-health*` 路由仍返回 404。`uptime_kuma_enabled` 和 `uptime_kuma_groups` 沿用旧键名，不轮询外部 Uptime Kuma。
- **保存与停用**：`GET /api/option/monitor` 返回同一版本的设置和状态源。将 `expected_version` 和全部变更的 `values` 一次提交到 `PATCH /api/option/monitor`。出现 409 时先重新加载并核对其他管理员的修改。停用分组可保留历史模型，重新启用前可清理失效的次模型。启用任一监控或修改间隔均须通过目标校验。单独关闭开关不受失效模型阻拦。官方诊断暂时不可用时仍可关闭付费探活。修改显示名称不更换分组。新增绑定只能选择已启用的状态源。停用源保留旧引用，恢复前不展示该源的当前健康信息。厂商默认继承状态源，也可显式指定。每轮每个付费目标只调用一次选定的协议，不会因失败再调用聊天接口。
- **手动付费探活**：`POST /api/uptime/probe` 必须携带已确认的 `expected_version`。单组指定 `group_id` 和 `model`，全部执行须明确传 `all: true`。配置变化后重新核对目标再确认。手动可提前探测，主库记录发送时间，后续定时任务按新时间计算间隔。关闭页面不会撤销这次发送。自动类型按映射后的真实模型选择协议和间隔。控制台每次确认携带独立的 `Idempotency-Key` 请求头（最长 64 字节），同一次确认重试沿用原键。批量预检不通过时不发送。若执行中有目标未发送或结果未确认，HTTP 200 的 `partial: true` 表示需要核对 `results`。`sent: true` 表示可能产生费用，`probed` 只计已写入历史的结果。网络断开后，在同一标签页用原确认键重试。若首次请求未到达，重试可能真正发起付费探活。重新加载设置不清除待核对结果。先核对逐组结果，再决定是否单独重试。渠道能力、映射模型或出口配置变化后，重新核对付费目标。新目标不继承旧路线的成功样本。
- **新增厂商**：在官方状态源中填写稳定的 ID、平台标识和公开 HTTPS 地址。新增主机须经审核，在 API 环境变量 `ADTY_OFFICIAL_STATUS_HOSTS` 追加逗号分隔的精确主机名并重启。组件 JSON 填服务 ID 或名称，通用 JSON 填字段路径和状态映射（可用率为 0–1 的比例，必须标明周期），RSS/Atom 和云事件按实际产品及区域匹配。先测试获取再保存和绑定。修改来源前核对关联分组，先解除引用再删除。
- **区域和数据范围**：Codex API 区别于桌面端，Claude Code 区别于 Claude API。组件 JSON 与通用 JSON 不提供区域筛选。Vertex 和 Azure 在确认产品与区域前只建议来源，旧分组仍使用本站统计。AWS Bedrock 的 `us-east-1` 是模板，其他区域请使用相应的服务订阅。没有适用的公开状态源时保留本站模式。仅有公告时无事件不代表 100% 正常。源同步默认 5 分钟，过期默认 15 分钟，设置过期时间时应留出网络和重试时间。
- **用户展示**：`/model-status` 按组展示本地化名称、当前用户倍率、监控模型和分组状态。概览与渠道页使用相同的分组状态和实测成功率，用户不能切换数据来源。状态排序按卡片的当前状态。页首汇总只统计当前站点可见且状态有效的分组，显示「全部正常」「部分异常」或「全部异常」，不受厂商筛选影响。无数据或已过期的分组不参与汇总，全部无效时隐藏汇总。
- **实测指标与历史**：近 24 小时的平均延迟与成功率来自本站请求或已启用的主动探活。指标不可用时显示 `—`，升降序均排在最后。延迟按首字、响应、出图、任务、探活等类型分别排序。自动刷新开启时，实测指标到期会重新读取数据。状态条两端显示本次记录的起止时间，缺少有效记录的小时显示灰色。只有后台分组编辑可展示标注为模拟的预览。
- **内部统计** 本站模式与混合模式同时累计分模型与整组数据，切换统计范围只改变查询。接口保留小时汇总、延迟以及独立的本站健康判断。默认近 10 分钟连续 3 次失败判为波动、5 次异常、3 次成功恢复。低流量仍可判定连续故障。写入失败或关机未排空时，主库记录缺样范围并自动重试。主库还保留分钟索引代次及覆盖期限，以便在缓存整体丢失后识别受影响的范围。样本不完整时，受影响范围暂停展示比例和实时结论，直到缺样分钟离开统计窗口。Root 可查看请求量。模型广场不展示连通性。
- **升级**：先备份旧配置并关闭旧监控，在所有旧调度进程退出后再开启新版。付费总开关默认关闭。旧分组按线路名称及未改作其他产品的预设绑定，其他分组使用本站监控。未指定代表模型的旧分组统计整组。上线前检查分组的模型归属、服务组件、区域和开关。回退前关闭总监控并恢复旧配置，避免旧版本恢复定时付费调用。多实例部署要共享 Redis，单机无 Redis 时重启后历史重新累计。新版使用独立的 `adty:traffic:v3` 键，从升级后开始积累样本，旧记录自行过期。在途任务保留原插件版本。`plugins/factory-history.zip` 随程序嵌入本轮升级前的八个内置版本。只有注册表和数据库都没有目标版本时，才按精确版本读取归档。数据库读取失败或同版覆盖无效时先修复覆盖配置。

**持久审计（ISS-R1-0043）**：Bot、翻译配置、API Key 写操作、通知隐藏及兑换码冻结或取消，将脱敏审计 intent 与主库修改放在同一事务。完整 Key 读取必须先持久化审计再返回。独立日志库中断时保留原事件身份并重投，主库审计写入失败时回滚修改或拒绝放出 Key；关站外层事务回滚不会留下撤券成功日志。日后重投不重做业务操作。

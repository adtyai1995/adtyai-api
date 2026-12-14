# 上线检查清单

首期上线前逐条做完、打勾。部署本身按 [deploy.md](deploy.md)，这里只列部署之外要设、要测的事。括号里是后台的位置或配置键。

## 1. 部署和初始化

- [ ] 按 [deploy.md](deploy.md) 第 1–4 节初始化宿主机 `/opt/adtyai/data` 与 `/opt/adtyai/logs` 目录，确认 `adtyai-api` 按实际安全基线（`cap_drop: [ALL]`、`security_opt: [no-new-privileges:true]`、`tmpfs /tmp` 与可写数据/日志卷）正常启动；若同时部署香港边缘节点，核验 `adtyai-edge` 的 `read_only: true`、`/etc/nginx/adty-edge-ro` + `tmpfs /run/adty-edge` 目录分离与命名卷 `edge_cache:/var/cache/nginx`；`docker network inspect` 确认网关和 `TRUSTED_PROXIES` 一致，日志里没有 `TRUSTED_PROXIES is unset`。
- [ ] 配 Nginx 之前，配置独立随机且至少 32 字符的 `ADTY_SETUP_TOKEN`；用 SSH 隧道（`ssh -L 3000:127.0.0.1:3000 <服务器>`）打开 `http://localhost:3000`，输入一次性安装口令完成初始化向导，只建超级管理员。完成后清空部署中的安装口令并重建 API。
- [ ] 建好超级管理员后再按 deploy.md 第 5 节开放 Nginx 和防火墙；之后的后台设置都用正式域名登录后改。
- [ ] 生产环境统一锁定不可变 `sha-<7位>` 标签（`ghcr.io/adtyai1995/adtyai-api:sha-<7位>`、`ghcr.io/adtyai1995/adtyai-edge:sha-<7位>`），严禁使用 `:main` 或 `:latest`；GHCR 包的可见性和 deploy.md 第 3 节选的拉取方式一致。

## 2. 环境变量

- [ ] `SESSION_SECRET`、`CRYPTO_SECRET` 分开设、固定不改，`.env` 另存一份到密码管理器。
- [ ] `SESSION_COOKIE_SECURE=true` 和 `SESSION_COOKIE_TRUSTED_URL` 同时设。
- [ ] `ERROR_LOG_ENABLED=true`。
- [ ] `TRUSTED_PROXIES` 是 compose 网络的网关（默认 `172.30.0.1`）。

## 3. Nginx、Cloudflare 和防火墙

- [ ] `client_max_body_size 100m`。
- [ ] Cloudflare 网段是最新的（跑过一次 `update-cloudflare-ips.sh`），每周的定时任务已加。
- [ ] 防火墙规则生效：443 只放行 Cloudflare 网段，SSH 能连。
- [ ] Cloudflare 面板按 deploy.md 第 6 节设好。

## 4. 后台设置

### 品牌和站点

- [ ] 系统名称 `ADTY AI`。
- [ ] Logo 设成 `/adty-logo.png`（浅色底字标；留空则用默认 `/logo.png`）。
- [ ] ServerAddress 设成正式主站 HTTPS Origin（默认 `https://www.adtyai.com`）。
- [ ] API 地址：核对站点设置里的专用 API 地址（`adty_site_setting.api_base_url`，默认 `https://api.adtyai.com`）已填好（原内容设置里的 API 信息面板 `console_setting.api_info*` 已退役）。
- [ ] 顶栏导航关掉 Console（Rankings 排行榜已退役下线，About 覆盖壳已移除）。
- [ ] `docs_link` 保持为空（默认留空，顶栏的「文档」直接指向同域 `/docs/`）。

### 在线客服与工单

- [ ] 填写本站客服邮箱和备用联系方式，选择服务商或关闭。分站不继承主站客服；关闭聊天后仍能提交工单。公示期冻结接待方与联系方式，只有 Root 可带理由并经二次验证紧急关闭聊天。
- [ ] 按[在线客服部署和切换](live-chat.md)更新独立页、允许嵌入的来源和每个 API 节点。核对 `GET /api/adty/site` 的 `site_id`、服务商与 `chat_origin`。验证旧节点混跑和旧页刷新；全部升级后才在隔离站切换服务商。
- [ ] SaleSmartly：访客在首页、登录和注册页可匿名咨询；已登录个人、团队成员和独立员工也可咨询。两家服务商均对管理人员和 OTP、密码重置、账号安全等敏感页默认隐藏，不加载插件。父页只传 `project` 和窗口命令，不传身份或业务信息。支付或二次验证时隐藏，恢复前复核。支持中心列表和详情只有行内按钮，与其他页面右下角共用同一会话。
- [ ] 已登录客户主动转 `/support#new-ticket`；访客分别走登录和注册，验证 OTP 成功和取消。取消回登录页并保留目标，成功回跳只打开一次个人新建表单，关闭后刷新不重开，不自动建单或复制聊天文字、图片。订单和请求工单按付款方隔离草稿与图片。平台投诉仅平台接单，客户通知能打开原单，站长与分站员工不能查看或重放取回投诉。
- [ ] 站长在同一请求中保存客服、品牌、SEO、首页和法律条款。原值冲突、条款校验或审计意图写入失败时均不能部分保存，成功后再刷新缓存。
- [ ] 用两节点验证停用、解绑和重绑。`pending` 域的公开配置返回 404，保留激活探针。`active` 且 `desired_state` 为空兼容 `serve`；`desired_state=removed` 即返回 404，不等待云端清理。已关站保留的 `redirect_only` 网站域请求公开配置返回 403。403/404 均立即撤下旧聊天。
- [ ] 使用 Edge 的站点验证清单构建失败返回 503，旧 API 的 `200 + success:false` 纯错误体也按失败处理。环境已确认且切换完成才保留上次有效配置；恢复后核对完整清单及解绑结果。
- [ ] 核对公开 GET 超时 10 秒、展开复核与 SDK 确认共限 15 秒、会话保留期间每 15 秒复核。断网或 503 不视为关站；距最后成功复核满 5 分钟仍无有效结果，撤下聊天并尝试重新核对，恢复后只用新配置。
- [ ] Tawk.to：核对本站 property ID 和 widget ID。在国内网络验证未登录公开页挂件加载及 `en` / `zh_cn` 切换，登录、注册页和允许咨询的客户控制台使用直聊，支持中心仅行内直聊，支付时隐藏。演练旧版回退前核对旧版实际读取的双 ID，避免 `off` 或紧急停用的站点重新显示客服。
- [ ] **单独签署真实 SaleSmartly 项目验收**：逐站验证中英文、转人工、国内网络和手机图文收发。用同一浏览器不清存储，A 留消息与未读后退出，B 登录重开，另测跨标签退出、换 SID、刷新后退及主分站切换。销毁窗口或禁用登录客户不能证明匿名历史隔离。无实测证据或发生串话，禁止上线 SaleSmartly，关闭或切回已核验的本站 Tawk。

### 注册和登录

- [ ] 打开邮箱验证。
- [ ] 打开注册。
- [ ] 确认对外登录方式只剩账号密码、邮箱验证和 TOTP；Passkey / WebAuthn（含前后端与 `go-webauthn` 依赖）及第三方登录均已彻底移除，不要再去开 GitHub、Discord、LinuxDO、微信、OIDC、Passkey 或 Telegram 登录。
- [ ] 按上线站点安全策略核验 Turnstile 人机验证配置（开启时确认公钥/私钥配对与登录/注册页正常加载）。

### 额度和运营

- [ ] 货币显示 USD。
- [ ] 新用户额度 0。
- [ ] 余额不足提醒：后台系统设置表单已退役，默认沿用服务端全局开关，无需在运营设置页另行配置。
- [ ] 渠道亲和打开。
- [ ] **不要关数据导出**（DataExportEnabled），概览的数据依赖它。
- [ ] 流式保活：「系统设置 → 模型 → Global Model Configuration」打开「Keep-alive Ping」，间隔设 30 秒（初始是关、60 秒）。不开的话，推理模型等首字超过 125 秒会被 Cloudflare 以 524 断开。
- [ ] 认证防爆破与人机验证（全站已移除业务限流）：确认应用层不启用按用户/Key/模型的 RPM/TPM/并发限流；实测密码错误登录锁定窗口、邮箱 OTP 验证码与 2FA TOTP 的单挑战错试上限，并按站点需求核验 Turnstile 人机验证与 Root 开启 2FA 后高危操作强制仅实时 TOTP（禁止降级密码/备用码及 PAT）。

### 条款

- [ ] 在「系统设置 → 内容 → 多语言条款」（`adty_legal_setting.*`）填写用户协议和隐私政策的简体中文和英文正式文本（仓库只剩这两种语言包）；保存后即可自动开启 `/api/status` 的用户协议与隐私政策开关并在注册页显示必选勾选框。

### 支付

- [ ] 充值赠送：没有内置值，且主站与分站统一仅支持 **USDT**（支付宝与微信支付不提供充值赠送）。在独立入口「充值赠送」（`/recharge-bonus`，旧路径 `/system-settings/billing/recharge-bonus` 重定向至此）设主站 USDT 比例（`adty_topup_setting.method_bonus`，`rate` 是 0–1 的小数，如 0.025 = 2.5%）。主站启用 USDT 后，分站站长可在站长中心配置本站 USDT 赠送比例（原逐站授权 `PUT /api/adty/admin/sites/:id/bonus-methods` / `site_method_auth` 已移除）；金额档位已退役，不要再填 `bonus_rates`。
- [ ] 易支付单通道下单超时（`channel_timeout_seconds`）在「支付宝和微信支付」分区里设；所选通道不可用时直接提示切换，不做静默自动切换。
- [ ] 易支付通道：每个通道的支付宝、微信填好显示名称（如「支付宝1」「微信2」），钱包里按通道平铺成按钮；测试下单通过后再启用通道。

### 推广返佣

- [ ] 先设默认返佣比例、最低提现、USDT 各启用链的提现手续费（留空或填 0 免费）、人民币提现汇率（`adty_referral_setting` 的 `default_rate`、`min_withdraw_usd`、`usdt_network_fees`、`withdraw_cny_rate`），并核对主站返佣冻结期 `freeze_days`（`ReferralSetting.FreezeDays`，默认 `7` 天，可配 `0–90` 天；设 `0` 表示整点入账即刻可用）。
- [ ] 再打开推广开关。没设默认比例时打不开。
- [ ] 批量注册阈值（`batch_register_threshold`）先设 0，第 9 节真实 IP 验证通过后再改回 3。

### 兑换码

- [ ] 分站后台「兑换码」分区先设主站发行额度；没设额度时发不出主站用户码和分站保证金充值码（`site_margin`）。

### 运营

- [ ] Telegram 双 Bot：**本期暂缓（不阻塞上线）**。确认前端 Telegram 配置与绑定入口保持隐藏、路由默认关闭，生产 `.env` 中 `ADTY_TELEGRAM_ALLOW_NETWORK` 设为 `0`；待后续正式启用期再按双 Bot 规则单独联调。
- [ ] 系统翻译：在「系统设置 → 运营 → System translation」选平台模型或独立接口并保存，点「测试连接」通过；按需设每日调用上限。
- [ ] 模型探活：在「系统设置 → 内容 → 服务监控 / 模型探活」确认内置轻量模型/图片探活引擎的探活间隔（`console_setting.model_probe_interval_minutes`、`image_probe_interval_minutes`）与超时（`model_probe_timeout_seconds`），并执行一次手动探活确认渠道状态页（`/model-status`）与控制台概览展示正常（模型广场 `/pricing` 不展示连通性，不再轮询外部 Uptime Kuma）。原「系统设置 → 运营 → 分组健康」已退役，不再配置。

## 5. 邮件

- [ ] 发件走 Resend 或 Amazon SES。
- [ ] 正式主站域名 `adtyai.com` 配好 SPF、DKIM、DMARC。
- [ ] 用主站及分站测试邮箱分别收发中英文内置事务邮件（验证码、密码重置及关站迁移同封双语通知）：确认收件箱送达正常、未进垃圾箱且 SPF/DKIM/DMARC 校验通过，核对发件地址、中英文双语文案（按收件人语言偏好择一，迁站通知同封双语）、本站站名和按钮目标；分站 Logo 应来自本站，关闭图片后站名、验证码、链接仍可读。

## 6. 支付实测

- [ ] BEpusdt：金额匹配用 has_prefix、订单有效期 15 分钟、确认区块数设好、回调地址公网可达。
- [ ] BEpusdt：每条链小额实付一次，其中一次让回调在本地订单超时之后才到，确认不会自动入账而是进入 `/recharge-audit` 异常支付队列（`payment-orphans`）待人工核实凭证后处理。
- [ ] 易支付：每个通道测试下单、实付 ¥1、回调验签、补查、维护切换和恢复。

## 7. 推广和后台权限实测

- [ ] USDT 人工打款确认：核对原单网络、该链指定 USDT 合约、收款地址、实付净额、成功及所需确认数；同链同凭证跨财务域拒绝复用，不同链同哈希须各自提供已核实的原链转账。系统不代替人工查验链上回执。

- [ ] 用两个账号走完 点击 → 注册 → 充值 → 实付本金终态消费 → 当小时实时预估与整点小时批量结算（验证主站推广 `freeze_days` 与分站客户邀请 `observation_days` 默认 7 天冻结期按配置落库 `pending`/`covered` 并到期经整点 `RunReferralSettlementOnce` / `ReleaseAdtySiteInviteCommissions` 自动释放，设 0 天时即时可用；另验证风控停结账号入 `risk_held` 并可释放/作废） → 三种提现（转入余额 `balance`、USDT `usdt`、支付宝 `alipay`，均受 `withdraw_methods` / `withdraw_usdt_networks` 控制；支付宝收款码为选填，微信提现已移除；营业中分站站长上传打款凭证后释放冻结、无 72 小时冷却，关站后由主站推广财务接管代付） → 核验主站、分站及 Root 后台均无客户站内充值退款入口残留，并实测外部支付商异常支付/拒付事件在 `/recharge-audit` 异常队列中的凭证核查与结案流程。
- [ ] 推广管理（`/admin-referral`）的「佣金明细」与「后台操作记录」页签能对上这几步的每一笔佣金变动与审核记录（原「计佣任务」「佣金流水」前端页签已移除）。
- [ ] 建一个管理员，分别套用客服、运营、财务预设，确认菜单和接口都按权限放行。

## 8. 浏览器和客户端回归

登录会话使用独立 Cookie 名（`adtyai_refresh`、`adtyai_has_session`）与浏览器本地存储前缀（`adtyai:`），首次切换上线后用户需重新登录一次。

- [ ] 浏览器里实际走一遍：登录、退出、两个标签页同步登录（一个标签页登录后另一个跟着登录，退出同理）、切换浅色/深色（Light/Dark）主题后刷新还在。
- [ ] 一键导入实测：Cherry Studio、AionUI、DeepChat、AQBot。
- [ ] Claude Code、Codex CLI、Cherry Studio：流式输出、工具调用、提示缓存命中、思考模式、长上下文、图片输入。

## 9. 真实 IP、备份和日志

- [ ] 按 deploy.md 第 7 节做真实 IP 验证（用户设置里要打开「记录 IP」）。
- [ ] 真实 IP 验证通过之后，把批量注册阈值改回 3。
- [ ] 主库、配置了 LOG_SQL_DSN 时的独立日志库、/data 按 deploy.md 第 9 节使用同时间戳备份做恢复演练，确认 `/opt/adtyai/data` 与 `/opt/adtyai/logs` 权限正常且在 `cap_drop: [ALL]` + `no-new-privileges: true` 容器下正常写日志、缓存与上传文件；核对活余额、订单、账本、消费/审计日志与上传文件，确认失败不发布不完整组，最好在另一台机器上。另行核验 `BACKUP_KEYS_CERT` / `BACKUP_KEYS_REMOTE` 的独立加密密钥包与异地保管，按受控离线流程恢复原 `SESSION_SECRET` / `CRYPTO_SECRET` 并记录演练证据；数据库恢复成功不能代替密钥恢复演练。
- [ ] 数据保留：在「数据保留」页为各分类设保留期（API 日志和工单最低 90 天；订单及支付事件、资金流水永久不自动删；任务产物 `task_artifacts` 按平台默认保留，到期或注销账号均不自动删除；通知历史按永久保留排除自动清理）。主节点每 24 小时自动清理一次，跑完在「数据保留」页下方的「最近的清理记录」看每类删了多少（接口 `GET /api/adty/admin/data-retention/runs`）。

## 10. SEO

- [ ] 服务器地址是正式主站 HTTPS Origin（默认 `https://www.adtyai.com`）。
- [ ] 后台填好简体中文和英文的首页标题和描述。
- [ ] 打开英文首页和简体中文首页看网页源码：有标题、描述、canonical 和正文，没有 noindex。不把其他语言网址当成正式首页。
- [ ] 随便开一个控制台页面，源码里有 noindex。
- [ ] 用 Google 的富媒体搜索结果测试检查首页的 WebSite 数据。
- [ ] 在 Telegram 里发一次正式主站域名 `https://www.adtyai.com`，预览显示 ADTY AI 和描述。

## 11. 站长分站

部署按 [deploy.md](deploy.md) 第 11–12 节。

### 先填好 Cloudflare 和 Resend，做完实测

- [ ] Cloudflare 各项在后台「分站管理 → 设置」里填好：API Token（`adtyaicf.top` Zone 的 `SSL and Certificates Write`，账号的 `Turnstile Sites Write`；若启用中国大陆首页边缘加速需补充该 Zone 的 `Zone:DNS:Edit`）、Zone ID、Account ID、CNAME 目标（默认内置 `edge.adtyaicf.top`）、回源主机名（默认内置 `origin.adtyaicf.top`）、Turnstile widget 列表（每个的 id、site key、secret）。旁边不再显示「未配置」。
- [ ] Resend：API Key 填在「系统设置 → 邮件」（`ResendApiKey`）。营销中心已整块删除，不再需要营销发件地址、webhook 签名密钥或 Broadcast 配置。
- [ ] 上线前实测以下四项，结果记下来，任何一项不通先改代码再上线：
  - [ ] Cloudflare 自定义主机名：用 API 建一个（`ssl.method=http`），另一个域名的子域名 CNAME 过来，等 `status` 和 `ssl.status` 都是 active，curl 确认证书有效，记下用了多久。
  - [ ] Turnstile：把这个自定义域名加进 widget 的 domains，在这个域名上能过验证，后端校验通过、返回的 hostname 对。
  - [ ] 分站发件配置：在「站长中心 → 邮件配置」（`/site-owner/mail`）验证分站自有 Resend API Key 或自定义 SMTP（`PUT /api/adty/site/mail-config`、`POST /api/adty/site/mail-config/test`，原平台默认发件模式已退役），发一封测试邮件确认送达且 SPF、DKIM 通过。原托管 Resend 发件域名（`sender_domain_enabled` / `POST /api/adty/site/sender-domain`）与营销联系人/Broadcast 均已退役。
  - [ ] SSE：自定义域名下跑首字延迟 100 秒和 150 秒的流式请求，开 30 秒 ping 时都不断，关了 ping 时 150 秒那个报 524。

### 设置

- [ ] 在「分站管理 → 设置」配置至少一个已启用且含正数供货折扣的分站等级，并填好根域名后再打开分站总开关（已退役的全局供货倍率/下限、旧版加赠额外上限、旧版试用额度预算不再配置且拒绝写入）。
- [ ] 分站开站协议与平台级分站客户条款（`site_customer_terms`）均已退役，无需再配置；主站维护主站用户协议和隐私政策，各分站在「站长中心 → 站点设置」独立维护本站多语言条款（严格隔离、不回退主站条款）。
- [ ] 分站等级与推荐返佣策略：在「分站管理 → 设置」的「分站等级」里建好等级（最低客户累计净充值本金门槛、供货折扣、保证金要求，以及可选等级推荐返佣比例 `partner_referral_rate` 0–50%、无有效期；建议配置双 0 起始档位作为新开分站默认等级），并核对全局推荐返佣默认比例与冻结期 `partner_referral_freeze_days`（默认 7 天，可配 0–90 天）；要手动指定的站点在分站详情里固定等级。

### 走一遍

- [ ] 用测试账号：Root 创建分站（填写 `owner_username`/`owner_password` 创建全新独立纯管理端站长账号）→ 设全站倍率 → 在站长中心「充值赠送」配置本站 USDT 赠送比例 → 在分站注册客户 → 充值 → 调用（流式和非流式各一次）→ 核对当小时预估与整点小时结算后入账的可用收益和钱包流水 → 核验站长概览页等级升级进度（`GET /api/adty/site/tier-progress`，继续确认不返回 `topup_usd` 且隐藏 `operating` 钱包）及充值/转保证金/保证金充值码核销/Root 保证金调账后的双条件实时自动升降级（`RefreshAdtySiteAutoTier`） → 核验活跃分站收益提现保证金底线校验（`margin.Balance >= required_balance`，低于底线时拒绝，补足或 0 保证金档位放行）与 Root 带理由扣减保证金（`POST /api/adty/admin/sites/:id/margin/debit`，不扣穿冻结担保、站长可见理由并隐藏操作人 ID、触发实时重评） → 站长在「收益提现」页申请 USDT 收益提现，Root 在「分站管理 → 提现」标记打款中、记录打款 → 关站并把客户转回主站。每一步都核对一次「客户付 = 平台收 + 站长赚」；普通管理员创建/旧申请审批及旧站内自助申请均应被拒绝。
- [ ] 分站合作、一键审核开站与老站长推荐开站：确认主站公开 `/partner` 展示分站等级政策、支持自助提交站长账密（服务端 Argon2id 哈希存储、列表/响应绝不回传）并在主站开启邮箱验证时校验单次邮箱 OTP（`POST /api/adty/partner/send-email-code`，防枚举），提交成功后展示招商 Telegram；确认分站域名访问 `/partner`、`/docs/guides/partner`、`/docs/assets/guides_partner*.js` 与 `/api/adty/partner/*` 严格返回 404，分站 `/docs/` 搜索索引不含主站域名与分站合作内容且无 favicon 泄露；Root 在「分站管理 → 开站申请」查看 `SameSourceRisk` 同源风控信号，对自助申请单执行一键审核自动开站（`POST /api/adty/admin/partner-leads/:id/approve`，含二次验证、幂等键、可选初始保证金入账与不含明文密码的双语审核邮件，并兼容历史无凭据意向单手动开站）；确认老站长通过 `/partner?ref=<code>` 推荐开新分站后，按新站每小时终态净平台供货成本及「单站覆写 > 被推荐分站等级 `partner_referral_rate` > 全局默认 5%」优先级结算推荐返佣，按 `partner_referral_freeze_days`（默认 7 天）进入 `pending` 冻结期并在退款时优先冲减冻结行、到期经 `ReleaseAdtySitePartnerCommissions` 释放入收益钱包（仅见脱敏 `Site #ID`）；同时核验 Root 推荐返佣流水查询（`GET /api/adty/admin/sites/:id/partner-earnings`）、单笔冻结作废（`POST /api/adty/admin/partner-commissions/:id/void`）、停发时可选 `void_pending: true`，以及跨站客户注册 `partner_overlap` 与站长同收款账号提现 `partner_payout_overlap` 异常告警。
- [ ] 自定义域名：按两种 role 各加一个测试域名。`role=site` 的域名可浏览、登录、充值、管密钥并拒绝模型调用（403）；`role=base_url` 的 API 地址验证模型中转（`/v1`、`/v1beta`、`/mj`；Playground 已删除，`/pg` 应 404）及本站页面/探活接口，且禁止访问平台管理接口（403）。两种域名都要验证主站 Key、其他分站 Key 和未知 Host 的请求被拒绝。
- [ ] 邮件：分站客户的验证码、找回密码邮件，链接是分站地址，站名是分站站名；用伪造的 Host 请求找回密码，收到的链接仍然是用户所属站点的地址。
- [ ] 支付：分站客户用支付宝付款，付完回到分站钱包。
- [ ] 搜索引擎：没开 SEO 的分站，首页网页源码里有 noindex。
- [ ] 后台能看到 Turnstile widget 用量（每个 widget 已登记域名数 / 10）。原托管 Resend 发件域名已退役，分站改用自有 Resend API Key 或自定义 SMTP，不再验收托管发件域名名额。

### 中国大陆首页加速（选配，按 deploy.md 第 12 节）

- [ ] 在阿里云根域 `adtyai-fz.top` 默认线路添加一次 `_acme-challenge.adtyai-fz.top CNAME wild.acme.adtyaicf.top`；源站 `.env` 配置 `ADTY_EDGE_TOKEN` 与 `ADTY_EDGE_ALLOW_IPS`，将香港 VPS 公网 IPv4 写入 `/etc/adtyai/edge-ips.txt` 并执行 `sudo /opt/adtyai/update-edge-ips.sh` 刷新 Nginx 白名单与 UFW `adtyai-edge` 规则。
- [ ] 先在源站放行节点 IP，再启动香港节点并确认清单可达；客户 DNS 保持 Cloudflare。按 deploy.md 第 12 节步骤 D 在隔离环境完成 staging 联调后切回 production，确认泛域名正式证书 ready、全部 Edge 的实际握手证书链与探活正常，再保存节点 IP 接入大陆线路。已接流量的生产环境先回切 Cloudflare 后才能测试；失败保持 Cloudflare，不混用环境材料。核验节点镜像 sha 标签、只读资产与 tmpfs 运行目录分离、缓存卷、nginx -t、未知 Host 及 API 域名拒绝。
- [ ] 验证阿里云按用途分流：平台网站域名（`role=site`）存在 `default -> edge.adtyaicf.top` 与 `internal -> cn.adtyaicf.top`；平台 API 域名（`role=base_url`）仅存在 `default -> edge.adtyaicf.top`，不经香港节点。
- [ ] 验证站长自定义域名极简绑定（新域名先提域名再加 2 条默认线路 CNAME 即可生效、无需 TXT；跨站认领历史释放域名仍强验 TXT；可选中国大陆首页加速默认折叠、支持展开第 1 步 `_acme-challenge` 并行预签与「立即检测证书」、仅在域名 `active` 且证书 `ready` 后才展示第 2 步大陆 CNAME；自定义 API 域名不展示）、Root 后台「一键回切 Cloudflare」（将 `cn.adtyaicf.top` 安全切换为指向 `origin.adtyaicf.top`/`edge.adtyaicf.top` 的橙云 `CNAME` `proxied=true`；缺失合法回源目标时拒切并高优告警，绝不退化为指向死机香港 IP 的橙云 A 记录）/「切回香港边缘节点」（恢复全部已配置节点灰云 TTL 60s）、每分钟并发多节点 HTTPS SNI 探活与节点明细表（含开启「自动摘除故障节点与全挂回切」后的连续 3 次失败摘除、连续 2 次成功恢复加回/自动切回，并遵守管理员手动回切锁定；5–10 分钟稳定健康、15 分钟冷却窗及 Redis 故障只读降级为尚未实现的上线后演进项，不计入现行功能验收）。

## 12. 收尾

- [ ] 复核全部上线检查项无阻塞遗留，记录首期上线镜像 `sha-<7位>` 标签与回滚预案。

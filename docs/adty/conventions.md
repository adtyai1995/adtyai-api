# 全局约定（每个任务都遵守）

抄自实施方案 WhiteRelay（文中称「本计划」）v2.5 的第三节，标「v2.5」的是这一版改过的地方。文中的任务号和执行层决定都指本计划，「设计稿」指本计划依据的设计文档；这两份文档都不在仓库里。和原文只有一处不同：仓库是公开的，所以本机路径改成了通用写法（「Windows 仓库」、`<旧项目目录>`、`~/adtyai/...` 这类），也去掉了本机的用户名。

**约定 A：代码放哪、怎么命名**
- 后端新文件以 `adty_` 开头（`model/adty_*.go`、`service/adty_*.go`、`controller/adty_*.go`、`middleware/adty_*.go`），配置放 `setting/adty_setting/`。从旧项目移植的文件沿用旧名（如 `service/bepusdt.go`、`model/referral.go`），方便对照。
- 新表名 `adty_*`；移植的返佣表沿用 `referral_*`。所有新表在 `model/adty_migrate.go` 的 `MigrateAdtyTables` 里登记，只在主节点执行（`model/main.go:395` 调用它；`migrateAdtyTables` 只是给测试用的同名别名。上游迁移只在主节点跑，主节点判断在 `model/main.go:193`）。
- 新接口一律在 `router/adty-router.go` 的 `SetAdtyRouter`（router 包，可直接用未导出的 `handlePermissionRoute`）里注册。全新接口用 `/api/adty/...`；移植的沿用旧项目路径（`/api/user/bepusdt/*`、`/api/user/referral/*`、`/api/user/admin/referral/*`、`/api/user/admin/finance/*`、`/api/referral-assets/*path`）；易支付回调用 `/api/user/epay/notify/:channelId`（和上游的 `/api/user/epay/notify` 不冲突，gin 静态路由优先）。
- 每个接口都登记访问令牌规则（执行层决定 14）。删接口时同步删 `middleware/access_token_routes.go` 里的规则。
- 前端新功能放 `web/src/features/adty-*`；钱包里的新组件放 `web/src/features/wallet/adty/`；移植的沿用 `features/referral`、`features/admin-referral`、`features/recharge-audit`。
- 脚本放 `scripts/adty/`，工程文档放 `docs/adty/`。本计划、设计稿和调研材料不进仓库。
- 从旧项目取文件只读：在 WSL 的任务脚本里 `git -C <旧项目目录> show main:<路径>`（旧项目目录是旧项目在 Windows 上的本地仓库，WSL 里经 `/mnt/c/` 下的对应路径访问；实测能读，当前是 b3c2552f0），输出进日志再读。Windows 的 git 也能读，但 PowerShell 会把中文显示成乱码。不在旧项目里做任何修改。

**约定 B：改上游文件**
- 只加挂载点或做删除，不顺手重构。每改一个上游文件（包括上游的测试文件），在 `docs/adty/upstream-touchpoints.md` 记一行：文件、改了什么、为什么。
- 主要挂载点：`router/api-router.go`（`SetApiRouter` 末尾一行 `SetAdtyRouter(apiRouter)`）、`main.go`（`model.InitDB()` 前一行 PostgreSQL 检查，`authz.Init` 前一行开启后台权限，`go model.SyncOptions` 后一行 `service.StartAdty()`）、`model/main.go`（一行 `MigrateAdtyTables`）、`middleware/auth.go`（一行后台权限检查）、`controller/user.go`（注册、ManageUser、UpdateUser、登录响应各一行钩子）、`controller/option.go`（一段分组校验）、`model/log.go`（日志投影、TPM 计数）、`model/topup.go`（一行拒绝）、几个中转路由文件（限流）、`i18n/i18n.go`（加载 `adty.zh-CN.yaml`、`adty.en.yaml` 并将非正式语言归一到简体中文或英文）、`web/src/styles/theme.css`（主题）。其余见各任务。
- 正式语言仅保留简体中文与英文（与 `AGENTS.md` 一致）：前端仅保留 `en.json`、`zh.json`（既有键只增不删），后端仅保留上游 `zh-CN.yaml`、`en.yaml` 及其键值不动并附加 `adty.zh-CN.yaml`、`adty.en.yaml`；其余六种非正式语言包已删除并记入 [deleted-paths.txt](deleted-paths.txt)（见约定 E）。
- `web/src/routeTree.gen.ts` 由构建生成并已入库。增删路由后先跑 `bun run build` 重新生成，用 `git grep` 确认旧路由不在了，再跑检查，和改动一起提交。它带 `// @ts-nocheck`，类型检查发现不了里面的旧引用。冲突时也重新生成，不手工合。

**约定 C：钱**
- 计算一律用 `github.com/shopspring/decimal`（go.mod 已有），不用 float 直接加减和比较。新表金额列写 `type:decimal(20,8);not null;default:0`；decimal 读到 NULL 会报错，LEFT JOIN 查询要 COALESCE。
- 余额沿用上游额度整数：1 USD = 500000 额度。`QuotaPerUnit` 只接受 500000；保存其他值必须拒绝，已存的其他值加载时不生效，也不能在内存里改成另一个比例。入账额度 = (面额 + 加赠) × 500000，先 `.Floor()` 再转成整数。退款不能超过原单可退额度，不调用支付商退款 API；已消费部分只有主站明确授权时才能登记，差额和责任留在人工记录。旧「只退未消费本金」的句子若与本节或约定 I 冲突，以约定 I 为准。
- 余额不能变负：每个钱包请求都要先预扣，余额不够就拒绝；结算补扣最多扣到 0，没扣到的差额记入日志和账户短差记录，不暂停后续有余额时的新付费请求（见 features.md 的「余额下限」）。新写的扣费代码要走「预扣分摊 → `model.ApplyBillingSettlement` 结算」这条路，不要直接改余额，也不要用不执行余额下限准入的 `model.DecreaseUserQuota`。（原来的 `model.ChargeUserQuotaUpTo` 已在 `ISS-R4-0054` 删除：它唯一的生产调用在运行期不可达。）
- 显示：美元、人民币保留 2 位；USDT 按网关返回的位数原样显示。
- 支付商名：`bepusdt`、`adty_epay`。支付方式：`usdt.trc20`、`usdt.erc20`、`usdt.bep20`、`usdt.polygon`、`usdt.xlayer`、`alipay`、`wxpay`。
- 订单状态沿用上游 `top_ups.status` 的 `pending`、`success`、`expired`、`failed`（`common/constants.go:256-260`），新增 `canceled`、`refunded`；`canceled` 定义在 extended 模型里（`model/adty_topup_order.go:21`）。注意表名是 `top_ups`。
- 后台「货币显示」设为 USD（上线清单）。TOKENS 显示模式会改变金额含义（`controller/topup.go:148-155`，该文件多处按 `QuotaDisplayTypeTokens` 换算），这时报价接口直接拒绝（`service/adty_topup_quote.go:94`）。

**约定 D：权限和密钥**
- 我们的后台接口一律用 `handlePermissionRoute(adminGroup, 方法, 路径, authz.AdtyXxx, 处理函数)` 注册，`adminGroup` 挂 `middleware.AdminAuth()`；权限清单见任务 2.6，文中写作「区域·动作」。只有超级管理员能做的（系统设置里的页面、易支付通道的新增和密钥、管理员任免）用 `middleware.RootAuth()`（`middleware/auth.go:162`），访问令牌规则登记为 `option:read` 或 `option:write`。
- 存进 options 的密钥，键名必须以 `secret`、`Secret`、`Key`、`Token` 或 `api_key` 结尾，`GET /api/option/` 才会过滤掉（`controller/option.go:84-88`）。易支付通道的商户密钥存在通道表的 `merchant_key` 列（列名用 merchant_key，不用笼统的 key），字段带 `json:"-"`。
- 仓库是公开的：密钥、证书、服务器地址都不进仓库。
- AGPL：不删 LICENSE、NOTICE、THIRD-PARTY-LICENSES.md 和上游源文件头（`bun run copyright:check` 会查），不自称官方。公开页脚不放上游署名、源码链接和客服邮箱。

**约定 E：文案和语言**
- 正式语言只有简体中文 `zh-CN` 和英文 `en`。用户端、后台、站长和员工工作区、团队页、订单、资金说明、表单、错误、文档和站内通知都要覆盖这两种，不能只翻译菜单。内置邮件主题及正文统一使用英文。语言不改变美元记账、支付币种、站点或价格。
- `zh-TW`、`fr`、`ja`、`ko`、`ru`、`vi` 的语言包和文档站内容已删除，登记在 [deleted-paths.txt](deleted-paths.txt)，合并上游时不带回来。它们不是开放语言：选择器、首页、文档和验收不得出现这六种。浏览器偏好是中文时用简体中文，否则用英文；用户手动选择优先。
- 内容语言键和界面语言码不要混用。前端 i18next 正式界面语言码为 `zhCN`、`en`（`web/src/i18n/languages.ts`），内容键用 `zh-CN`、`en`。需要转换时走现有 `toContentLang()` / `toIntlLocale()`，不要再写一套映射。
- 控制台接口的提示用 `common.ApiErrorT(c, "英文原文")`，译文放前端语言包，键就是英文原文。新的正式文案必须写入 `en.json` 和 `zh.json`。`i18n:sync` 如果会重排与本次无关的键，不要把那次重排提交进去；只插入本次的键。
- 固定界面、订单状态和机器人通知沿用中英模板。获准的动态中文在保存时生成英文。失败时保留中文，并写明英文未就绪。邮件不翻译站长填写的站名、用户名和业务数据；金额、订单号、模型名、URL 和占位符由程序插入，不交给模型改写。
- 中转接口（/v1）的报错用 `i18n.T` / `i18n.Translate`，键常量写 `i18n/keys_adty.go`（`MsgAdtyXxx = "adty.xxx"`），正式译文写中文和英文。邮件复用翻译键时显式取英文。
- 改了上游 `t()` 原文的地方，按新文案加新键，旧键留着。
- 站名写 ADTY AI，正式语言（简体中文与英文）均不翻译。代码里引用 `common.AdtyBrandName` 和前端的 `ADTY_BRAND_NAME`，不要另写字面量（任务 8.9）。
- 对外名字（任务 8.9，2026-11-21 用户决定）：访客、调用 API 的人、上游服务商和浏览器开发者工具能看到的名字是 ADTY AI 或 adtyai（后端常量 `common.AdtyBrandName`、`AdtyBrandSlug`、`AdtyBrandURL`）。公开仓库是 https://github.com/adtyai1995/adtyai-api 。容器镜像是 `ghcr.io/adtyai1995/adtyai-api`。创作者只有 adtyai1995。说明文件只有简体中文和英文。**下面这些不改**：
  - Go 模块路径和 import 路径（`github.com/QuantumNous/new-api/...`）。这是编译路径，不是本产品仓库，也不是创作者；
  - 镜像里的二进制文件名 `/new-api`（Dockerfile）；
  - Redis 键和锁的名字（如 `new-api:wsmanager:...`、`new-api:channel_affinity:...`）和服务端日志；
  - 渠道类型「New API」（type 60，指另一种上游）；
  - 插件市场单独配置的插件包地址。它不是本产品仓库；
  - 只有后台看得到的占位文字；
  - 源码版权头、LICENSE、NOTICE、THIRD-PARTY-LICENSES.md。这些是许可证声明，不是创作者名单；
  - `scripts/adty/merge-upstream.sh` 使用的历史上游远程。那是合并来源，不是本产品仓库；
  - 公开页脚和关于页空状态不显示旧项目名称、旧仓库链接或贡献者说明，不要加回去。
  - `--help` 和系统更新检查指向本产品仓库与创作者 adtyai1995，不指向旧仓库。

**约定 F：测试**
- 先写测试并确认失败，再实现并确认通过，然后提交。
- 后端用 testify 的 require/assert。
- （v2.5）我们写的、要用数据库的测试一律连 PostgreSQL，统一用各包的 `adtyTestDB(t)`（文件 `adty_testhelper_test.go`，任务 2.1 起）：
  - 连接串读环境变量 `ADTY_TEST_PG_DSN`，没设就 `t.Skip` 并说明原因。按 `[R-30]`，GitHub Actions CI（`.github/workflows/ci.yml`、`.github/workflows/adty-ghcr.yml`）与本地检查脚本 `scripts/adty/check.sh` 不连数据库：后端运行三个 Go 模块的 `go vet` + `go build` 及无 DB 依赖的 `relaykit`/`tokenkit` 纯单测（`go test ./...`），前端运行 `install`、`check-plugins`、`typecheck`、`build`、`docs-site` 构建校验、`lint` 基线棘轮、`i18n` 检查、`copyright` 基线棘轮、`check-docs`；本地 PostgreSQL 18 数据库测试与验收按需在设置了 `ADTY_TEST_PG_DSN` 的环境中显式执行。验收读取连接实例的 `server_version_num` 并记录，要求 180000 <= server_version_num < 190000，逐一核对实际连接及具名断言。
  - 每个测试建一个随机名字的 schema，连接时用 `search_path` 指向它，测试结束删掉。`go test` 会同时跑多个包，各测试互不干扰。
  - 单个测试若临时切换数据库，应在测试内切库并在清理阶段恢复数据库类型与列名状态；历史上基于 `adtyTestDB` 的测试辅助及上游测试文件已按 `[R-30]` 清理并登记在 [deleted-paths.txt](deleted-paths.txt)，后续按需新增本地数据库测试时仍遵守按测试隔离 schema 并完整还原的约束。
- 历史自动化测试文件（含原上游内存 SQLite 单测与早期删表回归测试）已按 `[R-30]` 统一清理并登记在 [deleted-paths.txt](deleted-paths.txt)；后续如有新增特征测试或合并上游时带回的测试，不得破坏已改动的上游代码，也不作为 ADTY PostgreSQL 18 验收替代证据。
- 前端测试放模块内的 `__tests__/`；新源文件带 AGPL 文件头（`bun run copyright`）。检查只要求文件头里有 QuantumNous、AGPL 和 `support@quantumnous.com`，空行和换行不影响构建。断言文件存在与否用 `node:fs`（`readFileSync`、`existsSync` 加 `import.meta.dirname`，上游 `theme-boot-script.test.ts:19-31` 就是这样写的），不用 `import.meta.glob`（类型检查不认）。
- 每个任务结束都跑 `scripts/adty/check.sh`（任务 0.3），不允许新增失败；`docs/adty/baseline.md` 里记录的基线失败不算。

**约定 G：提交**
- 提交信息：`feat(范围): …`、`fix`、`test`、`docs`、`ci`、`chore(delete): …`。删除功能单独提交，写清楚删了什么。
- 每个任务至少一个提交，一个提交只做一件事。

**约定 H：开发环境（v2.5：仓库在 Windows，WSL 只用来测试）**
- 仓库放在 Windows 上的一个目录里（下文的「Windows 仓库」），WSL 里经 `/mnt/c/` 下的对应路径访问同一个目录。改代码、git、推送都在 Windows 上做，用 Windows 的 git 和 gh（gh 使用 adtyai1995 账号登录）。设计文档放在 Windows 上仓库以外的目录里，不进仓库。派出去的子代理同样遵守。
- 换行：克隆时设 `core.autocrlf=false`、`core.eol=lf`（只写进这个仓库自己的 .git/config），工作区的文件和仓库里的字节完全一样，都是 LF。Windows 上 git 的系统默认是 `autocrlf=true`，不改的话，没写明换行的文件（测试数据、Dockerfile、.txt）会变成 CRLF，到了 WSL 里测试会失败。编辑器和代理的文件工具都保持 LF；不要用 PowerShell 的 Out-File、Set-Content 写仓库文件。
- 仓库局部提交身份固定为 `adtyai1995 <358059270+adtyai1995@users.noreply.github.com>`（写入本仓库 `.git/config` 或通过 `git -c user.name=adtyai1995 -c user.email=358059270+adtyai1995@users.noreply.github.com commit …` 指定，不改 Windows 全局 git 配置）。
- WSL（实测）：WSL2，发行版 `Debian`（Debian 13），systemd 已开，16 核、15 GiB 内存。只用来装依赖、构建、测试；WSL 里只跑只读的 git 命令（`git log`、`git diff`），暂存、提交都在 Windows 上做。
- 测试副本：WSL 里的 `~/adtyai/mirror/main` 是仓库的副本。`node_modules`（1.6 GB）和 `web/dist` 只放在副本里，Windows 仓库里不放：从 WSL 读写 /mnt/c 很慢（[Microsoft 文档](https://learn.microsoft.com/windows/wsl/filesystems)）。每次运行前用 rsync 把 Windows 仓库同步过去：跳过 .git、node_modules、web/dist，Windows 上删掉的文件副本里也删。
- 怎么跑：命令写成 bash 脚本，`wsl.exe -d Debian -- bash -l ~/adtyai/bin/wrun.sh <任务名>`。它先同步副本、确认测试用的 PostgreSQL 已启动，再在副本目录里运行，输出写进日志文件。`-l` 让 bash 读 `~/.profile`，PATH 和环境变量都写在那里。check.sh 拒绝在 /mnt 下运行，防止依赖装进 Windows 仓库。
- 会改仓库文件的命令（`bun run build` 重新生成 `web/src/routeTree.gen.ts`、`bun run i18n:sync`、`bun run copyright`、`bun add` 改 package.json 和 bun.lock）在副本里跑完，用 `bash ~/adtyai/bin/adty-pull.sh <路径...>` 把这些文件拉回 Windows 仓库，再在 Windows 上提交。
- 只用 Linux 版的工具：WSL 的 PATH 末尾带着 Windows 的目录，里面有 Windows 版的 node、npm、git、gh。任务 0.1 装的 Linux 版排在它们前面；`check.sh` 开头检查 `git go bun node npm gh rg` 都不在 /mnt/c 下，否则直接退出。Windows 版的 node、npm、bun、go 不要在仓库里跑。
- 在 WSL 里起的服务，用 Windows 的浏览器打开 `http://localhost:<端口>`（WSL2 默认把 localhost 转发过来）。
- 网络（实测）：proxy.golang.org 和 sum.golang.org 连不上，Go 改用 goproxy.cn；校验和数据库也经它代理，GOSUMDB 不用改。github.com、npm 仓库、bun.sh、nodejs.org、Debian 源都能连。
- 下载慢或失败时走代理：Windows 上的代理是 127.0.0.1:10808（HTTP、SOCKS 都行），用 `bash ~/adtyai/bin/with-proxy.sh <命令>` 重跑。实测这个代理只监听 Windows 的 127.0.0.1，而 WSL 现在是 NAT 网络模式，WSL 里的 127.0.0.1 指 WSL 自己，所以 WSL 暂时用不了它。要用的话二选一：在代理软件里打开「允许局域网连接」，脚本会改走 Windows 主机在 WSL 网络里的地址；或者把 WSL 改成镜像网络模式（`%USERPROFILE%\.wslconfig` 里写 `[wsl2]` 和 `networkingMode=mirrored`，再 `wsl --shutdown`）。两种都改你机器上的设置，由你来定。
- WSL 实例在没有 wsl.exe 连着时会自动停；/tmp 是内存盘，停一次就清空。中间结果和日志放 `~/.cache/`，不放 /tmp。
- 测试使用自己的隔离 PostgreSQL 实例和独立数据库或 schema，配置 `ADTY_TEST_PG_DSN`。连接后记录 `server_version_num`，要求主版本为 18。主库及配置的独立日志库均在隔离的 PostgreSQL 18 上验收。保留上游 SQLite、MySQL 兼容代码和已有单测，只用于避免破坏上游资产，不作为 ADTY 验收证据；缺失、未执行或失败不阻塞验收。资金集成验证必须用真实 PostgreSQL 和真实 Redis，并覆盖进程重启、缓存丢失、并发和故障恢复。系统自带的正式 PostgreSQL、Redis 服务和生产数据卷不用于测试。已有数据目录升级主要版本时，必须另建目录迁移并核对账目，不能直接换镜像启动。
- Docker 没装：镜像在 GitHub Actions 里构建；做 10.1 时如果要在本地试跑 compose 再装（要 sudo）。
- 检查脚本 `bash scripts/adty/check.sh`（在副本里跑，仅运行编译与静态门禁，不执行自动化测试）：`--backend` 跑三个 Go 模块（根模块、relaykit、tokenkit）的 `go vet` 和 `go build`；`--frontend` 依次跑 `bun install --frozen-lockfile`、`make check-plugins`、`bun run typecheck`、`bun run build`、`node scripts/adty/ratchet.mjs lint`、`web/scripts/adty/i18n-check.mjs`、`node scripts/adty/ratchet.mjs copyright` 和 `make check-docs`；不带参数两个都跑。脚本开头 `set -euo pipefail`，任何一步失败就停。
- 单测：后端 `GOWORK=off go test ./model -run TestXxx -count=1`；前端在 `web` 目录 `bun run test -- <文件名>`；都写进任务脚本，经 wrun.sh 在副本里跑。

**约定 I：已确认产品边界**

本节覆盖全平台审查方案里已经确认、且和旧 WhiteRelay 句子冲突的规则。冲突时以本节为准，不得用较宽松的旧句子绕过资金或安全约束。

- 站长不可更换。Root 开站时通过 `owner_username`/`owner_password` 创建全新独立纯管理端站长账号（不再从主站已有用户挑选 `user_id`）并固定唯一站长，转让、交接写接口和前端入口都必须拒绝。关站时客户和仍存续的团队迁入主站；负责人已退出而关闭的团队不复活。历史交接记录只解释旧订单的财务归属，不能作为新的交接入口。
- 站长界面只显示收益和保证金。经营钱包继续记账，但不出现在站长页面，站长充值汇总接口返回 403。
- 分站客户的一级邀请佣金单独记账，不进主站 `referral_*`，也不进站长收益提现。成立时先冻结本站收益；收益不够时，只在 Root 已授权的保证金周期额度内冻结。两边都不够就保持待覆盖，不能转余额，也不能提现。转到站内余额时，扣掉对应冻结并在同一事务里加可消费额度。站点营业期间现金提现由该站站长审核；站点关闭后存量分站客户邀请佣金提现由具备主站推广读取、审核与打款权限的主站推广财务席位（含 Root）承接审核与打款；外部打款仅为支付宝或 USDT。提交、驳回、撤销或打款失败都不释放冻结。外部打款只有标记打款完成后，才把冻结退回原来源。退款按已完成本金比例：还冻着的释放，已转余额的冲回用户余额，已外部打款的只记追偿。最低额、手续费和人民币汇率未保存时拒绝现金方式，不抄 `adty_site_withdraw.*`，也不调用 `Referral.CreateWithdrawal`。
- ADTY 的正式运行、部署、资金测试和验收只使用 PostgreSQL，不使用 SQLite 或 MySQL。主库和独立日志库均使用 PostgreSQL 18，验收分别核对服务端版本。已有数据目录升级主要版本时，必须另建目录迁移并核对账目，不能直接换镜像启动。仓库保留上游 SQLite、MySQL 兼容代码和已有单测，只用于避免破坏上游资产，不作为验收证据。这些测试缺失、未执行或失败，不阻塞 ADTY 验收。
- 全平台只有一种充值额度兑换码。优惠码已整条删除，报价和下单不再接受优惠码；升级库里的旧优惠码表和行原样保留，不读不写。兑换码不是优惠加赠，也不产生渠道赠金或邀请佣金。
- 团队只有一个负责人，不能转让。负责人退出或注销时关闭团队，共享余额保留，不自动退款或分给成员。绑定的 Key 只扣团队共享余额。主站团队最终价 = 主站当前分组售价 × 团队折扣（`0 < discount <= 10`，最多 4 位小数）；分站团队定价基准为供货价，最终价 = `max(供货价, 供货价 × 分站团队倍率)`，分站团队倍率限定为 `1.0x–10.0x`（最多 4 位小数），不得低于供货价下限，配置低于下限时直接拒绝（`ErrAdtySubsiteTeamDiscountBelowFloor`）；计费时遇到非法折扣或倍率亦在预扣前拒绝。
- Telegram 只有两个通知机器人：用户通知、管理通知。Token 仅 Root 配置，加密保存、脱敏展示，变更走二次验证。绑定不复用 Telegram OAuth，也不能登录、找回密码或充当二次验证。机器人不能查询或修改账户、余额、Key、退款或提现。
- 工单附件只允许图片。客户接口不能返回内部备注。客服身份不授予退款、调额、提现、Key 或钱包权限。
- 系统翻译是平台任务。不扣客户、团队或站长余额，不用客户 Key，不递归调用本站中转。旧任务晚返回不能覆盖新版本，人工修改不能被普通重试覆盖。
- 原分组健康监控及 `/group-health*` 路由（含 `/api/adty/groups/health`、`/api/adty/admin/group-health*`）已退役并返回 410 Gone，现由主节点内置轻量模型/图片探活引擎替代（不再轮询外部 Uptime Kuma，且模型广场 `/pricing` 不展示连通性）。仍须遵守既有监测边界：无样本、新建项或探活停止时显示暂无数据，不伪造 100% 或绿色；客户侧拒绝不计为上游故障；监控/探活数据不能自动改 Key 分组，也不能暴露上游渠道密钥、地址或凭据。
- 不建设公开平台服务状态页、用户消费分析报表、旧版上游兑换码批次系统（统一充值额度兑换码 `adty_vouchers` 支持单张与原子批量签发 1–100 张）、配置一键恢复、桌面客户端发布，以及 Telegram 内充值、登录、Mini App 或 Key 管理。已有相关代码只能隔离或退役，不能当成新需求已完成。

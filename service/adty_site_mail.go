package service

import (
	"context"
	"crypto/subtle"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

func mailTextHasHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func mailTextHasLatin(text string) bool {
	for _, r := range text {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// Lang returns the HTML document language attribute ("zh-CN" or "en") for
// transactional emails rendered through templates/transactional.gohtml.
func (m AdtyMailMessage) Lang() string {
	for _, candidate := range []string{m.ActionLabel, m.Footnote, m.Title, m.Intro} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if mailTextHasHan(candidate) {
			return i18n.LangZhCN
		}
		if mailTextHasLatin(candidate) {
			return i18n.LangEn
		}
	}
	for _, p := range m.Paragraphs {
		if mailTextHasHan(p) {
			return i18n.LangZhCN
		}
	}
	return i18n.LangEn
}

// FallbackLinkLabel returns the localized copy-link label displayed beneath
// the primary CTA button in templates/transactional.gohtml.
func (m AdtyMailMessage) FallbackLinkLabel() string {
	if label := strings.TrimSpace(m.ActionLabel); label != "" {
		hasHan := mailTextHasHan(label)
		hasLatin := mailTextHasLatin(label)
		if hasHan && hasLatin && strings.Contains(label, " / ") {
			return "或者复制此链接到浏览器打开 / Or copy this link into your browser:"
		}
		if hasHan {
			return "或者复制此链接到浏览器打开："
		}
		if hasLatin {
			return "Or copy this link into your browser:"
		}
	}
	if m.Lang() == i18n.LangZhCN {
		return "或者复制此链接到浏览器打开："
	}
	return "Or copy this link into your browser:"
}

// 站点品牌、系统邮件的发件人和站长发件域名（任务 11.3）。
// 链接和站名一律从站点表取（AdtySiteForUser、AdtySiteForRequest、AdtySiteBaseURL，见 adty_site_resolve.go），
// 不读 Host 头之外的请求数据（执行层决定 28）。

// adtyPlatformSender 是全局的系统邮件发件地址：Resend 用 ResendFrom，SMTP 用 SMTPFrom。
func adtyPlatformSender() (string, string) {
	common.OptionMapRWMutex.RLock()
	provider, resendFrom := common.OptionMap["EmailProvider"], common.OptionMap["ResendFrom"]
	smtpFrom, smtpAccount := common.SMTPFrom, common.SMTPAccount
	common.OptionMapRWMutex.RUnlock()
	if provider == "resend" {
		if parsed, err := mail.ParseAddress(strings.TrimSpace(resendFrom)); err == nil && parsed != nil {
			return strings.TrimSpace(parsed.Address), provider
		}
	}
	from := strings.TrimSpace(smtpFrom)
	if from == "" {
		from = strings.TrimSpace(smtpAccount)
	}
	if parsed, err := mail.ParseAddress(from); err == nil && parsed != nil && strings.TrimSpace(parsed.Address) != "" {
		return strings.TrimSpace(parsed.Address), provider
	}
	return from, provider
}

// adtyFormatSender 写成「站名 <地址>」。站名只有字母、数字、空格和常见标点时不加引号（和平台的 ResendFrom 写法一致），
// 否则交给 net/mail 按 RFC 5322 加引号或编码。
func adtyFormatSender(name, address string) string {
	plain := name != ""
	for _, r := range name {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" -_!#$%&'*+/=?^`{|}~", r)) {
			plain = false
			break
		}
	}
	if plain && strings.TrimSpace(name) == name {
		return name + " <" + address + ">"
	}
	return (&mail.Address{Name: name, Address: address}).String()
}

// AdtySenderFor 是系统邮件的发件人：站点开了站长发件、发件域名在 Resend 验证通过，并且全局用 Resend 发信时，
// 用「站名 <noreply@站长发件域名>」；否则用「站名 <全局发件地址>」。SMTP 只能用全局发件地址，只换显示名。
func AdtySenderFor(site *model.AdtySite) string {
	name := AdtyBrandFor(site).Name
	if site != nil {
		if cfg, found, err := loadAdtySiteMailConfig(site.Id); err == nil && found && cfg != nil &&
			(cfg.Provider == "" || cfg.Provider == model.AdtySiteMailProviderPlatform) &&
			strings.TrimSpace(cfg.SenderName) != "" {
			name = strings.TrimSpace(cfg.SenderName)
		}
		if strings.TrimSpace(name) == "" {
			name = AdtySiteDisplayHost(site)
		}
	}
	platform, _ := adtyPlatformSender()
	return adtyFormatSender(name, platform)
}

// AdtySendSiteEmail 用站点的发件配置发一封系统邮件；site 为 nil 时和上游 SendEmail 一样。
func AdtySendSiteEmail(site *model.AdtySite, subject, receiver, content string) error {
	return AdtySendSiteEmailWithContext(adtyBackgroundContext(), site, subject, receiver, content)
}

func AdtySendSiteEmailWithContext(ctx context.Context, site *model.AdtySite, subject, receiver, content string) error {
	if site == nil {
		return common.SendEmail(subject, receiver, content)
	}
	if !adtyUsesDefaultDeliverSiteEmail() {
		return AdtyDeliverSiteEmail(site, subject, receiver, content)
	}
	return sendSubsiteConfiguredEmailWithContext(ctx, site, subject, receiver, content)
}

func startAdtySiteCloseMailRetryTask() {
	RunAdtyTickerTask("site_close_mail_retry", 2*time.Minute, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		if err := RunAdtySiteCloseMailRetryOnce(time.Now()); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("site close mail retry task: %s", err.Error()))
		}
	})
}

func adtyMailWhen(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).In(adtyFixedBusinessLocation()).Format("2006-01-02 15:04 MST")
}

func adtyMarkupRaisedDetail(raised []model.AdtySitePrice, lang string) (string, int64) {
	isZh := isChineseMailLanguage(lang)
	parts := make([]string, 0, len(raised))
	var at int64
	for _, row := range raised {
		group := row.Group
		if group == "" {
			if isZh {
				group = "继承默认倍率的分组"
			} else {
				group = "groups using the default multiplier"
			}
		}
		if modelName := strings.TrimSpace(row.Model); modelName != "" {
			group = group + " / " + modelName
		}
		next := row.Markup
		parts = append(parts, group+" → "+next.String())
		if row.UpdatedAt > at {
			at = row.UpdatedAt
		}
	}
	sep := "; "
	if isZh {
		sep = "；"
	}
	return strings.Join(parts, sep), at
}

// adtyNotifySiteMarkupIncrease 给 k 变高的客户发邮件。
func adtyNotifySiteMarkupIncrease(site *model.AdtySite, userId int, raised []model.AdtySitePrice) {
	if site == nil || len(raised) == 0 {
		return
	}
	detailEn, at := adtyMarkupRaisedDetail(raised, i18n.LangEn)
	detailZh, _ := adtyMarkupRaisedDetail(raised, i18n.LangZhCN)
	notifyRetailIncrease(site, userId, detailEn, detailZh, at)
}

// MigrateAdtyGroup sends notifications only after all rules and keys commit.
func MigrateAdtyGroup(from, to string, actor int) (model.AdtyGroupRefs, error) {
	moved, err := model.MigrateAdtyGroup(from, to, actor)
	if err != nil {
		return moved, err
	}
	for _, increase := range moved.RetailRaises {
		site, err := GetAdtySite(increase.SiteID)
		if err != nil {
			common.SysError(common.LogText("load site %d customers for mail: %s", increase.SiteID, err.Error()))
			continue
		}
		var en, zh []string
		if increase.SourceRaised {
			en = append(en, "Prices increased for personal keys moved from "+from+" to "+to+".")
			zh = append(zh, "从 "+from+" 迁移至 "+to+" 的个人 Key 价格已提高。")
		}
		if increase.TargetRaised {
			en = append(en, "Prices increased for existing personal keys in "+to+".")
			zh = append(zh, to+" 分组原有个人 Key 的价格已提高。")
		}
		notifyRetailIncrease(site, 0, strings.Join(en, " "), strings.Join(zh, ""), increase.EffectiveAt)
	}
	return moved, nil
}

func notifyRetailIncrease(site *model.AdtySite, userId int, detailEn, detailZh string, at int64) {
	name := AdtyBrandFor(site).Name
	when := adtyMailWhen(at)
	actionURL := AdtySitePublicBaseURL(site)
	msgEn := AdtyMailMessage{
		Title:       "Prices on " + name + " have increased",
		Intro:       "New pricing: " + detailEn,
		Paragraphs:  []string{"The new pricing applies to requests accepted from " + when + ". Previously accepted requests and tasks keep their original price."},
		ActionLabel: "Sign in", ActionURL: actionURL,
	}
	msgZh := AdtyMailMessage{
		Title:       name + " 价格上调通知",
		Intro:       "新定价：" + detailZh,
		Paragraphs:  []string{"新定价将适用于自 " + when + " 起受理的请求。此前已受理的请求与任务仍按原价格计费。"},
		ActionLabel: "前往登录", ActionURL: actionURL,
	}
	var users []model.User
	if userId > 0 {
		if user, err := model.GetUserById(userId, false); err == nil {
			users = []model.User{*user}
		}
	} else {
		users = adtySiteCustomerUsers(site.Id)
	}
	for i := range users {
		if isChineseMailLanguage(AccountMailLanguageForUser(&users[i])) {
			adtySendSitePricingMail(site, &users[i], msgZh)
		} else {
			adtySendSitePricingMail(site, &users[i], msgEn)
		}
	}
}

func adtySendSitePricingMail(site *model.AdtySite, user *model.User, message AdtyMailMessage) {
	if user == nil || strings.TrimSpace(user.Email) == "" || AdtySendSiteEmailAsync == nil {
		return
	}
	AdtySendSiteEmailAsync(site, message.Title, user.Email, AdtyRenderMail(site, message))
}

// adtyNotifySiteCostFactorPending 在提高 d 写入待生效时通知站长，不把新系数当成已经生效。
// 平台向站长发送的管理通知固定使用平台发信通道（site = nil），不走分站自有发件域。
func adtyNotifySiteCostFactorPending(site *model.AdtySite) {
	if site == nil || site.PendingCostFactor == nil {
		return
	}
	owner, err := model.GetUserById(site.OwnerUserId, false)
	if err != nil {
		common.SysError(common.LogText("load site %d owner for pending cost factor mail: %s", site.Id, err.Error()))
		return
	}
	var msg AdtyMailMessage
	if isChineseMailLanguage(AccountMailLanguageForUser(owner)) {
		msg = AdtyMailMessage{
			Title: "站点供货折扣即将调整",
			Intro: "您的站点供货折扣将于 " + adtyMailWhen(site.PendingCostFactorAt) + " 调整为 " + site.PendingCostFactor.String() + "。在此之前仍按当前折扣执行。",
		}
	} else {
		msg = AdtyMailMessage{
			Title: "Your site cost factor will change",
			Intro: "Your site cost factor will change to " + site.PendingCostFactor.String() + " on " + adtyMailWhen(site.PendingCostFactorAt) + ". Until then the current factor applies.",
		}
	}
	adtySendSitePricingMail(nil, owner, msg)
}

// adtyNotifySiteCostFactor 给站长发邮件，说明当前生效的 d。
// 平台向站长发送的管理通知固定使用平台发信通道（site = nil），不走分站自有发件域。
func adtyNotifySiteCostFactor(site *model.AdtySite) {
	if site == nil {
		return
	}
	owner, err := model.GetUserById(site.OwnerUserId, false)
	if err != nil {
		common.SysError(common.LogText("load site %d owner for cost factor mail: %s", site.Id, err.Error()))
		return
	}
	factor, ok := AdtySiteCostFactor(site)
	if !ok {
		factor = decimal.Zero
	}
	var msg AdtyMailMessage
	if isChineseMailLanguage(AccountMailLanguageForUser(owner)) {
		msg = AdtyMailMessage{
			Title: "站点供货折扣已调整",
			Intro: "您的站点供货折扣当前已更新为 " + factor.String() + "。",
		}
	} else {
		msg = AdtyMailMessage{
			Title: "Your site cost factor changed",
			Intro: "Your site cost factor is now " + factor.String() + ".",
		}
	}
	adtySendSitePricingMail(nil, owner, msg)
}

// 支付跳回（任务 11.3，执行层决定 30）。易支付的 return_url 一律是主站的 /pay/result/<订单号>.<签名>：
// 网关会往 return_url 后面加自己的参数，所以不带 query；签名防止拿别人的订单号探测订单属于哪个站。
// 分站客户在主站没有登录会话（会话按 Host），这里不能靠登录判断订单归属，靠的是签名：只有我们生成的地址才会跳。

const adtyPayResultPath = "/pay/result/"

func adtyPayResultSignature(tradeNo string) string {
	return common.GenerateHMAC("adty-pay-result:" + tradeNo)[:16]
}

// AdtyPayResultURL 是给易支付的 return_url。
func AdtyPayResultURL(tradeNo string) string {
	return AdtySiteBaseURL(nil) + adtyPayResultPath + tradeNo + "." + adtyPayResultSignature(tradeNo)
}

// AdtyPayResultURLForHost returns a signed pay-result return URL that preserves
// the main-host session when a site owner starts margin top-up on the main host.
func AdtyPayResultURLForHost(tradeNo string, preferMainHost bool) string {
	if !preferMainHost {
		return AdtyPayResultURL(tradeNo)
	}
	payload := tradeNo + ".main"
	return AdtySiteBaseURL(nil) + adtyPayResultPath + payload + "." + adtyPayResultSignature(payload)
}

// AdtyPayResultTarget 是 /pay/result/<订单号>.<签名> 要跳到的地址：签名对、订单存在时，跳订单所属用户的站点的
// 钱包并带上订单号；其余一律跳主站钱包，不带订单号。
func AdtyPayResultTarget(token string) string {
	fallback := AdtySiteBaseURL(nil) + "/wallet"
	// 订单号本身可能带点：签名是最后一段
	dot := strings.LastIndex(token, ".")
	if dot <= 0 {
		return fallback
	}
	payload, signature := token[:dot], token[dot+1:]
	if subtle.ConstantTimeCompare([]byte(signature), []byte(adtyPayResultSignature(payload))) != 1 {
		return fallback
	}
	tradeNo := payload
	preferMainHost := false
	if trimmed, ok := strings.CutSuffix(payload, ".main"); ok && trimmed != "" {
		tradeNo = trimmed
		preferMainHost = true
	}
	ext, err := model.GetPaymentOrderByTradeNo(tradeNo)
	if err != nil || ext == nil {
		return fallback
	}
	if ext.IsOwnerBusiness() {
		site := AdtySiteById(ext.SiteId)
		if site == nil || site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return fallback
		}
		baseURL := AdtySitePublicBaseURL(site)
		if preferMainHost {
			baseURL = AdtySiteBaseURL(nil)
		}
		target := baseURL + "/site-owner/wallets?trade_no=" + url.QueryEscape(tradeNo)
		if ext.IsOwnerMargin() {
			target += "&business=owner_margin_topup#margin"
		}
		return target
	}
	if ext.IsTeamTopup() {
		return AdtySitePublicBaseURL(AdtySiteForUser(ext.UserId)) + "/my-team?trade_no=" + url.QueryEscape(tradeNo)
	}
	// 跳回优先用站长的自定义域名：客户是在站长的牌子上付的钱，就该回到站长的站。
	// 客户在那个域名上本来就登录着，回来直接看到钱包和这笔订单。
	return AdtySitePublicBaseURL(AdtySiteForUser(ext.UserId)) + "/wallet?trade_no=" + url.QueryEscape(tradeNo)
}

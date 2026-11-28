package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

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

var (
	ErrAdtySenderDomainOff       = common.NewMessage("Sender domains are not available")
	ErrAdtySenderDomainInvalid   = common.NewMessage("Enter a domain you own, such as mail.example.com; our own domains cannot be used")
	ErrAdtySenderDomainQuotaFull = common.NewMessage("No sender domain slots are left. Please contact the platform")
	ErrAdtySenderDomainFailed    = common.NewMessage("The email provider could not complete the request; try again later")
)

// adtyResendUserError 把 Resend 的错误换成给人看的提示：名额满了提示联系平台。原始错误只记状态码和名称。
func adtyResendUserError(err error) error {
	var apiErr *AdtyResendError
	if errors.As(err, &apiErr) {
		common.SysError(common.LogText("resend domain request failed: status=%d name=%s", apiErr.StatusCode, apiErr.Name))
		message := strings.ToLower(apiErr.Message)
		if apiErr.StatusCode == http.StatusForbidden || strings.Contains(message, "limit") || strings.Contains(message, "quota") {
			adtyNoteSenderQuotaFull() // 后台用量页显示最近一次名额满（11.9）
			return ErrAdtySenderDomainQuotaFull
		}
		return ErrAdtySenderDomainFailed
	}
	if errors.Is(err, ErrAdtyResendNotConfigured) {
		return ErrAdtySenderDomainOff
	}
	common.SysError(common.LogText("resend domain request failed: %s", err.Error()))
	return ErrAdtySenderDomainFailed
}

// deleteSenderDomainIfPresent 从 Resend 删域名。404 当成已经不在，避免旧 id 失效后换域名一直失败。
func deleteSenderDomainIfPresent(ctx context.Context, domainID string) error {
	if domainID == "" {
		return nil
	}
	err := AdtyResend.DeleteDomain(ctx, domainID)
	if err == nil {
		return nil
	}
	var apiErr *AdtyResendError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil
	}
	return adtyResendUserError(err)
}

// GetAdtySiteSenderDomain 是站长自己站上的发件域名；没有返回 nil。
func GetAdtySiteSenderDomain(ownerUserId int) (*model.AdtySiteSenderDomain, error) {
	site, err := adtyOwnerSite(ownerUserId)
	if err != nil {
		return nil, err
	}
	var row model.AdtySiteSenderDomain
	if model.DB.Where("site_id = ? AND (status <> ? OR disabled_by > 0)", site.Id, model.AdtySenderDomainDisabled).Limit(1).Find(&row).RowsAffected == 0 {
		return nil, nil
	}
	return &row, nil
}

// RemoveAdtySiteSenderDomain 是站长删除自己的发件域名。
func RemoveAdtySiteSenderDomain(ctx context.Context, ownerUserId int) error {
	site, err := adtyOwnerSite(ownerUserId)
	if err != nil {
		return err
	}
	return DisableAdtySiteSenderDomain(ctx, site.Id, 0)
}

// DisableAdtySiteSenderDomain 从 Resend 删掉站点的发件域名，回退到平台发件地址。operatorId 是停用的管理员（站长自己删时为 0）。
func DisableAdtySiteSenderDomain(ctx context.Context, siteId, operatorId int) error {
	return DisableAdtySiteSenderDomainForActor(ctx, siteId, operatorId, 0, false)
}

func DisableAdtySiteSenderDomainForActor(ctx context.Context, siteId, operatorId, actorRole int, denyAdminTarget bool) error {
	if siteId > 0 {
		if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id", "status").Where("id = ?", siteId).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteNotFound
				}
				return err
			}
			if site.Status == model.AdtySiteStatusDeleting {
				return ErrAdtySiteStatus
			}
			if actorRole > 0 || denyAdminTarget {
				return checkAdtySiteTargetActorTx(tx, &site, operatorId, actorRole, denyAdminTarget)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var row model.AdtySiteSenderDomain
	lookup := model.DB.Where("site_id = ?", siteId).Limit(1).Find(&row)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected == 0 || row.Status == model.AdtySenderDomainDisabled {
		return nil
	}
	if operatorId == 0 && row.Status == model.AdtySenderDomainRemoving && row.DisabledBy > 0 {
		return common.NewMessage("This sender domain is being disabled by the platform")
	}
	disabledBy := operatorId
	if disabledBy == 0 && row.DisabledBy > 0 {
		disabledBy = row.DisabledBy
	}
	writeSenderDomainUpdate := func(updates map[string]any) error {
		return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if siteId > 0 {
				var site model.AdtySite
				if err := model.AdtyLockForUpdate(tx).Select("id", "status").Where("id = ?", siteId).First(&site).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return ErrAdtySiteNotFound
					}
					return err
				}
				if site.Status == model.AdtySiteStatusDeleting {
					return ErrAdtySiteStatus
				}
			}
			return tx.Model(&model.AdtySiteSenderDomain{}).Where("site_id = ? AND resend_domain_id = ?", siteId, row.ResendDomainId).Updates(updates).Error
		})
	}
	if row.ResendDomainId != "" {
		if err := AdtyResend.DeleteDomain(ctx, row.ResendDomainId); err != nil {
			var apiErr *AdtyResendError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
				failure := adtyResendUserError(err)
				if storeErr := writeSenderDomainUpdate(map[string]any{
					"status": model.AdtySenderDomainRemoving, "disabled_by": disabledBy, "cleanup_error": failure.Error(), "retry_at": time.Now().Add(10 * time.Minute).Unix(),
				}); storeErr != nil {
					return storeErr
				}
				return failure
			}
		}
	}
	return writeSenderDomainUpdate(map[string]any{
		"status": model.AdtySenderDomainDisabled, "disabled_by": disabledBy, "cleanup_error": "", "retry_at": 0, "last_checked_at": time.Now().Unix(),
	})
}

func cleanReplacedSenderDomains(ctx context.Context, now int64, siteID int) error {
	var rows []model.AdtySenderDomainCleanup
	q := model.DB.Where("retry_at <= ?", now)
	if siteID != 0 {
		q = q.Where("site_id = ?", siteID)
	}
	if err := q.Order("retry_at,remote_id").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var remoteID string
		var claimRetryAt int64
		// Phase 1 (short tx): lock AdtySite -> AdtySenderDomainCleanup, remove immediately if
		// actively bound, otherwise claim a short lease and release all DB locks before HTTP.
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			siteMissing := false
			if err := model.AdtyLockForUpdate(tx).First(&site, row.SiteID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					siteMissing = true
				} else {
					return err
				}
			}
			if !siteMissing && site.Status == model.AdtySiteStatusDeleting {
				return nil
			}
			var job model.AdtySenderDomainCleanup
			lookup := model.AdtyLockForUpdate(tx).Where("remote_id = ? AND site_id = ? AND retry_at <= ?", row.RemoteID, row.SiteID, now).Limit(1).Find(&job)
			if lookup.Error != nil || lookup.RowsAffected == 0 {
				return lookup.Error
			}
			var bound int64
			if !siteMissing {
				if err := tx.Model(&model.AdtySiteSenderDomain{}).Where("resend_domain_id = ? AND status <> ?", job.RemoteID, model.AdtySenderDomainDisabled).Count(&bound).Error; err != nil {
					return err
				}
			}
			if bound > 0 || strings.TrimSpace(job.RemoteID) == "" {
				return tx.Delete(&job).Error
			}
			claimRetryAt = now + 120
			if err := tx.Model(&job).Update("retry_at", claimRetryAt).Error; err != nil {
				return err
			}
			remoteID = job.RemoteID
			return nil
		}); err != nil {
			common.SysError(common.LogText("sender domain cleanup job remote_id=%s site=%d: %s", row.RemoteID, row.SiteID, err.Error()))
			continue
		}
		if remoteID == "" {
			continue
		}

		// Phase 2 (outside tx, no DB locks held): delete the remote domain via Resend API.
		delErr := deleteSenderDomainIfPresent(ctx, remoteID)

		// Phase 3 (short tx): re-lock AdtySite -> AdtySenderDomainCleanup and persist retry backoff
		// on failure or remove the completed cleanup row on success.
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			siteMissing := false
			if err := model.AdtyLockForUpdate(tx).First(&site, row.SiteID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					siteMissing = true
				} else {
					return err
				}
			}
			if !siteMissing && site.Status == model.AdtySiteStatusDeleting {
				return nil
			}
			var job model.AdtySenderDomainCleanup
			lookup := model.AdtyLockForUpdate(tx).Where("remote_id = ? AND site_id = ?", remoteID, row.SiteID).Limit(1).Find(&job)
			if lookup.Error != nil || lookup.RowsAffected == 0 {
				return lookup.Error
			}
			if delErr != nil {
				if job.RetryAt != claimRetryAt {
					return nil
				}
				return tx.Model(&job).Updates(map[string]any{"retry_at": now + 600, "last_error": delErr.Error()}).Error
			}
			return tx.Delete(&job).Error
		}); err != nil {
			common.SysError(common.LogText("sender domain cleanup job remote_id=%s site=%d: %s", row.RemoteID, row.SiteID, err.Error()))
		}
	}
	return nil
}

// RunAdtySenderDomainCheckOnce 清理已替换、停用或已关停分站的存量托管发件域名，并重试关站通知邮件。
// R-37 (#5) / R3-43: 平台托管 Resend 发件域名已退役，不再把历史 pending 记录升级为 verified。
func RunAdtySenderDomainCheckOnce(ctx context.Context, now time.Time) error {
	if err := cleanReplacedSenderDomains(ctx, now.Unix(), 0); err != nil {
		common.SysError(common.LogText("clean replaced sender domains: %s", err.Error()))
	}
	var cleanup []model.AdtySiteSenderDomain
	closedSites := model.DB.Model(&model.AdtySite{}).Select("id").Where("status = ?", model.AdtySiteStatusClosed)
	deletingSites := model.DB.Model(&model.AdtySite{}).Select("id").Where("status = ?", model.AdtySiteStatusDeleting)
	if err := model.DB.Where("status <> ? AND retry_at <= ? AND site_id NOT IN (?) AND (status = ? OR site_id IN (?))",
		model.AdtySenderDomainDisabled, now.Unix(), deletingSites, model.AdtySenderDomainRemoving, closedSites).
		Find(&cleanup).Error; err != nil {
		return err
	}
	for _, row := range cleanup {
		if err := DisableAdtySiteSenderDomain(ctx, row.SiteId, row.DisabledBy); err != nil {
			common.SysError(common.LogText("sender domain cleanup site %d: %s", row.SiteId, err.Error()))
		}
	}
	if err := RunAdtySiteCloseMailRetryOnce(now); err != nil {
		common.SysError(common.LogText("close migration mail retry: %s", err.Error()))
	}
	return nil
}

// adtyRemoveSenderDomainOfClosedSite 在关站后删掉发件域名（AdtyOnSiteClosed）。失败只记日志。
func adtyRemoveSenderDomainOfClosedSite(site *model.AdtySite) {
	if err := DisableAdtySiteSenderDomain(context.Background(), site.Id, 0); err != nil {
		common.SysError(common.LogText("remove sender domain of closed site %d failed", site.Id))
	}
}

func startAdtySenderDomainTask() {
	RunAdtyTickerTask("sender_domain", 10*time.Minute, func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 5*time.Minute)
		defer cancel()
		if err := RunAdtySenderDomainCheckOnce(ctx, time.Now()); err != nil {
			common.SysError(common.LogText("sender domain check task: %s", err.Error()))
		}
	})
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
	return time.Unix(unix, 0).Format("2006-01-02 15:04 MST")
}

func adtyMarkupRaisedDetail(raised []model.AdtySitePrice) (string, int64) {
	parts := make([]string, 0, len(raised))
	var at int64
	for _, row := range raised {
		group := row.Group
		if group == "" {
			group = "all groups"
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
	return strings.Join(parts, "; "), at
}

// adtyNotifySiteMarkupIncrease 给 k 变高的客户发邮件。
func adtyNotifySiteMarkupIncrease(site *model.AdtySite, userId int, raised []model.AdtySitePrice) {
	if site == nil || len(raised) == 0 {
		return
	}
	detail, at := adtyMarkupRaisedDetail(raised)
	name := AdtyBrandFor(site).Name
	message := AdtyMailMessage{
		Title:       "Prices on " + name + " have increased",
		Intro:       "New pricing: " + detail,
		Paragraphs:  []string{"The new pricing applies to requests accepted from " + adtyMailWhen(at) + ". Previously accepted requests and tasks keep their original price."},
		ActionLabel: "Sign in", ActionURL: AdtySitePublicBaseURL(site),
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
		adtySendSitePricingMail(site, &users[i], message)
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
	adtySendSitePricingMail(nil, owner, AdtyMailMessage{
		Title: "Your site cost factor will change",
		Intro: "Your site cost factor will change to " + site.PendingCostFactor.String() + " on " + adtyMailWhen(site.PendingCostFactorAt) + ". Until then the current factor applies.",
	})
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
	adtySendSitePricingMail(nil, owner, AdtyMailMessage{
		Title: "Your site cost factor changed",
		Intro: "Your site cost factor is now " + factor.String() + ".",
	})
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
	topUp := model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil {
		return fallback
	}
	ext, err := model.GetAdtyTopupOrder(tradeNo)
	if err != nil {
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
		return AdtySitePublicBaseURL(AdtySiteForUser(topUp.UserId)) + "/my-team?trade_no=" + url.QueryEscape(tradeNo)
	}
	// 跳回优先用站长的自定义域名：客户是在站长的牌子上付的钱，就该回到站长的站。
	// 客户在那个域名上本来就登录着，回来直接看到钱包和这笔订单。
	return AdtySitePublicBaseURL(AdtySiteForUser(topUp.UserId)) + "/wallet?trade_no=" + url.QueryEscape(tradeNo)
}

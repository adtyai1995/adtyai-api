package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 站长分站（P11）的站点、开站邀请码和站点审计。只由 service/adty_site*.go 写。

// 站点状态和开站方式。
const (
	AdtySiteStatusPending  = "pending"
	AdtySiteStatusActive   = "active"
	AdtySiteStatusClosing  = "closing"
	AdtySiteStatusClosed   = "closed"
	AdtySiteStatusDeleting = "deleting"

	AdtySiteOpenedByApply  = "apply"
	AdtySiteOpenedByAdmin  = "admin"
	AdtySiteOpenedByInvite = "invite"
)

// AdtySite 是一个分站。一个用户同时最多一个没关闭的站：开站事务里先锁用户行再查，不靠唯一索引（关闭的站保留存档）。
// 子域名全局唯一，关站后保留，用来把老链接跳到客户的新归属。
type AdtySite struct {
	MaxMarkup                  *decimal.Decimal        `json:"-" gorm:"type:decimal(10,4);->"` // historical metadata
	TierMaxMarkup              *decimal.Decimal        `json:"-" gorm:"type:decimal(10,4);->"`
	MarketingPolicy            AdtySiteMarketingPolicy `json:"-" gorm:"embedded"`
	MarketingPolicyInitialized bool                    `json:"-"`
	InviteFundingStartedAtUS   int64                   `json:"-" gorm:"not null;default:0"`
	InviteFundingPaused        bool                    `json:"-" gorm:"not null;default:false"`
	Id                         int                     `json:"id"`
	OwnerUserId                int                     `json:"owner_user_id" gorm:"index"`
	OwnershipVersion           int64                   `json:"ownership_version" gorm:"not null;default:0"`
	Subdomain                  string                  `json:"subdomain" gorm:"uniqueIndex;type:varchar(63)"`
	RootDomain                 string                  `json:"root_domain" gorm:"type:varchar(253)"`
	Status                     string                  `json:"status" gorm:"type:varchar(16);index"`
	CostFactor                 *decimal.Decimal        `json:"cost_factor" gorm:"type:decimal(10,6)"` // 单站 d；空就用档位或全局
	// 平台提高 d 先记在这里，到点才写入 CostFactor。降低立即写 CostFactor 并清空这两列。
	PendingCostFactor   *decimal.Decimal `json:"pending_cost_factor" gorm:"type:decimal(10,6)"`
	PendingCostFactorAt int64            `json:"pending_cost_factor_at" gorm:"index"`
	TierCostFactor      *decimal.Decimal `json:"tier_cost_factor" gorm:"type:decimal(10,6)"`
	// 业绩档位算出的更高 d 先记在这里，到点才写入 TierCostFactor。降低立即写入并清空这两列。
	PendingTierCostFactor      *decimal.Decimal `json:"pending_tier_cost_factor" gorm:"type:decimal(10,6)"`
	PendingTierCostFactorAt    int64            `json:"pending_tier_cost_factor_at" gorm:"index"`
	TierMonth                  string           `json:"tier_month" gorm:"type:varchar(7)"`
	TierCode                   string           `json:"tier_code" gorm:"type:varchar(32);index"`
	TierMode                   string           `json:"tier_mode" gorm:"type:varchar(16)"`
	TierUpdatedAt              int64            `json:"tier_updated_at"`
	TierPrincipalAdjustmentUSD decimal.Decimal  `json:"tier_principal_adjustment_usd" gorm:"type:decimal(20,8);not null;default:0"`
	Visibility                 string           `json:"visibility" gorm:"type:text"`
	AllowedGroups              string           `json:"allowed_groups" gorm:"type:text"`
	Brand                      string           `json:"brand" gorm:"type:text"`
	AuthConfig                 string           `json:"-" gorm:"type:text"`
	AuthConfigRevision         int64            `json:"-" gorm:"not null;default:1"`
	HomePageContent            string           `json:"home_page_content" gorm:"type:text"`
	LegalDocs                  string           `json:"-" gorm:"type:text"`
	SeoIndex                   bool             `json:"seo_index"`
	ArchivedHiddenAt           int64            `json:"archived_hidden_at" gorm:"index;not null;default:0"`
	AgreementVer               string           `json:"agreement_ver" gorm:"type:varchar(32)"`
	AgreementAt                int64            `json:"agreement_at"`
	ContactInfo                string           `json:"contact_info" gorm:"type:text"`
	OpenedBy                   string           `json:"opened_by" gorm:"type:varchar(16)"`
	OpenKey                    *string          `json:"-" gorm:"uniqueIndex;type:varchar(64)"`
	OpenFingerprint            string           `json:"-" gorm:"type:varchar(64)"`
	ReviewNote                 string           `json:"review_note" gorm:"type:text"`
	// 关站：站长申请时写 CloseRequestedAt；管理员定下客户去向后状态改 closing，到 CloseExecuteAt 由主节点执行。
	CloseRequestedAt int64  `json:"close_requested_at"`
	CloseMailBatchId int64  `json:"close_mail_batch_id,omitempty" gorm:"-"`
	CloseRevision    int    `json:"close_revision,omitempty" gorm:"-"`
	CloseExecuteAt   int64  `json:"close_execute_at" gorm:"index"`
	CloseTransferTo  int    `json:"close_transfer_to"` // 新关站只记 0（由主站继承）；历史已转到其他站的已关闭行可能仍非 0
	CloseClawBack    bool   `json:"close_claw_back"`
	CloseReason      string `json:"close_reason" gorm:"type:text"`
	ClosedAt         int64  `json:"closed_at"`
	// 老站长推荐开新分站（R-49）：纯随机脱敏推荐码 + 单层推荐分站关系（不穿透二级）。
	PartnerCode              *string                                     `json:"partner_code,omitempty" gorm:"uniqueIndex;type:varchar(24)"`
	ReferrerSiteId           int                                         `json:"referrer_site_id" gorm:"index;not null;default:0"`
	ReferrerRate             *decimal.Decimal                            `json:"referrer_rate" gorm:"type:decimal(10,6)"`
	ReferrerInheritanceBasis AdtyJSONObject[AdtyPartnerInheritanceBasis] `json:"-" gorm:"column:referrer_inheritance_basis"`
	ReferrerBoundAt          int64                                       `json:"referrer_bound_at" gorm:"not null;default:0"`
	ReferrerLateBound        bool                                        `json:"referrer_late_bound" gorm:"not null"`
	ReferrerStoppedAt        int64                                       `json:"referrer_stopped_at" gorm:"not null;default:0"`
	ReferrerStopReason       string                                      `json:"referrer_stop_reason" gorm:"type:text"`
	// 日结算对不上消费日志时暂停正收益，等管理员核对后恢复。负收益照常结算。
	SettleHoldReason string                            `json:"settle_hold_reason" gorm:"type:text"`
	SettleHolds      AdtyJSONObject[map[string]string] `json:"-" gorm:"column:settle_holds"`
	// 收益钩子写库失败的次数。只记数，不重试；日结算对账会拦住漏记的正收益。
	EarningHookFailures int64                                      `json:"earning_hook_failures"`
	MailConfig          AdtyJSONObject[AdtySiteMailConfigStored]   `json:"-" gorm:"column:mail_config"`
	ReferralRateConfig  AdtyJSONObject[AdtySiteReferralRateStored] `json:"-" gorm:"column:referral_rate_config"`
	SettlementScan      AdtyJSONObject[AdtySettlementScan]         `json:"-" gorm:"column:settlement_scan"`
	PriceVersion        int64                                      `json:"-" gorm:"not null;default:0"`
	PriceScopeVersions  AdtyJSONObject[map[int]int64]              `json:"-" gorm:"column:price_scope_versions"`
	TierEvalPeriods     AdtyJSONSlice[string]                      `json:"-" gorm:"column:tier_eval_periods"`
	CreatedAt           int64                                      `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt           int64                                      `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtySite) TableName() string { return "adty_sites" }

const (
	AdtyPartnerRateSourceTier          = "tier"
	AdtyPartnerRateSourceGlobal        = "global_default"
	AdtyPartnerRateSourceOverride      = "site_override"
	AdtyPartnerInheritanceTierDisabled = "tier_disabled"
)

// AdtyPartnerInheritanceBasis preserves the source used by an existing
// referral when disabling its assigned tier changes the site's level.
type AdtyPartnerInheritanceBasis struct {
	Source   string `json:"source"`
	TierCode string `json:"tier_code,omitempty"`
	Reason   string `json:"reason"`
}

// AdtySiteAuthConfig stores per-subsite Basic Authentication rules.
// Subsites default to password login/registration enabled and email verification
// disabled until the site owner configures their own email provider (SMTP/Resend).
type AdtySiteAuthConfig struct {
	PasswordLoginEnabled          bool     `json:"password_login_enabled"`
	RegisterEnabled               bool     `json:"register_enabled"`
	PasswordRegisterEnabled       bool     `json:"password_register_enabled"`
	EmailVerificationEnabled      bool     `json:"email_verification_enabled"`
	EmailDomainRestrictionEnabled bool     `json:"email_domain_restriction_enabled"`
	EmailAliasRestrictionEnabled  bool     `json:"email_alias_restriction_enabled"`
	EmailDomainWhitelist          []string `json:"email_domain_whitelist"`
}

// New sites configure their own policies. Upgraded rows are initialized once
// from the settings in force before the site-specific fields existed.
func (s *AdtySite) BeforeCreate(tx *gorm.DB) error {
	s.MarketingPolicyInitialized = true
	return nil
}

type AdtySiteMarketingPolicy struct {
	WithdrawRevision         int64                  `json:"revision" gorm:"column:invite_withdraw_revision;not null;default:0"`
	PendingCoverageCap       *decimal.Decimal       `json:"-" gorm:"type:decimal(20,8)"`
	CancelWindowMinutes      *int64                 `json:"cancel_window_minutes" gorm:"column:invite_cancel_window_minutes"`
	ObservationDays          *int64                 `json:"observation_days"`
	CookieTTLDays            *int64                 `json:"cookie_ttl_days" gorm:"column:invite_cookie_ttl_days"`
	SelfInviteWindowDays     *int64                 `json:"self_invite_window_days" gorm:"column:invite_self_invite_window_days"`
	BatchRegisterThreshold   *int64                 `json:"batch_register_threshold" gorm:"column:invite_batch_register_threshold"`
	BatchRegisterWindowHours *int64                 `json:"batch_register_window_hours" gorm:"column:invite_batch_register_window_hours"`
	MinUSD                   *decimal.Decimal       `json:"min_usd" gorm:"column:invite_withdraw_min;type:decimal(20,8)"`
	FeeUSD                   *decimal.Decimal       `json:"fee_usd" gorm:"column:invite_withdraw_fee;type:decimal(20,8)"`
	CNYRate                  *decimal.Decimal       `json:"cny_rate" gorm:"column:invite_withdraw_cny_rate;type:decimal(20,8)"`
	WithdrawMethods          *string                `json:"-" gorm:"column:invite_withdraw_methods;type:varchar(64)"`
	USDTNetworkFees          common.USDTNetworkFees `json:"usdt_network_fees" gorm:"column:invite_usdt_network_fees;serializer:json;type:text"`
	WithdrawUSDTNetworks     *string                `json:"-" gorm:"column:invite_withdraw_usdt_networks;type:varchar(128)"`
	TrialGrantMaxUSD         *decimal.Decimal       `json:"trial_grant_max_usd" gorm:"type:decimal(20,8)"`
	TrialGrantDailyUSD       *decimal.Decimal       `json:"trial_grant_daily_usd" gorm:"type:decimal(20,8)"`
}

const (
	AdtySiteAffiliateStatusApproved = "approved"
	AdtySiteAffiliateStatusDisabled = "disabled"
)

// AdtySiteReferralAffiliate is the DTO projection of per-affiliate subsite
// controls stored in unified `referral_affiliates` (site_id > 0).
type AdtySiteReferralAffiliate struct {
	Id                int64            `json:"id"`
	SiteId            int              `json:"site_id"`
	UserId            int              `json:"user_id"`
	RateOverride      *decimal.Decimal `json:"rate_override"`
	Status            string           `json:"status"`
	SettlementEnabled bool             `json:"settlement_enabled"`
	WithdrawalEnabled bool             `json:"withdrawal_enabled"`
	RiskReason        string           `json:"risk_reason"`
	RiskNote          string           `json:"risk_note"`
	DisabledBy        int              `json:"disabled_by"`
	DisabledAt        int64            `json:"disabled_at"`
	CreatedAt         int64            `json:"created_at"`
	UpdatedAt         int64            `json:"updated_at"`
}

// AdtySiteReferralAuditLog records subsite referral administration actions
// (settings changes, affiliate adjustments, withdrawal reviews/payouts, invite binds).
type AdtySiteReferralAuditLog struct {
	Id           int64  `json:"id" gorm:"primaryKey"`
	SiteId       int    `json:"site_id" gorm:"index"`
	Action       string `json:"action" gorm:"type:varchar(64);index"`
	TargetUserId int    `json:"target_user_id" gorm:"index"`
	OperatorId   int    `json:"operator_id" gorm:"index"`
	Reason       string `json:"reason" gorm:"type:text"`
	Ip           string `json:"ip" gorm:"type:varchar(64)"`
	UserAgent    string `json:"user_agent" gorm:"type:text"`
	OldValue     string `json:"old_value" gorm:"type:text"`
	NewValue     string `json:"new_value" gorm:"type:text"`
	CreatedAt    int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

func (a *AdtySiteReferralAuditLog) BeforeCreate(*gorm.DB) error {
	a.Reason = RedactAuditText(a.Reason)
	a.UserAgent = RedactAuditText(a.UserAgent)
	a.OldValue = RedactAuditText(a.OldValue)
	a.NewValue = RedactAuditText(a.NewValue)
	return nil
}

// AdtySiteAudit 是分站的操作记录：开站、审核、改 d 和 k、关站、客户转移。
type AdtySiteAudit struct {
	Id         int64  `json:"id"`
	SiteId     int    `json:"site_id" gorm:"index"`
	Action     string `json:"action" gorm:"type:varchar(32);index"`
	OperatorId int    `json:"operator_id" gorm:"index"`
	OldValue   string `json:"old_value" gorm:"type:text"`
	NewValue   string `json:"new_value" gorm:"type:text"`
	Reason     string `json:"reason" gorm:"type:text"`
	CreatedAt  int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

func (a *AdtySiteAudit) BeforeCreate(*gorm.DB) error {
	a.Reason = RedactAuditText(a.Reason)
	a.OldValue = RedactAuditText(a.OldValue)
	a.NewValue = RedactAuditText(a.NewValue)
	return nil
}

// 分站客户成员状态。关站继承到主站时归档原站成员关系，不删除行。
const (
	AdtySiteCustomerActive   = "active"
	AdtySiteCustomerArchived = "archived"
)

// AdtyCustomerRiskReview records an explicit risk review decision on a site
// customer so pending billing operations know whether a later review released them.
type AdtyCustomerRiskReview struct {
	Seq            int64  `json:"seq"`
	SiteId         int    `json:"site_id"`
	RiskFlag       string `json:"risk_flag"`
	ConvertSkipped bool   `json:"convert_skipped"`
	CreatedAt      int64  `json:"created_at"`
}

// AdtySiteCustomer 是分站客户，和 users.site_id 同步写（11.2 注册、11.1 关站继承）。
// 风控标记和复核在 11.5，条款勾选在 11.7。关站迁入主站时归档（保留原 site_id 和 user_id），不删除。
type AdtySiteCustomer struct {
	UserId              int                                   `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	SiteId              int                                   `json:"site_id" gorm:"index"`
	Status              string                                `json:"status" gorm:"type:varchar(16);index;not null;default:active"`
	ArchivedAt          int64                                 `json:"archived_at"`
	RiskFlag            string                                `json:"risk_flag" gorm:"type:varchar(16)"` // 空 | self_use | migration
	RiskReason          string                                `json:"-" gorm:"type:text"`                // 只给后台看
	Reviewed            bool                                  `json:"reviewed"`
	EarningRiskReleased bool                                  `json:"-"` // only an explicit review converting skipped earnings releases old charges
	RiskReviewHistory   AdtyJSONSlice[AdtyCustomerRiskReview] `json:"-" gorm:"column:risk_review_history"`
	TermsVersion        string                                `json:"terms_version" gorm:"type:varchar(32)"`
	TermsAt             int64                                 `json:"terms_at"`
	JoinedAt            int64                                 `json:"joined_at"`
	InviteCode          *string                               `json:"invite_code,omitempty" gorm:"uniqueIndex;type:varchar(24)"`
}

func (AdtySiteCustomer) TableName() string { return "adty_site_customers" }

func (c *AdtySiteCustomer) BeforeCreate(tx *gorm.DB) error {
	if c.Status == "" {
		c.Status = AdtySiteCustomerActive
	}
	return nil
}

// AdtyLiveSiteCustomer 只保留未归档的成员行，供运营查询使用；归档行仍留在表里供追溯。
func AdtyLiveSiteCustomer(db *gorm.DB) *gorm.DB {
	return db.Where("archived_at = 0 AND status <> ?", AdtySiteCustomerArchived)
}

// Only explicitly enabled group rows participate in retail pricing. The
// ungrouped default predates group pricing and does not require this flag.
type AdtySitePrice struct {
	GroupEnabled  bool            `json:"-" gorm:"not null;default:false"`
	Id            int             `json:"id"`
	SiteId        int             `json:"site_id" gorm:"uniqueIndex:idx_site_price_model"`
	UserId        int             `json:"user_id" gorm:"uniqueIndex:idx_site_price_model"`                                     // 0 = 全站默认
	Group         string          `json:"group" gorm:"uniqueIndex:idx_site_price_model;type:varchar(64)"`                      // 空 = 所有分组
	Model         string          `json:"model" gorm:"uniqueIndex:idx_site_price_model;type:varchar(191);not null;default:''"` // 空 = 所有模型的默认
	Markup        decimal.Decimal `json:"markup" gorm:"type:decimal(10,4);not null;default:1"`
	PendingMarkup decimal.Decimal `json:"pending_markup" gorm:"type:decimal(10,4);not null;default:0"` // 0 = 没有待生效的涨价
	PendingAt     int64           `json:"pending_at"`
	Version       int64           `json:"version"`
	UpdatedAt     int64           `json:"updated_at"`
}

func (AdtySitePrice) TableName() string { return "adty_site_prices" }

// AdtySitePriceScope persists monotonic pricing scope version metadata inline on adty_sites.
type AdtySitePriceScope struct {
	Id        int   `json:"id"`
	SiteId    int   `json:"site_id"`
	UserId    int   `json:"user_id"`
	Version   int64 `json:"version"`
	UpdatedAt int64 `json:"updated_at"`
}

// BackfillAdtySitePriceScopes preserves versions from pre-scope price rows on adty_sites.
// Repeated migration never lowers an existing scope version.
func BackfillAdtySitePriceScopes(db *gorm.DB) error {
	var scopes []AdtySitePriceScope
	if err := db.Model(&AdtySitePrice{}).Select("site_id, user_id, MAX(version) AS version").Group("site_id, user_id").Order("site_id, user_id").Scan(&scopes).Error; err != nil {
		return err
	}
	if len(scopes) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, scope := range scopes {
			if err := UpsertAdtySitePriceScopeVersionTx(tx, scope.SiteId, scope.UserId, scope.Version, true); err != nil {
				return err
			}
		}
		return nil
	})
}

func GetAdtySitePriceScopeVersionTx(tx *gorm.DB, siteID, userID int) (int64, error) {
	var site AdtySite
	res := tx.Select("id", "price_version", "price_scope_versions").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil || res.RowsAffected == 0 {
		return 0, res.Error
	}
	if userID == 0 {
		return site.PriceVersion, nil
	}
	if site.PriceScopeVersions.Data == nil {
		return 0, nil
	}
	return (*site.PriceScopeVersions.Data)[userID], nil
}

func UpsertAdtySitePriceScopeVersionTx(tx *gorm.DB, siteID, userID int, version int64, monotonicOnly bool) error {
	if userID == 0 {
		q := tx.Model(&AdtySite{}).Where("id = ?", siteID)
		if monotonicOnly {
			q = q.Where("COALESCE(price_version, 0) < ?", version)
		}
		return q.Update("price_version", version).Error
	}
	var site AdtySite
	res := lockForUpdate(tx).Select("id", "price_scope_versions").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	m := map[int]int64{}
	if site.PriceScopeVersions.Data != nil {
		for k, v := range *site.PriceScopeVersions.Data {
			m[k] = v
		}
	}
	if monotonicOnly && m[userID] >= version {
		return nil
	}
	m[userID] = version
	return tx.Model(&AdtySite{}).Where("id = ?", siteID).
		Update("price_scope_versions", AdtyJSONObject[map[int]int64]{Data: &m}).Error
}

// 站长收益日汇总的类型和状态（11.5）。
const (
	AdtySiteEarningUsage         = "usage"
	AdtySiteEarningRefund        = "refund"
	AdtySiteEarningBonus         = "bonus"
	AdtySiteEarningBonusReversal = "bonus_reversal"
	AdtySiteEarningTrial         = "trial"
	AdtySiteEarningSkipped       = "skipped"

	AdtySiteEarningPending   = "pending"
	AdtySiteEarningAvailable = "available"
	AdtySiteEarningVoid      = "void"

	AdtySiteRiskSelfUse        = "self_use"
	AdtySiteRiskMigration      = "migration"
	AdtySiteRiskPartnerOverlap = "partner_overlap"
)

// AdtySiteEarningDaily 按「站、客户、日期、类型」汇总站长收益，一天一行（11.5）。
// 只用 OnConflict DoUpdate 累加，状态在结算时改成 available。结算后同一天、同一类型再有消费，
// 记进 Day 加 "+n" 的新行（见 service 的记账），不改已经结算的行。
type AdtySiteEarningDaily struct {
	Id              int64                                   `json:"id"`
	SiteId          int                                     `json:"site_id" gorm:"uniqueIndex:idx_site_earning_owner"`
	SiteOwnerUserId int                                     `json:"site_owner_user_id" gorm:"uniqueIndex:idx_site_earning_owner;not null;default:0"`
	UserId          int                                     `json:"user_id" gorm:"uniqueIndex:idx_site_earning_owner"`
	Day             string                                  `json:"day" gorm:"uniqueIndex:idx_site_earning_owner;type:varchar(64)"`
	Kind            string                                  `json:"kind" gorm:"uniqueIndex:idx_site_earning_owner;type:varchar(16)"`
	Quota           int64                                   `json:"quota"`
	Revenue         decimal.Decimal                         `json:"revenue" gorm:"type:decimal(20,8);not null;default:0"`
	Platform        decimal.Decimal                         `json:"platform" gorm:"type:decimal(20,8);not null;default:0"`
	Earning         decimal.Decimal                         `json:"earning" gorm:"type:decimal(20,8);not null;default:0"`
	Reason          string                                  `json:"reason" gorm:"type:varchar(16)"` // skipped 行的原因类别：self_use | migration
	Status          string                                  `json:"status" gorm:"type:varchar(16);index"`
	SettledAt       int64                                   `json:"settled_at"`
	EarliestFactAt  int64                                   `json:"-" gorm:"not null;default:0;index"`
	Facts           AdtyJSONSlice[AdtySiteEarningFact]      `json:"-" gorm:"type:jsonb"`
	LineMeta        AdtyJSONObject[AdtySiteEarningLineMeta] `json:"-" gorm:"type:jsonb"`
	CreatedAt       int64                                   `json:"-" gorm:"autoCreateTime"`
	UpdatedAt       int64                                   `json:"updated_at"`
}

func (AdtySiteEarningDaily) TableName() string { return "adty_site_earning_daily" }

// AdtySiteEarningFact keeps the occurrence time of each legacy aggregate update
// (stored inline in adty_site_earning_daily.facts).
type AdtySiteEarningFact struct {
	Id         int64           `json:"id"`
	SiteId     int             `json:"site_id"`
	DailyId    int64           `json:"daily_id"`
	OccurredAt int64           `json:"occurred_at"`
	Revenue    decimal.Decimal `json:"revenue"`
	Platform   decimal.Decimal `json:"platform"`
	Earning    decimal.Decimal `json:"earning"`
}

// 举报状态（11.6 站长举报客户，11.9 后台处理）。
const (
	AdtySiteReportPending   = "pending"
	AdtySiteReportResolved  = "resolved"
	AdtySiteReportDismissed = "dismissed"
)

// AdtySiteReport 是站长对自己站上客户的举报（存储在 adty_tickets 中，kind='site_report'）。
type AdtySiteReport struct {
	Id         int    `json:"id"`
	SiteId     int    `json:"site_id"`
	UserId     int    `json:"user_id"`
	ReporterId int    `json:"reporter_id"`
	Reason     string `json:"reason"`
	Status     string `json:"status"`
	HandledBy  int    `json:"handled_by"`
	HandleNote string `json:"handle_note"`
	HandledAt  int64  `json:"handled_at"`
	CreatedAt  int64  `json:"created_at"`
}

// AdtySiteLegalDocs stores a subsite's own multilingual legal documents (en, zh-CN)
// for publication. Subsites never fall back to main site legal docs.
type AdtySiteLegalDocs struct {
	UserAgreement map[string]string `json:"user_agreement"`
	PrivacyPolicy map[string]string `json:"privacy_policy"`
}

// AdtySiteTables 是分站的表，迁移和测试共用。
func AdtySiteTables() []any {
	return []any{&AdtySite{}, &AdtySiteCustomer{}, &AdtySitePrice{}, &AdtySiteDomain{},
		&AdtySiteEarningDaily{},
		&AdtySiteTier{}, &AdtySiteWallet{}, &AdtySiteWalletLedger{}, &AdtyWithdrawal{}, &AdtySiteStaff{},
		&AdtySiteSettlementSheet{},
		&ReferralAffiliate{}, &ReferralBinding{}, &AdtyEdgeCert{},
		&AdtyPartnerLead{}, &ReferralCommission{}, &AdtyOperatingPrincipalEvent{}, &AdtyCommissionOffset{}, &AdtySiteDebtRepayment{}}
}

// AdtySetUsersSiteTx 把 fromSite 的客户全部改到 toSite（0 是主站），同事务撤销旧Key。
// 转到主站时同时写下 inherited_from_site_id，并记一条迁移身份映射；不合并、不覆盖同邮箱的主站已有账号，也不改 user_id。
// users.site_id 只由分站服务通过这里和 AdtySetUserSiteTx 改（UpdateWithTx 不会改它）。
// 客户的资金批次也要一起搬（ISS-R4-0047）：批次自带 site_id 之后，不搬就是
// 「客户在新站、本金挂旧站」，两边的本金负债同时算错。
func AdtySetUsersSiteTx(tx *gorm.DB, fromSite, toSite int) ([]int, error) {
	ids, _, _, err := AdtySetUsersSiteWithMovedPrincipalTx(tx, fromSite, toSite)
	return ids, err
}

// AdtyInvalidateTokensCache clears cached API tokens after the revoking transaction commits.
func AdtyInvalidateTokensCache(tokens []Token) error {
	return invalidateTokensCache(tokens)
}

// AdtySetUsersSiteWithMovedPrincipalTx migrates all customers on fromSite to toSite,
// revokes subsite staff accounts and migrated customer/staff tokens & PATs, rewrites
// customer fund batches' site_id, and returns the moved user IDs, total non-legacy
// principal quota remaining that left fromSite (R3-015), and revoked API tokens whose
// cache entries must be invalidated after transaction commit.
func AdtySetUsersSiteWithMovedPrincipalTx(tx *gorm.DB, fromSite, toSite int, extraLockUserIDs ...int) ([]int, int64, []Token, error) {
	if fromSite == toSite {
		return nil, 0, nil, nil
	}
	// R5-12 / R5-13: Preserve canonical AdtySite -> AdtyTeam -> AdtySiteStaff / AdtyTeamMember -> User
	// lock order before locking User rows so concurrent admin operations (PreLockScopedEmployeeRowsTx)
	// cannot AB-BA deadlock with site closure.
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return nil, 0, nil, err
	}
	if hasStaffTable {
		var preLockedStaff []AdtySiteStaff
		if err := lockForUpdate(tx).Select("id").Where("site_id = ?", fromSite).Order("id ASC").Find(&preLockedStaff).Error; err != nil {
			return nil, 0, nil, err
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return nil, 0, nil, err
	}
	if hasTeamMemberTable {
		var siteCustomerIDs []int
		if err := tx.Model(&User{}).Where("site_id = ? AND staff_site_id = 0", fromSite).Pluck("id", &siteCustomerIDs).Error; err != nil {
			return nil, 0, nil, err
		}
		if len(siteCustomerIDs) > 0 {
			var preLockedMembers []AdtyTeamMember
			if err := lockForUpdate(tx).Select("id").
				Where("independent_employee = ? AND user_id IN ?", true, siteCustomerIDs).
				Order("id ASC").Find(&preLockedMembers).Error; err != nil {
				return nil, 0, nil, err
			}
		}
	}
	var extraIDs []int
	for _, uid := range extraLockUserIDs {
		if uid > 0 {
			extraIDs = append(extraIDs, uid)
		}
	}
	var users []User
	userQuery := lockForUpdate(tx).Select("id", "site_id", "staff_site_id", "auth_version")
	if len(extraIDs) > 0 {
		userQuery = userQuery.Where("site_id = ? OR staff_site_id = ? OR id IN ?", fromSite, fromSite, extraIDs)
	} else {
		userQuery = userQuery.Where("site_id = ? OR staff_site_id = ?", fromSite, fromSite)
	}
	if err := userQuery.Order("id").Find(&users).Error; err != nil {
		return nil, 0, nil, err
	}
	ids := make([]int, 0, len(users))
	staffIDs := make([]int, 0)
	prevAuthVersionByID := make(map[int]int64, len(users))
	for i := range users {
		prevAuthVersionByID[users[i].Id] = users[i].AuthVersion
		if users[i].StaffSiteId == fromSite {
			staffIDs = append(staffIDs, users[i].Id)
			continue
		}
		if users[i].SiteId == fromSite && users[i].StaffSiteId == 0 {
			ids = append(ids, users[i].Id)
		}
	}
	if len(ids) == 0 && len(staffIDs) == 0 {
		return nil, 0, nil, nil
	}
	tokenTargetIDs := make([]int, 0, len(ids)+len(staffIDs))
	tokenTargetIDs = append(tokenTargetIDs, ids...)
	tokenTargetIDs = append(tokenTargetIDs, staffIDs...)
	var tokens []Token
	if err := lockForUpdate(tx).Select("id", commonKeyCol).Where("user_id IN ?", tokenTargetIDs).Order("id").Find(&tokens).Error; err != nil {
		return nil, 0, nil, err
	}
	if len(tokens) > 0 {
		tokenIDs := make([]int, len(tokens))
		for i := range tokens {
			tokenIDs[i] = tokens[i].Id
		}
		// Soft deletion keeps historical identifiers and quota facts, while normal
		// token edits cannot reactivate the original secret at the destination.
		// Callers must invalidate token cache after COMMIT using the returned slice.
		if err := tx.Where("id IN ?", tokenIDs).Delete(&Token{}).Error; err != nil {
			return nil, 0, nil, err
		}
	}
	// Revoke scoped personal access tokens (PATs) for both migrated customers and
	// disabled subsite staff inside the migration transaction.
	hasAccessTokenTable, err := AdtyTableExists(tx, &UserAccessToken{})
	if err != nil {
		return nil, 0, nil, err
	}
	if hasAccessTokenTable {
		if err := tx.Where("user_id IN ?", tokenTargetIDs).Delete(&UserAccessToken{}).Error; err != nil {
			return nil, 0, nil, err
		}
	}
	// Subsite staff belong strictly to the closing subsite and must never migrate
	// to the main site as customers: disable their accounts and bump auth_version.
	if len(staffIDs) > 0 {
		if err := IncrementUsersAuthVersionBatchWithTx(tx, staffIDs); err != nil {
			return nil, 0, nil, err
		}
		if err := tx.Model(&User{}).Where("id IN ?", staffIDs).Update("status", common.UserStatusDisabled).Error; err != nil {
			return nil, 0, nil, err
		}
		if hasStaffTable {
			if err := tx.Model(&AdtySiteStaff{}).Where("site_id = ? AND user_id IN ?", fromSite, staffIDs).
				Updates(map[string]any{"status": "disabled", "disabled_auth_version": 0}).Error; err != nil {
				return nil, 0, nil, err
			}
		}
	}
	hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return nil, 0, nil, err
	}
	var movedPrincipal int64
	if len(ids) > 0 {
		if err := IncrementUsersAuthVersionBatchWithTx(tx, ids); err != nil {
			return nil, 0, nil, err
		}
		if err := syncStaffAndTeamDisabledAuthVersionBatchTx(tx, ids, prevAuthVersionByID); err != nil {
			return nil, 0, nil, err
		}
		updates := map[string]any{"site_id": toSite}
		if toSite == 0 {
			updates["inherited_from_site_id"] = gorm.Expr(
				"CASE WHEN inherited_from_site_id = 0 THEN ? ELSE inherited_from_site_id END", fromSite)
		}
		if err := tx.Model(&User{}).Where("id IN ?", ids).Updates(updates).Error; err != nil {
			return nil, 0, nil, err
		}
		if fromSite > 0 && hasFundBatchTable {
			var customerBatches []AdtyFundBatch
			siteMatch := tx.Where("site_id = ?", fromSite)
			hasOrders, err := AdtyTableExists(tx, &PaymentOrder{})
			if err != nil {
				return nil, 0, nil, err
			}
			if hasOrders {
				order := personalWalletTopupOrders(tx.Model(&PaymentOrder{})).Select("1").
					Where("trade_no = adty_fund_batches.source AND user_id = adty_fund_batches.user_id AND site_id = ?", fromSite)
				siteMatch = siteMatch.Or("site_id IS NULL AND kind = ? AND source <> ? AND owner_type = ? AND (owner_id = 0 OR owner_id = user_id) AND EXISTS (?)",
					AdtyFundBatchKindPrincipal, adtyLegacyBatchSource, AdtyBalanceOwnerUser, order)
			}
			if err := lockForUpdate(tx).Where("user_id IN ?", ids).Where(siteMatch).
				Order("id ASC").
				Find(&customerBatches).Error; err != nil {
				return nil, 0, nil, err
			}
			if len(customerBatches) > 0 {
				moveBatchIDs := make([]int64, 0, len(customerBatches))
				for _, batch := range customerBatches {
					moveBatchIDs = append(moveBatchIDs, batch.Id)
					if batch.Kind == AdtyFundBatchKindPrincipal && batch.Source != adtyLegacyBatchSource && batch.Remaining > 0 {
						movedPrincipal += batch.Remaining
					}
				}
				if err := tx.Model(&AdtyFundBatch{}).
					Where("id IN ?", moveBatchIDs).
					Update("site_id", toSite).Error; err != nil {
					return nil, 0, nil, err
				}
			}
		} else if err := adtyMoveFundBatchesToSiteTx(tx, ids, fromSite, toSite); err != nil {
			return nil, 0, nil, err
		}
	}
	return ids, movedPrincipal, tokens, nil
}

// ArchiveAdtySiteCustomersOnCloseTx 归档原站成员关系，保留原来的 site_id 和 user_id。已归档的行不会被改回或删掉。
func ArchiveAdtySiteCustomersOnCloseTx(tx *gorm.DB, userIds []int, siteId int, now int64) error {
	if len(userIds) == 0 {
		return nil
	}
	return tx.Model(&AdtySiteCustomer{}).
		Where("user_id IN ? AND site_id = ? AND archived_at = 0 AND status <> ?", userIds, siteId, AdtySiteCustomerArchived).
		Updates(map[string]any{"status": AdtySiteCustomerArchived, "archived_at": now}).Error
}

// AdtySetUserSiteTx 设置一个用户的所属分站（注册时用）。
func AdtySetUserSiteTx(tx *gorm.DB, userId, siteId int) error {
	return tx.Model(&User{}).Where("id = ?", userId).Update("site_id", siteId).Error
}

// AdtyInvalidateUserCaches 在改了 site_id 的事务提交后清这些用户的缓存，下次读取从库里重建。
func AdtyInvalidateUserCaches(ids []int) {
	for _, id := range ids {
		if err := InvalidateUserTokensCache(id); err != nil {
			common.SysError(common.LogText("invalidate token cache after site migration user=%d: %s", id, err.Error()))
		}
		if err := invalidateUserCache(id); err != nil {
			common.SysError(common.LogText("invalidate user cache failed user=%d: %s", id, err.Error()))
		}
		if err := PublishUserAuthCache(id); err != nil {
			common.SysError(common.LogText("publish user cache after site migration user=%d: %s", id, err.Error()))
		}
	}
}

// AdtyOnConsumeLog 由分站注册（任务 11.4、11.5），RecordConsumeLog 在消费日志开关之前调用：
// 把这次请求的分站倍率写进 params.Other 的 admin_info，并给站长记收益。
var AdtyOnConsumeLog func(c *gin.Context, userId int, params *RecordConsumeLogParams)

// AdtyOnTaskBillingLog 由分站注册（任务 11.5），RecordTaskBillingLog 在消费日志开关之前调用。
var AdtyOnTaskBillingLog func(params *RecordTaskBillingLogParams)

// AdtyGroupColumn 是带引号的 group 列名（保留字），service 包写原生 Select 时用。
func AdtyGroupColumn() string {
	return commonGroupCol
}

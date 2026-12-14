package service

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 分站定价按 G.2：供货价 = 模型基础价格 × 分站供货倍率 × 本次实际计费分组倍率，
// 普通售价 = 供货价 × (1 + 分站加价比例)。加价比例为 0 时售价等于供货价。
// 这些因子只乘进分组倍率，按倍率、按次、阶梯、图片、任务提交、工具附加费、违规扣费都从这条路径走，
// 不在 HandleGroupRatio 的 Realtime 预扣和任务按 token 重算里再乘一次。
// 加价幅度不进 PriceData.OtherRatios（会出现在客户日志的计价参数里）。
//
// 存储字段 Markup 仍是历史上的 k 倍率（库默认 1，界面也按倍率录入）。
// 1 表示不加价，因此计费时 加价比例 = k - 1；保存值 1.2 是 20% 加价，不能当成 120%。
// CostFactor 是供货倍率，小于 1 的值要原样使用，不再把 k<1 回退成 1，也不再要求供货倍率 ≤ 1。

// gin 上下文里记下的仍是存储口径的 k 和供货倍率 d：同一个请求后面的消费日志都从这里取（11.5 的记账）。
const (
	AdtySiteMarkupContextKey      = "adty_site_markup"
	AdtyTeamDiscountContextKey    = "adty_team_discount"
	AdtyTeamPriceBlockedKey       = "adty_team_price_blocked"
	AdtySiteCostFactorContextKey  = "adty_site_cost_factor"
	AdtySiteBilledRatioContextKey = "adty_site_billed_ratio"
	AdtySiteIdContextKey          = "adty_site_id"
	AdtySiteOwnerContextKey       = "adty_site_owner_user_id"
)

var (
	ErrAdtySitePricingConflict           = common.NewMessage("The prices were changed elsewhere. Reload and try again")
	ErrAdtySiteSingleMultiplierOnly      = common.NewMessage("Retail multiplier must be between 1 and 10 (up to 4 decimal places).")
	ErrAdtySubsiteTeamDiscountBelowFloor = common.NewMessage("Subsite team multiplier cannot be below 1 (supply price floor)")
	adtySiteMinMarkup                    = decimal.NewFromInt(1)
	adtySiteMaxMarkup                    = decimal.NewFromInt(10)
	adtyMainTeamMaxDiscount              = decimal.NewFromInt(1)
	adtyTeamMaxDiscount                  = decimal.NewFromInt(10)
)

func adtyNormalizeSitePriceModel(name string) string {
	return strings.TrimSpace(name)
}

func adtySitePrices(siteID int) ([]model.AdtySitePrice, error) {
	var rows []model.AdtySitePrice
	err := model.DB.Where("site_id = ? AND user_id = 0", siteID).Order("id").Find(&rows).Error
	return rows, err
}

// Load supply, retail rules and their version from a single SQL snapshot.
// The site anchors the join even when the last override has been removed.
func readRetailTerms(siteID int) (model.AdtySite, []model.AdtySitePrice, error) {
	var rows []struct {
		model.AdtySitePrice
		SiteVersion int64
		SiteStatus  string
		SiteOwner   int
		SiteCost    *decimal.Decimal
		TierCost    *decimal.Decimal
	}
	err := model.DB.Model(&model.AdtySite{}).
		Select(`prices.*, COALESCE(adty_sites.price_version, 0) AS site_version,
   adty_sites.status AS site_status, adty_sites.owner_user_id AS site_owner,
   adty_sites.cost_factor AS site_cost, adty_sites.tier_cost_factor AS tier_cost`).
		Joins(`LEFT JOIN adty_site_prices AS prices ON prices.site_id = adty_sites.id AND prices.user_id = 0 AND prices.model = '' AND (prices."group" = '' OR prices.group_enabled)`).
		Where("adty_sites.id = ?", siteID).Order("prices.id").Scan(&rows).Error
	if err != nil {
		return model.AdtySite{}, nil, err
	}
	if len(rows) == 0 {
		return model.AdtySite{}, nil, gorm.ErrRecordNotFound
	}
	first := rows[0]
	site := model.AdtySite{Id: siteID, Status: first.SiteStatus, OwnerUserId: first.SiteOwner, PriceVersion: first.SiteVersion, CostFactor: first.SiteCost, TierCostFactor: first.TierCost}
	prices := make([]model.AdtySitePrice, 0, len(rows))
	for _, row := range rows {
		if row.Id != 0 {
			prices = append(prices, row.AdtySitePrice)
			site.PriceVersion = max(site.PriceVersion, row.Version)
		}
	}
	return site, prices, nil
}

// AdtyBillingSiteForUser 是用户所属、并且按分站价扣费的站点：active、paused、closing 都按分站价，
// 其余（pending、closed、查不到）返回 nil。充值下单也用它决定加赠档位和谁出加赠。
func AdtyBillingSiteForUser(userId int) *model.AdtySite {
	if userId <= 0 || !resellerSetting().Enabled {
		return nil
	}
	site := AdtySiteForUser(userId)
	if !AdtySiteServesCustomers(site) {
		return nil
	}
	return site
}

// AdtySiteMarkup 返回分站客户在指定计费分组下的零售倍率 M（1 <= M <= 10）；
// 未配置分组覆盖时继承站点默认值。
func AdtySiteMarkup(userId int, group, modelName string) decimal.Decimal {
	site := AdtyBillingSiteForUser(userId)
	if site == nil {
		return adtySiteMinMarkup
	}
	prices, err := adtySitePrices(site.Id)
	if err != nil {
		common.SysError(common.LogText("load adty site prices failed: %s", err.Error()))
		return adtySiteMinMarkup
	}
	return adtyValidStoredMarkup(ResolveAdtySiteMarkupForGroup(prices, group), userId, group)
}

// AdtySiteCostFactor 是站点当前的供货折扣：单站覆盖 → 分站等级供货折扣（历史无等级行才回退旧全局值）。
func AdtySiteCostFactor(site *model.AdtySite) (decimal.Decimal, bool) {
	cfg := resellerSetting()
	var d decimal.Decimal
	switch {
	case site != nil && site.CostFactor != nil:
		d = *site.CostFactor
	case site != nil && site.TierCostFactor != nil:
		d = *site.TierCostFactor
	case cfg.CostFactor != nil:
		d = decimal.NewFromFloat(*cfg.CostFactor)
	default:
		return decimal.Zero, false
	}
	if !d.IsPositive() {
		return decimal.Zero, false
	}
	return d, true
}

// adtyStoredMarkupRatio 把存储的 k 换成已确认的加价比例。历史字段是倍率，默认 1 表示不加价，所以比例 = k - 1。
func adtyStoredMarkupRatio(k decimal.Decimal) decimal.Decimal {
	return k.Sub(decimal.NewFromInt(1))
}

// adtyMarkupFloat 把存储的 k 转成 float 给上下文和快照用。NaN、Inf 或非正数按 1（不加价）处理并记日志；0<k<1 原样返回。
func adtyMarkupFloat(k decimal.Decimal, userId int, group string) float64 {
	return adtyValidStoredMarkup(k, userId, group).InexactFloat64()
}

func adtyDecimalFloatInvalid(d decimal.Decimal) bool {
	// R5-05: Guard against huge exponents (e.g. "1e2000000000") before InexactFloat64/Rat
	// invokes big.Int.Exp and exhausts CPU/memory.
	if exp := d.Exponent(); exp < -18 || exp > 18 {
		return true
	}
	value := d.InexactFloat64()
	return math.IsNaN(value) || math.IsInf(value, 0)
}

func adtyValidStoredMarkup(k decimal.Decimal, userId int, group string) decimal.Decimal {
	if !k.IsPositive() || adtyDecimalFloatInvalid(k) {
		common.SysError(common.LogText("invalid site markup %s for user %d group %s, using 1", k.String(), userId, group))
		return adtySiteMinMarkup
	}
	if k.LessThan(adtySiteMinMarkup) {
		return adtySiteMinMarkup
	}
	if k.GreaterThan(adtySiteMaxMarkup) {
		return adtySiteMaxMarkup
	}
	return k
}

func adtyDecimalFiniteNonNegative(d decimal.Decimal) bool {
	value := d.InexactFloat64()
	return !math.IsNaN(value) && !math.IsInf(value, 0) && !d.IsNegative()
}

// adtySiteOrdinarySellRatioDec 用精确十进制计算：供货价因子 = 分组倍率 × 供货倍率，
// 普通售价因子 = 供货价因子 × 分组零售倍率 M（1 <= M <= 10）。计费结果不再经过 float64 往返。
func adtySiteOrdinarySellRatioDec(groupRatio, k, costFactor decimal.Decimal, userId int, group string) (marked, storedK decimal.Decimal, ok bool) {
	storedK = adtyValidStoredMarkup(k, userId, group)
	if !costFactor.IsPositive() {
		common.SysError(common.LogText("invalid site cost factor %s for user %d group %s, leaving group ratio unchanged", costFactor.String(), userId, group))
		return groupRatio, adtySiteMinMarkup, false
	}
	marked = groupRatio.Mul(costFactor).Mul(storedK)
	if !adtyDecimalFiniteNonNegative(marked) {
		common.SysError(common.LogText("site sell price overflow for user %d group %s, leaving group ratio unchanged", userId, group))
		return groupRatio, adtySiteMinMarkup, false
	}
	return marked, storedK, true
}

func adtyRememberBilledRatio(c *gin.Context, billed decimal.Decimal) {
	if c != nil {
		c.Set(AdtySiteBilledRatioContextKey, billed)
	}
}

// AdtyBilledGroupRatioFromContext 取出本次请求按精确十进制算出的计费分组倍率。
func AdtyBilledGroupRatioFromContext(c *gin.Context) (decimal.Decimal, bool) {
	if c == nil {
		return decimal.Zero, false
	}
	value, ok := c.Get(AdtySiteBilledRatioContextKey)
	if !ok {
		return decimal.Zero, false
	}
	billed, ok := value.(decimal.Decimal)
	return billed, ok
}

// AdtyApplySiteMarkupDecimal 按已确认公式用精确十进制计算供货价、售价和团队下限。
// 返回最终计费分组倍率和存储 k（1 表示加价比例为 0）。
func AdtyApplySiteMarkupDecimal(c *gin.Context, userId int, group string, groupRatio decimal.Decimal, modelName string) (billed, storedK decimal.Decimal) {
	if snap := AdtyFrozenPriceSnapshot(c); snap != nil && (snap.BillingGroup == "" || snap.BillingGroup == group) {
		if billed, ok := snap.BilledGroupRatioDecimal(); ok {
			k, ok := model.ParseSnapshotDecimal(snap.StoredMarkupK)
			if !ok {
				k = decimal.NewFromInt(1)
			}
			return billed, k
		}
	}
	teamFound, team, teamBlocked := adtyResolveTeamForRequest(c, userId, group)
	if teamFound && !teamBlocked && team.SiteId == 0 {
		// 主站团队 Key 优先判定：直接跳过分站加价链路，避免因客户所属分站缺少
		// 供货系数等配置误置 AdtyTeamPriceBlockedKey 导致 403，同时省去无效分站查询。
		billed, storedK = adtyApplyResolvedTeamProtocolPriceDecimal(c, group, groupRatio, groupRatio, decimal.NewFromInt(1), teamFound, team, teamBlocked)
		adtyRememberBilledRatio(c, billed)
		return billed, storedK
	}
	marked, storedK := adtyApplySiteMarkupOnlyDecimal(c, userId, group, groupRatio, team)
	billed, storedK = adtyApplyResolvedTeamProtocolPriceDecimal(c, group, groupRatio, marked, storedK, teamFound, team, teamBlocked)
	adtyRememberBilledRatio(c, billed)
	return billed, storedK
}

func adtyApplySiteMarkupOnlyDecimal(c *gin.Context, userId int, group string, groupRatio decimal.Decimal, team adtyTeamPrice) (decimal.Decimal, decimal.Decimal) {
	one := decimal.NewFromInt(1)
	factors := adtyDefaultPriceFactors(group, groupRatio)
	siteID := team.SiteId
	if siteID == 0 && resellerSetting().Enabled && userId > 0 {
		if c != nil {
			siteID = common.GetContextKeyInt(c, constant.ContextKeyUserSiteId)
		}
		if siteID == 0 {
			if site := AdtyBillingSiteForUser(userId); site != nil {
				siteID = site.Id
			}
		}
	}
	if siteID == 0 {
		adtyRememberPriceFactors(c, factors)
		return groupRatio, one
	}
	factors.MainSite = false
	factors.SiteId = siteID
	site, prices, err := readRetailTerms(siteID)
	if err != nil {
		if c != nil {
			c.Set(AdtyTeamPriceBlockedKey, true)
		}
		common.SysError(common.LogText("load adty site prices failed: %s", err.Error()))
		return groupRatio, one
	}
	// For a team key the team query already captured the supply terms. Use
	// those same terms for the retail comparison and the charged team price.
	if team.SiteId > 0 {
		site.CostFactor, site.TierCostFactor = team.SiteCostFactor, team.SiteTierCostFactor
	}
	if !AdtySiteServesCustomers(&site) {
		if c != nil {
			c.Set(AdtyTeamPriceBlockedKey, true)
		}
		return groupRatio, one
	}
	selected := ResolveAdtySitePriceForGroup(prices, group)
	factors.RuleVersion = fmt.Sprintf("site:%d:v%d:user:0:group:%s:row:%d:v%d", site.Id, site.PriceVersion, group, selected.Id, selected.Version)
	kDec := selected.Markup
	kUsed := adtyValidStoredMarkup(kDec, userId, group)
	k := kUsed.InexactFloat64()
	d, dOK := AdtySiteCostFactor(&site)
	if c != nil {
		c.Set(AdtySiteMarkupContextKey, k)
		c.Set(AdtySiteIdContextKey, site.Id)
		ownerID := site.OwnerUserId
		c.Set(AdtySiteOwnerContextKey, ownerID)
		factors.SiteOwnerUserId = ownerID
		if dOK {
			c.Set(AdtySiteCostFactorContextKey, d.InexactFloat64())
		}
	}
	if !dOK {
		if c != nil {
			c.Set(AdtyTeamPriceBlockedKey, true)
		}
		common.SysError(common.LogText("site cost factor missing for user %d group %s, blocking billing fail-closed", userId, group))
		adtyRememberPriceFactors(c, factors)
		return groupRatio, one
	}
	marked, storedK, ok := adtySiteOrdinarySellRatioDec(groupRatio, kUsed, d, userId, group)
	if !ok {
		if c != nil {
			c.Set(AdtyTeamPriceBlockedKey, true)
		}
		adtyRememberPriceFactors(c, factors)
		return marked, storedK
	}
	factors.RetailK = storedK
	factors.StoredK = storedK
	factors.MarkupRatio = adtyStoredMarkupRatio(storedK)
	factors.CostFactor = d
	factors.SupplyPrice = groupRatio.Mul(d)
	factors.SellPrice = marked
	adtyRememberPriceFactors(c, factors)
	return marked, storedK
}

func adtyResolveTeamForRequest(c *gin.Context, userId int, group string) (found bool, team adtyTeamPrice, blocked bool) {
	if c == nil || userId <= 0 {
		return false, team, false
	}
	tokenId := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if tokenId <= 0 || model.DB == nil {
		return false, team, false
	}
	var tok model.Token
	lookup := model.DB.Unscoped().Select("id", "team_id", "user_id", "team_key_status").Where("id = ? AND user_id = ? AND team_key_status = ?", tokenId, userId, model.AdtyTeamMemberActive).Limit(1).Find(&tok)
	if lookup.Error != nil {
		return false, team, true
	}
	if lookup.RowsAffected == 0 || tok.TeamId <= 0 {
		return false, team, false
	}
	team, err := readAdtyTeamPrice(model.DB, tok.TeamId, group)
	if err != nil || team.Status != model.AdtyTeamStatusActive || !team.valid() {
		return true, team, true
	}
	return true, team, false
}

// adtyApplyTeamProtocolPriceDecimal 计算团队计费倍率（R-32 #24 & #7）：
//   - 主站团队（team.SiteId == 0）：team_price = main_group_price × team.Discount（0 < discount <= 1，无下限）。
//   - 分站团队（team.SiteId > 0）：team_price = max(supply_price, supply_price × team.Discount)，
//     其中 supply_price = 分组倍率 × 供货倍率，team.Discount >= 1.0 是基于供货价的直接倍率（不得低于供货价）。
//
// 支付比例无效或结果溢出时置 AdtyTeamPriceBlockedKey，在预扣前拒绝。
func adtyApplyTeamProtocolPriceDecimal(c *gin.Context, userId int, groupRatio, marked, storedK decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	found, team, blocked := adtyResolveTeamForRequest(c, userId, "")
	return adtyApplyResolvedTeamProtocolPriceDecimal(c, "", groupRatio, marked, storedK, found, team, blocked)
}

func adtyApplyResolvedTeamProtocolPriceDecimal(c *gin.Context, group string, groupRatio, marked, storedK decimal.Decimal, found bool, team adtyTeamPrice, blocked bool) (decimal.Decimal, decimal.Decimal) {
	if c == nil {
		return marked, storedK
	}
	if blocked {
		c.Set(AdtyTeamPriceBlockedKey, true)
		return marked, storedK
	}
	if !found {
		return marked, storedK
	}
	factorDec := team.PayRatio
	var nextDec decimal.Decimal
	var supply decimal.Decimal
	var teamSiteID int
	var teamSiteOwnerID int
	var teamCostFactor decimal.Decimal
	effectiveK := storedK
	floorApplied := false
	if team.SiteId > 0 {
		if !resellerSetting().Enabled {
			c.Set(AdtyTeamPriceBlockedKey, true)
			return marked, storedK
		}
		site := team.site()
		if site.Id <= 0 || !AdtySiteServesCustomers(&site) {
			c.Set(AdtyTeamPriceBlockedKey, true)
			return marked, storedK
		}
		d, ok := AdtySiteCostFactor(&site)
		if !ok {
			c.Set(AdtyTeamPriceBlockedKey, true)
			return marked, storedK
		}
		ownerID := site.OwnerUserId
		if ownerID <= 0 {
			common.SysError("Request earning owner snapshot unavailable for team site billing")
			c.Set(AdtyTeamPriceBlockedKey, true)
			return marked, storedK
		}
		teamSiteID = site.Id
		teamSiteOwnerID = ownerID
		teamCostFactor = d
		supply = groupRatio.Mul(d)
		nextDec = team.billed(groupRatio, d)
		floorApplied = true
		effectiveK = decimal.Max(adtySiteMinMarkup, factorDec)
	} else {
		nextDec = team.billed(groupRatio, decimal.NewFromInt(1))
	}
	if !adtyDecimalFiniteNonNegative(nextDec) {
		c.Set(AdtyTeamPriceBlockedKey, true)
		return marked, storedK
	}
	if floorApplied {
		storedK = effectiveK
		c.Set(AdtySiteIdContextKey, teamSiteID)
		c.Set(AdtySiteOwnerContextKey, teamSiteOwnerID)
		c.Set(AdtySiteCostFactorContextKey, teamCostFactor.InexactFloat64())
		c.Set(AdtySiteMarkupContextKey, storedK.InexactFloat64())
	} else {
		// Main-site team key used by a subsite customer: clear any pre-existing
		// subsite markers and block flag via Gin's synchronized c.Set API (never
		// raw delete on c.Keys) so downstream snapshots, earnings, and gate checks
		// treat this charge strictly as main-site.
		storedK = adtySiteMinMarkup
		c.Set(AdtyTeamPriceBlockedKey, false)
		c.Set(AdtySiteIdContextKey, 0)
		c.Set(AdtySiteOwnerContextKey, 0)
		c.Set(AdtySiteCostFactorContextKey, 0.0)
		c.Set(AdtySiteMarkupContextKey, 0.0)
	}
	c.Set(AdtyTeamDiscountContextKey, factorDec.InexactFloat64())
	factors, ok := adtyPriceFactorsFromContext(c)
	if !ok {
		factors = adtyDefaultPriceFactors(group, groupRatio)
		factors.SellPrice = marked
		factors.StoredK = storedK
		factors.MarkupRatio = adtyStoredMarkupRatio(storedK)
	}
	factors.TeamApplied = true
	factors.TeamPayRatio = factorDec
	if floorApplied {
		factors.MainSite = false
		factors.SiteId = teamSiteID
		factors.SiteOwnerUserId = teamSiteOwnerID
		factors.CostFactor = teamCostFactor
		factors.SupplyPrice = supply
		factors.StoredK = storedK
		factors.MarkupRatio = adtyStoredMarkupRatio(storedK)
		factors.FloorApplied = true
		factors.SupplyFloor = supply
	} else {
		billingGroup := factors.BillingGroup
		if billingGroup == "" {
			billingGroup = group
		}
		factors = adtyDefaultPriceFactors(billingGroup, groupRatio)
		factors.TeamApplied = true
		factors.TeamPayRatio = factorDec
	}
	if factors.RuleVersion == "" {
		factors.RuleVersion = "platform"
	}
	factors.TeamID = team.Id
	factors.TeamPricingVersion = team.PricingVersion
	factors.TeamRuleVersion = team.RuleVersion
	factors.TeamPriceSource = team.source()
	factors.RuleVersion += fmt.Sprintf(":team:%d:v%d:%s:row:%d:v%d", team.Id, team.PricingVersion, team.source(), team.RuleID, team.RuleVersion)
	adtyRememberPriceFactors(c, factors)
	return nextDec, storedK
}

// AdtyTeamPriceBlocked 表示本次请求的团队支付比例无效或折后价溢出，计费应拒绝。
func AdtyTeamPriceBlocked(c *gin.Context) bool {
	return c != nil && c.GetBool(AdtyTeamPriceBlockedKey)
}

// validateAdtyTeamDiscountForSite 校验团队倍率配置（R-32 #24 & #7）：
// - 主站团队（siteID == 0）：0 < discount <= 1（最多 4 位小数）。
// - 分站团队（siteID > 0）：1 <= discount <= 10（最多 4 位小数，低于 1 返回供货价下限错误）。
func validateAdtyTeamDiscountForSite(siteID int, ratio decimal.Decimal) error {
	if adtyDecimalFloatInvalid(ratio) {
		return ErrAdtyTeamInvalid
	}
	if siteID > 0 {
		if ratio.LessThan(adtySiteMinMarkup) {
			return ErrAdtySubsiteTeamDiscountBelowFloor
		}
		if ratio.GreaterThan(adtyTeamMaxDiscount) || !ratio.Equal(ratio.Truncate(4)) {
			return ErrAdtyTeamInvalid
		}
		return nil
	}
	if !ratio.IsPositive() || ratio.GreaterThan(adtyMainTeamMaxDiscount) || !ratio.Equal(ratio.Truncate(4)) {
		return ErrAdtyTeamInvalid
	}
	return nil
}

// adtySiteTeamPayRatioConfigValidForSite 判断指定站点的团队倍率是否合法。
func adtySiteTeamPayRatioConfigValidForSite(siteID int, ratio decimal.Decimal) bool {
	return validateAdtyTeamDiscountForSite(siteID, ratio) == nil
}

// AdtySiteMarkupFromContext 取同一个请求里记下的 k 和 d；没有时 ok 为 false。
func AdtySiteMarkupFromContext(c *gin.Context) (k, d float64, ok bool) {
	if c == nil {
		return 0, 0, false
	}
	k = c.GetFloat64(AdtySiteMarkupContextKey)
	d = c.GetFloat64(AdtySiteCostFactorContextKey)
	return k, d, k > 0 && d > 0
}

// AdtyAppendSiteMarkupAdminInfo 把 k、d 记进日志的 admin_info，后台核对用；普通用户的日志投影看不到 admin_info。
func AdtyAppendSiteMarkupAdminInfo(c *gin.Context, other *model.LogOther) {
	k, d, ok := AdtySiteMarkupFromContext(c)
	if !ok || other == nil {
		return
	}
	other.SetAdmin("site_markup", k)
	other.SetAdmin("site_cost_factor", d)
	if siteId := c.GetInt(AdtySiteIdContextKey); siteId > 0 {
		other.SetAdmin("site_id", siteId)
		other.SetAdmin("site_owner_user_id", c.GetInt(AdtySiteOwnerContextKey))
	}
}

// AdtySitePricingInput 是站长保存定价的请求：默认 k、按分组的 k、按模型的独立 k，带乐观锁版本。
type AdtySitePricingInput struct {
	SiteId          int
	UserId          int // 0 = 全站定价；否则是这个客户的单独定价
	ActorId         int // 变更操作人（0 时默认取站点当前 OwnerUserId）
	DefaultMarkup   *decimal.Decimal
	ClearDefault    bool
	GroupMarkups    map[string]decimal.Decimal // 值为 0 表示删掉这个分组的单独价
	ModelMarkups    map[string]decimal.Decimal // 值为 0 表示删掉这个模型的独立加价，恢复全局
	ExpectedVersion int64
	Now             int64
}

func adtyUpsertPriceScopeVersion(tx *gorm.DB, siteId, userId int, version, _ int64) error {
	return model.UpsertAdtySitePriceScopeVersionTx(tx, siteId, userId, version, false)
}

func adtySitePricingVersionTx(tx *gorm.DB, siteId, userId int) (int64, error) {
	var version int64
	if err := tx.Model(&model.AdtySitePrice{}).Where("site_id = ? AND user_id = ?", siteId, userId).Select("COALESCE(MAX(version), 0)").Scan(&version).Error; err != nil {
		return 0, err
	}
	scopeVersion, err := model.GetAdtySitePriceScopeVersionTx(tx, siteId, userId)
	if err != nil {
		return 0, err
	}
	return max(version, scopeVersion), nil
}

func recordRetailRevisionTx(tx *gorm.DB, siteID, actorID int, next, now int64, before, after model.AdtySitePrice, existsBefore, existsAfter bool, group, kind, action string) error {
	beforeState, err := common.Marshal(map[string]any{"override": existsBefore, "price": before})
	if err != nil {
		return err
	}
	afterState, err := common.Marshal(map[string]any{"override": existsAfter, "price": after})
	if err != nil {
		return err
	}
	rev := model.AdtyPriceRevision{SiteId: siteID, ActorId: actorID, UserId: 0, Group: group, Model: "", Kind: kind, Action: action, Version: next, EffectiveAt: now, BeforeState: string(beforeState), AfterState: string(afterState), Before: before.Markup.String(), After: after.Markup.String(), CreatedAt: now}
	_, err = model.RecordAdtyPriceRevisionAuditTx(tx, rev)
	return err
}

// Newly saved retail prices take effect at commit. Pending maps are retained for API compatibility.
type AdtySitePricingResult struct {
	Version        int64                 `json:"version"`
	Immediate      []string              `json:"immediate"`
	Pending        map[string]int64      `json:"pending"` // 分组（空串是默认）→ 生效时间
	ModelImmediate []string              `json:"model_immediate,omitempty"`
	ModelPending   map[string]int64      `json:"model_pending,omitempty"`
	Prices         []model.AdtySitePrice `json:"prices"`
	Raised         []model.AdtySitePrice `json:"-"`
	Site           *model.AdtySite       `json:"-"`
}

// Retail multipliers must be between 1.0 and 10.0 with at most 4 decimal places.
func validRetailMarkup(k decimal.Decimal) bool {
	return !adtyDecimalFloatInvalid(k) && !k.LessThan(adtySiteMinMarkup) && !k.GreaterThan(adtySiteMaxMarkup) && k.Equal(k.Truncate(4))
}

// Only the final set of overrides determines which groups inherit a changed
// default. The positive supply factor cancels; a zero base stays free.
func retailRaisesTx(tx *gorm.DB, site *model.AdtySite, before, after []model.AdtySitePrice, now int64) ([]model.AdtySitePrice, error) {
	var groups []string
	if err := tx.Model(&model.AdtyGroup{}).Order("id").Pluck("id", &groups).Error; err != nil {
		return nil, err
	}
	var option model.Option
	if err := tx.Where(&model.Option{Key: "GroupRatio"}).Limit(1).Find(&option).Error; err != nil {
		return nil, err
	}
	var bases map[string]decimal.Decimal
	if option.Value != "" {
		if err := common.UnmarshalJsonStr(option.Value, &bases); err != nil {
			return nil, err
		}
	}
	var raised []model.AdtySitePrice
	for _, group := range groups {
		if model.IsReservedAdtyGroupID(group) || !adtySiteRowAllowsGroup(site, group) {
			continue
		}
		if base, ok := bases[group]; ok && base.IsZero() {
			continue
		}
		old := adtyValidStoredMarkup(ResolveAdtySiteMarkupForGroup(before, group), 0, group)
		next := ResolveAdtySitePriceForGroup(after, group)
		next.Markup = adtyValidStoredMarkup(next.Markup, 0, group)
		if next.Markup.GreaterThan(old) {
			next.Group, next.UpdatedAt = group, now
			raised = append(raised, next)
		}
	}
	return raised, nil
}

// SaveAdtySitePricing commits the site default and optional per-group retail
// multipliers. Legacy customer/model rows are retained for audit but are not
// considered by the new group resolver.
func SaveAdtySitePricing(input AdtySitePricingInput) (*AdtySitePricingResult, error) {
	if input.UserId != 0 || len(input.ModelMarkups) > 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if input.ClearDefault && input.DefaultMarkup != nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	if input.DefaultMarkup != nil && !validRetailMarkup(*input.DefaultMarkup) {
		return nil, ErrAdtySiteSingleMultiplierOnly
	}
	for rawGroup, value := range input.GroupMarkups {
		group := strings.TrimSpace(rawGroup)
		if group == "" || model.IsReservedAdtyGroupID(group) || !value.IsZero() && !validRetailMarkup(value) {
			return nil, ErrAdtySiteSingleMultiplierOnly
		}
	}
	now := input.Now
	if now == 0 {
		now = time.Now().Unix()
	}
	result := &AdtySitePricingResult{Pending: map[string]int64{}, ModelPending: map[string]int64{}}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockPricingGroupsTx(tx, input.GroupMarkups); err != nil {
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", input.SiteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status != model.AdtySiteStatusActive {
			return ErrAdtySiteStatus
		}
		for rawGroup, value := range input.GroupMarkups {
			if !value.IsZero() && !adtySiteRowAllowsGroup(&site, strings.TrimSpace(rawGroup)) {
				return model.ErrAdtyGroupNotFound
			}
		}
		var allRows []model.AdtySitePrice
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ?", site.Id).Order("id asc").Find(&allRows).Error; err != nil {
			return err
		}
		var defaultRow model.AdtySitePrice
		hasDefault := false
		groupRows := make(map[string]model.AdtySitePrice)
		for _, row := range allRows {
			if row.UserId != 0 || adtyNormalizeSitePriceModel(row.Model) != "" {
				continue
			}
			group := strings.TrimSpace(row.Group)
			if group == "" {
				if !hasDefault || row.Id > defaultRow.Id {
					defaultRow, hasDefault = row, true
				}
				continue
			}
			if !row.GroupEnabled {
				continue
			}
			if prior, exists := groupRows[group]; !exists || row.Id > prior.Id {
				groupRows[group] = row
			}
		}
		version, err := adtySitePricingVersionTx(tx, site.Id, 0)
		if err != nil {
			return err
		}
		if version != input.ExpectedVersion {
			return ErrAdtySitePricingConflict
		}
		next := version + 1
		actorID := input.ActorId
		if actorID <= 0 {
			actorID = site.OwnerUserId
		}
		writeRevision := func(before, after model.AdtySitePrice, existsBefore, existsAfter bool, group, kind, action string) error {
			return recordRetailRevisionTx(tx, site.Id, actorID, next, now, before, after, existsBefore, existsAfter, group, kind, action)
		}
		beforeDefault := adtySiteMinMarkup
		if hasDefault && defaultRow.Markup.IsPositive() {
			beforeDefault = defaultRow.Markup
		}
		if input.ClearDefault {
			if hasDefault {
				if err := tx.Delete(&defaultRow).Error; err != nil {
					return err
				}
				if err := writeRevision(defaultRow, model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: "", Model: "", Markup: adtySiteMinMarkup, Version: next, UpdatedAt: now}, true, false, "", "default", "deleted"); err != nil {
					return err
				}
				result.Immediate = append(result.Immediate, "")
				hasDefault = false
			}
		} else if input.DefaultMarkup != nil {
			after := *input.DefaultMarkup
			before := defaultRow
			if !hasDefault {
				before = model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: "", Model: "", Markup: beforeDefault}
			}
			afterRow := model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: "", Model: "", Markup: after, Version: next, UpdatedAt: now}
			if hasDefault {
				if err := tx.Model(&defaultRow).Updates(map[string]any{"markup": after, "pending_markup": decimal.Zero, "pending_at": 0, "version": next, "updated_at": now}).Error; err != nil {
					return err
				}
				afterRow = defaultRow
				afterRow.Markup, afterRow.PendingMarkup, afterRow.PendingAt, afterRow.Version, afterRow.UpdatedAt = after, decimal.Zero, 0, next, now
			} else if err := tx.Create(&afterRow).Error; err != nil {
				return err
			}
			if err := writeRevision(before, afterRow, hasDefault, true, "", "default", "immediate"); err != nil {
				return err
			}
			result.Immediate = append(result.Immediate, "")
			hasDefault, defaultRow = true, afterRow
		}
		afterDefault := adtySiteMinMarkup
		if hasDefault {
			afterDefault = defaultRow.Markup
		}
		for rawGroup, value := range input.GroupMarkups {
			group := strings.TrimSpace(rawGroup)
			before, exists := groupRows[group]
			if value.IsZero() {
				if !exists {
					continue
				}
				if err := tx.Delete(&before).Error; err != nil {
					return err
				}
				after := model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: group, Model: "", Markup: afterDefault, Version: next, UpdatedAt: now}
				if err := writeRevision(before, after, true, false, group, "group", "deleted"); err != nil {
					return err
				}
				result.Immediate = append(result.Immediate, group)
				delete(groupRows, group)
				continue
			}
			if !exists {
				before = model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: group, Model: "", Markup: beforeDefault}
			}
			after := model.AdtySitePrice{SiteId: site.Id, UserId: 0, Group: group, GroupEnabled: true, Model: "", Markup: value, Version: next, UpdatedAt: now}
			if exists {
				after.Id = before.Id
				if err := tx.Model(&after).Updates(map[string]any{"markup": value, "pending_markup": decimal.Zero, "pending_at": 0, "version": next, "updated_at": now}).Error; err != nil {
					return err
				}
			} else if err := tx.Create(&after).Error; err != nil {
				return err
			}
			if err := writeRevision(before, after, exists, true, group, "group", "immediate"); err != nil {
				return err
			}
			result.Immediate = append(result.Immediate, group)
			groupRows[group] = after
		}
		if err := tx.Model(&model.AdtySitePrice{}).Where(`site_id = ? AND user_id = 0 AND model = '' AND ("group" = '' OR group_enabled)`, site.Id).Update("version", next).Error; err != nil {
			return err
		}
		if err := adtyUpsertPriceScopeVersion(tx, site.Id, 0, next, now); err != nil {
			return err
		}
		result.Version, result.Site = next, &site
		if err := tx.Where(`site_id = ? AND user_id = 0 AND model = '' AND ("group" = '' OR group_enabled)`, site.Id).Order("id").Find(&result.Prices).Error; err != nil {
			return err
		}
		result.Raised, err = retailRaisesTx(tx, &site, allRows, result.Prices, now)
		if err != nil {
			return err
		}
		if len(result.Raised) > 0 {
			return EnsureAdtySiteMailConfiguredTx(tx, &site)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(result.Raised) > 0 {
		adtyNotifySiteMarkupIncrease(result.Site, 0, result.Raised)
	}
	return result, nil
}

// AdtyStampTaskSiteBilling 在任务提交时把这次请求的完整 G.2-11 快照和兼容 k、d 写进 BillingContext。
// 轮询结算和退款沿用快照，不受之后改价的影响。
func AdtyStampTaskSiteBilling(c *gin.Context, bc *model.TaskBillingContext) {
	if bc == nil {
		return
	}
	if k, d, ok := AdtySiteMarkupFromContext(c); ok {
		bc.SiteMarkup, bc.SiteCostFactor, bc.SiteId = k, d, c.GetInt(AdtySiteIdContextKey)
		bc.SiteOwnerUserId = c.GetInt(AdtySiteOwnerContextKey)
	}
	if snap := AdtyFrozenPriceSnapshot(c); snap != nil {
		bc.PriceSnapshot = snap
		if bc.SiteId == 0 && snap.SiteId > 0 {
			bc.SiteId, bc.SiteOwnerUserId = snap.SiteId, snap.SiteOwnerUserId
		}
		if bc.SiteMarkup == 0 {
			bc.SiteMarkup = snap.LegacyMarkupFloat()
		}
		if bc.SiteCostFactor == 0 {
			bc.SiteCostFactor = snap.LegacyCostFactorFloat()
		}
	}
}

// A legacy task without an accepted price keeps its original reservation.
// Today's group and site configuration cannot reconstruct yesterday's charge.
func adtyTaskRecalcGroupRatioDecimal(task *model.Task) (decimal.Decimal, bool) {
	if bc := task.PrivateData.BillingContext; bc != nil {
		if bc.PriceSnapshot != nil {
			if billed, ok := bc.PriceSnapshot.BilledGroupRatioDecimal(); ok && !billed.IsNegative() {
				return billed, true
			}
		}
		if bc.GroupRatio > 0 {
			return safeDecimalFromFiniteFloat(bc.GroupRatio)
		}
	}
	return decimal.Zero, false
}

// adtyOnConsumeLog 在每条消费日志之前调用：记下 k、d（admin_info），再交给 11.5 的收益记账。
func adtyOnConsumeLog(c *gin.Context, userId int, params *model.RecordConsumeLogParams) {
	if params == nil {
		return
	}
	// 只有乘过 k 的请求才补 admin_info；Other 为 nil 的日志保持原样（上游按 nil 存空串）。
	if _, _, ok := AdtySiteMarkupFromContext(c); ok {
		if params.Other == nil {
			params.Other = model.NewLogOther()
		}
		AdtyAppendSiteMarkupAdminInfo(c, params.Other)
	}
	if c != nil {
		if discount := c.GetFloat64(AdtyTeamDiscountContextKey); discount > 0 {
			if params.Other == nil {
				params.Other = model.NewLogOther()
			}
			params.Other.SetAdmin("team_discount", discount)
		}
	}
	adtyTakeBillingShortfall(c, params) // 余额下限：结算没扣到的差额记 admin_info
	if c != nil && c.GetBool(adtyDurableBillingContextKey) {
		if params.Other == nil {
			params.Other = model.NewLogOther()
		}
		key := c.GetString(adtyBillingOperationContextKey)
		params.Other.SetAdmin("billing_operation_key", key)
		if value, ok := c.Get(usageBillingContextKey); ok {
			if op, ok := value.(*model.BillingOperation); ok && op.OperationKey == key && op.UserId == userId {
				stampRequestUsageOwner(params.Other, op)
			}
		}
	}
	adtyRecordConsumeEarning(c, userId, params)
}

// AdtyApplySitePricing adjusts only the supplied group prices and fails closed on subsite pricing errors (R5-039).
func AdtyApplySitePricing(c *gin.Context, groupRatio map[string]float64) error {
	if _, err := AdtySitePriceList(c, groupRatio, "", nil); err != nil {
		common.SysError(common.LogText("load adty site prices failed: %s", err.Error()))
		return err
	}
	return nil
}

// AdtySitePriceList presents group and model prices from the same committed overrides.
func AdtySitePriceList(c *gin.Context, groupRatio map[string]float64, displayGroup string, pricing []model.Pricing) ([]model.Pricing, error) {
	return retailPriceList(c, groupRatio, pricing, nil)
}

func retailPriceList(c *gin.Context, groupRatio map[string]float64, pricing []model.Pricing, supply *decimal.Decimal) ([]model.Pricing, error) {
	userID := c.GetInt("id")
	priceUserID := userID
	var site *model.AdtySite
	if userID > 0 {
		site = AdtyBillingSiteForUser(userID)
	}
	// R3-052: When browsing a subsite anonymously or as a main-site user (e.g. the site owner
	// previewing their own subsite pricing), fall back to the request host's site with
	// site-level pricing (priceUserID = 0) instead of serving un-marked main-site prices.
	if site == nil {
		site = AdtySiteForRequest(c)
		if site != nil {
			priceUserID = 0
		}
	}
	if !AdtySiteServesCustomers(site) || !resellerSetting().Enabled {
		return pricing, nil
	}
	terms, prices, err := readRetailTerms(site.Id)
	if err != nil {
		return nil, err
	}
	d, ok := AdtySiteCostFactor(&terms)
	if supply != nil {
		d, ok = *supply, supply.IsPositive()
	}
	if !ok || !AdtySiteServesCustomers(&terms) {
		return nil, common.NewMessage("Subsite pricing configuration is invalid")
	}
	for group, ratio := range groupRatio {
		siteMultiplier := adtyValidStoredMarkup(ResolveAdtySiteMarkupForGroup(prices, group), priceUserID, group)
		marked, _, valid := adtySiteOrdinarySellRatioDec(decimal.NewFromFloat(ratio), siteMultiplier, d, priceUserID, group)
		if !valid {
			return nil, common.NewMessage("Subsite pricing configuration is invalid")
		}
		groupRatio[group] = marked.InexactFloat64()
	}
	return adtyAdjustModelPriceList(groupRatio, pricing), nil
}

func adtyAdjustModelPriceList(markedGroupRatio map[string]float64, pricing []model.Pricing) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	out := make([]model.Pricing, len(pricing))
	copy(out, pricing)
	for i := range out {
		out[i].GroupRatio = maps.Clone(markedGroupRatio)
	}
	return out
}

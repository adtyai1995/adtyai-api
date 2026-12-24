package service

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type AdtyPaymentScenes struct {
	Version         int64                    `json:"version"`
	Scenes          []model.AdtyPaymentScene `json:"scenes"`
	ProviderOptions []AdtyPaymentCapability  `json:"provider_options,omitempty"`
	MethodOptions   []AdtyMethodInfo         `json:"method_options,omitempty"`
}

type AdtyPaymentSceneView struct {
	Key     string           `json:"key"`
	Name    string           `json:"name"`
	MinUSD  decimal.Decimal  `json:"min_usd"`
	MaxUSD  decimal.Decimal  `json:"max_usd"`
	Methods []AdtyMethodInfo `json:"methods"`
}

var adtySceneKey = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
var adtySceneCurrency = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,15}$`)

func GetAdtyPaymentScenes() (*AdtyPaymentScenes, error) {
	config, err := model.GetAdtyPaymentSceneConfig(model.DB, false)
	if err != nil {
		return nil, err
	}
	view := &AdtyPaymentScenes{Version: config.Version}
	err = common.UnmarshalJsonStr(config.Payload, &view.Scenes)
	if err == nil {
		filtered := make([]model.AdtyPaymentScene, 0, len(view.Scenes))
		for _, scene := range view.Scenes {
			if !model.IsAllowedAdtyPaymentSceneBusiness(scene.Business) {
				continue
			}
			filtered = append(filtered, scene)
		}
		view.Scenes = filtered
		view.ProviderOptions = operableAdtyPaymentCapabilities()
		for _, provider := range AdtyPaymentProviders() {
			if !model.IsAdtyPaymentProvider(provider.Name()) {
				continue
			}
			view.MethodOptions = append(view.MethodOptions, provider.Methods()...)
		}
	}
	return view, err
}

func PrepareAdtyPaymentScenes(expected int64, scenes []model.AdtyPaymentScene) ([]byte, error) {
	if expected <= 0 || len(scenes) > 100 {
		return nil, common.NewMessage("Invalid parameters")
	}
	seen := map[string]bool{}
	for i := range scenes {
		scene := &scenes[i]
		// Keep optional restrictions as arrays in the editor's JSON contract.
		scene.Methods = append([]string{}, scene.Methods...)
		scene.ChannelIDs = append([]int{}, scene.ChannelIDs...)
		scene.Currencies = append([]string{}, scene.Currencies...)
		scene.SiteIDs = append([]int{}, scene.SiteIDs...)
		scene.UserTypes = append([]string{}, scene.UserTypes...)
		scene.Name = strings.TrimSpace(scene.Name)
		if !adtySceneKey.MatchString(scene.Key) || seen[scene.Key] || scene.Name == "" || utf8.RuneCountInString(scene.Name) > 120 ||
			!model.IsAllowedAdtyPaymentSceneBusiness(scene.Business) || len(scene.Providers) == 0 || len(scene.Providers) > 6 ||
			len(scene.Methods) > 100 || len(scene.ChannelIDs) > 1000 || len(scene.SiteIDs) > 1000 || len(scene.Currencies) > 32 || len(scene.UserTypes) > 6 ||
			!slices.Contains([]string{"all", "main", "all_sites", "selected"}, scene.SiteScope) ||
			(scene.SiteScope == "selected" && len(scene.SiteIDs) == 0) || (scene.SiteScope != "selected" && len(scene.SiteIDs) != 0) ||
			scene.MinUSD.IsNegative() || scene.MaxUSD.IsNegative() || (scene.MaxUSD.IsPositive() && scene.MinUSD.GreaterThan(scene.MaxUSD)) {
			return nil, common.NewMessage("Invalid parameters")
		}
		if len(scene.TeamIDs) > 1000 || (len(scene.TeamIDs) > 0 && scene.Business != model.AdtyBusinessTeamTopup) {
			return nil, common.NewMessage("Invalid parameters")
		}
		if len(scene.TeamIDs) > 0 {
			deduped := make([]int64, 0, len(scene.TeamIDs))
			seenTeams := make(map[int64]struct{}, len(scene.TeamIDs))
			for _, id := range scene.TeamIDs {
				if id <= 0 {
					return nil, common.NewMessage("Invalid parameters")
				}
				if _, dup := seenTeams[id]; dup {
					continue
				}
				seenTeams[id] = struct{}{}
				deduped = append(deduped, id)
			}
			scene.TeamIDs = deduped
		}
		if scene.Business == model.AdtyBusinessTeamTopup && (scene.SiteScope != "main" || len(scene.SiteIDs) != 0) {
			return nil, common.NewMessage("Invalid parameters")
		}
		if scene.Business == model.AdtyBusinessOwnerMarginTopup &&
			(!slices.Contains([]string{"all_sites", "selected"}, scene.SiteScope) || len(scene.UserTypes) != 1 || scene.UserTypes[0] != "site_owner") {
			return nil, common.NewMessage("Invalid parameters")
		}
		seen[scene.Key] = true
		for _, amount := range []decimal.Decimal{scene.MinUSD, scene.MaxUSD} {
			if amount.IsPositive() {
				if _, err := common.WalletQuotaFromDecimalStrict(amount.Mul(common.QuotaPerUnitDecimal())); err != nil {
					return nil, common.NewMessage("Invalid parameters")
				}
			}
		}
		for _, provider := range scene.Providers {
			if !model.IsAdtyPaymentProvider(provider) {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		for _, method := range scene.Methods {
			if len(method) == 0 || len(method) > 255 || strings.TrimSpace(method) != method {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		for _, currency := range scene.Currencies {
			if !adtySceneCurrency.MatchString(currency) {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		for _, kind := range scene.UserTypes {
			if !slices.Contains([]string{"main_customer", "site_customer", "site_owner", "affiliate", "admin", "root"}, kind) {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		for _, id := range scene.SiteIDs {
			if id <= 0 {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		for _, id := range scene.ChannelIDs {
			if id <= 0 || !slices.Contains(scene.Providers, model.PaymentProviderAdtyEpay) {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
	}
	if scenes == nil {
		scenes = []model.AdtyPaymentScene{}
	}
	payload, err := common.Marshal(scenes)
	if err != nil {
		return nil, err
	}
	if len(payload) > 256<<10 {
		return nil, common.NewMessage("Invalid parameters")
	}
	return payload, nil
}

// SaveAdtyPaymentScenes uses one CAS transaction for configuration and durable
// audit evidence. A log-store outage cannot erase a committed policy change.
func SaveAdtyPaymentScenes(actorID int, expected int64, scenes []model.AdtyPaymentScene, audit model.AuditLog) (*AdtyPaymentScenes, error) {
	payload, err := PrepareAdtyPaymentScenes(expected, scenes)
	if err != nil {
		return nil, err
	}
	if scenes == nil {
		scenes = []model.AdtyPaymentScene{}
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		config, err := model.GetAdtyPaymentSceneConfig(tx, true)
		if err != nil {
			return err
		}
		if config.Version != expected {
			return model.ErrAdtyPaymentSceneConflict
		}
		// R7-28 & R8-15: Validate referenced site, team, and epay channel IDs inside the
		// transaction after locking the scene config (canonical lock order:
		// adty_payment_scene_configs -> adty_sites -> adty_teams -> adty_epay_channels).
		// S05-P2-08: Batch-validate unique site, team, and channel IDs with IN queries.
		siteIDSet := make(map[int]struct{})
		teamIDSet := make(map[int64]struct{})
		channelIDSet := make(map[int]struct{})
		for _, scene := range scenes {
			for _, id := range scene.SiteIDs {
				siteIDSet[id] = struct{}{}
			}
			for _, id := range scene.TeamIDs {
				teamIDSet[id] = struct{}{}
			}
			for _, id := range scene.ChannelIDs {
				channelIDSet[id] = struct{}{}
			}
		}
		if len(siteIDSet) > 0 {
			siteIDs := make([]int, 0, len(siteIDSet))
			for id := range siteIDSet {
				siteIDs = append(siteIDs, id)
			}
			var count int64
			if err := tx.Model(&model.AdtySite{}).Where("id IN ? AND status <> ?", siteIDs, model.AdtySiteStatusDeleting).Count(&count).Error; err != nil {
				return err
			}
			if count != int64(len(siteIDs)) {
				return common.NewMessage("Invalid parameters")
			}
		}
		if len(teamIDSet) > 0 {
			teamIDs := make([]int64, 0, len(teamIDSet))
			for id := range teamIDSet {
				teamIDs = append(teamIDs, id)
			}
			var count int64
			if err := tx.Model(&model.AdtyTeam{}).Where("id IN ? AND site_id = ?", teamIDs, 0).Count(&count).Error; err != nil {
				return err
			}
			if count != int64(len(teamIDs)) {
				return common.NewMessage("Invalid parameters")
			}
		}
		if len(channelIDSet) > 0 {
			channelIDs := make([]int, 0, len(channelIDSet))
			for id := range channelIDSet {
				channelIDs = append(channelIDs, id)
			}
			var count int64
			if err := tx.Model(&model.AdtyEpayChannel{}).Where("id IN ?", channelIDs).Count(&count).Error; err != nil {
				return err
			}
			if count != int64(len(channelIDs)) {
				return common.NewMessage("Invalid parameters")
			}
		}
		var actor model.User
		if err := tx.First(&actor, actorID).Error; err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser || actor.Status != common.UserStatusEnabled || actor.StaffSiteId != 0 {
			return common.NewMessage("Forbidden")
		}
		if err := model.SaveAdtyPaymentSceneConfigCAS(tx, expected, string(payload), actorID, time.Now().Unix()); err != nil {
			return err
		}
		siteID := 0
		other := audit.Other
		other.RootInfo = model.AuditFields{
			"previous_version": expected,
			"version":          expected + 1,
			"scene_count":      len(scenes),
		}
		prepared, err := model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
			UserId: actor.Id, Username: actor.Username, ActorRole: actor.Role,
			SiteID: &siteID, ObjectType: "adty.payment_scenes", ObjectID: "config",
			Action: "adty.payment_scenes.update", Category: model.AuditCategoryOperation,
			Content: "Updated payment scenes",
			Before:  map[string]any{"version": expected},
			After:   map[string]any{"version": expected + 1, "scene_count": len(scenes)},
			Result:  model.AuditResultSuccess, Success: true,
			Status: audit.Status, Ip: audit.Ip, TokenRef: audit.TokenRef, AuthMethod: audit.AuthMethod,
			EventId: audit.EventId, RequestId: audit.RequestId, CreatedAt: audit.CreatedAt,
			Other: other,
		})
		if err != nil {
			return err
		}
		audit = prepared
		return model.AppendAuditIntentTx(tx, audit)
	})
	if err != nil {
		return nil, err
	}
	deliveryContext, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = model.DeliverAuditIntent(deliveryContext, audit.EventId)
	return &AdtyPaymentScenes{Version: expected + 1, Scenes: scenes}, nil
}

// SQL identities, never client-supplied roles or cached site assignments, decide
// audience eligibility. Employee accounts cannot pay even with a matching rule.
func adtyPaymentIdentity(db *gorm.DB, userID int, lock bool) (*model.User, string, error) {
	if userID <= 0 {
		return nil, "", common.NewMessage("This payment method is not available")
	}
	var user model.User
	query := db
	if lock {
		query = model.AdtyLockForUpdate(query)
	}
	if err := query.First(&user, userID).Error; err != nil {
		return nil, "", err
	}
	if user.Status != common.UserStatusEnabled || user.StaffSiteId != 0 {
		return nil, "", common.NewMessage("This payment method is not available")
	}
	if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(db, userID); empErr != nil {
		return nil, "", empErr
	} else if isEmp {
		return nil, "", common.NewMessage("This payment method is not available")
	}
	kind := "main_customer"
	switch {
	case user.Role == common.RoleRootUser:
		kind = "root"
	case user.SiteId > 0:
		kind = "site_customer"
	default:
		var ownedSites int64
		hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
		if err != nil {
			return nil, "", err
		}
		if hasSiteTable {
			if err := db.Model(&model.AdtySite{}).
				Where("owner_user_id = ? AND status NOT IN ?", userID, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
				Count(&ownedSites).Error; err != nil {
				return nil, "", err
			}
		}
		if ownedSites > 0 {
			kind = "site_owner"
		} else if user.Role == common.RoleAdminUser {
			kind = "admin"
		} else {
			var affiliates []model.ReferralAffiliate
			if err := db.Where("site_id = 0 AND user_id = ?", userID).Limit(1).Find(&affiliates).Error; err != nil {
				return nil, "", err
			}
			if len(affiliates) > 0 && affiliates[0].Status == model.ReferralAffiliateStatusApproved {
				kind = "affiliate"
			}
		}
	}
	return &user, kind, nil
}

func adtySceneAudience(scene model.AdtyPaymentScene, siteID int, kind string, business ...string) bool {
	want := model.AdtyBusinessWalletTopup
	if len(business) > 0 && business[0] != "" {
		want = business[0]
	}
	if !model.IsAllowedAdtyPaymentSceneBusiness(scene.Business) || !model.IsAllowedAdtyPaymentSceneBusiness(want) {
		return false
	}
	if !scene.Enabled || scene.Business != want || (len(scene.UserTypes) > 0 && !slices.Contains(scene.UserTypes, kind)) {
		return false
	}
	switch scene.SiteScope {
	case "all":
		return true
	case "main":
		return siteID == 0
	case "all_sites":
		return siteID > 0
	case "selected":
		return slices.Contains(scene.SiteIDs, siteID)
	}
	return false
}

// adtyScopedScenes resolves which payment scenes govern a top-up:
//   - Subsite teams (site > 0) always resolve via wallet_topup ("全站用户充值") rules
//     using siteID = team.SiteId and teamID = 0, never team_topup.
//   - Main-site teams (site == 0) resolve via team_topup ("主站团队充值") rules matching
//     teamID; an explicit main-site team policy replaces wallet inheritance even when
//     disabled, while fresh setups without any team_topup rule fall back to wallet_topup.
func adtyScopedScenes(scenes []model.AdtyPaymentScene, business string, site int, kind string, teamID int64) ([]model.AdtyPaymentScene, string) {
	if business != model.AdtyBusinessTeamTopup {
		return scenes, business
	}
	if site > 0 {
		return scenes, model.AdtyBusinessWalletTopup
	}
	var scoped []model.AdtyPaymentScene
	for _, scene := range scenes {
		if len(scene.TeamIDs) > 0 && !slices.Contains(scene.TeamIDs, teamID) {
			continue
		}
		enabled := scene.Enabled
		scene.Enabled = true
		if adtySceneAudience(scene, site, kind, business) {
			scene.Enabled = enabled
			scoped = append(scoped, scene)
		}
	}
	if len(scoped) > 0 {
		return scoped, business
	}
	for _, scene := range scenes {
		if scene.Key == model.AdtyBusinessWalletTopup {
			return []model.AdtyPaymentScene{scene}, model.AdtyBusinessWalletTopup
		}
	}
	return nil, business
}

func adtySceneMethod(scene model.AdtyPaymentScene, provider, method, currency string) bool {
	return slices.Contains(scene.Providers, provider) && (len(scene.Methods) == 0 || slices.Contains(scene.Methods, method)) &&
		(len(scene.Currencies) == 0 || slices.Contains(scene.Currencies, strings.ToUpper(currency)))
}

func AdtyPaymentScenesForUser(userID int, scope ...AdtyPaymentScope) ([]AdtyPaymentSceneView, error) {
	config, err := GetAdtyPaymentScenes()
	if err != nil {
		return nil, err
	}
	user, kind, err := adtyPaymentIdentity(model.DB, userID, false)
	if err != nil {
		return nil, err
	}
	siteID, business, err := adtyPaymentScopeIdentity(model.DB, user, scope, false)
	if err != nil {
		return nil, err
	}
	if isOwnerTopupBusiness(business) {
		kind = "site_owner"
	}
	views := []AdtyPaymentSceneView{}
	var teamID int64
	if len(scope) > 0 {
		teamID = scope[0].TeamID
	}
	scenes, business := adtyScopedScenes(config.Scenes, business, siteID, kind, teamID)
	var cachedEpayChannels []model.AdtyEpayChannel
	epayChannelsLoaded := false
	loadEpayChannels := func() ([]model.AdtyEpayChannel, error) {
		if !epayChannelsLoaded {
			var loadErr error
			cachedEpayChannels, loadErr = model.ListAdtyEpayChannels()
			if loadErr != nil {
				return nil, loadErr
			}
			epayChannelsLoaded = true
		}
		return cachedEpayChannels, nil
	}
	for _, scene := range scenes {
		if !adtySceneAudience(scene, siteID, kind, business) {
			continue
		}
		view := AdtyPaymentSceneView{Key: scene.Key, Name: scene.Name, MinUSD: scene.MinUSD, MaxUSD: scene.MaxUSD, Methods: []AdtyMethodInfo{}}
		for _, provider := range AdtyPaymentProviders() {
			for _, method := range provider.Methods() {
				if !method.Available || !adtySceneMethod(scene, provider.Name(), method.Id, method.Currency) {
					continue
				}
				if method.Kind == "epay" {
					channels, err := loadEpayChannels()
					if err != nil {
						return nil, err
					}
					channelMethods := adtyEpaySceneChannelMethodsFromList(channels, scene, method)
					view.Methods = append(view.Methods, channelMethods...)
					continue
				}
				if method.FaceUSD != "" {
					face, err := common.ParseBoundedDecimalString(method.FaceUSD, 12, 8)
					if err != nil || face.LessThan(scene.MinUSD) || (scene.MaxUSD.IsPositive() && face.GreaterThan(scene.MaxUSD)) {
						continue
					}
				}
				view.Methods = append(view.Methods, method)
			}
		}
		if len(view.Methods) > 0 {
			views = append(views, view)
		}
	}
	return views, nil
}

// AdtyPublicWalletPaymentMethodIDsForSite returns the distinct live wallet_topup
// payment method IDs permitted for the public customer audience of siteID
// (main_customer when siteID == 0, site_customer when siteID > 0), intersecting
// enabled payment scene rules with currently available provider methods/channels.
func AdtyPublicWalletPaymentMethodIDsForSite(siteID int) []string {
	if model.DB == nil {
		return AdtyAvailablePaymentMethodIDs()
	}
	config, err := GetAdtyPaymentScenes()
	if err != nil {
		return []string{}
	}
	kind := "main_customer"
	if siteID > 0 {
		kind = "site_customer"
	}
	matchedScenes := make([]model.AdtyPaymentScene, 0, len(config.Scenes))
	for _, scene := range config.Scenes {
		if adtySceneAudience(scene, siteID, kind, model.AdtyBusinessWalletTopup) {
			matchedScenes = append(matchedScenes, scene)
		}
	}
	if len(matchedScenes) == 0 {
		return []string{}
	}
	var cachedEpayChannels []model.AdtyEpayChannel
	epayChannelsLoaded := false
	epayChannelsErr := error(nil)
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, provider := range AdtyPaymentProviders() {
		for _, method := range provider.Methods() {
			if !method.Available || method.Id == "" {
				continue
			}
			if _, ok := seen[method.Id]; ok {
				continue
			}
			for _, scene := range matchedScenes {
				if !adtySceneMethod(scene, provider.Name(), method.Id, method.Currency) {
					continue
				}
				if method.Kind == "epay" {
					if !epayChannelsLoaded {
						cachedEpayChannels, epayChannelsErr = model.ListAdtyEpayChannels()
						epayChannelsLoaded = true
					}
					if epayChannelsErr != nil || len(adtyEpaySceneChannelMethodsFromList(cachedEpayChannels, scene, method)) == 0 {
						continue
					}
				}
				if method.FaceUSD != "" {
					face, parseErr := common.ParseBoundedDecimalString(method.FaceUSD, 12, 8)
					if parseErr != nil || face.LessThan(scene.MinUSD) || (scene.MaxUSD.IsPositive() && face.GreaterThan(scene.MaxUSD)) {
						continue
					}
				}
				seen[method.Id] = struct{}{}
				ids = append(ids, method.Id)
				break
			}
		}
	}
	return ids
}

// adtyEpaySceneChannelMethodsFromList 把一种易支付方式按通道展开成钱包里的按钮：每个启用的、
// 支持这种方式的、场景允许的通道各一个，名字用后台设的显示名称。顺序同挑通道（优先级高的在前）。
func adtyEpaySceneChannelMethodsFromList(channels []model.AdtyEpayChannel, scene model.AdtyPaymentScene, method AdtyMethodInfo) []AdtyMethodInfo {
	out := []AdtyMethodInfo{}
	for i := range channels {
		channel := &channels[i]
		if channel.Status != model.AdtyEpayStatusEnabled || !channel.HasCredentials() || (len(scene.ChannelIDs) > 0 && !slices.Contains(scene.ChannelIDs, channel.Id)) {
			continue
		}
		channelMethod := channel.MethodFor(method.Id)
		if channelMethod == nil {
			continue
		}
		entry := method
		entry.ChannelId = channel.Id
		entry.Label = channelMethod.DisplayName
		out = append(out, entry)
	}
	return out
}

// ErrAdtyEpayChosenChannelUnavailable 是客户选的易支付通道下不了单时的提示：不替客户换通道，让客户自己换一个按钮。
var ErrAdtyEpayChosenChannelUnavailable = common.NewMessage("This payment channel is not available right now. Choose another payment method.")

// AdtyEpayChannelAllowed 检查客户选的通道在这个场景里能不能用，返回挑通道时的候选范围。
// channelID 为 0 表示不指定，候选就是场景限定的通道（空表示不限）。
func AdtyEpayChannelAllowed(scene *model.AdtyPaymentScene, channelID int) ([]int, bool) {
	if channelID <= 0 {
		if scene == nil {
			return nil, true
		}
		return scene.ChannelIDs, true
	}
	if scene != nil && len(scene.ChannelIDs) > 0 && !slices.Contains(scene.ChannelIDs, channelID) {
		return nil, false
	}
	return []int{channelID}, true
}

func authorizeAdtyPaymentScene(db *gorm.DB, config *AdtyPaymentScenes, userID int, key, provider, method string, quote *AdtyQuote, lockUser bool) (*model.AdtyPaymentScene, *model.User, error) {
	if quote == nil {
		return nil, nil, common.NewMessage("Invalid parameters")
	}
	// R3-003 / R5-003 / S05-P2-04: Acquire AdtySite and AdtyTeam locks BEFORE User lock
	// to match canonical global lock order AdtySite -> AdtyTeam -> User, including when
	// owner margin top-up passes SiteID == 0.
	if lockUser && isOwnerTopupBusiness(quote.Business) {
		targetSiteID := quote.SiteID
		if targetSiteID <= 0 {
			var owned struct {
				Id int
			}
			if err := db.Model(&model.AdtySite{}).Select("id").Where("owner_user_id = ? AND status IN ?", userID, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Order("id ASC").Limit(1).Scan(&owned).Error; err != nil {
				return nil, nil, err
			}
			targetSiteID = owned.Id
		}
		if targetSiteID > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(db).First(&site, targetSiteID).Error; err != nil {
				return nil, nil, err
			}
		}
	}
	if lockUser && quote.Business == model.AdtyBusinessTeamTopup && quote.TeamID > 0 {
		var team model.AdtyTeam
		if err := model.AdtyLockForUpdate(db).First(&team, quote.TeamID).Error; err != nil {
			return nil, nil, err
		}
	}
	user, kind, err := adtyPaymentIdentity(db, userID, lockUser)
	if err != nil {
		return nil, nil, err
	}
	siteID, business, err := adtyPaymentScopeIdentity(db, user, []AdtyPaymentScope{{Business: quote.Business, SiteID: quote.SiteID, TeamID: quote.TeamID}}, lockUser)
	if err != nil {
		return nil, nil, err
	}
	scenes, business := adtyScopedScenes(config.Scenes, business, siteID, kind, quote.TeamID)
	if isOwnerTopupBusiness(business) {
		kind = "site_owner"
	}
	matchesScene := func(scene model.AdtyPaymentScene) bool {
		return adtySceneAudience(scene, siteID, kind, business) && quote.FaceUSD.IsPositive() &&
			!quote.FaceUSD.LessThan(scene.MinUSD) && (!scene.MaxUSD.IsPositive() || !quote.FaceUSD.GreaterThan(scene.MaxUSD)) &&
			adtySceneMethod(scene, provider, method, quote.PayCurrency)
	}
	if key != "" {
		for _, scene := range scenes {
			if scene.Key != key {
				continue
			}
			if matchesScene(scene) {
				return &scene, user, nil
			}
			break
		}
		return nil, nil, common.NewMessage("This payment method is not available")
	}
	// When no explicit payment_scene key is provided, prefer the default key
	// matching the resolved business, then fall back to the first matching scene.
	for _, scene := range scenes {
		if scene.Key == business && matchesScene(scene) {
			return &scene, user, nil
		}
	}
	for _, scene := range scenes {
		if matchesScene(scene) {
			return &scene, user, nil
		}
	}
	return nil, nil, common.NewMessage("This payment method is not available")
}

func AuthorizeAdtyPaymentScene(userID int, key, provider, method string, quote *AdtyQuote) (*model.AdtyPaymentScene, error) {
	config, err := GetAdtyPaymentScenes()
	if err != nil {
		return nil, err
	}
	scene, _, err := authorizeAdtyPaymentScene(model.DB, config, userID, key, provider, method, quote, false)
	return scene, err
}

// All production payment entry points converge here. Read/quote authorization
// cannot replace this transaction's check of the latest policy and SQL identity.
func CreateAdtyPaymentOrder(ext *model.PaymentOrder, key string, selected ...*model.AdtyEpayChannel) error {
	if ext == nil || ext.UserId <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	method := ext.Method
	quote := &AdtyQuote{TeamID: ext.TeamId, Business: ext.Business, SiteID: ext.SiteId, FaceUSD: ext.FaceUSD, PayAmount: ext.PayAmount, PayCurrency: ext.PayCurrency}
	config := &AdtyPaymentScenes{}
	bonusValues := map[string]string{}
	lockedSiteStatus := ""
	var lockedChannel *model.AdtyEpayChannel
	prepare := func(tx *gorm.DB) error {
		row, err := model.GetAdtyPaymentSceneConfig(tx, true)
		if err != nil {
			return err
		}
		for _, key := range []string{adty_setting.TopupSettingKeyMethodBonus, adty_setting.TopupSettingKeySiteBonusMarginFill, adty_setting.TopupSettingKeySiteMethodBonus} {
			value, err := model.LockOptionValueTx(tx, key)
			if err != nil {
				return err
			}
			bonusValues[key] = value
		}
		config.Version = row.Version
		if err := common.UnmarshalJsonStr(row.Payload, &config.Scenes); err != nil {
			return err
		}
		lockSiteID := ext.SiteId
		if lockSiteID <= 0 && ext.IsOwnerBusiness() {
			var owned struct {
				Id int
			}
			if err := tx.Model(&model.AdtySite{}).Select("id").
				Where("owner_user_id = ? AND status IN ?", ext.UserId, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).
				Order("id ASC").Limit(1).Scan(&owned).Error; err != nil {
				return err
			}
			lockSiteID = owned.Id
		}
		if lockSiteID > 0 {
			// R5-003 / F-P2-19: Lock AdtySite BEFORE AdtyEpayChannel so CreateAdtyPaymentOrder matches
			// CompleteAdtyTopUpTx's canonical AdtySite -> AdtyEpayChannel lock order, including when
			// owner margin top-up passes SiteId == 0.
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, lockSiteID).Error; err != nil {
				return err
			}
			if ext.SiteId > 0 {
				lockedSiteStatus = site.Status
			}
		}
		if ext.Provider == model.PaymentProviderAdtyEpay {
			var channel model.AdtyEpayChannel
			if ext.ChannelId <= 0 {
				return common.NewMessage("This payment method is not available")
			}
			if err := model.AdtyLockForUpdate(tx).First(&channel, ext.ChannelId).Error; err != nil {
				return err
			}
			if channel.Status != model.AdtyEpayStatusEnabled || !channel.HasCredentials() || len(selected) != 1 || !channel.SamePaymentIdentity(selected[0]) {
				return common.NewMessage("This payment method is not available")
			}
			ext.ChannelName = channel.Name
			ext.CheckoutGateway = strings.TrimRight(strings.TrimSpace(channel.GatewayURL), "/")
			ext.ProviderMerchantId = strings.TrimSpace(channel.MerchantId)
			ext.ChannelConfigVersion = channel.ConfigVersion
			lockedChannel = &channel
		}
		return nil
	}
	validate := func(tx *gorm.DB) error {
		scene, user, err := authorizeAdtyPaymentScene(tx, config, ext.UserId, key, ext.Provider, method, quote, true)
		if err != nil {
			return err
		}
		if !ext.IsOwnerBusiness() && user.SiteId != ext.SiteId {
			return common.NewMessage("This payment method is not available")
		}
		if ext.IsOwnerMargin() && !ext.ValidOwnerMarginCredit() {
			return common.NewMessage("Invalid parameters")
		}
		if err := model.ValidateAdtyTeamTopupCreateTx(tx, ext); err != nil {
			return err
		}
		// Epay capability is checked on this transaction's locked rows. Its
		// registry probe uses the global pool and must not run inside it.
		if ext.Provider != model.PaymentProviderAdtyEpay {
			provider := AdtyPaymentProviderByName(ext.Provider)
			if provider == nil || !provider.AvailableFor(method, quote) {
				return common.NewMessage("This payment method is not available")
			}
		}
		if ext.Provider == model.PaymentProviderAdtyEpay {
			if ext.PayAmount.LessThan(adtyMinEpayPayCNY) {
				return ErrAdtyEpayPayAmountTooSmall
			}
			if len(scene.ChannelIDs) > 0 && !slices.Contains(scene.ChannelIDs, ext.ChannelId) {
				return common.NewMessage("This payment method is not available")
			}
			var channelMethod *model.AdtyEpayChannelMethod
			if lockedChannel != nil {
				for i := range lockedChannel.Methods {
					if lockedChannel.Methods[i].Method == method {
						channelMethod = &lockedChannel.Methods[i]
						break
					}
				}
			}
			if channelMethod == nil {
				return gorm.ErrRecordNotFound
			}
			if !channelMethod.Enabled || (channelMethod.MinCNY.IsPositive() && ext.PayAmount.LessThan(channelMethod.MinCNY)) || (channelMethod.MaxCNY.IsPositive() && ext.PayAmount.GreaterThan(channelMethod.MaxCNY)) {
				return common.NewMessage("This payment method is not available")
			}
		}
		quotedBonusRate := ext.BonusRate
		quotedBonusUSD := ext.BonusUSD
		quotedCreditQuota := ext.CreditQuota
		var rule adty_setting.MethodBonusRule
		authorized, marginAllowed := false, false
		bonusMethod := AdtyBonusMethod(method)
		siteActive := ext.SiteId == 0 || lockedSiteStatus == model.AdtySiteStatusActive
		if bonusMethod != "" && ext.TeamId == 0 && !ext.IsOwnerBusiness() && siteActive {
			if ext.SiteId == 0 {
				rule, authorized, err = adty_setting.ParseMainMethodBonus(bonusValues[adty_setting.TopupSettingKeyMethodBonus], bonusMethod)
			} else {
				rule, authorized, err = adty_setting.ParseSiteMethodBonusRule(bonusValues[adty_setting.TopupSettingKeySiteMethodBonus], ext.SiteId, bonusMethod)
			}
			if err != nil {
				return err
			}
		}
		if ext.SiteId > 0 && siteActive {
			marginAllowed, err = adty_setting.ParseSiteBonusMarginFillAllowed(bonusValues[adty_setting.TopupSettingKeySiteBonusMarginFill], ext.SiteId)
			if err != nil {
				return err
			}
		}
		recalcBonusRate, recalcBonusUSD := decimal.Zero, decimal.Zero
		if authorized && rule.Enabled {
			rate, err := common.ParseBoundedDecimalString(rule.Rate, 4, 8)
			if err != nil || rate.IsNegative() || rate.GreaterThan(decimal.NewFromInt(1)) {
				return common.NewMessage("Invalid parameters")
			}
			recalcBonusRate, recalcBonusUSD = rate, ext.FaceUSD.Mul(rate).Round(8)
			if !recalcBonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor().IsPositive() {
				recalcBonusRate, recalcBonusUSD = decimal.Zero, decimal.Zero
			}
		}
		credit, err := common.WalletQuotaFromDecimalStrict(ext.FaceUSD.Add(recalcBonusUSD).Mul(common.QuotaPerUnitDecimal()).Floor())
		if err != nil || credit <= 0 {
			return common.NewMessage("Top-up quota exceeds the range the system can represent")
		}
		if ext.EnforceQuoteSnapshot {
			// C-P2-08: 事务内校验重算结果与下单前报价快照一致，避免管理员并发调价或改赠金导致静默错单。
			if !recalcBonusRate.Equal(quotedBonusRate) || !recalcBonusUSD.Equal(quotedBonusUSD) || int64(credit) != quotedCreditQuota {
				return ErrAdtyQuoteChanged
			}
			if ext.Provider == model.PaymentProviderAdtyEpay {
				currentPrice := decimal.NewFromFloat(operation_setting.GetPrice())
				if !currentPrice.IsPositive() {
					return common.NewMessage("The top-up price is not configured")
				}
				ratio := ext.TopupGroupRatio
				if !ratio.IsPositive() {
					ratio = decimal.NewFromInt(1)
				}
				expectedPay := ext.FaceUSD.Mul(currentPrice).Mul(ratio).Round(2)
				if !expectedPay.Equal(ext.PayAmount) {
					return ErrAdtyQuoteChanged
				}
			}
		}
		ext.BonusMethod, ext.BonusRate, ext.BonusUSD = bonusMethod, recalcBonusRate, recalcBonusUSD
		ext.CreditQuota = int64(credit)
		snapshot, err := common.Marshal(struct {
			Version         int64                  `json:"version"`
			Scene           model.AdtyPaymentScene `json:"scene"`
			UserRole        int                    `json:"user_role"`
			SiteID          int                    `json:"site_id"`
			BonusAuthorized bool                   `json:"bonus_authorized"`
			BonusEnabled    bool                   `json:"bonus_enabled"`
			BonusMethod     string                 `json:"bonus_method"`
			BonusRate       decimal.Decimal        `json:"bonus_rate"`
			BonusUSD        decimal.Decimal        `json:"bonus_usd"`
			FaceUSD         decimal.Decimal        `json:"face_usd"`
			MarginAllowed   bool                   `json:"margin_allowed"`
		}{config.Version, *scene, user.Role, ext.SiteId, authorized, authorized && rule.Enabled, bonusMethod, ext.BonusRate, ext.BonusUSD, ext.FaceUSD, marginAllowed})
		if err != nil {
			return err
		}
		ext.PaymentScene, ext.PaymentSceneName, ext.PaymentSceneVersion, ext.PaymentSceneSnapshot = scene.Key, scene.Name, config.Version, string(snapshot)
		if !siteActive {
			return nil
		}
		return ReserveAdtySiteGiftTx(tx, ext, marginAllowed)
	}
	return model.CreateAdtyTopUpWithPolicy(ext, prepare, validate)
}

func operableAdtyPaymentCapabilities() []AdtyPaymentCapability {
	out := make([]AdtyPaymentCapability, 0)
	for _, item := range AdtyPaymentCapabilities() {
		if model.IsAdtyPaymentProvider(item.Provider) {
			out = append(out, item)
		}
	}
	return out
}

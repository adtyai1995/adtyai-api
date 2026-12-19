package controller

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// 站长定价接口（任务 11.4）。站长中心的其余接口在 11.6；要求重新验证身份的二次确认也在 11.6 接上。

// adtyOwnedSite 取当前用户是站长的、没关的站；不是站长返回 403。
func adtyOwnedSite(c *gin.Context) (*model.AdtySite, bool) {
	var sites []model.AdtySite
	if err := model.DB.Where("owner_user_id = ? AND status IN ?", c.GetInt("id"),
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Limit(1).Find(&sites).Error; err != nil {
		common.ApiError(c, err)
		return nil, false
	}
	if len(sites) == 0 {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("You do not have an open site"))
		return nil, false
	}
	return &sites[0], true
}

type adtySitePricingBody struct {
	DefaultMarkup   *string           `json:"default_markup"`
	ClearDefault    bool              `json:"clear_default"`
	GroupMarkups    map[string]string `json:"group_markups"` // 值为 "0" 表示删掉这个分组的单独价
	ModelMarkups    map[string]string `json:"model_markups"` // 值为 "0" 表示删掉这个模型的独立加价
	ExpectedVersion int64             `json:"expected_version"`
}

// Limit the plain-decimal representation before parsing externally supplied exponents or coefficients.
var retailMarkupPattern = regexp.MustCompile(`^(?:[0-9]{1,2}(?:\.[0-9]{0,4})?|\.[0-9]{1,4})$`)

func parseRetailMarkup(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if !retailMarkupPattern.MatchString(raw) {
		return decimal.Zero, service.ErrAdtySiteSingleMultiplierOnly
	}
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, service.ErrAdtySiteSingleMultiplierOnly
	}
	if value.LessThan(decimal.NewFromInt(1)) || value.GreaterThan(decimal.NewFromInt(10)) {
		return decimal.Zero, service.ErrAdtySiteSingleMultiplierOnly
	}
	return value, nil
}

func decodeAdtySitePricingInput(c *gin.Context, site *model.AdtySite) (service.AdtySitePricingInput, bool) {
	if site == nil || (site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("You do not have an open site"))
		return service.AdtySitePricingInput{}, false
	}
	if site.Status != model.AdtySiteStatusActive {
		writePricingError(c, service.ErrAdtySiteStatus)
		return service.AdtySitePricingInput{}, false
	}
	var body adtySitePricingBody
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return service.AdtySitePricingInput{}, false
	}
	if len(body.ModelMarkups) > 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return service.AdtySitePricingInput{}, false
	}
	groupMarkups := make(map[string]decimal.Decimal, len(body.GroupMarkups))
	for group, raw := range body.GroupMarkups {
		trimmedGroup := strings.TrimSpace(group)
		if trimmedGroup == "" || model.IsReservedAdtyGroupID(trimmedGroup) {
			common.ApiError(c, service.ErrAdtySiteSingleMultiplierOnly)
			return service.AdtySitePricingInput{}, false
		}
		if strings.TrimSpace(raw) == "0" {
			groupMarkups[group] = decimal.Zero
			continue
		}
		value, err := parseRetailMarkup(raw)
		if err != nil {
			common.ApiError(c, err)
			return service.AdtySitePricingInput{}, false
		}
		groupMarkups[group] = value
	}
	input := service.AdtySitePricingInput{
		SiteId:          site.Id,
		UserId:          0,
		ClearDefault:    body.ClearDefault,
		ActorId:         c.GetInt("id"),
		ExpectedVersion: body.ExpectedVersion,
		GroupMarkups:    groupMarkups,
	}
	if body.DefaultMarkup != nil && strings.TrimSpace(*body.DefaultMarkup) != "" {
		value, err := parseRetailMarkup(*body.DefaultMarkup)
		if err != nil {
			common.ApiError(c, err)
			return service.AdtySitePricingInput{}, false
		}
		input.DefaultMarkup = &value
	}
	if input.ClearDefault && input.DefaultMarkup != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return service.AdtySitePricingInput{}, false
	}
	return input, true
}

func commitAdtySitePricing(c *gin.Context, input service.AdtySitePricingInput) {
	result, err := service.SaveAdtySitePricing(input)
	if err != nil {
		writePricingError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func saveAdtySitePricing(c *gin.Context, site *model.AdtySite) {
	input, ok := decodeAdtySitePricingInput(c, site)
	if !ok {
		return
	}
	commitAdtySitePricing(c, input)
}

// putAdtySitePricing 保存全站默认倍率和可选的分组零售倍率覆盖：必须经由
// PutAdtySitePricingWithProof 校验二次验证后调用。供货倍率、模型覆盖和主站标准
// 价格不能从这条路径改（SPRC-014）。
func putAdtySitePricing(c *gin.Context) {
	site, ok := adtyOwnedSite(c)
	if !ok {
		return
	}
	saveAdtySitePricing(c, site)
}

func writePricingError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrAdtySitePricingConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, err)
		return
	}
	common.ApiError(c, err)
}

package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type Midjourney struct {
	Id          int    `json:"id"`
	Code        int    `json:"code"`
	UserId      int    `json:"user_id" gorm:"index"`
	Action      string `json:"action" gorm:"type:varchar(40);index"`
	MjId        string `json:"mj_id" gorm:"index"`
	Prompt      string `json:"prompt"`
	PromptEn    string `json:"prompt_en"`
	Description string `json:"description"`
	State       string `json:"state"`
	SubmitTime  int64  `json:"submit_time" gorm:"index"`
	StartTime   int64  `json:"start_time" gorm:"index"`
	FinishTime  int64  `json:"finish_time" gorm:"index"`
	ImageUrl    string `json:"image_url"`
	VideoUrl    string `json:"video_url"`
	VideoUrls   string `json:"video_urls"`
	Status      string `json:"status" gorm:"type:varchar(20);index"`
	Progress    string `json:"progress" gorm:"type:varchar(30);index"`
	FailReason  string `json:"fail_reason"`
	ChannelId   int    `json:"channel_id"`
	Quota       int    `json:"quota"`
	Buttons     string `json:"buttons"`
	Properties  string `json:"properties"`

	TokenId                int     `json:"-" gorm:"default:0"`
	BillingChannelId       int     `json:"-" gorm:"default:0"`
	BillingSiteId          int     `json:"-" gorm:"default:0"`
	BillingSiteOwnerUserId int     `json:"-" gorm:"not null;default:0"`
	BillingSiteMarkup      float64 `json:"-" gorm:"default:0"`
	BillingSiteCostFactor  float64 `json:"-" gorm:"default:0"`
	BillingPriceSnapshot   string  `json:"-" gorm:"type:text"`
	BillingChargePending   bool    `json:"-" gorm:"index;not null"`
	BillingPending         bool    `json:"-" gorm:"index;not null"`
	BillingOperationKey    string  `json:"-" gorm:"type:varchar(191)"`
	BillingPayerKind       string  `json:"-" gorm:"type:varchar(16);not null;default:''"`
	BillingPayerTeamId     int64   `json:"-" gorm:"not null;default:0"`
	BillingTokenQuota      int     `json:"-"`
}

// TaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type TaskQueryParams struct {
	ChannelID      string
	MjID           string
	StartTimestamp string
	EndTimestamp   string
}

func GetAllUserTask(userId int, startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var tasks []*Midjourney
	if err := buildMidjourneyQuery(DB, userId, queryParams).Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		common.SysError(common.LogText("failed to query user midjourney tasks: %v", err))
		return nil
	}
	return tasks
}

func GetAllTasks(startIdx int, num int, queryParams TaskQueryParams) []*Midjourney {
	var tasks []*Midjourney
	if err := buildMidjourneyQuery(DB, 0, queryParams).Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		common.SysError(common.LogText("failed to query midjourney tasks: %v", err))
		return nil
	}
	return tasks
}

func GetAllUnFinishTasks() []*Midjourney {
	var tasks []*Midjourney
	var err error
	// get all tasks progress is not 100%
	err = DB.Where("progress != ? AND billing_charge_pending = ?", "100%", false).Order("id ASC").Limit(1000).Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedMidjourneyTasks reports whether at least one Midjourney task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the midjourney_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedMidjourneyTasks() bool {
	var id int
	err := DB.Model(&Midjourney{}).
		Where("progress != ?", "100%").
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyMJId(mjId string) *Midjourney {
	var mj *Midjourney
	var err error
	err = DB.Where("mj_id = ?", mjId).First(&mj).Error
	if err != nil {
		return nil
	}
	return mj
}

func GetByMJId(userId int, mjId string) (*Midjourney, error) {
	var rows []Midjourney
	if err := DB.Where("user_id = ? and mj_id = ?", userId, mjId).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

func GetByMJIds(userId int, mjIds []string) ([]*Midjourney, error) {
	var mj []*Midjourney
	if err := DB.Where("user_id = ? and mj_id in (?)", userId, mjIds).Find(&mj).Error; err != nil {
		return nil, err
	}
	return mj, nil
}

func (midjourney *Midjourney) Insert() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if midjourney.BillingSiteId > 0 {
			owner, err := CurrentAdtySiteFinancialOwnerTx(tx, midjourney.BillingSiteId)
			if err != nil {
				return err
			}
			midjourney.BillingSiteOwnerUserId = owner
		}
		if err := tx.Create(midjourney).Error; err != nil {
			return err
		}
		// R9-05: Atomically bind the pre-reserved BillingOperation to this
		// persisted Midjourney row in the same transaction (mirroring Task.InsertWithContext)
		// so a crash or DB hiccup before SettleMidjourneyTaskBilling cannot
		// leave reference_id=0 eligible for lease-expiry auto-refund or starve recovery.
		if midjourney.BillingChargePending && midjourney.BillingOperationKey != "" {
			hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
			if err != nil {
				return err
			}
			if hasOpTable {
				var existing []BillingOperation
				if err := lockForUpdate(tx).Where("operation_key = ?", midjourney.BillingOperationKey).Limit(1).Find(&existing).Error; err != nil {
					return err
				}
				if len(existing) > 0 {
					cur := existing[0]
					if cur.UserId != midjourney.UserId || cur.State != BillingReserved {
						return ErrBillingOperationConflict
					}
					updates := map[string]any{
						"kind":         "mj_charge",
						"reference_id": int64(midjourney.Id),
						"actual_quota": midjourney.Quota,
						"state":        BillingSettlePending,
					}
					if cur.EarningRootKey == "" {
						updates["earning_root_key"] = midjourney.BillingOperationKey
					}
					res := tx.Model(&BillingOperation{}).
						Where("operation_key = ? AND state = ?", midjourney.BillingOperationKey, BillingReserved).
						Updates(updates)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected != 1 {
						return ErrBillingOperationConflict
					}
				}
			}
		}
		return nil
	})
}

func (midjourney *Midjourney) Update() error {
	var err error
	err = DB.Save(midjourney).Error
	return err
}

func (midjourney *Midjourney) GetBillingChannelId() int {
	if midjourney.BillingChannelId > 0 {
		return midjourney.BillingChannelId
	}
	return midjourney.ChannelId
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus.
// Uses Model().Select("*").Updates() to avoid GORM Save()'s INSERT fallback.
func (midjourney *Midjourney) UpdateWithStatus(fromStatus string) (bool, error) {
	if midjourney.Status != fromStatus && (midjourney.Status == "FAILURE" || midjourney.Progress == "100%") && (midjourney.Quota > 0 || midjourney.BillingTokenQuota > 0) {
		midjourney.BillingPending = true
	}
	result := DB.Model(midjourney).Where("status = ?", fromStatus).Select("*").Updates(midjourney)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// CountAllTasks returns total midjourney tasks for admin query
func CountAllTasks(queryParams TaskQueryParams) int64 {
	var total int64
	if err := buildMidjourneyQuery(DB, 0, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count midjourney tasks: %v", err))
		return 0
	}
	return total
}

// CountAllUserTask returns total midjourney tasks for user
func CountAllUserTask(userId int, queryParams TaskQueryParams) int64 {
	var total int64
	if err := buildMidjourneyQuery(DB, userId, queryParams).Count(&total).Error; err != nil {
		common.SysError(common.LogText("failed to count user midjourney tasks: %v", err))
		return 0
	}
	return total
}

package model

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func queueChannelDeletedUnknownOrphansTx(tx *gorm.DB, channelID int, channelName, reason string) error {
	if tx == nil || channelID <= 0 {
		return nil
	}
	hasOrders, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil || !hasOrders {
		return err
	}
	hasOrphans, err := AdtyTableExists(tx, &PaymentOrphanEvent{})
	if err != nil || !hasOrphans {
		return err
	}
	var pending []PaymentOrder
	if err := tx.Select("trade_no, gateway_trade_id").
		Where("provider = ? AND channel_id = ? AND status = ?", PaymentProviderAdtyEpay, channelID, common.TopUpStatusPending).
		Order("id ASC").
		Find(&pending).Error; err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	now := common.GetTimestamp()
	for _, order := range pending {
		event := &PaymentOrphanEvent{
			Provider:    PaymentProviderAdtyEpay,
			EventID:     "epay-channel-unavailable:" + order.TradeNo,
			EventType:   "channel_deleted_unknown",
			ReferenceID: order.TradeNo,
			SessionID:   strings.TrimSpace(order.GatewayTradeId),
			Reason:      reason,
			Error:       fmt.Sprintf("channel %d (%s): %s", channelID, strings.TrimSpace(channelName), reason),
			Status:      PaymentOrphanStatusPendingReview,
			CreateTime:  now,
			UpdateTime:  now,
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(event).Error; err != nil {
			return err
		}
	}
	return nil
}

// AdtyEpayChannelSaveOptions unifies credential-retention semantics across MD5
// and RSA channels (C-P2-06). Each field explicitly declares whether an existing
// stored credential should be preserved during an update.
type AdtyEpayChannelSaveOptions struct {
	KeepMerchantKey        bool
	KeepMerchantPrivateKey bool
	KeepPlatformPublicKey  bool
	Audit                  *AuditLog
}

// adtyEpayChannelAuditValue deliberately excludes all signing material,
// including the platform public key. Only configuration and credential presence
// belong in the recoverable management evidence.
func adtyEpayChannelAuditValue(channel *AdtyEpayChannel) map[string]any {
	return map[string]any{
		"id": channel.Id, "name": channel.Name, "gateway_url": channel.GatewayURL,
		"merchant_id": channel.MerchantId, "sign_type": channel.EffectiveSignType(),
		"priority": channel.Priority, "weight": channel.Weight,
		"order_mode": channel.OrderMode, "probe_mode": channel.ProbeMode,
		"status": channel.Status, "status_reason": channel.StatusReason,
		"unpaid_threshold": channel.UnpaidThreshold, "methods": append([]AdtyEpayChannelMethod(nil), channel.Methods...),
		"unpaid_streak": channel.UnpaidStreak, "probe_fail_count": channel.ProbeFailCount,
		"probe_ok_count": channel.ProbeOkCount, "last_probe_at": channel.LastProbeAt,
		"config_version": channel.ConfigVersion, "credential_present": channel.HasCredentials(),
	}
}

func appendAdtyEpayChannelAuditTx(tx *gorm.DB, event *AuditLog, id int, params map[string]any, before, after any) error {
	if event == nil {
		return nil
	}
	var err error
	event.ObjectType, event.ObjectId = "adty.epay_channel", strconv.Itoa(id)
	event.BeforeValue, err = encodeOfficialAuditValue(before)
	if err != nil {
		return err
	}
	event.AfterValue, err = encodeOfficialAuditValue(after)
	if err != nil {
		return err
	}
	if event.Other.Op == nil {
		event.Other.Op = &AuditOperation{Action: event.Action}
	}
	if event.Other.Op.Params == nil {
		event.Other.Op.Params = AuditFields{}
	}
	event.Other.Op.Params["id"] = id
	for key, value := range params {
		event.Other.Op.Params[key] = value
	}
	return AppendAuditIntentTx(tx, *event)
}

func updatePaymentScenesForChannelTx(tx *gorm.DB, oldID, replacementID, actorID int) (updatedScenes, disabledScenes int, err error) {
	sceneCfg, err := GetAdtyPaymentSceneConfig(tx, true)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	var scenes []AdtyPaymentScene
	if strings.TrimSpace(sceneCfg.Payload) != "" {
		if err := common.Unmarshal([]byte(sceneCfg.Payload), &scenes); err != nil {
			return 0, 0, err
		}
	}
	for i := range scenes {
		if !slices.Contains(scenes[i].ChannelIDs, oldID) {
			continue
		}
		nextIDs := make([]int, 0, len(scenes[i].ChannelIDs))
		for _, cid := range scenes[i].ChannelIDs {
			if cid != oldID {
				nextIDs = append(nextIDs, cid)
			}
		}
		if replacementID > 0 {
			if !slices.Contains(nextIDs, replacementID) {
				nextIDs = append(nextIDs, replacementID)
			}
			scenes[i].ChannelIDs = nextIDs
		} else if len(nextIDs) > 0 {
			scenes[i].ChannelIDs = nextIDs
		} else {
			// R8-15: Removing the sole restricted Epay channel must never silently
			// widen the scene to all Epay channels (empty channel_ids means unrestricted).
			scenes[i].ChannelIDs = []int{}
			otherProviders := make([]string, 0, len(scenes[i].Providers))
			for _, p := range scenes[i].Providers {
				if p != PaymentProviderAdtyEpay {
					otherProviders = append(otherProviders, p)
				}
			}
			if len(otherProviders) > 0 {
				scenes[i].Providers = otherProviders
			} else {
				scenes[i].Enabled = false
				disabledScenes++
			}
		}
		updatedScenes++
	}
	if updatedScenes == 0 {
		return 0, 0, nil
	}
	payload, err := common.Marshal(scenes)
	if err != nil {
		return 0, 0, err
	}
	sceneCfg.Version++
	sceneCfg.Payload = string(payload)
	sceneCfg.UpdatedBy = actorID
	sceneCfg.UpdatedAt = time.Now().Unix()
	if err := SaveAdtyPaymentSceneConfig(tx, sceneCfg); err != nil {
		return 0, 0, err
	}
	return updatedScenes, disabledScenes, nil
}

// SaveAdtyEpayChannelWithOptions 新建或更新易支付通道，并按统一显式选项控制 MD5/RSA 密钥保留（C-P2-06）。
// 修改支付凭据或网关身份时会递增配置版本并重置故障计数；订单自身在创建时已冻结通道快照，无需历史回填。
func SaveAdtyEpayChannelWithOptions(channel *AdtyEpayChannel, opts AdtyEpayChannelSaveOptions) error {
	if channel == nil {
		return common.NewMessage("Invalid parameters")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var before any
		channel.SignType = channel.EffectiveSignType()
		methods := channel.Methods
		defer func() { channel.Methods = methods }()
		keepPublicKey := false
		keepCorruptedKey := false
		keepCorruptedPrivateKey := false
		identityChanged := false
		merchantOrGatewayChanged := false
		credentialsOrSignTypeChanged := false
		if channel.Id != 0 {
			var existing AdtyEpayChannel
			if err := AdtyLockForUpdate(tx).First(&existing, channel.Id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyEpayChannelNotFound
				}
				return err
			}
			if opts.Audit != nil {
				before = adtyEpayChannelAuditValue(&existing)
			}
			merchantOrGatewayChanged = strings.TrimSpace(existing.MerchantId) != strings.TrimSpace(channel.MerchantId) ||
				!strings.EqualFold(strings.TrimRight(strings.TrimSpace(existing.GatewayURL), "/"), strings.TrimRight(strings.TrimSpace(channel.GatewayURL), "/"))
			if channel.IsRSA() {
				// Clear inactive MD5 key so stale/corrupted columns never poison an RSA channel.
				channel.MerchantKey = ""
				if opts.KeepMerchantPrivateKey {
					if existing.Status == AdtyEpayStatusRevoked {
						return common.NewMessage("The Epay merchant private key is missing or invalid")
					}
					if existing.CredentialDecryptErr && existing.IsRSA() && existing.MerchantPrivateKey == "" {
						keepCorruptedPrivateKey = true
					}
					channel.MerchantPrivateKey = existing.MerchantPrivateKey
				}
				if opts.KeepPlatformPublicKey {
					if existing.Status == AdtyEpayStatusRevoked {
						return common.NewMessage("The Epay platform public key is missing or invalid")
					}
					keepPublicKey = true
					channel.PlatformPublicKey = existing.PlatformPublicKey
				}
				if !keepCorruptedPrivateKey && !channel.HasCredentials() {
					if strings.TrimSpace(channel.MerchantPrivateKey) == "" {
						return common.NewMessage("The Epay merchant private key is missing or invalid")
					}
					return common.NewMessage("The Epay platform public key is missing or invalid")
				}
			} else {
				// Clear inactive RSA columns so stale/corrupted columns never poison an MD5 channel.
				channel.MerchantPrivateKey = ""
				channel.PlatformPublicKey = ""
				if opts.KeepMerchantKey {
					if existing.Status == AdtyEpayStatusRevoked {
						return common.NewMessage("The merchant key is required")
					}
					if existing.CredentialDecryptErr && !existing.IsRSA() && existing.MerchantKey == "" {
						keepCorruptedKey = true
					}
					channel.MerchantKey = existing.MerchantKey
				}
				if !keepCorruptedKey && !channel.HasCredentials() {
					return common.NewMessage("The merchant key is required")
				}
			}
			credentialsOrSignTypeChanged = existing.EffectiveSignType() != channel.EffectiveSignType() ||
				(channel.IsRSA() && (existing.MerchantPrivateKey != channel.MerchantPrivateKey || existing.PlatformPublicKey != channel.PlatformPublicKey)) ||
				(!channel.IsRSA() && existing.MerchantKey != channel.MerchantKey)
			identityChanged = existing.Status == AdtyEpayStatusRevoked || !existing.SamePaymentIdentity(channel)
			verificationChanged := existing.Status == AdtyEpayStatusRevoked || !existing.PreservesOrderVerificationIdentity(channel)
			if verificationChanged {
				channel.ConfigVersion = existing.ConfigVersion + 1
			} else {
				channel.ConfigVersion = existing.ConfigVersion
			}
			if identityChanged {
				channel.UnpaidStreak = 0
				channel.ProbeFailCount = 0
				channel.ProbeOkCount = 0
				channel.LastProbeAt = 0
				for i := range methods {
					methods[i].ReturnType = ""
				}
			}
			// Status writes use their own operation; do not restore a stale status read
			// before acquiring the row lock. Re-configuring a revoked channel restores it
			// to disabled so Root can test and enable it again.
			if existing.Status == AdtyEpayStatusRevoked {
				channel.Status = AdtyEpayStatusDisabled
				channel.StatusReason = AdtyEpayReasonManual
			} else {
				channel.Status, channel.StatusReason = existing.Status, existing.StatusReason
			}
		}
		for i := range methods {
			if methods[i].TypeCode == "" {
				methods[i].TypeCode = methods[i].Method
			}
		}
		channel.Methods = nil
		toSave := *channel
		if err := sealAdtyEpayChannelCredentials(&toSave, keepCorruptedKey, keepCorruptedPrivateKey); err != nil {
			return err
		}
		if channel.Id == 0 {
			if toSave.ConfigVersion <= 0 {
				toSave.ConfigVersion = 1
			}
			channel.ConfigVersion = toSave.ConfigVersion
			toSave.Methods = methods
			if err := tx.Create(&toSave).Error; err != nil {
				return err
			}
			channel.Id = toSave.Id
			channel.CreatedAt = toSave.CreatedAt
			channel.UpdatedAt = toSave.UpdatedAt
			for i := range methods {
				methods[i].Id = adtyEpayMethodID(channel.Id, i+1)
				methods[i].ChannelId = channel.Id
			}
			if len(methods) > 0 {
				if err := tx.Model(&AdtyEpayChannel{}).Where("id = ?", channel.Id).Update("methods", AdtyJSONSlice[AdtyEpayChannelMethod](methods)).Error; err != nil {
					return err
				}
			}
		} else {
			for i := range methods {
				methods[i].Id = adtyEpayMethodID(channel.Id, i+1)
				methods[i].ChannelId = channel.Id
			}
			toSave.Methods = methods
			omit := []string{"created_at"}
			if !identityChanged {
				omit = append(omit, "unpaid_streak", "probe_fail_count", "probe_ok_count", "last_probe_at")
			}
			if keepCorruptedKey {
				omit = append(omit, "merchant_key")
			}
			if keepCorruptedPrivateKey {
				omit = append(omit, "merchant_private_key")
			}
			if keepPublicKey {
				omit = append(omit, "platform_public_key")
			}
			result := tx.Model(&AdtyEpayChannel{}).Where("id = ?", channel.Id).Omit(omit...).Select("*").Updates(&toSave)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return ErrAdtyEpayChannelNotFound
			}
			channel.UpdatedAt = toSave.UpdatedAt
			if merchantOrGatewayChanged || credentialsOrSignTypeChanged {
				reason := "Epay channel merchant or gateway changed while orders were pending"
				if !merchantOrGatewayChanged {
					reason = "Epay channel signing credentials or sign type changed while orders were pending"
				}
				if err := queueChannelDeletedUnknownOrphansTx(tx, channel.Id, channel.Name, reason); err != nil {
					return err
				}
			}
		}
		channel.Methods = methods
		if opts.Audit != nil {
			var saved AdtyEpayChannel
			if err := tx.First(&saved, channel.Id).Error; err != nil {
				return err
			}
			return appendAdtyEpayChannelAuditTx(tx, opts.Audit, saved.Id, map[string]any{
				"name": saved.Name, "sign_type": saved.EffectiveSignType(), "key_changed": credentialsOrSignTypeChanged,
			}, before, adtyEpayChannelAuditValue(&saved))
		}
		return nil
	})
}

// AdtyEpayChannelDeleteResult summarizes side effects of deleting a payment channel.
type AdtyEpayChannelDeleteResult struct {
	Id             int    `json:"id"`
	Name           string `json:"name"`
	UpdatedScenes  int    `json:"updated_scenes"`
	DisabledScenes int    `json:"disabled_scenes"`
}

// DeleteAdtyEpayChannel deletes any Epay payment channel while keeping payment
// scene restrictions safe.
func DeleteAdtyEpayChannel(id int) error {
	_, err := DeleteAdtyEpayChannelWithActor(id, 0)
	return err
}

// DeleteAdtyEpayChannelWithActor deletes a payment channel and cleans up payment
// scene references in one transaction (canonical lock order:
// adty_payment_scene_configs -> adty_epay_channels).
func DeleteAdtyEpayChannelWithActor(id, actorID int) (*AdtyEpayChannelDeleteResult, error) {
	return deleteAdtyEpayChannel(id, actorID, nil)
}

// DeleteAdtyEpayChannelWithAudit atomically persists management evidence and all
// channel deletion side effects, including scene changes and pending-order alerts.
func DeleteAdtyEpayChannelWithAudit(id, actorID int, event AuditLog) (*AdtyEpayChannelDeleteResult, error) {
	return deleteAdtyEpayChannel(id, actorID, &event)
}

func deleteAdtyEpayChannel(id, actorID int, event *AuditLog) (*AdtyEpayChannelDeleteResult, error) {
	var res *AdtyEpayChannelDeleteResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		updatedScenes, disabledScenes, err := updatePaymentScenesForChannelTx(tx, id, 0, actorID)
		if err != nil {
			return err
		}
		var channel AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&channel, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyEpayChannelNotFound
			}
			return err
		}
		if err := queueChannelDeletedUnknownOrphansTx(tx, id, channel.Name, "Epay channel was deleted while orders were pending"); err != nil {
			return err
		}
		if err := tx.Where("id = ?", id).Delete(&AdtyEpayChannel{}).Error; err != nil {
			return err
		}
		res = &AdtyEpayChannelDeleteResult{
			Id:             id,
			Name:           channel.Name,
			UpdatedScenes:  updatedScenes,
			DisabledScenes: disabledScenes,
		}
		return appendAdtyEpayChannelAuditTx(tx, event, id, map[string]any{
			"name": channel.Name, "updated_scenes": updatedScenes, "disabled_scenes": disabledScenes,
		}, adtyEpayChannelAuditValue(&channel), nil)
	})
	return res, err
}

// AdtyEpayChannelReplaceOptions describes how to replace an existing payment channel.
type AdtyEpayChannelReplaceOptions struct {
	TargetChannelID             int
	NewChannel                  *AdtyEpayChannel
	DeleteOld                   bool
	EnableTarget                bool
	ActorID                     int
	ExpectedTargetConfigVersion int64
	Audit                       *AuditLog
}

// AdtyEpayChannelReplaceResult summarizes a payment channel replacement.
type AdtyEpayChannelReplaceResult struct {
	OldID         int    `json:"old_id"`
	OldName       string `json:"old_name"`
	NewID         int    `json:"new_id"`
	NewName       string `json:"new_name"`
	DeletedOld    bool   `json:"deleted_old"`
	UpdatedScenes int    `json:"updated_scenes"`
}

// ReplaceAdtyEpayChannel replaces oldID with either an existing channel
// (TargetChannelID) or a newly created channel (NewChannel), atomically
// migrating all payment scene references and disabling or deleting the old channel.
func ReplaceAdtyEpayChannel(oldID int, opts AdtyEpayChannelReplaceOptions) (*AdtyEpayChannelReplaceResult, error) {
	hasTarget := opts.TargetChannelID > 0
	hasNew := opts.NewChannel != nil
	if hasTarget == hasNew {
		return nil, common.NewMessage("Invalid parameters")
	}
	if hasTarget && opts.TargetChannelID == oldID {
		return nil, common.NewMessage("Cannot replace a payment channel with itself")
	}
	var result *AdtyEpayChannelReplaceResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Acquire payment scene config option row lock before adty_epay_channels to match
		// the canonical lock order used by DeleteAdtyEpayChannel and SaveAdtyPaymentScenes.
		if _, err := GetAdtyPaymentSceneConfig(tx, true); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var oldChannel AdtyEpayChannel
		var targetChannel AdtyEpayChannel
		var targetBefore any
		if hasTarget {
			firstID, secondID := min(oldID, opts.TargetChannelID), max(oldID, opts.TargetChannelID)
			var first, second AdtyEpayChannel
			if err := AdtyLockForUpdate(tx).First(&first, firstID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyEpayChannelNotFound
				}
				return err
			}
			if err := AdtyLockForUpdate(tx).First(&second, secondID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyEpayChannelNotFound
				}
				return err
			}
			if first.Id == oldID {
				oldChannel, targetChannel = first, second
			} else {
				oldChannel, targetChannel = second, first
			}
			if opts.Audit != nil {
				targetBefore = adtyEpayChannelAuditValue(&targetChannel)
			}
			if targetChannel.Status == AdtyEpayStatusRevoked || !targetChannel.HasCredentials() {
				return common.NewMessage("The replacement payment channel is revoked or missing credentials")
			}
			if opts.EnableTarget {
				if opts.ExpectedTargetConfigVersion > 0 && targetChannel.ConfigVersion != opts.ExpectedTargetConfigVersion {
					return common.NewMessage("Channel configuration changed, please retry")
				}
				if targetChannel.CredentialDecryptErr {
					return common.NewMessage("Cannot enable this payment channel because its stored credentials cannot be decrypted. Re-enter the credentials first")
				}
				if err := setAdtyEpayChannelStatus(tx, targetChannel.Id, AdtyEpayStatusEnabled, AdtyEpayReasonManual); err != nil {
					return err
				}
			}
		} else {
			if err := AdtyLockForUpdate(tx).First(&oldChannel, oldID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyEpayChannelNotFound
				}
				return err
			}
			newCh := *opts.NewChannel
			newCh.Id = 0
			newCh.ConfigVersion = 1
			newCh.SignType = newCh.EffectiveSignType()
			methods := append([]AdtyEpayChannelMethod(nil), newCh.Methods...)
			newCh.Methods = nil
			if opts.EnableTarget {
				newCh.Status = AdtyEpayStatusEnabled
				newCh.StatusReason = ""
			} else {
				newCh.Status = AdtyEpayStatusDisabled
				newCh.StatusReason = AdtyEpayReasonManual
			}
			if err := sealAdtyEpayChannelCredentials(&newCh, false, false); err != nil {
				return err
			}
			if err := tx.Create(&newCh).Error; err != nil {
				return err
			}
			for i := range methods {
				methods[i].Id = adtyEpayMethodID(newCh.Id, i+1)
				methods[i].ChannelId = newCh.Id
				if methods[i].TypeCode == "" {
					methods[i].TypeCode = methods[i].Method
				}
			}
			if len(methods) > 0 {
				if err := tx.Model(&AdtyEpayChannel{}).Where("id = ?", newCh.Id).Update("methods", AdtyJSONSlice[AdtyEpayChannelMethod](methods)).Error; err != nil {
					return err
				}
			}
			newCh.Methods = methods
			targetChannel = newCh
			opts.NewChannel.Id = newCh.Id
			opts.NewChannel.ConfigVersion = newCh.ConfigVersion
			opts.NewChannel.Methods = methods
		}

		updatedScenes, _, err := updatePaymentScenesForChannelTx(tx, oldID, targetChannel.Id, opts.ActorID)
		if err != nil {
			return err
		}

		if opts.DeleteOld {
			if err := queueChannelDeletedUnknownOrphansTx(tx, oldID, oldChannel.Name, "Epay channel was replaced and deleted while orders were pending"); err != nil {
				return err
			}
			if err := tx.Where("id = ?", oldID).Delete(&AdtyEpayChannel{}).Error; err != nil {
				return err
			}
		} else if oldChannel.Status != AdtyEpayStatusRevoked {
			if err := setAdtyEpayChannelStatus(tx, oldID, AdtyEpayStatusDisabled, AdtyEpayReasonManual); err != nil {
				return err
			}
		}

		result = &AdtyEpayChannelReplaceResult{
			OldID:         oldChannel.Id,
			OldName:       oldChannel.Name,
			NewID:         targetChannel.Id,
			NewName:       targetChannel.Name,
			DeletedOld:    opts.DeleteOld,
			UpdatedScenes: updatedScenes,
		}
		if opts.Audit != nil {
			var savedTarget AdtyEpayChannel
			if err := tx.First(&savedTarget, targetChannel.Id).Error; err != nil {
				return err
			}
			before := adtyEpayChannelAuditValue(&oldChannel)
			before["target"] = targetBefore
			after := map[string]any{
				"deleted_old": opts.DeleteOld, "updated_scenes": updatedScenes,
				"target": adtyEpayChannelAuditValue(&savedTarget),
			}
			if !opts.DeleteOld {
				var savedOld AdtyEpayChannel
				if err := tx.First(&savedOld, oldID).Error; err != nil {
					return err
				}
				after["old_channel"] = adtyEpayChannelAuditValue(&savedOld)
			}
			return appendAdtyEpayChannelAuditTx(tx, opts.Audit, oldID, map[string]any{
				"old_name": result.OldName, "new_id": result.NewID, "new_name": result.NewName,
				"deleted_old": result.DeletedOld, "enable_target": opts.EnableTarget, "updated_scenes": result.UpdatedScenes,
			}, before, after)
		}
		return nil
	})
	return result, err
}

// SetAdtyEpayChannelStatus 改通道状态和原因；启用时清零连续未付和探活计数。
func SetAdtyEpayChannelStatus(id int, status, reason string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return setAdtyEpayChannelStatus(tx, id, status, reason)
	})
}

// SetAdtyEpayChannelStatusWithAudit freezes the actual row transition together
// with its management event before the status transaction can commit.
func SetAdtyEpayChannelStatusWithAudit(id int, status, reason string, event AuditLog) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var before AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&before, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyEpayChannelNotFound
			}
			return err
		}
		if err := setAdtyEpayChannelStatus(tx, id, status, reason); err != nil {
			return err
		}
		var after AdtyEpayChannel
		if err := tx.First(&after, id).Error; err != nil {
			return err
		}
		return appendAdtyEpayChannelAuditTx(tx, &event, id, map[string]any{"status": after.Status},
			adtyEpayChannelAuditValue(&before), adtyEpayChannelAuditValue(&after))
	})
}

// IncrementAdtyEpayUnpaidAndMaybeMaintain atomically verifies config_version
// under a FOR UPDATE row lock, increments unpaid_streak, and moves an enabled
// channel to maintenance(reason=unpaid) when the effective threshold is reached.
func IncrementAdtyEpayUnpaidAndMaybeMaintain(channelID int, expectedConfigVersion int64, threshold int) (movedToMaintenance bool, channelName string, streak int, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		var current AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&current, channelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if current.ConfigVersion != expectedConfigVersion || current.Status == AdtyEpayStatusRevoked {
			return nil
		}
		movedToMaintenance, channelName, streak, err = IncrementAdtyEpayUnpaidTx(tx, &current, threshold)
		return err
	})
	return
}

// IncrementAdtyEpayUnpaidTx updates a channel the caller has locked for this transition.
func IncrementAdtyEpayUnpaidTx(tx *gorm.DB, current *AdtyEpayChannel, threshold int) (bool, string, int, error) {
	nextStreak := current.UnpaidStreak + 1
	effectiveThreshold := threshold
	if current.UnpaidThreshold > 0 {
		effectiveThreshold = current.UnpaidThreshold
	}
	updates := map[string]any{"unpaid_streak": nextStreak}
	willMaintain := effectiveThreshold > 0 && nextStreak >= effectiveThreshold && current.Status == AdtyEpayStatusEnabled
	query := tx.Model(&AdtyEpayChannel{}).Where("id = ? AND config_version = ?", current.Id, current.ConfigVersion)
	if willMaintain {
		updates["status"] = AdtyEpayStatusMaintenance
		updates["status_reason"] = AdtyEpayReasonUnpaid
		query = query.Where("status = ?", AdtyEpayStatusEnabled)
	}
	res := query.Updates(updates)
	if res.Error != nil {
		return false, "", 0, res.Error
	}
	if res.RowsAffected == 0 {
		return false, "", 0, nil
	}
	return willMaintain, current.Name, nextStreak, nil
}

// ApplyAdtyEpayProbeResult atomically persists an Epay probe outcome inside a
// row-locked transaction, guarded by config_version and probeable status so a
// slow probe can never clobber an admin disable, revoke, edit, or manual
// maintenance transition that occurred while the probe was in flight (C2-P1-03).
func ApplyAdtyEpayProbeResult(id int, expectedConfigVersion int64, now int64, ok bool) (restored bool, okCount int, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		var current AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&current, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if current.ConfigVersion != expectedConfigVersion || current.CredentialDecryptErr || !current.HasCredentials() {
			return nil
		}
		probeable := current.Status == AdtyEpayStatusEnabled ||
			(current.Status == AdtyEpayStatusMaintenance && current.StatusReason == AdtyEpayReasonProbe)
		if !probeable {
			return nil
		}
		updates := map[string]any{"last_probe_at": now}
		if !ok {
			updates["probe_fail_count"] = current.ProbeFailCount + 1
			updates["probe_ok_count"] = 0
			if current.Status == AdtyEpayStatusEnabled {
				updates["status"] = AdtyEpayStatusMaintenance
				updates["status_reason"] = AdtyEpayReasonProbe
			}
			return tx.Model(&AdtyEpayChannel{}).
				Where("id = ? AND config_version = ? AND status = ? AND status_reason = ?", id, expectedConfigVersion, current.Status, current.StatusReason).
				Updates(updates).Error
		}
		nextOK := current.ProbeOkCount + 1
		if current.Status == AdtyEpayStatusMaintenance && current.StatusReason == AdtyEpayReasonProbe && nextOK >= 3 {
			updates["status"] = AdtyEpayStatusEnabled
			updates["status_reason"] = ""
			updates["unpaid_streak"] = 0
			updates["probe_fail_count"] = 0
			updates["probe_ok_count"] = 0
			res := tx.Model(&AdtyEpayChannel{}).
				Where("id = ? AND config_version = ? AND status = ? AND status_reason = ?", id, expectedConfigVersion, AdtyEpayStatusMaintenance, AdtyEpayReasonProbe).
				Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				restored = true
				okCount = nextOK
			}
			return nil
		}
		updates["probe_ok_count"] = nextOK
		updates["probe_fail_count"] = 0
		return tx.Model(&AdtyEpayChannel{}).
			Where("id = ? AND config_version = ? AND status = ? AND status_reason = ?", id, expectedConfigVersion, current.Status, current.StatusReason).
			Updates(updates).Error
	})
	return restored, okCount, err
}

// RevokeAdtyEpayChannelWithAudit commits permanent credential removal together
// with recoverable evidence. A log-store outage cannot lose the operation.
func RevokeAdtyEpayChannelWithAudit(id int, event AuditLog) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var channel AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&channel, id).Error; err != nil {
			return err
		}
		if err := setAdtyEpayChannelStatus(tx, id, AdtyEpayStatusRevoked, AdtyEpayReasonManual); err != nil {
			return err
		}
		if err := queueChannelDeletedUnknownOrphansTx(tx, id, channel.Name, "Epay channel credentials were revoked while orders were pending"); err != nil {
			return err
		}
		var revoked AdtyEpayChannel
		if err := tx.First(&revoked, id).Error; err != nil {
			return err
		}
		return appendAdtyEpayChannelAuditTx(tx, &event, id, nil,
			adtyEpayChannelAuditValue(&channel), adtyEpayChannelAuditValue(&revoked))
	})
}

func setAdtyEpayChannelStatus(tx *gorm.DB, id int, status, reason string) error {
	var current AdtyEpayChannel
	if err := AdtyLockForUpdate(tx).First(&current, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAdtyEpayChannelNotFound
		}
		return err
	}
	if current.Status == AdtyEpayStatusRevoked {
		if status == AdtyEpayStatusRevoked {
			return nil
		}
		return common.NewMessage("This payment channel's credentials have been revoked. Re-enter valid credentials to restore it")
	}
	if status == AdtyEpayStatusEnabled {
		if current.CredentialDecryptErr {
			return common.NewMessage("Cannot enable this payment channel because its stored credentials cannot be decrypted. Re-enter the credentials first")
		}
		if !current.HasCredentials() {
			return common.NewMessage("Cannot enable this payment channel because its credentials are incomplete")
		}
	}
	updates := map[string]any{"status": status, "status_reason": reason}
	if status == AdtyEpayStatusRevoked {
		updates["merchant_key"] = ""
		updates["merchant_private_key"] = ""
		updates["platform_public_key"] = ""
		updates["status_reason"] = AdtyEpayReasonManual
	}
	if status == AdtyEpayStatusEnabled {
		updates["status_reason"] = ""
		updates["unpaid_streak"] = 0
		updates["probe_fail_count"] = 0
		updates["probe_ok_count"] = 0
	}
	return tx.Model(&AdtyEpayChannel{}).Where("id = ?", id).Updates(updates).Error
}

func updateAdtyEpayMethodField(channelID int, methodName string, expectedConfigVersion int64, mutate func(*AdtyEpayChannelMethod)) error {
	methodName = strings.TrimSpace(methodName)
	if channelID <= 0 || methodName == "" {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var channel AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&channel, channelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if channel.ConfigVersion != expectedConfigVersion || channel.Status == AdtyEpayStatusRevoked {
			return nil
		}
		changed := false
		for i := range channel.Methods {
			if channel.Methods[i].Method == methodName {
				mutate(&channel.Methods[i])
				changed = true
				break
			}
		}
		if !changed {
			return nil
		}
		return tx.Model(&AdtyEpayChannel{}).
			Where("id = ? AND config_version = ?", channel.Id, expectedConfigVersion).
			Update("methods", channel.Methods).Error
	})
}

// AdtyEpayChannelTestChange contains only persistent facts from an authenticated
// test response. Gateway requests finish before this batch acquires any row lock.
type AdtyEpayChannelTestChange struct {
	Method     string
	Disable    bool
	ReturnType string
}

// ApplyAdtyEpayChannelTestResults commits all method changes and the test event
// together. A concurrent edit or status transition invalidates the whole batch.
func ApplyAdtyEpayChannelTestResults(tested *AdtyEpayChannel, changes []AdtyEpayChannelTestChange, event AuditLog) (map[string]bool, error) {
	disabled := make(map[string]bool)
	err := DB.Transaction(func(tx *gorm.DB) error {
		var current AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&current, tested.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyEpayChannelNotFound
			}
			return err
		}
		if current.ConfigVersion != tested.ConfigVersion || current.Status != tested.Status ||
			current.StatusReason != tested.StatusReason || current.OrderMode != tested.OrderMode ||
			current.Status == AdtyEpayStatusRevoked {
			return common.NewMessage("Channel configuration changed, please retry")
		}
		before := adtyEpayChannelAuditValue(&current)
		changed := false
		for _, change := range changes {
			for i := range current.Methods {
				method := &current.Methods[i]
				if method.Method != change.Method {
					continue
				}
				if change.Disable {
					changed = changed || method.Enabled
					method.Enabled = false
					disabled[method.Method] = true
				}
				if change.ReturnType != "" && method.ReturnType != change.ReturnType {
					method.ReturnType = change.ReturnType
					changed = true
				}
				break
			}
		}
		if changed {
			if err := tx.Model(&AdtyEpayChannel{}).Where("id = ?", current.Id).Update("methods", current.Methods).Error; err != nil {
				return err
			}
		}
		return appendAdtyEpayChannelAuditTx(tx, &event, current.Id, map[string]any{"order_mode": current.OrderMode},
			before, adtyEpayChannelAuditValue(&current))
	})
	return disabled, err
}

// UpdateAdtyEpayMethodReturnType 记下这种方式实际返回的是二维码、链接还是 scheme，
// 按通道 ID、方式名与 config_version 精准匹配，避免重排方式或并发编辑时误写。
func UpdateAdtyEpayMethodReturnType(channelID int, methodName string, expectedConfigVersion int64, returnType string) error {
	return updateAdtyEpayMethodField(channelID, methodName, expectedConfigVersion, func(m *AdtyEpayChannelMethod) {
		m.ReturnType = returnType
	})
}

// SetAdtyEpayMethodEnabled 打开或关闭一种方式（测试下单发现没开通时关掉），
// 按通道 ID、方式名与 config_version 精准匹配。
func SetAdtyEpayMethodEnabled(channelID int, methodName string, expectedConfigVersion int64, enabled bool) error {
	return updateAdtyEpayMethodField(channelID, methodName, expectedConfigVersion, func(m *AdtyEpayChannelMethod) {
		m.Enabled = enabled
	})
}

// AppendAdtyEpayChannelMethod appends or replaces a method on an existing channel row.
func AppendAdtyEpayChannelMethod(db *gorm.DB, method AdtyEpayChannelMethod) (*AdtyEpayChannelMethod, error) {
	if db == nil {
		db = DB
	}
	var saved AdtyEpayChannelMethod
	err := db.Transaction(func(tx *gorm.DB) error {
		var channel AdtyEpayChannel
		if err := AdtyLockForUpdate(tx).First(&channel, method.ChannelId).Error; err != nil {
			return err
		}
		if method.TypeCode == "" {
			method.TypeCode = method.Method
		}
		replaced := false
		for i := range channel.Methods {
			if channel.Methods[i].Method == method.Method {
				method.Id = adtyEpayMethodID(channel.Id, i+1)
				method.ChannelId = channel.Id
				channel.Methods[i] = method
				saved = method
				replaced = true
				break
			}
		}
		if !replaced {
			method.Id = adtyEpayMethodID(channel.Id, len(channel.Methods)+1)
			method.ChannelId = channel.Id
			channel.Methods = append(channel.Methods, method)
			saved = method
		}
		return tx.Model(&AdtyEpayChannel{}).Where("id = ?", channel.Id).Update("methods", channel.Methods).Error
	})
	return &saved, err
}

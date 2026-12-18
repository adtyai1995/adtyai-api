package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R18_03_EdgeCertExpiryAlertsUseDedicatedRootOnlyNotifyType(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Option{},
		&model.AdtyBilingualNoticeTemplate{},
		&model.AdtyEdgeCert{},
		&model.AdtyNotificationPublication{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyTodoItem{},
	)

	// Root user has default UpstreamModelUpdateNotifyEnabled == false.
	root := model.User{
		Id:       18301,
		Username: "r18_cert_root",
		Email:    "root@example.test",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&root).Error)

	// Customize channel_update notice template to ensure cert expiry alerts are NOT hijacked.
	require.NoError(t, db.Create(&model.AdtyBilingualNoticeTemplate{
		Key:       dto.NotifyTypeChannelUpdate,
		TitleZh:   "HIJACKED_ZH_SUBJECT",
		TitleEn:   "HIJACKED_EN_SUBJECT",
		ContentZh: "HIJACKED_ZH_BODY {{1}}",
		ContentEn: "HIJACKED_EN_BODY {{1}}",
		UpdatedAt: time.Now().Unix(),
	}).Error)

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	cert := model.AdtyEdgeCert{
		Environment: "prod",
		CertName:    "edge.example.test",
		Status:      model.AdtyEdgeCertStatusReady,
		CertPEM:     "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----",
		NotAfter:    now.Add(12 * time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&cert).Error)

	adtyEmitEdgeCertExpiryAlerts(context.Background(), "prod", []string{cert.CertName}, now)

	// 1. Watcher notice uses adtyNotifyTypeEdgeCertExpiry and is NOT overwritten by channel_update template.
	var notices []model.AdtyNotificationPublication
	require.NoError(t, db.Where("notice_kind = ?", model.AdtyNoticeKindWatcher).Find(&notices).Error)
	require.Len(t, notices, 1)
	assert.Equal(t, adtyNotifyTypeEdgeCertExpiry, notices[0].NotifyType)
	assert.Contains(t, notices[0].Title, "edge.example.test")
	assert.NotContains(t, notices[0].Title, "HIJACKED_")
	assert.NotContains(t, notices[0].Content, "HIJACKED_")

	// 2. Outbox entry uses adtyNotifyTypeEdgeCertExpiry and outbox retry with receives == nil
	// MUST NOT revoke the alert even when Root has UpstreamModelUpdateNotifyEnabled == false.
	var outboxes []model.AdtyOutboxDelivery
	require.NoError(t, db.Where("channel = ?", model.AdtyOutboxChannelWatcher).Find(&outboxes).Error)
	require.Len(t, outboxes, 1)
	assert.Equal(t, adtyNotifyTypeEdgeCertExpiry, outboxes[0].NotifyType)

	entry := outboxes[0].ToAdtyChannelWatcherOutbox()
	// Reset status to failed and invoke retry path (receives == nil); delivery may fail due to
	// no SMTP server in unit test, but status MUST NOT become "revoked".
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("id = ?", entry.Id).Update("status", AdtyWatcherOutboxFailed).Error)
	_ = deliverWatcherOutboxEntry(&entry, nil, false)
	var after model.AdtyOutboxDelivery
	require.NoError(t, db.First(&after, entry.Id).Error)
	assert.NotEqual(t, AdtyWatcherOutboxRevoked, after.Status, "edge cert expiry retry must never revoke when UpstreamModelUpdateNotifyEnabled is false")

	// 3. Scope check: edge cert expiry is Root-only (canEpay), never granted via channel:read alone.
	assert.True(t, adtyIsRootOnlyWatcherNotifyType(adtyNotifyTypeEdgeCertExpiry))
	assert.True(t, adtyWatcherNoticePermitted(adtyNotifyTypeEdgeCertExpiry, false, true))
	assert.False(t, adtyWatcherNoticePermitted(adtyNotifyTypeEdgeCertExpiry, true, false))
}

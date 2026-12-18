package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R12_04_OutboxRetentionDeletesDeliveredWatcherRows(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&AdtyOutboxDelivery{}))

	now := time.Now().Unix()
	cutoff := now - 3600

	oldDelivered := AdtyOutboxDelivery{
		Channel:   "watcher",
		Recipient: "channel:1",
		Status:    "delivered",
		CreatedAt: cutoff - 120,
		UpdatedAt: cutoff - 120,
	}
	oldPending := AdtyOutboxDelivery{
		Channel:   "watcher",
		Recipient: "channel:2",
		Status:    "pending",
		CreatedAt: cutoff - 120,
		UpdatedAt: cutoff - 120,
	}
	freshDelivered := AdtyOutboxDelivery{
		Channel:   "watcher",
		Recipient: "channel:3",
		Status:    "delivered",
		CreatedAt: cutoff + 120,
		UpdatedAt: cutoff + 120,
	}
	require.NoError(t, db.Create(&oldDelivered).Error)
	require.NoError(t, db.Create(&oldPending).Error)
	require.NoError(t, db.Create(&freshDelivered).Error)

	deleted, _, err := DeleteOldAdtyOutboxDeliveriesBatchAfter(context.Background(), cutoff, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted, "old delivered watcher row must be deleted")

	var remaining []AdtyOutboxDelivery
	require.NoError(t, db.Order("id ASC").Find(&remaining).Error)
	require.Len(t, remaining, 2)
	assert.Equal(t, oldPending.Id, remaining[0].Id)
	assert.Equal(t, freshDelivered.Id, remaining[1].Id)
}

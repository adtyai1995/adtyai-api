package service

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAdtyTranslationSlotsExpireIndependently(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Unix(1000, 0)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	long, err := acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, long)
	short, err := acquireAdtyTranslationSlot(client, 2, time.Second)
	require.NoError(t, err)
	require.NotNil(t, short)
	require.Equal(t, time.Minute, server.TTL(translationLeasesKey))

	denied, err := acquireAdtyTranslationSlot(client, 2, time.Second)
	require.NoError(t, err)
	require.Nil(t, denied)

	server.SetTime(now.Add(time.Second))
	server.FastForward(time.Second)
	next, err := acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next)
	short()
	denied, err = acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.Nil(t, denied)

	long()
	next()
	require.False(t, server.Exists(translationLeasesKey))
}

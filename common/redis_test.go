package common

import (
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedisPubSubTopicAndHelpers(t *testing.T) {
	oldRDB := RDB
	t.Cleanup(func() {
		RDB = oldRDB
	})

	RDB = nil
	assert.Equal(t, "adty:options:reload", RedisPubSubTopic("adty:options:reload"))
	assert.Equal(t, "", RedisPubSubTopic(""))

	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", DB: 7})
	t.Cleanup(func() { _ = client.Close() })
	RDB = client
	assert.Equal(t, "adty:options:reload:db:7", RedisPubSubTopic("adty:options:reload"))

	ctx, cancel := RedisOpContext()
	defer cancel()
	_, hasDeadline := ctx.Deadline()
	assert.True(t, hasDeadline)

	type sample struct {
		Id       int
		Name     string
		Enabled  bool
		Optional *string
	}
	var out sample
	require.NoError(t, RedisDecodeHashMap(map[string]string{
		"Id":       "42",
		"Name":     "alice",
		"Enabled":  "true",
		"Optional": "ok",
	}, &out))
	assert.Equal(t, 42, out.Id)
	assert.Equal(t, "alice", out.Name)
	assert.True(t, out.Enabled)
	require.NotNil(t, out.Optional)
	assert.Equal(t, "ok", *out.Optional)

	assert.Error(t, RedisDecodeHashMap(map[string]string{}, &out))
}

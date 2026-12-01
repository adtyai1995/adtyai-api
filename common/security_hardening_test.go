package common

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alicebob/miniredis/v2"
	"github.com/pquerna/otp"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewInsecureTLSConfigReturnsIsolatedCopy(t *testing.T) {
	c1 := NewInsecureTLSConfig()
	c2 := NewInsecureTLSConfig()
	require.NotNil(t, c1)
	require.NotNil(t, c2)
	assert.True(t, c1.InsecureSkipVerify)
	assert.True(t, c2.InsecureSkipVerify)
	assert.NotSame(t, c1, c2)

	c1.ServerName = "mutated.example.com"
	assert.Empty(t, c2.ServerName)
}

func TestDerivePurposeKeyDomainSeparation(t *testing.T) {
	origCrypto := CryptoSecret
	t.Cleanup(func() { CryptoSecret = origCrypto })
	CryptoSecret = "0123456789abcdef0123456789abcdef-original"

	k1 := DerivePurposeKey("purpose-alpha")
	k2 := DerivePurposeKey("purpose-beta")
	k1Again := DerivePurposeKey("purpose-alpha")

	assert.Len(t, k1, 32)
	assert.Len(t, k2, 32)
	assert.Equal(t, k1, k1Again)
	assert.NotEqual(t, k1, k2)
	assert.Equal(t, "0123456789abcdef0123456789abcdef-original", CryptoSecret)
}

func TestValidJSONAndSafeDecimalFromFloat(t *testing.T) {
	assert.True(t, Valid([]byte(`{"ok":true,"n":123}`)))
	assert.False(t, Valid([]byte(`{"ok":`)))

	d, err := SafeDecimalFromFloat(12.34)
	require.NoError(t, err)
	assert.Equal(t, "12.34", d.String())

	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := SafeDecimalFromFloat(bad)
		assert.Error(t, err)
	}
}

func TestIsPrivateIPUnifiedAndPortRanges(t *testing.T) {
	privateCases := []string{
		"0.0.0.0",
		"10.0.0.1",
		"100.64.0.1",
		"127.0.0.1",
		"169.254.169.254",
		"172.16.0.1",
		"192.168.1.1",
		"198.18.0.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::",
		"::1",
		"fc00::1",
		"fd12:3456::1",
		"fe80::1",
		"64:ff9b::127.0.0.1",
		"2002:7f00:1::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:0:127.0.0.1",
	}
	for _, raw := range privateCases {
		ip := net.ParseIP(raw)
		require.NotNil(t, ip, raw)
		assert.True(t, IsPrivateIP(ip), "expected %s to be private/reserved", raw)
	}
	assert.True(t, IsPrivateIP(nil))

	publicCases := []string{
		"1.1.1.1",
		"8.8.8.8",
		"::ffff:8.8.8.8",
		"2606:4700:4700::1111",
	}
	for _, raw := range publicCases {
		ip := net.ParseIP(raw)
		require.NotNil(t, ip, raw)
		assert.False(t, IsPrivateIP(ip), "expected %s to be public", raw)
	}

	ranges, err := parsePortRanges([]string{"80", "443", "1-65535"})
	require.NoError(t, err)
	assert.Len(t, ranges, 3)

	p, err := NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{"80", "8000-9000"}, false)
	require.NoError(t, err)
	assert.True(t, p.isAllowedPort(80))
	assert.True(t, p.isAllowedPort(8500))
	assert.False(t, p.isAllowedPort(443))
}

func TestRecordLoginFailureRedisAtomicTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	origRDB := RDB
	origEnabled := RedisEnabled
	t.Cleanup(func() {
		RDB = origRDB
		RedisEnabled = origEnabled
	})
	RDB = client
	RedisEnabled = true

	require.NoError(t, RecordLoginFailure("Alice"))
	redisKey := loginLockRedisKey(loginLockNameKey("Alice"))
	val, err := client.Get(context.Background(), redisKey).Int()
	require.NoError(t, err)
	assert.Equal(t, 1, val)
	assert.Greater(t, mr.TTL(redisKey), time.Duration(0))

	// Second failure after time advances must refresh the sliding window TTL.
	mr.FastForward(10 * time.Minute)
	assert.Less(t, mr.TTL(redisKey), 6*time.Minute)
	require.NoError(t, RecordLoginFailure("Alice"))
	val, err = client.Get(context.Background(), redisKey).Int()
	require.NoError(t, err)
	assert.Equal(t, 2, val)
	assert.Greater(t, mr.TTL(redisKey), 14*time.Minute)

	// Pre-existing key without TTL must also have a TTL restored atomically.
	require.NoError(t, mr.Set(redisKey, "3"))
	assert.Equal(t, time.Duration(0), mr.TTL(redisKey))
	require.NoError(t, RecordLoginFailure("Alice"))
	val, err = client.Get(context.Background(), redisKey).Int()
	require.NoError(t, err)
	assert.Equal(t, 4, val)
	assert.Greater(t, mr.TTL(redisKey), 14*time.Minute)
}

func TestParseSSRFIPLiteralRejectsNonStandardIPv4(t *testing.T) {
	for _, bad := range []string{
		"0177.0.0.1",
		"0177.0.0.01",
		"0x7f000001",
		"0X7F.0.0.1",
		"2130706433",
		"127.1",
		"127.0.1",
		"127.0.0.1.",
		"0177.0.0.1.",
		"fe80::1%eth0",
	} {
		_, isIP, err := ParseSSRFIPLiteral(bad)
		assert.True(t, isIP, "expected %s to be recognized as IP literal", bad)
		assert.Error(t, err, "expected %s to be rejected", bad)
	}

	ip, isIP, err := ParseSSRFIPLiteral("1.1.1.1")
	require.NoError(t, err)
	assert.True(t, isIP)
	assert.Equal(t, "1.1.1.1", ip.String())

	for _, domain := range []string{"example.com", "0xdead.example.com", "123.example.org"} {
		ip, isIP, err := ParseSSRFIPLiteral(domain)
		require.NoError(t, err, domain)
		assert.False(t, isIP, domain)
		assert.Nil(t, ip, domain)
	}
}

func TestVerificationRedisEVALSHAAndReload(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	origRDB := RDB
	origEnabled := RedisEnabled
	t.Cleanup(func() {
		RDB = origRDB
		RedisEnabled = origEnabled
	})
	RDB = client
	RedisEnabled = true

	require.NoError(t, RegisterVerificationCodeWithKey("user@example.com", "654321", EmailVerificationPurpose))
	assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("user@example.com", "000000", EmailVerificationPurpose))

	require.NoError(t, client.ScriptFlush(context.Background()).Err())
	issued, status := ConsumeVerificationCodeWithKeyStatus("user@example.com", "654321", EmailVerificationPurpose)
	assert.Equal(t, VerificationOK, status)
	assert.False(t, issued.IsZero())
	assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("user@example.com", "654321", EmailVerificationPurpose))

	// Redis challenge must invalidate and delete itself on the 5th failed attempt.
	require.NoError(t, RegisterVerificationCodeWithKey("limit@example.com", "999888", EmailVerificationPurpose))
	for range MaxFailAttempts - 1 {
		assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("limit@example.com", "111111", EmailVerificationPurpose))
	}
	assert.Equal(t, VerificationLocked, VerifyCodeWithKeyStatus("limit@example.com", "111111", EmailVerificationPurpose))
	assert.False(t, mr.Exists(verificationRedisKey(EmailVerificationPurpose, "limit@example.com")), "exhausted Redis challenge must be deleted immediately")
	assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("limit@example.com", "999888", EmailVerificationPurpose))
}

func TestVerificationHardening(t *testing.T) {
	origRedis := RedisEnabled
	origRDB := RDB
	origHardLimit := verificationMapHardLimit
	t.Cleanup(func() {
		RedisEnabled = origRedis
		RDB = origRDB
		verificationMapHardLimit = origHardLimit
		verificationMutex.Lock()
		verificationMap = make(map[string]verificationValue)
		verificationMutex.Unlock()
	})
	RedisEnabled = false
	RDB = nil

	assert.Len(t, GenerateVerificationCode(0), 32)
	assert.Len(t, GenerateVerificationCode(-5), 32)
	assert.Len(t, GenerateVerificationCode(6), 6)
	assert.Len(t, GenerateVerificationCode(200), maxVerificationCodeLength)

	// Distinct (purpose, key) pairs must not collide even if purpose+key matches.
	require.NoError(t, RegisterVerificationCodeWithKey("a@example.com", "111111", "v"))
	require.NoError(t, RegisterVerificationCodeWithKey("@example.com", "222222", "va"))
	assert.True(t, VerifyCodeWithKey("a@example.com", "111111", "v"))
	assert.True(t, VerifyCodeWithKey("@example.com", "222222", "va"))
	assert.False(t, VerifyCodeWithKey("@example.com", "111111", "va"))

	// Up to 4 incorrect guesses keep a valid, unexpired code usable exactly once.
	for range MaxFailAttempts - 1 {
		assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("a@example.com", "000000", "v"))
	}
	_, status := ConsumeVerificationCodeWithKeyStatus("a@example.com", "111111", "v")
	assert.Equal(t, VerificationOK, status)
	assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("a@example.com", "111111", "v"))

	// Reaching 5 incorrect guesses immediately invalidates and deletes the challenge.
	require.NoError(t, RegisterVerificationCodeWithKey("lock@example.com", "333333", "v"))
	for range MaxFailAttempts - 1 {
		assert.Equal(t, VerificationInvalid, VerifyCodeWithKeyStatus("lock@example.com", "000000", "v"))
	}
	assert.Equal(t, VerificationLocked, VerifyCodeWithKeyStatus("lock@example.com", "000000", "v"))
	verificationMutex.Lock()
	_, stillStored := verificationMap[verificationMemoryKey("v", "lock@example.com")]
	verificationMutex.Unlock()
	assert.False(t, stillStored, "exhausted memory challenge must be deleted immediately")
	_, status = ConsumeVerificationCodeWithKeyStatus("lock@example.com", "333333", "v")
	assert.Equal(t, VerificationInvalid, status)

	// Hard capacity cap evicts oldest entry rather than growing unbounded.
	verificationMutex.Lock()
	verificationMap = make(map[string]verificationValue)
	verificationMutex.Unlock()
	verificationMapHardLimit = 3
	now := time.Now()
	verificationMutex.Lock()
	verificationMap[verificationMemoryKey("v", "k1")] = verificationValue{code: "c1", time: now.Add(-3 * time.Second)}
	verificationMap[verificationMemoryKey("v", "k2")] = verificationValue{code: "c2", time: now.Add(-2 * time.Second)}
	verificationMap[verificationMemoryKey("v", "k3")] = verificationValue{code: "c3", time: now.Add(-1 * time.Second)}
	verificationMutex.Unlock()

	require.NoError(t, RegisterVerificationCodeWithKey("k4", "c4", "v"))
	verificationMutex.Lock()
	assert.Len(t, verificationMap, 3)
	_, hasOldest := verificationMap[verificationMemoryKey("v", "k1")]
	_, hasNewest := verificationMap[verificationMemoryKey("v", "k4")]
	verificationMutex.Unlock()
	assert.False(t, hasOldest)
	assert.True(t, hasNewest)
}

func TestGenerateQRCodeDataPreventsParameterInjection(t *testing.T) {
	const secret = "JBSWY3DPEHPK3PXP"
	uri := GenerateQRCodeData(secret, "alice&secret=EVIL?period=1/path")

	parsed, err := url.Parse(uri)
	require.NoError(t, err)
	assert.Equal(t, "otpauth", parsed.Scheme)
	assert.Equal(t, "totp", parsed.Host)
	assert.Equal(t, secret, parsed.Query().Get("secret"))
	assert.Equal(t, "30", parsed.Query().Get("period"))
	assert.Equal(t, "6", parsed.Query().Get("digits"))

	key, err := otp.NewKeyFromURL(uri)
	require.NoError(t, err)
	assert.Equal(t, secret, key.Secret())
	assert.Equal(t, uint64(30), key.Period())
}

func TestSendSMTPEmailWithConfigValidation(t *testing.T) {
	cfg := SMTPTransportConfig{
		Server: "127.0.0.1",
		Port:   2525,
		From:   "noreply@example.com",
	}

	assert.Error(t, SendSMTPEmailWithConfig(cfg, "", "Hi", "not-an-email", "body"))
	assert.Error(t, SendSMTPEmailWithConfig(cfg, "", "Hi", "a@example.com, b@example.com", "body"))
	assert.Error(t, SendSMTPEmailWithConfig(cfg, "", "Hi", ";;; ", "body"))

	tooMany := make([]string, maxSMTPRecipients+1)
	for i := range tooMany {
		tooMany[i] = "user@example.com"
	}
	err := SendSMTPEmailWithConfig(cfg, "", "Hi", strings.Join(tooMany, ";"), "body")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Too many")
}

func TestCustomEventLocalLogPreviewAndMiscUtils(t *testing.T) {
	rec := httptest.NewRecorder()
	require.NoError(t, CustomEvent{Data: 12345}.Render(rec))
	assert.Equal(t, "12345", rec.Body.String())

	rec2 := httptest.NewRecorder()
	require.NoError(t, CustomEvent{Data: "data: a\rb"}.Render(rec2))
	assert.Equal(t, "data: a\\rb\n\n", rec2.Body.String())

	origDebug := DebugEnabled
	t.Cleanup(func() { DebugEnabled = origDebug })
	DebugEnabled = false
	chinese := strings.Repeat("中", 1000)
	preview := LocalLogPreview(chinese)
	assert.True(t, utf8.ValidString(preview))
	assert.Contains(t, preview, "[truncated")

	assert.Equal(t, []byte("hello"), StringToByteSlice("hello"))
	assert.Empty(t, StringToByteSlice(""))

	assert.True(t, isRFC1918IPv4(net.ParseIP("10.1.2.3")))
	assert.True(t, isRFC1918IPv4(net.ParseIP("172.16.0.1")))
	assert.True(t, isRFC1918IPv4(net.ParseIP("172.31.255.254")))
	assert.True(t, isRFC1918IPv4(net.ParseIP("192.168.1.1")))
	assert.False(t, isRFC1918IPv4(net.ParseIP("104.16.0.1")))
	assert.False(t, isRFC1918IPv4(net.ParseIP("172.15.255.255")))
	assert.False(t, isRFC1918IPv4(net.ParseIP("172.32.0.1")))
}

func TestGetOpusDurationChunkedResync(t *testing.T) {
	var page bytes.Buffer
	// Leading non-Ogg bytes crossing multiple 32 KiB chunks plus odd offset.
	page.Write(bytes.Repeat([]byte{0x55}, oggSyncChunkSize+25))
	hdr := make([]byte, 27)
	copy(hdr[0:4], "OggS")
	hdr[5] = 0x02 | 0x04
	binary.LittleEndian.PutUint64(hdr[6:14], 48000)
	binary.LittleEndian.PutUint32(hdr[14:18], 1)
	hdr[26] = 1
	page.Write(hdr)
	page.WriteByte(1)    // 1-byte segment
	page.WriteByte(0x00) // TOC 0 (480 samples)

	dur, err := getOpusDuration(context.Background(), bytes.NewReader(page.Bytes()))
	require.NoError(t, err)
	assert.InDelta(t, 1.0, dur, 1e-6)
}

func TestRedisNilGuardsAndPruneOldPprofFiles(t *testing.T) {
	origRDB := RDB
	t.Cleanup(func() { RDB = origRDB })
	RDB = nil

	assert.Error(t, RedisSet("k", "v", time.Minute))
	_, err := RedisGet("k")
	assert.Error(t, err)
	assert.Error(t, RedisDel("k"))
	assert.Error(t, RedisHGetObj("k", &struct{ A string }{}))

	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	RDB = client
	mr.HSet("obj:1", "Public", "ok", "secret", "ignored")
	type sampleObj struct {
		Public string
		secret string
	}
	var loaded sampleObj
	require.NoError(t, RedisHGetObj("obj:1", &loaded))
	assert.Equal(t, "ok", loaded.Public)
	assert.Equal(t, "", loaded.secret)
	RDB = nil

	dir := t.TempDir()
	for i := range 25 {
		name := filepath.Join(dir, "cpu-202601010000"+string(rune('0'+i/10))+string(rune('0'+i%10))+".pprof")
		require.NoError(t, os.WriteFile(name, []byte("x"), 0640))
	}
	pruneOldPprofFiles(dir, 20)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 20)
}

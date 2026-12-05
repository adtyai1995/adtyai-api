package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const MidjourneyImageAccessTTL = 24 * time.Hour

// midjourneyImageMessage is the signed payload. Upstream Midjourney ids are not
// unique across channels, so a link is bound to the task row it was issued for
// (taskID > 0). taskID == 0 is the legacy form issued before that binding; it
// keeps its old payload so links already handed out stay valid until they expire.
func midjourneyImageMessage(mjID string, taskID int, exp int64) []byte {
	msg := "mj-image\x00" + strings.TrimSpace(mjID) + "\x00" + strconv.FormatInt(exp, 10)
	if taskID > 0 {
		msg += "\x00task\x00" + strconv.Itoa(taskID)
	}
	return []byte(msg)
}

// IssueMidjourneyImageAccess signs one image until exp. The signature is not a user secret.
func IssueMidjourneyImageAccess(mjID string, taskID int, exp int64) (string, error) {
	mjID = strings.TrimSpace(mjID)
	if mjID == "" || strings.Contains(mjID, "/") || taskID < 0 || exp <= 0 || common.CryptoSecret == "" {
		return "", ErrTaskArtifactAccessInvalid
	}
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write(midjourneyImageMessage(mjID, taskID, exp))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// VerifyMidjourneyImageAccess rejects a missing, swapped, or expired signature before any task lookup.
func VerifyMidjourneyImageAccess(mjID string, taskID int, access string, exp, now int64) bool {
	mjID = strings.TrimSpace(mjID)
	if mjID == "" || taskID < 0 || exp <= now || common.CryptoSecret == "" || len(access) != 43 {
		return false
	}
	actual, err := base64.RawURLEncoding.Strict().DecodeString(access)
	if err != nil || len(actual) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write(midjourneyImageMessage(mjID, taskID, exp))
	return hmac.Equal(actual, mac.Sum(nil))
}

// MidjourneyImagePath is the signed proxy path, including the expiry query and
// the task row the link belongs to.
func MidjourneyImagePath(taskID int, mjID string, now time.Time) (string, error) {
	exp := now.Add(MidjourneyImageAccessTTL).Unix()
	access, err := IssueMidjourneyImageAccess(mjID, taskID, exp)
	if err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("sig", access)
	query.Set("exp", strconv.FormatInt(exp, 10))
	if taskID > 0 {
		query.Set("t", strconv.Itoa(taskID))
	}
	return "/mj/image/" + url.PathEscape(strings.TrimSpace(mjID)) + "?" + query.Encode(), nil
}

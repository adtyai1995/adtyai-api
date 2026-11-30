package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactAdtySecretsCoversSecurityProofWithoutPayoutProofFalsePositive(t *testing.T) {
	in := `X-Security-Proof: proof-val-999 security_proof="sec-888" proof_token=tok-777 payout_proof=txhash-0x1234`
	out := redactAdtySecrets(in)
	assert.NotContains(t, out, "proof-val-999")
	assert.NotContains(t, out, "sec-888")
	assert.NotContains(t, out, "tok-777")
	assert.Contains(t, out, "txhash-0x1234")
}

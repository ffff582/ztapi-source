package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestReviewedBasisFilesBoundToCredentialAndFundingEvidence(t *testing.T) {
	b := basis()
	raw, e := common.Marshal(b)
	require.NoError(t, e)
	read := func(manifest, evidence, key string) error {
		_, e := decodeBasis(strings.NewReader(manifest), strings.NewReader(evidence), key)
		return e
	}
	require.NoError(t, read(string(raw), "synthetic account funding receipt", testKey))
	require.Error(t, read(string(raw), "another account funding receipt", testKey))
	require.Error(t, read(string(raw), "synthetic account funding receipt", "sk-wrong-account-token"))
	require.Error(t, read(strings.Replace(string(raw), `"group":`, `"group":"gpt-plus","group":`, 1), "synthetic account funding receipt", testKey))
	require.Error(t, read(string(bytes.Repeat([]byte(" "), 9000))+string(raw), "synthetic account funding receipt", testKey))
	var output bytes.Buffer
	require.NotZero(t, command(nil, &output))
	require.NotContains(t, output.String(), testKey)

	normal := watchDelay(testKey, nil)
	rateLimited := watchDelay(testKey, errorsString("supplier read returned HTTP 429; watermark unchanged"))
	explicitRetryAfter := watchDelay(testKey, supplierRateLimitError{retryAfter: 180 * time.Second})
	require.GreaterOrEqual(t, normal, 95*time.Second)
	require.LessOrEqual(t, normal, 115*time.Second)
	require.GreaterOrEqual(t, rateLimited, 120*time.Second)
	require.LessOrEqual(t, rateLimited, 150*time.Second)
	require.Greater(t, rateLimited, normal)
	require.GreaterOrEqual(t, explicitRetryAfter, 180*time.Second)
	require.LessOrEqual(t, explicitRetryAfter, 195*time.Second)
	require.Equal(t, 180*time.Second, parseSupplierRetryAfter("180", time.Now()))
	require.Equal(t, 65*time.Second, parseSupplierRetryAfter("10", time.Now()))
	require.Equal(t, 300*time.Second, parseSupplierRetryAfter("999", time.Now()))
}

type errorsString string

func (e errorsString) Error() string { return string(e) }

package main

import (
	"bytes"
	"strings"
	"testing"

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
}

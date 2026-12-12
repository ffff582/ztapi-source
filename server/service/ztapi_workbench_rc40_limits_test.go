package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchRC40TextBoundary(t *testing.T) {
	const targetWire = 1048576
	const name = "zt-claude-sonnet-5"
	for _, tc := range []struct {
		title    string
		wire     string
		validate func([]byte, string) (int, error)
	}{
		{"messages", `{"model":"zt-claude-sonnet-5","max_tokens":16384,"stream":true,"messages":[{"role":"user","content":"INSERT"}]}`, ZTAPIWorkbenchMessagesOutput},
		{"responses", `{"model":"zt-claude-sonnet-5","max_output_tokens":16384,"stream":true,"store":false,"input":[{"role":"user","content":"INSERT"}]}`, ZTAPIWorkbenchWireOutput},
	} {
		t.Run(tc.title, func(t *testing.T) {
			wire := strings.Replace(tc.wire, "INSERT", strings.Repeat("a", targetWire-len(tc.wire)+len("INSERT")), 1)
			require.Len(t, wire, targetWire)
			output, err := tc.validate([]byte(wire), name)
			require.NoError(t, err)
			require.Equal(t, 16384, output)
			_, err = tc.validate([]byte(wire+" "), name)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			_, err = tc.validate([]byte(strings.Replace(tc.wire, "16384", "16385", 1)), name)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
	t.Run("frozen quote", func(t *testing.T) {
		snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatOpenAIResponses)
		smaller, err := ZTAPIWorkbenchQuote(snapshot, targetWire, 4096)
		require.NoError(t, err)
		full, err := ZTAPIWorkbenchQuote(snapshot, targetWire, 16384)
		require.NoError(t, err)
		require.Greater(t, full, smaller)
		_, err = ZTAPIWorkbenchQuote(snapshot, targetWire, 16385)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		_, err = ZTAPIWorkbenchQuote(snapshot, targetWire+1, 16384)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	})
}

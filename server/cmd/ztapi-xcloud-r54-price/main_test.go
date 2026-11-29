package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCandidatePriceCommand(t *testing.T) {
	const body = `{"model":"claude-haiku-5-5","channel":4,"group":"claude-max","usage":{"input_tokens":16,"output_tokens":4,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0}}`
	check := strings.TrimSuffix(body, "}") + `,"actual_cash_micro_u":2,"proposed_quota":2}`
	for _, c := range []struct {
		mode, data string
		ok         bool
	}{
		{"quote", body, true}, {"check", check, true}, {"check", body, false}, {"quote", check, false},
		{"check", strings.Replace(check, `"actual_cash_micro_u":2`, `"actual_cash_micro_u":3`, 1), false},
		{"quote", strings.Replace(body, `"cache_read":0`, `"cache_read":null`, 1), false},
		{"quote", strings.Replace(body, `"cache_read":0`, `"cache_read":0,"cache_read":0`, 1), false},
		{"quote", body + body, false}, {"apply", body, false},
	} {
		var out bytes.Buffer
		err := run(c.mode, strings.NewReader(c.data), &out)
		if (err == nil) != c.ok {
			t.Fatalf("mode=%s expected ok=%v err=%v", c.mode, c.ok, err)
		}
		if c.ok && (!strings.Contains(out.String(), `"publication_status":"blocked_preview_only"`) || !strings.Contains(out.String(), `"candidate_quota":2`)) {
			t.Fatal("unsafe or incorrect preview")
		}
		if !c.ok && out.Len() != 0 {
			t.Fatal("rejected request emitted a price")
		}
	}
}

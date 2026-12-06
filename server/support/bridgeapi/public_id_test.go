package bridgeapi

import (
	"strings"
	"testing"
)

func TestGrayPublicIDBoundary(t *testing.T) {
	const uuid = "bc805c91-265c-41b6-809b-d8f258f6b3af"
	const hex = "c4808b137aa9025891afed101d889fcd"
	for _, id := range []string{uuid, hex, strings.ToUpper(uuid), strings.ToUpper(hex)} {
		if !ValidPublicRequestID(id) {
			t.Fatal("exact opaque format rejected")
		}
	}
	for _, id := range []string{"", "42", "req-" + hex, hex[:31], hex + "0", uuid + "%", " " + uuid, uuid + "\n",
		strings.Replace(uuid, "-4", "-1", 1), strings.Replace(uuid, "-8", "-7", 1), strings.Repeat("1", 32),
		strings.Repeat("0123456789abcdef", 2), "12345678901234567890123456789012", "00000000-0000-4000-8000-000000000042", "00000000000000000000000000abcdef"} {
		if ValidPublicRequestID(id) {
			t.Fatal("unsupported or predictable shape accepted")
		}
	}
}

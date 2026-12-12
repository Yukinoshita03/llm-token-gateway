package quota

import (
	"testing"
	"time"
)

func TestBuildRateLimitKeys(t *testing.T) {
	const start int64 = 1800000000
	for _, tc := range []struct {
		name     string
		id, sec  int64
		rpm, tpm string
	}{
		{"start", 1001, start, "rate:{1001}:rpm:30000000", "rate:{1001}:tpm:30000000"},
		{"same_minute", 1001, start + 59, "rate:{1001}:rpm:30000000", "rate:{1001}:tpm:30000000"},
		{"next_minute", 1001, start + 60, "rate:{1001}:rpm:30000001", "rate:{1001}:tpm:30000001"},
		{"other_key", 1002, start, "rate:{1002}:rpm:30000000", "rate:{1002}:tpm:30000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpm, tpm := buildRateLimitKeys(tc.id, time.Unix(tc.sec, 0))
			if rpm != tc.rpm || tpm != tc.tpm {
				t.Errorf("got (%q, %q), want (%q, %q)", rpm, tpm, tc.rpm, tc.tpm)
			}
		})
	}
}

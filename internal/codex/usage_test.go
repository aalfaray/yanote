package codex

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestSummarizeRateLimitsMapsWindowsByLength(t *testing.T) {
	raw := json.RawMessage(`{"rateLimits":{"primary":{"usedPercent":12.5,"windowDurationMins":300,"resetsAt":1796776951},
		"secondary":{"usedPercent":140,"windowDurationMins":10080,"resetsAt":1796890871},"planType":"plus"}}`)
	u := SummarizeRateLimits(raw)
	if !u.Success || !u.Available {
		t.Fatalf("expected available usage, got %+v", u)
	}
	if u.FiveHour == nil || u.FiveHour.Percent != 12.5 || u.FiveHour.ResetsAt == nil || *u.FiveHour.ResetsAt != "2026-12-09T00:42:31Z" {
		t.Fatalf("five hour window wrong: %+v", u.FiveHour)
	}
	if u.Weekly == nil || u.Weekly.Percent != 100 {
		t.Fatalf("weekly window should be clamped to 100: %+v", u.Weekly)
	}
	if u.Plan == nil || *u.Plan != "plus" {
		t.Fatalf("plan wrong: %v", u.Plan)
	}
}

func TestSummarizeRateLimitsWeeklyOnly(t *testing.T) {
	u := SummarizeRateLimits(json.RawMessage(`{"rateLimits":{"primary":{"usedPercent":40,"windowDurationMins":10080}}}`))
	if u.FiveHour != nil || u.Weekly == nil || u.Weekly.Percent != 40 {
		t.Fatalf("a weekly-only primary must show as weekly: %+v", u)
	}
}

func TestSummarizeRateLimitsMissing(t *testing.T) {
	u := SummarizeRateLimits(json.RawMessage(`{"rateLimits":null}`))
	if !u.Success || u.Available {
		t.Fatalf("no limits: success but not available, got %+v", u)
	}
}

func TestWaitForSkipsNotificationsAndReportsErrors(t *testing.T) {
	in := `{"method":"remoteControl/status/changed","params":{}}
{"id":1,"result":{"ok":true}}
{"id":2,"error":{"code":-32600,"message":"codex account authentication required to read rate limits"}}
`
	sc := bufio.NewScanner(strings.NewReader(in))
	res, err := waitFor(sc, 1)
	if err != nil || string(res) != `{"ok":true}` {
		t.Fatalf("id 1: %s %v", res, err)
	}
	if _, err := waitFor(sc, 2); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("id 2 should fail with the server message, got %v", err)
	}
}

package winshell

import (
	"encoding/json"
	"testing"
)

func TestOverallAndSummary(t *testing.T) {
	for _, c := range []struct {
		body    string // "" means the engine did not answer
		want    Overall
		summary string
	}{
		{"", Attention, "엔진 응답 없음"},
		{`{"drives":[]}`, Idle, "드라이브 없음"},
		{`{"drives":[{"state":"idle"},{"state":"paused"}]}`, Idle, "모두 최신 상태"},
		{`{"drives":[{"state":"paused"},{"state":"paused"}]}`, Idle, "일시정지됨"},
		{`{"drives":[{"state":"idle"},{"state":"connecting"}]}`, Syncing, "동기화 중…"},
		{`{"drives":[{"state":"syncing"},{"state":"paused"}]}`, Syncing, "동기화 중…"},
		{`{"drives":[{"state":"syncing"},{"state":"error"}]}`, Attention, "확인이 필요합니다"},
		{`{"drives":[{"state":"needs_attention"},{"state":"idle"}]}`, Attention, "확인이 필요합니다"},
		{`{"drives":[{"state":"something new"}]}`, Attention, "확인이 필요합니다"},
	} {
		var st *status
		if c.body != "" {
			st = new(status)
			if err := json.Unmarshal([]byte(c.body), st); err != nil {
				t.Fatal(err)
			}
		}
		if got := overall(st); got != c.want {
			t.Errorf("overall(%s) = %d, want %d", c.body, got, c.want)
		}
		if got := summary(st); got != c.summary {
			t.Errorf("summary(%s) = %q, want %q", c.body, got, c.summary)
		}
	}
}

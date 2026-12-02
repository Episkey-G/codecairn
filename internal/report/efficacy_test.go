package report

import (
	"reflect"
	"strings"
	"testing"
)

func TestStatsFollowedOrganicAndNoisy(t *testing.T) {
	ev := []Event{
		{"2026-12-03T01:00:00Z", "prompt", "s1", []string{"a", "b"}}, // a、b 都被提示
		{"2026-12-03T01:01:00Z", "open", "s1", []string{"a"}},        // a 被打开：有用；b 没打开
		{"2026-12-03T01:00:00Z", "open", "s2", []string{"c"}},        // c 没提示就被打开：路由漏了
		{"2026-12-03T01:00:00Z", "open", "s3", []string{"a"}},        // s3 里先打开 a
		{"2026-12-03T01:05:00Z", "tool", "s3", []string{"a"}},        // 后提示 a：不算提示有用，算自己找到
		{"2026-12-03T01:06:00Z", "tool", "s4", []string{"b"}},
	}
	got := Stats(ev)
	want := []EntryStats{{"a", 2, 1, 1}, {"b", 2, 0, 0}, {"c", 0, 0, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	lines := strings.Join(Efficacy(ev, 5), "\n")
	for _, s := range []string{"提示 4 次，之后打开 1 次（25%）", "b（2/2 没打开）", "c（1 次）"} {
		if !strings.Contains(lines, s) {
			t.Errorf("missing %q in\n%s", s, lines)
		}
	}
	if !strings.Contains(Efficacy(ev[:1], 5)[0], "还没有") {
		t.Error("no opens yet")
	}
}

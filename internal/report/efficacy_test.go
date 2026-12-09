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
	want := []EntryStats{{"a", 2, 1, 1, 0}, {"b", 2, 0, 0, 0}, {"c", 0, 0, 1, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	lines := strings.Join(Efficacy(ev, 5, ""), "\n")
	for _, s := range []string{"提示 4 次，之后打开 1 次（25%）", "b（2/2 没打开）", "c（1 次）"} {
		if !strings.Contains(lines, s) {
			t.Errorf("missing %q in\n%s", s, lines)
		}
	}
	if !strings.Contains(Efficacy(ev[:1], 5, "")[0], "还没有") {
		t.Error("no opens yet")
	}
}

func TestStatsCatalogPickIsNotOrganic(t *testing.T) {
	ev := []Event{
		{"2026-12-03T01:00:00Z", "catalog", "s1", []string{"a", "b"}}, // 没命中，给了列着 a、b 的目录
		{"2026-12-03T01:01:00Z", "open", "s1", []string{"a"}},         // 从目录挑中 a：目录起作用了
		{"2026-12-03T01:00:00Z", "open", "s2", []string{"a"}},         // s2 没给目录：路由漏了
	}
	want := []EntryStats{{"a", 0, 0, 1, 1}}
	if got := Stats(ev); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestEfficacyIgnoresHintsBeforeOpensWereRecorded(t *testing.T) {
	ev := []Event{
		{"2026-12-01T01:00:00Z", "prompt", "old", []string{"a"}}, // 记录“打开”之前的提示：不算
		{"2026-12-03T01:00:00Z", "prompt", "s1", []string{"a"}},
		{"2026-12-03T01:01:00Z", "open", "s1", []string{"a"}},
	}
	if got := Efficacy(ev, 5, "")[0]; !strings.Contains(got, "提示 1 次，之后打开 1 次（100%）") {
		t.Fatal(got)
	}
}

func TestEfficacyUsesTrackingStartMark(t *testing.T) {
	ev := []Event{
		{"2026-12-02T01:00:00Z", "prompt", "s0", []string{"a"}}, // 标记之后、还没人打开过：也要算进分母
		{"2026-12-03T01:00:00Z", "prompt", "s1", []string{"a"}},
		{"2026-12-03T01:01:00Z", "open", "s1", []string{"a"}},
	}
	if got := Efficacy(ev, 5, "2026-12-02T00:00:00Z")[0]; !strings.Contains(got, "2026-12-02 起") || !strings.Contains(got, "提示 2 次，之后打开 1 次（50%）") {
		t.Fatal(got)
	}
}

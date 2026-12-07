package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

// ui 进程的 TZ（终端里设的）和看页面的人不在一个时区时，按小时、按天的统计要按浏览器的时区分桶。
func TestHourlyAndDailyFollowBrowserTimeZone(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{}, map[tk.PackKey]string{
		{Pack: "demo", ID: "gw"}: "---\ntitle: 网关超时\n---\n网关超时是 10 秒。\n"}, "")
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local, _ = time.LoadLocation("America/Los_Angeles")
	defer func() { time.Local = old }()

	at := time.Now().UTC().Add(-90 * time.Minute)
	os.MkdirAll(filepath.Dir(ws.State("x")), 0o755)
	os.WriteFile(ws.State("route-log.jsonl"), []byte(`{"event":"prompt","time":"`+at.Format(time.RFC3339)+`","ids":["gw"]}`+"\n"), 0o644)
	os.WriteFile(ws.State("distill-log.jsonl"), []byte(`{"time":"`+at.Format(time.RFC3339)+`","cost_usd":0.5,"items":1}`+"\n"), 0o644)

	sh, _ := time.LoadLocation("Asia/Shanghai")
	var got struct {
		Hourly []struct {
			Hour string `json:"hour"`
			Hit  int    `json:"hit"`
		} `json:"hourly"`
		Daily []struct {
			Day  string  `json:"day"`
			Cost float64 `json:"cost_usd"`
		} `json:"daily_cost"`
	}
	get(t, (&Server{Current: root}).Handler(), "/api/obs?tz=Asia/Shanghai", &got)
	want := at.In(sh).Truncate(time.Hour).Format("15:04")
	hourOK := false
	for _, h := range got.Hourly {
		if h.Hit > 0 {
			if h.Hour != want {
				t.Fatalf("hit bucket labelled %s, want %s (Shanghai)", h.Hour, want)
			}
			hourOK = true
		}
	}
	if !hourOK {
		t.Fatal("hit not counted")
	}
	if last := got.Hourly[len(got.Hourly)-1].Hour; last != time.Now().In(sh).Format("15")+":00" {
		t.Fatalf("last bucket %s, want current Shanghai hour", last)
	}
	if d := got.Daily[len(got.Daily)-1].Day; d != time.Now().In(sh).Format("2006-01-02") {
		t.Fatalf("today is %s, want Shanghai date", d)
	}
	day := at.In(sh).Format("2006-01-02")
	for _, d := range got.Daily {
		if d.Cost > 0 && d.Day != day {
			t.Fatalf("cost on %s, want %s", d.Day, day)
		}
	}
}

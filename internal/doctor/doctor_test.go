package doctor_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/doctor"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func find(cs []doctor.Check, name string) doctor.Check {
	for _, c := range cs {
		if strings.HasPrefix(c.Name, name) {
			return c
		}
	}
	return doctor.Check{}
}

func TestDoctor(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	t.Setenv("CODEX_HOME", "")
	tk.WriteFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"enabledPlugins":{"codecairn@codecairn":true},"hooks":{"UserPromptSubmit":[{"hooks":[{"command":"/x/codecairn hook prompt"}]}]}}`)
	tk.WriteFile(t, filepath.Join(home, ".codex", "hooks.json"), `{"hooks":{"UserPromptSubmit":[{"hooks":[{"command":"codecairn hook prompt"}]}]}}`)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gone": filepath.Join(base, "nope")}, nil, "")
	cs := doctor.Run(doctor.Options{Root: root, Cwd: base, Home: home})
	if c := find(cs, "知识库"); c.Level != doctor.OK {
		t.Errorf("kb: %+v", c)
	}
	if c := find(cs, "仓库 gone"); c.Level != doctor.Fail {
		t.Errorf("missing repo: %+v", c)
	}
	if c := find(cs, "Claude Code hook"); c.Level != doctor.Warn || !strings.Contains(c.Msg, "两次") {
		t.Errorf("plugin + settings should warn about double firing: %+v", c)
	}
	if c := find(cs, "Codex hook"); c.Level != doctor.Warn || !strings.Contains(c.Msg, "--agent codex") {
		t.Errorf("codex hook without --agent codex: %+v", c)
	}
}

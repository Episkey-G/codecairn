package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/i18n"
	"github.com/Episkey-G/codecairn/internal/index"
)

// CodexHooks 只改用户级 hooks.json。保留已有分组的位置，避免改变其他 hook 的信任记录。
func CodexHooks(path string, cfg agent.CodexConfig) (changed bool, backup string, err error) {
	dir := filepath.Dir(path)
	if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() {
		return false, "", fmt.Errorf("%s", i18n.T("只支持普通文件，请检查路径或软链接", "expected a regular file, check path or symlink"))
	}
	toml, e := os.ReadFile(filepath.Join(dir, "config.toml"))
	if e != nil && !os.IsNotExist(e) {
		return false, "", e
	}
	if bytes.Contains(toml, []byte("codecairn hook ")) {
		return false, "", fmt.Errorf("%s", i18n.T("config.toml 已配置 codecairn hook，请避免重复安装", "codecairn hooks found in config.toml, check for duplicates first"))
	}
	data, err := os.ReadFile(path)
	exists := err == nil
	if !exists {
		if !os.IsNotExist(err) {
			return false, "", err
		}
		data = []byte("{}")
	}
	merged, err := mergeCodexHooks(data, cfg)
	if err != nil || merged == nil {
		return false, "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return false, "", err
	}
	if exists {
		backup, err = writeTemp(dir, "hooks.json.bak-*", data)
		if err != nil {
			return false, "", err
		}
	}
	tmp, err := writeTemp(dir, ".hooks-*", merged)
	if err != nil {
		return false, backup, err
	}
	defer os.Remove(tmp)
	if err = os.Rename(tmp, path); err != nil {
		return false, backup, err
	}
	return true, backup, nil
}

func writeTemp(dir, pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// 用 RawMessage 保留未知字段和数值精度。没有变动时返回 nil，不重写或生成备份。
func mergeCodexHooks(data []byte, cfg agent.CodexConfig) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("expected JSON object")
	}
	events := map[string]json.RawMessage{}
	raw, wrapped := doc["hooks"]
	if wrapped {
		if err := json.Unmarshal(raw, &events); err != nil || events == nil {
			return nil, fmt.Errorf("expected hooks object")
		}
	}
	changed := false
	for event, groups := range cfg.Hooks {
		if legacy, ok := doc[event]; ok {
			if wrapped {
				return nil, fmt.Errorf("ambiguous top-level %s and hooks object", event)
			}
			events[event] = legacy
			delete(doc, event)
			changed = true
		}
		var current []json.RawMessage
		if raw, ok := events[event]; ok {
			if err := json.Unmarshal(raw, &current); err != nil || current == nil {
				return nil, fmt.Errorf("expected hooks.%s array", event)
			}
		}
		for _, group := range groups {
			found := false
			for _, item := range current {
				var g struct{ Hooks []struct{ Command string } }
				if err := json.Unmarshal(item, &g); err != nil || len(g.Hooks) == 0 {
					return nil, fmt.Errorf("invalid hooks.%s group", event)
				}
				for _, h := range g.Hooks {
					if h.Command == group.Hooks[0].Command {
						found = true
					} else if strings.Contains(h.Command, "codecairn hook ") {
						return nil, fmt.Errorf(i18n.T("%s 已有不同的 codecairn 命令，请先检查", "%s has a different codecairn command, review it first"), event)
					}
				}
			}
			if !found {
				b, err := json.Marshal(group)
				if err != nil {
					return nil, err
				}
				current = append(current, b)
				changed = true
			}
		}
		b, err := json.Marshal(current)
		if err != nil {
			return nil, err
		}
		events[event] = b
	}
	if !changed {
		return nil, nil
	}
	b, err := json.Marshal(events)
	if err != nil {
		return nil, err
	}
	doc["hooks"] = b
	out, err := index.MarshalJSON(doc, "  ")
	return append(out, '\n'), err
}

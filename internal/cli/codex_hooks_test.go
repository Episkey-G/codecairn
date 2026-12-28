package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func fakeCodexPath(t *testing.T) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my bin")
	cmd := filepath.Join(dir, "codecairn")
	tk.WriteFile(t, cmd, "#!/bin/sh\n")
	if err := os.Chmod(cmd, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestInstallCodexHooks(t *testing.T) {
	const existing = `{"description":"mine","SessionStart":[{"hooks":[{"type":"command","command":"check-update","extra":9007199254740993}]}]}`
	dir := t.TempDir()
	fakeCodexPath(t)
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "hooks.json")
	tk.WriteFile(t, path, existing)
	install := func() {
		t.Helper()
		if r := run("", false, "hooks", "install", "codex"); r.code != 0 || !strings.Contains(r.out, "/hooks") {
			t.Fatalf("%+v", r)
		}
	}
	install()
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Description string
		Hooks       map[string][]json.RawMessage
	}
	if err := json.Unmarshal(first, &cfg); err != nil || cfg.Description != "mine" || len(cfg.Hooks) != 4 || len(cfg.Hooks["SessionStart"]) != 2 || !strings.Contains(string(cfg.Hooks["SessionStart"][0]), "check-update") || !strings.Contains(string(first), "9007199254740993") || strings.Count(string(first), "--agent codex") != 4 {
		t.Fatalf("merged: %s (%v)", first, err)
	}
	install()
	second, _ := os.ReadFile(path)
	backups, _ := filepath.Glob(path + ".bak-*")
	if string(first) != string(second) || len(backups) != 1 {
		t.Fatalf("not idempotent: %s %v", second, backups)
	}
	if b, err := os.ReadFile(backups[0]); err != nil || string(b) != existing {
		t.Fatalf("backup: %s %v", b, err)
	}
}

func TestInstallCodexHooksDefaultHome(t *testing.T) {
	home := t.TempDir()
	fakeCodexPath(t)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOME", home)
	if r := run("", false, "hooks", "install", "codex"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	b, err := os.ReadFile(filepath.Join(home, ".codex", "hooks.json"))
	if err != nil || strings.Count(string(b), "--agent codex") != 4 {
		t.Fatalf("file: %s %v", b, err)
	}
}

func TestInstallCodexHooksRejectInvalid(t *testing.T) {
	dir := t.TempDir()
	fakeCodexPath(t)
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "hooks.json")
	for _, bad := range []string{`{`, `null`, `{"hooks":null}`, `{"hooks":{"Stop":{}}}`, `{"hooks":{"SessionStart":[{}]}}`, `{"hooks":{},"Stop":[]}`} {
		tk.WriteFile(t, path, bad)
		if r := run("", false, "hooks", "install", "codex"); r.code == 0 {
			t.Errorf("accepted %s", bad)
		}
		if b, _ := os.ReadFile(path); string(b) != bad {
			t.Fatalf("overwrote %s", bad)
		}
	}
}

func TestInstallCodexHooksPartial(t *testing.T) {
	fakeCodexPath(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "hooks.json")
	cmd := "'" + filepath.Join(os.Getenv("PATH"), "codecairn") + "' hook prompt --agent codex"
	file := `{"hooks":{"PreToolUse":[],"UserPromptSubmit":[{"hooks":[{"type":"command","command":"` + cmd + `","timeout":12}]}]}}`
	tk.WriteFile(t, path, file)
	if r := run("", false, "hooks", "install", "codex"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Count(string(b), "--agent codex") != 4 || !strings.Contains(string(b), `"timeout": 12`) || !strings.Contains(string(b), "PreToolUse") {
		t.Fatalf("merge: %s %v", b, err)
	}
}

func TestInstallCodexHooksInline(t *testing.T) {
	fakeCodexPath(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	tk.WriteFile(t, filepath.Join(dir, "config.toml"), "[[hooks.UserPromptSubmit.hooks]]\ncommand = 'codecairn hook prompt --agent codex'\n")
	if r := run("", false, "hooks", "install", "codex"); r.code == 0 || !strings.Contains(r.errOut, "config.toml") {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

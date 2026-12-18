package index

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/match"
)

var settingName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*(_[a-zA-Z0-9]+|[A-Z][a-z0-9]+)[a-zA-Z0-9_]*$`)

var privateSetting = regexp.MustCompile(`(?i)pin$|otp$|passcode|access_?id|account_?id|phone|mobile|credit_?card|identity|private|verification_?code`)

// RecentDeclarations runs only during a freshness check. Compare both ends
// instead of teaching transient edits or scanning unrelated directories.
func RecentDeclarations(ws *core.Workspace, a core.Anchor, tip string, ignored map[string]bool) []match.Source {
	if !commitID.MatchString(a.Verified) || !commitID.MatchString(tip) {
		return nil
	}
	paths := map[string]bool{}
	args := []string{"--no-lazy-fetch", "--literal-pathspecs", "diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--diff-filter=AM", "--no-ext-diff", "--no-textconv", a.Verified, tip, "--"}
	for _, p := range a.Watch {
		if !fs.ValidPath(p) || strings.ContainsAny(p, "*?[:\r\n") || paths[p] {
			continue
		}
		switch filepath.Ext(p) {
		case ".go", ".yaml", ".yml", ".json":
		default:
			continue
		}
		paths[p] = true
		args = append(args, p)
	}
	if len(paths) == 0 {
		return nil
	}
	dir := ws.Repos[a.Repo]
	diff := gitx.RunTimeout(dir, 3*time.Second, args...)
	if !diff.OK() {
		return nil
	}
	var out []match.Source
	fields := strings.Split(diff.Stdout, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		m, p := strings.Fields(fields[i]), fields[i+1]
		if len(m) != 5 || !paths[p] || !strings.HasPrefix(m[1], "100") {
			continue
		}
		file := a.Repo + ":" + p
		data := sourceFile(ws, file)
		if len(data) == 0 || !sameBlob(data, m[3]) {
			continue
		}
		old := map[string]string{}
		if m[4] == "M" {
			size := gitx.RunTimeout(dir, 3*time.Second, "--no-lazy-fetch", "cat-file", "-s", m[2])
			n, err := strconv.Atoi(strings.TrimSpace(size.Stdout))
			if !size.OK() || err != nil || n > maxSourceSize {
				continue
			}
			b := gitx.RunTimeout(dir, 3*time.Second, "--no-lazy-fetch", "cat-file", "blob", m[2])
			if !b.OK() {
				continue
			}
			prev := []byte(b.Stdout)
			for _, d := range append(declarations(p, prev), rules(p, prev)...) {
				old[d.name] = d.value
			}
		}
		now := append(declarations(p, data), rules(p, data)...)
		count := map[string]int{}
		for _, d := range now {
			count[d.name]++
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		lines := bytes.Split(data, []byte("\n"))
		for _, d := range now {
			if d.value == "" || old[d.name] == d.value || ignored[d.name] || count[d.name] != 1 || privateName.MatchString(d.name) || privateSetting.MatchString(d.name) || !settingName.MatchString(d.name) || core.Redact(d.name) != d.name {
				continue
			}
			text := d.name + " = " + d.value
			if strings.HasPrefix(d.value, "func ") {
				text = d.value
			} else if d.value != "true" && d.value != "false" {
				if _, err := strconv.ParseUint(d.value, 10, 64); err != nil {
					continue
				}
			}
			out = append(out, match.Source{ID: tip, File: file, Text: text, Symbol: d.name, Line: d.line, LineHash: LineHash(lines[d.line-1]), Digest: digest})
		}
	}
	return out
}

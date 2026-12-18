package index

import (
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Only explicit index runs inspect local commits. Infer moves from unique, identical
// Git blobs, never similarity scores. A hook can reuse the checked mapping.
type moves map[string]map[string]string

var commitID = regexp.MustCompile("^[a-fA-F0-9]{7,64}$")

func (m moves) target(dir, rev, path string) string {
	if m == nil || !commitID.MatchString(rev) || !gitx.IsRepo(dir) {
		return ""
	}
	key := dir + "\x00" + rev
	if _, ok := m[key]; !ok {
		targets := map[string]string{}
		m[key] = targets
		diff := gitx.RunTimeout(dir, 3*time.Second, "--no-lazy-fetch", "diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-textconv", "--diff-filter=AD", rev, "HEAD", "--")
		if !diff.OK() {
			return ""
		}
		old, added := map[string][]string{}, map[string][]string{}
		fields := strings.Split(diff.Stdout, "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			row := strings.Fields(fields[i])
			if len(row) != 5 {
				return ""
			}
			if row[4] == "D" && strings.HasPrefix(row[0], ":100") {
				old[row[2]] = append(old[row[2]], fields[i+1])
			}
			if row[4] == "A" && strings.HasPrefix(row[1], "100") {
				added[row[3]] = append(added[row[3]], fields[i+1])
			}
		}
		for hash, from := range old {
			to := added[hash]
			if len(from) == 1 && len(to) == 1 && !strings.ContainsAny(to[0], "\r\n:") && filepath.Ext(from[0]) == filepath.Ext(to[0]) {
				targets[from[0]] = hash + ":" + to[0]
			}
		}
	}
	return m[key][path]
}

func missingPath(ws *core.Workspace, file string) bool {
	repo, path, ok := strings.Cut(file, ":")
	if !ok || ws.Repos[repo] == "" || !fs.ValidPath(path) {
		return false
	}
	root, err := os.OpenRoot(ws.Repos[repo])
	if err != nil {
		return false
	}
	defer root.Close()
	_, err = root.Lstat(path)
	return os.IsNotExist(err)
}

func (m moves) repair(ws *core.Workspace, repo, rev string, c core.Claim, src, prev match.Source) match.Source {
	dir := ws.Repos[repo]
	if src.Line != 0 || dir == "" {
		return src
	}
	if !missingPath(ws, src.File) {
		return src
	}
	hash, path, ok := strings.Cut(m.target(dir, rev, c.File), ":")
	if !ok {
		if m != nil || prev.MovedFrom != src.File || !CurrentSource(ws, prev) {
			return src
		}
		return prev
	}
	moved := c
	moved.File = path
	dest := locate(ws, repo, rev, moved)
	if dest.Line == 0 {
		return src
	}
	b := sourceFile(ws, dest.File)
	if fmt.Sprintf("%x", sha256.Sum256(b)) != dest.Digest {
		return src
	}
	// Match the working bytes to the committed object without invoking Git filters.
	if !sameBlob(b, hash) {
		return src
	}
	dest.MovedFrom, dest.ID = src.File, src.ID
	return dest
}

func sameBlob(b []byte, hash string) bool {
	blob := append([]byte(fmt.Sprintf("blob %d\x00", len(b))), b...)
	return fmt.Sprintf("%x", sha1.Sum(blob)) == hash || fmt.Sprintf("%x", sha256.Sum256(blob)) == hash
}

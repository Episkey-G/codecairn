package index

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
)

// SessionNote 只来自现有路由回执。历史检索没有读取原始对话的权限或入口。
type SessionNote struct {
	Directory, Session, Time, Question, Entries string
}

// History 按需同步已记录的问题。每个会话仅在内容变化时重写，源记录删除时清理对应的索引。
func History(ws *core.Workspace, cwd, query string, notes []SessionNote) ([]SessionNote, error) {
	db, err := database(ws)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS history USING fts5(dir UNINDEXED, sid UNINDEXED, stamp UNINDEXED,question,entries,tokenize='trigram');
 CREATE TABLE IF NOT EXISTS sessions(dir TEXT,sid TEXT,hash TEXT,PRIMARY KEY(dir,sid));`)
	if err != nil {
		return nil, err
	}
	type key struct{ dir, id string }
	groups := map[key][]SessionNote{}
	if ws.Settings.Route.LogPrompts != "off" {
		for _, n := range notes {
			if n.Directory == "" || n.Session == "" || n.Question == "" {
				continue
			}
			k := key{n.Directory, n.Session}
			n.Question = core.Redact(n.Question)
			groups[k] = append(groups[k], n)
		}
	}
	rows, err := tx.Query("SELECT dir,sid,hash FROM sessions")
	if err != nil {
		return nil, err
	}
	old := map[key]string{}
	for rows.Next() {
		var k key
		var hash string
		if err := rows.Scan(&k.dir, &k.id, &hash); err != nil {
			rows.Close()
			return nil, err
		}
		old[k] = hash
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for k, ns := range groups {
		if k.dir != cwd {
			// 清理已删除的会话时不为其他目录建立索引。
			delete(old, k)
			continue
		}
		digest := sha256.New()
		for _, n := range ns {
			fmt.Fprintf(digest, "%q %q %q\n", n.Time, n.Question, n.Entries)
		}
		hash := fmt.Sprintf("%x", digest.Sum(nil))
		prev := old[k]
		delete(old, k)
		if prev == hash {
			continue
		}
		if prev != "" {
			if _, err = tx.Exec("DELETE FROM history WHERE dir=? AND sid=?", k.dir, k.id); err != nil {
				return nil, err
			}
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO sessions VALUES(?,?,?)", k.dir, k.id, hash); err != nil {
			return nil, err
		}
		for _, n := range ns {
			if _, err = tx.Exec("INSERT INTO history VALUES(?,?,?,?,?)", k.dir, k.id, n.Time, n.Question, n.Entries); err != nil {
				return nil, err
			}
		}
	}
	for k := range old {
		if _, err = tx.Exec("DELETE FROM history WHERE dir=? AND sid=?", k.dir, k.id); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("DELETE FROM sessions WHERE dir=? AND sid=?", k.dir, k.id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	stmt := "SELECT sid,stamp,question,entries FROM history WHERE dir=?"
	args := []any{cwd}
	switch term := expression(query); {
	case query == "":
		stmt += " ORDER BY stamp DESC,rowid DESC"
	case term != "":
		stmt += " AND history MATCH ? ORDER BY rank,stamp DESC"
		args = append(args, term)
	default:
		stmt += " AND instr(lower(question||' '||entries),lower(?))>0 ORDER BY stamp DESC"
		args = append(args, query)
	}
	rows, err = db.Query(stmt+" LIMIT 5", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionNote
	for rows.Next() {
		var n SessionNote
		if err = rows.Scan(&n.Session, &n.Time, &n.Question, &n.Entries); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Handoff 是用户主动保留的临时进度，不进知识包，也不依赖 SQLite。
func Handoff(ws *core.Workspace, cwd string) string {
	return ws.State("handoffs", fmt.Sprintf("%x.md", sha256.Sum256([]byte(cwd))))
}

func SaveHandoff(ws *core.Workspace, cwd, text string, clear bool) error {
	path := Handoff(ws, cwd)
	if clear {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(text) == "" {
		return core.Errorf("memory handoff <progress and next step> | --clear")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".handoff-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, "# %s\n\n%s\n", time.Now().UTC().Format(time.RFC3339), core.Redact(text))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

package index

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
	_ "modernc.org/sqlite"
)

// SQLite 只保存可以重建的检索数据。正文、锚点与核实状态仍然从 Markdown 读取。
const localFile = "index.sqlite"

func database(ws *core.Workspace) (*sql.DB, error) {
	path := ws.State(localFile)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(250)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type Fact struct {
	ID, Heading, Text string
	Line              int
}

// 只摘取完整句子或列表项。代码、表格和分段过长的内容留在原文，按行号展开。
func facts(id, source string) []Fact {
	body := core.BodyOf(source)
	first := 1 + strings.Count(source[:len(source)-len(body)], "\n")
	var result []Fact
	for _, part := range match.Sections(id, body, first) {
		for _, line := range part.Section.Facts {
			result = append(result, Fact{id, part.Section.Heading, line.Text, line.Line})
		}
	}
	return result
}

func syncFacts(store *core.Store) error {
	db, err := database(store.WS)
	if err != nil {
		return err
	}
	defer db.Close()
	entries, err := store.Entries("", true)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS documents(id TEXT PRIMARY KEY,hash TEXT NOT NULL);
 CREATE VIRTUAL TABLE IF NOT EXISTS facts USING fts5(id UNINDEXED, line UNINDEXED, heading, body, tokenize='trigram');`)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT id,hash FROM documents")
	if err != nil {
		return err
	}
	old := map[string]string{}
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			rows.Close()
			return err
		}
		old[id] = hash
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	insert, err := tx.Prepare("INSERT INTO facts(id,line,heading,body) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, e := range entries {
		if !active(e) {
			continue
		}
		data, err := os.ReadFile(e.Path)
		if err != nil {
			return err
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		prev := old[e.ID]
		delete(old, e.ID)
		if prev == hash {
			continue
		}
		if prev != "" {
			if _, err = tx.Exec("DELETE FROM facts WHERE id=?", e.ID); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO documents VALUES(?,?)", e.ID, hash); err != nil {
			return err
		}
		for _, f := range facts(e.ID, string(data)) {
			if _, err = insert.Exec(e.ID, f.Line, f.Heading, core.Redact(f.Text)); err != nil {
				return err
			}
		}
	}
	for id := range old {
		if _, err = tx.Exec("DELETE FROM facts WHERE id=?", id); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM documents WHERE id=?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 子串切成三字符词，不允许用户输入成为 MATCH 运算符。
func expression(q string) string {
	var terms []string
	seen := map[string]bool{}
	for _, s := range strings.Fields(strings.ToLower(core.Head(q, 512))) {
		r := []rune(s)
		for i := 2; i < len(r); i++ {
			t := string(r[i-2 : i+1])
			if !seen[t] {
				terms = append(terms, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
				seen[t] = true
			}
		}
	}
	return strings.Join(terms, " OR ")
}

// SearchFacts 在仓库作用域内按行查证据。两字词走字面包含查询。
func SearchFacts(ws *core.Workspace, q string, allowed map[string]bool, limit int) ([]Fact, error) {
	return SearchFactsIn(ws, nil, q, allowed, limit)
}

// SearchFactsIn 和 SearchFacts 一样，但用调用方已经读过的路由表判断 SQLite 索引要不要重建，
// 不为一个字段把整个 route.json 再解析一遍。route 为 nil 时自己读。
func SearchFactsIn(ws *core.Workspace, route *Route, q string, allowed map[string]bool, limit int) ([]Fact, error) {
	q = strings.TrimSpace(q)
	if q == "" || len(allowed) == 0 {
		return nil, nil
	}
	if route == nil {
		route = readRoute(ws)
	}
	if route.SQLiteError != "" || !core.IsFile(ws.State(localFile)) {
		if err := syncFacts(&core.Store{WS: ws}); err != nil {
			return nil, err
		}
	}
	db, err := database(ws)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var exists int
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='facts')").Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		if err := syncFacts(&core.Store{WS: ws}); err != nil {
			return nil, err
		}
	}
	var rows *sql.Rows
	if query := expression(q); query != "" {
		rows, err = db.Query("SELECT id,line,heading,body FROM facts WHERE facts MATCH ? ORDER BY rank,rowid", query)
	} else {
		rows, err = db.Query("SELECT id,line,heading,body FROM facts WHERE instr(lower(body),lower(?))>0 OR instr(lower(heading),lower(?))>0 ORDER BY rowid", q, q)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []Fact
	seen := map[string]bool{}
	for rows.Next() {
		var f Fact
		if err = rows.Scan(&f.ID, &f.Line, &f.Heading, &f.Text); err != nil {
			return nil, err
		}
		if !allowed[f.ID] || seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		found = append(found, f)
		if len(found) == limit {
			break
		}
	}
	return found, rows.Err()
}

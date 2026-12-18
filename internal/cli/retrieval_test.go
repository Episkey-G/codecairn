package cli_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/ab"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestLocalVectorIndexAndScopedQuery(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "route:\n  embedding_model: local-embed\n  bm25: off\n  catalog_on_miss: off\n")
	calls := 0
	result := `{"embeddings":[[1,0]],"prompt_eval_count":6}`
	tk.HTTP(t, func(r *http.Request) (int, string) {
		calls++
		var payload struct {
			Model string
			Input []string
		}
		if r.URL.String() != "http://127.0.0.1:11434/api/embed" || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Input) != 1 || payload.Model != "local-embed" {
			t.Error("bad embed request")
		}
		return 200, result
	})
	for i := 0; i < 2; i++ {
		if x := run(u.Local, false, "--root", root, "index"); x.code != 0 {
			t.Fatal(x)
		}
	}
	if calls != 1 {
		t.Fatal("did not reuse index", calls)
	}
	find := func(cwd string) string {
		return run(cwd, false, "--root", root, "find", "--context", "how is this request verified").out
	}
	if s := find(u.Local); !strings.Contains(s, "references/e.md") || !strings.Contains(s, "6 tokens") {
		t.Fatal(s)
	}
	if s := find(filepath.Join(t.TempDir(), "other")); strings.Contains(s, "references/") || calls != 2 {
		t.Fatal("wrong scope", s, calls)
	}
	result = `{"embeddings":[[0,0]]}`
	if s := find(u.Local); !strings.Contains(s, "向量检索不可用") || strings.Contains(s, "references/") {
		t.Fatal(s)
	}
}

func TestABPairedUsageAndDuplicateIDs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	tmp := t.TempDir()
	t.Setenv("PATH", tmp+string(os.PathListSeparator)+os.Getenv("PATH"))
	tk.WriteFile(t, filepath.Join(tmp, "claude"), `#!/bin/sh
cat >/dev/null
case " $* " in
 *" --output-format json "*) printf '%s\n' '{"result":"{\"hits\":[true],\"contradicts\":false}"}'; exit 0;;
esac
case " $* " in
 *" --append-system-prompt "*) ;;
 *) exit 1;;
esac
printf '%s\n' '{"type":"result","result":"ok","duration_ms":1000,"usage":{"input_tokens":12,"output_tokens":3,"cache_creation_input_tokens":5,"cache_read_input_tokens":80}}'
`)
	if err := os.Chmod(filepath.Join(tmp, "claude"), 0700); err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(map[string]any{"id": "q", "cwd": u.Local, "q": "how does it work?", "points": []string{"ok"}})
	path := filepath.Join(root, ".state", "ab-questions.jsonl")
	tk.WriteFile(t, path, string(q)+"\n")
	if x := run(root, false, "--root", root, "ab", "run", "--runs", "1"); x.code != 0 {
		t.Fatal(x)
	}
	ws, _ := tk.Open(t, root)
	res := ab.LoadResult(ws)
	if res == nil || !res.SharedSteer || len(res.Runs) != 2 || res.Arms["kb"].TotalTokens != 100 || res.Arms["nokb"].Tokens != 20 || res.Arms["kb"].Score != 1 {
		t.Fatalf("%+v", res)
	}
	tk.WriteFile(t, path, string(q)+"\n"+string(q)+"\n")
	if x := run(root, false, "--root", root, "ab", "hints"); x.code == 0 {
		t.Error("duplicate ids contaminate paired results")
	}
}

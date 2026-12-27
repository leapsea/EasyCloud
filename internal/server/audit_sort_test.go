package server_test

import (
	"fmt"
	"testing"
	"time"
)

// 审计日志由服务端排序：跨页有序、不重不漏，未知列名回退到默认顺序。
func TestAuditSort(t *testing.T) {
	e := newEnv(t)
	admin := e.client()
	admin.login("admin", "adminpass1")
	for _, n := range []string{"b", "c", "a", "d"} {
		if c, b := admin.do("POST", "/api/admin/groups", map[string]any{"name": n}); c != 201 {
			t.Fatalf("group %s: %d %v", n, c, b)
		}
	}
	list := func(q string) []map[string]any {
		t.Helper()
		c, b := admin.do("GET", "/api/admin/audit?"+q, nil)
		if c != 200 {
			t.Fatalf("%s: %d %v", q, c, b)
		}
		var out []map[string]any
		for _, x := range b["items"].([]any) {
			out = append(out, x.(map[string]any))
		}
		return out
	}
	total := 0
	for i := 0; i < 100 && total < 5; i++ { // 日志异步写入
		time.Sleep(20 * time.Millisecond)
		total = len(list("limit=100"))
	}
	if total < 5 {
		t.Fatalf("entries: %d", total)
	}
	for _, col := range []string{"time", "user", "action", "path", "detail", "ip"} {
		for _, order := range []string{"asc", "desc"} {
			seen := map[any]bool{}
			for off := 0; off < total; off += 2 {
				for _, x := range list(fmt.Sprintf("sort=%s&order=%s&limit=2&offset=%d", col, order, off)) {
					if seen[x["id"]] {
						t.Errorf("%s %s: id %v repeated", col, order, x["id"])
					}
					seen[x["id"]] = true
				}
			}
			if len(seen) != total {
				t.Errorf("%s %s: %d of %d entries", col, order, len(seen), total)
			}
		}
	}
	for q, up := range map[string]bool{"sort=action&order=asc": true, "sort=action&order=desc": false} {
		xs := list(q)
		for i := 1; i < len(xs); i++ {
			a, b := xs[i-1]["action"].(string), xs[i]["action"].(string)
			if a != b && (a < b) != up {
				t.Errorf("%s: %q before %q", q, a, b)
			}
		}
	}
	if xs := list("sort=id;DROP&order=desc"); len(xs) != total || xs[0]["id"].(float64) < xs[1]["id"].(float64) {
		t.Errorf("unknown column: %v", xs)
	}
}

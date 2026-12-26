package vikunja

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestClient_ListOpenTasks_AuthPaginationSortAndFilter(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 26, 20, 30, 0, 0, loc)

	var seenAuth string
	var taskPages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/v1/projects":
			page := r.URL.Query().Get("page")
			if page == "" || page == "1" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 1, "title": "工作"},
					{"id": 2, "title": "兼职"},
					{"id": 3, "title": "任务"},
				})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}

		case "/api/v1/tasks":
			if gotFilter := r.URL.Query().Get("filter"); gotFilter != "done = false" {
				t.Errorf("filter query = %q, want %q", gotFilter, "done = false")
			}
			page := r.URL.Query().Get("page")
			taskPages = append(taskPages, page)
			w.Header().Set("x-pagination-total-pages", "2")
			if page == "1" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"id":         10,
						"title":      "未来低优",
						"done":       false,
						"priority":   1,
						"due_date":   "2027-01-14T10:00:00+08:00",
						"project_id": 1,
					},
					{
						"id":         11,
						"title":      "无日期中优",
						"done":       false,
						"priority":   2,
						"due_date":   "0001-01-01T00:00:00Z",
						"project_id": 2,
					},
					{
						"id":         12,
						"title":      "今天高优",
						"done":       false,
						"priority":   3,
						"due_date":   "2026-12-26T23:59:00+08:00",
						"project_id": 1,
					},
					{
						"id":         13,
						"title":      "被过滤项目",
						"done":       false,
						"priority":   5,
						"due_date":   "2026-12-01T00:00:00+08:00",
						"project_id": 3,
					},
				})
			} else if page == "2" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"id":         14,
						"title":      "逾期更久",
						"done":       false,
						"priority":   2,
						"due_date":   "2026-12-10T09:00:00+08:00",
						"project_id": 1,
					},
					{
						"id":         15,
						"title":      "今天普通",
						"done":       false,
						"priority":   0,
						"due_date":   "2026-12-26T08:00:00+08:00",
						"project_id": 1,
					},
					{
						"id":         16,
						"title":      "无日期普通",
						"done":       false,
						"priority":   0,
						"due_date":   "0001-01-01T00:00:00Z",
						"project_id": 2,
					},
					{
						"id":         17,
						"title":      "已完成任务",
						"done":       true,
						"priority":   5,
						"due_date":   "2026-12-01T00:00:00+08:00",
						"project_id": 1,
					},
				})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "tk_test", srv.Client())
	tasks, err := client.ListOpenTasks(context.Background(), []int64{1, 2}, now)
	if err != nil {
		t.Fatalf("ListOpenTasks err: %v", err)
	}

	if seenAuth != "Bearer tk_test" {
		t.Fatalf("Authorization = %q, want Bearer tk_test", seenAuth)
	}
	if len(taskPages) != 2 || taskPages[0] != "1" || taskPages[1] != "2" {
		t.Fatalf("unexpected task pages fetched: %v", taskPages)
	}

	// Expected order:
	// 14 (overdue 16d), 12 (today prio 3), 15 (today prio 0), 11 (prio 2 no due), 10 (upcoming), 16 (no due prio 0)
	wantIDs := []int64{14, 12, 15, 11, 10, 16}
	if len(tasks) != len(wantIDs) {
		t.Fatalf("got %d tasks (%+v), want %d", len(tasks), tasks, len(wantIDs))
	}
	for i, id := range wantIDs {
		if tasks[i].ID != id {
			t.Fatalf("pos %d: got ID=%d (%s), want ID=%d", i, tasks[i].ID, tasks[i].Title, id)
		}
	}

	if tasks[0].ProjectName != "工作" {
		t.Fatalf("tasks[0].ProjectName = %q, want 工作", tasks[0].ProjectName)
	}
	// Review Focus #1: 0001-01-01T00:00:00Z must have HasDueDate == false
	if tasks[3].HasDueDate || tasks[5].HasDueDate {
		t.Fatalf("expected HasDueDate=false for zero Vikunja due dates: %+v %+v", tasks[3], tasks[5])
	}
}

func TestClient_PaginationStopsOnShortPageWithoutHeader(t *testing.T) {
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/projects":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "title": "任务"}})
		case "/api/v1/tasks":
			pages++
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if p == 1 {
				items := make([]map[string]any, 50)
				for i := range items {
					items[i] = map[string]any{"id": i + 1, "title": fmt.Sprintf("T%d", i+1), "project_id": 1}
				}
				_ = json.NewEncoder(w).Encode(items)
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 51, "title": "T51", "project_id": 1},
				})
			}
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "tk_x", srv.Client())
	tasks, err := client.ListOpenTasks(context.Background(), nil, time.Now())
	if err != nil {
		t.Fatalf("ListOpenTasks err: %v", err)
	}
	if pages != 2 || len(tasks) != 51 {
		t.Fatalf("got pages=%d tasks=%d, want 2 and 51", pages, len(tasks))
	}
}

func TestFormatDueLabelAndPriority(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 26, 23, 50, 0, 0, loc)

	if lbl, urg := FormatDueLabel(time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), false, now); lbl != "" || urg {
		t.Fatalf("zero due date = (%q, %v), want (\"\", false)", lbl, urg)
	}
	if lbl, urg := FormatDueLabel(time.Date(2026, 12, 10, 0, 1, 0, 0, loc), true, now); lbl != "逾期16天" || !urg {
		t.Fatalf("overdue = (%q, %v), want (\"逾期16天\", true)", lbl, urg)
	}
	if lbl, urg := FormatDueLabel(time.Date(2026, 12, 26, 0, 5, 0, 0, loc), true, now); lbl != "今天" || !urg {
		t.Fatalf("today = (%q, %v), want (\"今天\", true)", lbl, urg)
	}
	if lbl, urg := FormatDueLabel(time.Date(2026, 12, 27, 0, 5, 0, 0, loc), true, now); lbl != "明天" || urg {
		t.Fatalf("tomorrow = (%q, %v), want (\"明天\", false)", lbl, urg)
	}
	if lbl, urg := FormatDueLabel(time.Date(2027, 1, 14, 1, 0, 0, 0, loc), true, now); lbl != "19天内" || urg {
		t.Fatalf("19d = (%q, %v), want (\"19天内\", false)", lbl, urg)
	}

	prioCases := []struct {
		p    int
		want string
		hl   bool
	}{
		{0, "", false},
		{1, "!低", false},
		{2, "!中", true},
		{3, "!高", true},
		{4, "!急", true},
		{5, "!立刻", true},
	}
	for _, tc := range prioCases {
		got, hl := FormatPriority(tc.p)
		if got != tc.want || hl != tc.hl {
			t.Fatalf("FormatPriority(%d) = (%q, %v), want (%q, %v)", tc.p, got, hl, tc.want, tc.hl)
		}
	}
}

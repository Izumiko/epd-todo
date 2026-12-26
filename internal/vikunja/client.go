package vikunja

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const perPage = 50

// Project represents a Vikunja project.
type Project struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// Task represents a normalized Vikunja task.
type Task struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Done        bool      `json:"done"`
	Priority    int       `json:"priority"`
	DueDate     time.Time `json:"due_date"`
	HasDueDate  bool      `json:"has_due_date"`
	ProjectID   int64     `json:"project_id"`
	ProjectName string    `json:"project_name"`
}

// Client queries Vikunja REST API v1 using a Bearer token.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// NewClient constructs a Vikunja REST API v1 client.
func NewClient(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:      strings.TrimSpace(token),
		httpClient: httpClient,
	}
}

// ListProjects returns all accessible Vikunja projects.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	if c.baseURL == "" || c.token == "" {
		return nil, errors.New("vikunja url and api token are required")
	}
	var all []Project
	for page := 1; ; page++ {
		u := fmt.Sprintf("%s/api/v1/projects?per_page=%d&page=%d", c.baseURL, perPage, page)
		var batch []Project
		totalPages, err := c.getJSON(ctx, u, &batch)
		if err != nil {
			return nil, fmt.Errorf("list projects page %d: %w", page, err)
		}
		all = append(all, batch...)
		if hasMorePages(page, len(batch), totalPages) {
			continue
		}
		break
	}
	return all, nil
}

type rawTask struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
	Priority  int       `json:"priority"`
	DueDate   time.Time `json:"due_date"`
	ProjectID int64     `json:"project_id"`
}

// ListOpenTasks fetches all unfinished tasks, resolves project names, optionally
// filters by projectIDs (when non-empty), and sorts by urgency.
func (c *Client) ListOpenTasks(ctx context.Context, projectIDs []int64, now time.Time) ([]Task, error) {
	if c.baseURL == "" || c.token == "" {
		return nil, errors.New("vikunja url and api token are required")
	}

	projects, err := c.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	projNames := make(map[int64]string, len(projects))
	for _, p := range projects {
		projNames[p.ID] = p.Title
	}

	var allowProj map[int64]bool
	if len(projectIDs) > 0 {
		allowProj = make(map[int64]bool, len(projectIDs))
		for _, id := range projectIDs {
			allowProj[id] = true
		}
	}

	var tasks []Task
	filter := strings.ReplaceAll(url.QueryEscape("done = false"), "+", "%20")
	for page := 1; ; page++ {
		u := fmt.Sprintf("%s/api/v1/tasks?filter=%s&per_page=%d&page=%d", c.baseURL, filter, perPage, page)
		var batch []rawTask
		totalPages, err := c.getJSON(ctx, u, &batch)
		if err != nil {
			return nil, fmt.Errorf("list open tasks page %d: %w", page, err)
		}
		for _, rt := range batch {
			if rt.Done {
				continue
			}
			if allowProj != nil && !allowProj[rt.ProjectID] {
				continue
			}
			hasDue := !rt.DueDate.IsZero() && rt.DueDate.Year() > 1900
			tasks = append(tasks, Task{
				ID:          rt.ID,
				Title:       rt.Title,
				Done:        rt.Done,
				Priority:    rt.Priority,
				DueDate:     rt.DueDate,
				HasDueDate:  hasDue,
				ProjectID:   rt.ProjectID,
				ProjectName: projNames[rt.ProjectID],
			})
		}
		if hasMorePages(page, len(batch), totalPages) {
			continue
		}
		break
	}

	sortTasks(tasks, now)
	return tasks, nil
}

func hasMorePages(page, batchLen, totalPages int) bool {
	if batchLen == 0 {
		return false
	}
	if totalPages > 0 {
		return page < totalPages
	}
	return batchLen >= perPage
}

func (c *Client) getJSON(ctx context.Context, rawURL string, dst any) (totalPages int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return 0, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if tp := resp.Header.Get("x-pagination-total-pages"); tp != "" {
		if n, err := strconv.Atoi(tp); err == nil {
			totalPages = n
		}
	}

	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return 0, err
	}
	return totalPages, nil
}

func sortTasks(tasks []Task, now time.Time) {
	loc := now.Location()
	today := calendarDay(now, loc)

	bucket := func(t Task) int {
		if t.HasDueDate {
			dueDay := calendarDay(t.DueDate, loc)
			if dueDay.Before(today) {
				return 0 // overdue
			}
			if dueDay.Equal(today) {
				return 1 // due today
			}
		}
		if t.Priority >= 2 {
			return 2 // medium+ priority
		}
		if t.HasDueDate {
			return 3 // upcoming
		}
		return 4 // no due date & low priority
	}

	sort.Slice(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		ba, bb := bucket(a), bucket(b)
		if ba != bb {
			return ba < bb
		}

		switch ba {
		case 0: // overdue: oldest due date first, then priority desc
			da, db := calendarDay(a.DueDate, loc), calendarDay(b.DueDate, loc)
			if !da.Equal(db) {
				return da.Before(db)
			}
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
		case 1: // today: priority desc, due timestamp asc
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
			if !a.DueDate.Equal(b.DueDate) {
				return a.DueDate.Before(b.DueDate)
			}
		case 2: // priority >= 2: priority desc, due date asc (with due before without due)
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
			if a.HasDueDate != b.HasDueDate {
				return a.HasDueDate
			}
			if a.HasDueDate && !a.DueDate.Equal(b.DueDate) {
				return a.DueDate.Before(b.DueDate)
			}
		case 3: // upcoming: due date asc, priority desc
			da, db := calendarDay(a.DueDate, loc), calendarDay(b.DueDate, loc)
			if !da.Equal(db) {
				return da.Before(db)
			}
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
		case 4: // no due date: priority desc
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
		}

		return a.ID < b.ID
	})
}

func calendarDay(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
}

// FormatDueLabel formats a relative Chinese due label and reports whether it is urgent (overdue/today).
func FormatDueLabel(due time.Time, hasDue bool, now time.Time) (label string, urgent bool) {
	if !hasDue || due.IsZero() || due.Year() <= 1900 {
		return "", false
	}
	loc := now.Location()
	today := calendarDay(now, loc)
	dueDay := calendarDay(due, loc)
	days := int(math.Round(dueDay.Sub(today).Hours() / 24.0))

	switch {
	case days < 0:
		return fmt.Sprintf("逾期%d天", -days), true
	case days == 0:
		return "今天", true
	case days == 1:
		return "明天", false
	default:
		return fmt.Sprintf("%d天内", days), false
	}
}

// FormatPriority formats Vikunja priority (0..5) into a compact label and highlight flag.
func FormatPriority(priority int) (label string, highlight bool) {
	switch priority {
	case 1:
		return "!低", false
	case 2:
		return "!中", true
	case 3:
		return "!高", true
	case 4:
		return "!急", true
	case 5:
		return "!立刻", true
	default:
		return "", false
	}
}

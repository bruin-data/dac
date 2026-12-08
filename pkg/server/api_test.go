package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bruin-data/dac/pkg/dashboard"
	"github.com/bruin-data/dac/pkg/query"
)

// ---------------------------------------------------------------------------
// Mock backend
// ---------------------------------------------------------------------------

type mockBackend struct {
	result *query.QueryResult
	err    error
	mu     sync.Mutex
	calls  []mockCall
}

type mockCall struct {
	Connection string
	SQL        string
}

func (m *mockBackend) Execute(_ context.Context, conn string, sql string) (*query.QueryResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, mockCall{Connection: conn, SQL: sql})
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	return m.result, nil
}

// ---------------------------------------------------------------------------
// resolveWidgetJobs unit tests
// ---------------------------------------------------------------------------

func TestResolveWidgetJobs_RegularSQLWidgets(t *testing.T) {
	d := &dashboard.Dashboard{
		Name:       "test",
		Connection: "test-conn",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Name: "Table",
				Type: "table",
				SQL:  "SELECT * FROM orders",
			}},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	assertEqual(t, jobs[0].SQL, "SELECT * FROM orders")
}

func TestResolveWidgetJobs_SkipsTextDivider(t *testing.T) {
	d := &dashboard.Dashboard{
		Name: "test",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{
				{Name: "txt", Type: "text", Content: "hi"},
				{Name: "div", Type: "divider"},
			},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected 0 jobs for text/divider, got %d", len(jobs))
	}
}

func TestGetDashboardDoesNotExecuteFilterOptionsQueries(t *testing.T) {
	dir := t.TempDir()
	definition := `name: Query Options
connection: warehouse
filters:
  - name: region
    type: select
    options:
      values: [Manual]
      query: SELECT DISTINCT region FROM customers ORDER BY region
  - name: customer
    type: select
    options:
      query: SELECT DISTINCT customer FROM customers ORDER BY customer
      connection: customer_db
rows:
  - widgets:
      - name: Summary
        type: text
        content: Customers by region
`
	if err := os.WriteFile(filepath.Join(dir, "query-options.yml"), []byte(definition), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DashboardDir: dir, TemplateName: "bruin"})
	if err != nil {
		t.Fatal(err)
	}
	backend := &mockBackend{err: errors.New("options database unavailable")}
	s.backend = backend

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dashboards/Query%20Options", nil)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	var resp dashboard.Dashboard
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(resp.Filters[0].Options.Values, ","), "Manual"; got != want {
		t.Errorf("region options = %q, want %q", got, want)
	}
	if got, want := strings.Join(resp.Filters[1].Options.Values, ","), ""; got != want {
		t.Errorf("customer options = %q, want %q", got, want)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("backend calls = %d, want 0", len(backend.calls))
	}
	if got, want := resp.Filters[1].Options.Query, "SELECT DISTINCT customer FROM customers ORDER BY customer"; got != want {
		t.Errorf("customer options query = %q, want %q", got, want)
	}
}

// A data-driven image widget now yields a data job like a table.
func TestResolveWidgetJobs_ImageGetsJob(t *testing.T) {
	d := &dashboard.Dashboard{
		Name: "test",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{
				{Name: "img", Type: "image", Src: "photo", SQL: "SELECT photo FROM listings"},
			},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job for a data-driven image widget, got %d", len(jobs))
	}
}

func TestResolveWidgetJobs_InlineDataNoBackend(t *testing.T) {
	d := &dashboard.Dashboard{
		Name: "test",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Name: "Static",
				Type: "table",
				Data: &dashboard.WidgetData{
					Columns: []string{"region", "revenue"},
					Rows:    [][]any{{"EU", 100}, {"US", 200}},
				},
			}},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	assertEqual(t, jobs[0].SQL, "")
	if jobs[0].InlineData == nil {
		t.Fatal("expected job to carry inline data")
	}

	// A nil backend would panic if executed — inline data must short-circuit.
	wr := ExecuteWidgetQuery(context.Background(), nil, jobs[0])
	assertEqual(t, wr.Error, "")
	if len(wr.Columns) != 2 || wr.Columns[0].Name != "region" {
		t.Fatalf("unexpected columns: %+v", wr.Columns)
	}
	if len(wr.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(wr.Rows))
	}
}

func TestResolveWidgetJobs_JinjaFiltersRendered(t *testing.T) {
	d := &dashboard.Dashboard{
		Filters:    []dashboard.Filter{{Name: "region", Type: "text"}},
		Name:       "test",
		Connection: "conn",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Name: "Filtered",
				Type: "table",
				SQL:  "SELECT * FROM orders WHERE region = '{{ filters.region }}'",
			}},
		}},
	}

	filters := map[string]any{"region": "US"}
	// With no explicit config, the backend still lets Bruin discover its own.
	jobs, err := ResolveWidgetJobs(d, filters, &query.BruinCLIBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatal("expected 1 job")
	}
	assertContains(t, jobs[0].SQL, "region = 'US'")
	assertNotContains(t, jobs[0].SQL, "{{")
}

func TestResolveWidgetJobs_ExternalSemanticProjectDashboard(t *testing.T) {
	d, err := dashboard.LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	if err != nil {
		t.Fatal(err)
	}

	jobs, err := ResolveWidgetJobs(d, map[string]any{"country": "CA"})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 6 {
		t.Fatalf("expected 6 jobs, got %d", len(jobs))
	}

	assertContains(t, jobs[0].SQL, "sum(amount) AS revenue")
	assertContains(t, jobs[1].SQL, "avg_order_value")
	assertContains(t, jobs[1].SQL, "country = 'CA'")
	assertContains(t, jobs[3].SQL, "date_trunc('month', order_date) AS order_date")
	assertContains(t, jobs[3].SQL, "ORDER BY order_date ASC")
	assertContains(t, jobs[4].SQL, "status = 'completed'")
	assertContains(t, jobs[4].SQL, "LIMIT 5")
	assertContains(t, jobs[5].SQL, "count(distinct order_id) AS order_count")
}

func TestBatchQuery_RegularDashboard(t *testing.T) {
	mock := &mockBackend{
		result: &query.QueryResult{
			Columns: []query.ColumnInfo{{Name: "total"}},
			Rows:    [][]any{{100}},
		},
	}
	s := &Server{
		backend: mock,
		loader:  &dashboardLoader{dir: "../../testdata/dashboards"},
	}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("POST /api/v1/dashboards/{name}/data", s.handleBatchQuery)

	body := `{"filters":{}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dashboards/Sales%20Analytics/data", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	assertEqual(t, w.Code, http.StatusOK)

	var resp struct {
		Widgets map[string]*WidgetQueryResult `json:"widgets"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}

	// Sales dashboard has 11 widgets, all SQL-based.
	if len(resp.Widgets) == 0 {
		t.Fatal("expected widgets in response")
	}

	for id, wr := range resp.Widgets {
		if wr.Error != "" {
			t.Errorf("widget %q has error: %s", id, wr.Error)
		}
	}
}

func TestBatchQuery_ProjectSemanticDashboard(t *testing.T) {
	mock := &mockBackend{
		result: &query.QueryResult{
			Columns: []query.ColumnInfo{{Name: "value"}},
			Rows:    [][]any{{100}},
		},
	}
	s := &Server{
		backend: mock,
		paths:   dashboard.ResolveProjectPaths("../../testdata/project"),
		loader:  &dashboardLoader{dir: "../../testdata/project"},
	}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("POST /api/v1/dashboards/{name}/data", s.handleBatchQuery)

	body := `{"filters":{"country":"CA"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dashboards/Semantic%20Sales/data", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	assertEqual(t, w.Code, http.StatusOK)

	var resp struct {
		Widgets map[string]*WidgetQueryResult `json:"widgets"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}

	if len(resp.Widgets) != 6 {
		t.Fatalf("expected 6 widgets, got %d", len(resp.Widgets))
	}
	if len(mock.calls) != 6 {
		t.Fatalf("expected 6 backend calls, got %d", len(mock.calls))
	}
	for _, call := range mock.calls {
		assertNotContains(t, call.SQL, "{{")
		assertNotContains(t, call.SQL, "{%")
	}
}

func TestBatchQuery_NotFound(t *testing.T) {
	s := testServer(t)
	body := `{}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dashboards/nonexistent/data", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	assertEqual(t, w.Code, http.StatusNotFound)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func assertContains(t *testing.T, s, substr string) {
	t.Helper()
	if !strings.Contains(s, substr) {
		t.Errorf("missing %q in:\n  %s", substr, s)
	}
}

func assertNotContains(t *testing.T, s, substr string) {
	t.Helper()
	if strings.Contains(s, substr) {
		t.Errorf("should not contain %q in:\n  %s", substr, s)
	}
}

func TestResolveWidgetJobs_TabsKeyedByName(t *testing.T) {
	d := &dashboard.Dashboard{
		Name:       "test",
		Connection: "test-conn",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Name: "Sales",
				Type: dashboard.WidgetTypeTabs,
				Tabs: []dashboard.Widget{
					{Name: "Revenue / Q1", Type: "table", SQL: "SELECT 1"},
					{Name: "Orders", Type: "table", SQL: "SELECT 2"},
				},
			}},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(jobs))
	}
	assertEqual(t, jobs[0].ID, "r0-w0::Revenue / Q1")
	assertEqual(t, jobs[1].ID, "r0-w0::Orders")
}

func TestWidgetQuery_TabIDInPath(t *testing.T) {
	// A tab id carries the tab name, which may contain spaces or slashes; the
	// frontend path-escapes it and the route must still resolve the tab.
	dir := t.TempDir()
	yml := `name: T
rows:
  - widgets:
      - type: tabs
        tabs:
          - name: Revenue / Q1
            type: table
            data: { columns: [v], rows: [[7]] }
`
	if err := os.WriteFile(filepath.Join(dir, "t.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{backend: &mockBackend{}, loader: &dashboardLoader{dir: dir}}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("POST /api/v1/dashboards/{name}/widgets/{widgetId}/query", s.handleWidgetQuery)

	path := "/api/v1/dashboards/T/widgets/" + url.PathEscape("r0-w0::Revenue / Q1") + "/query"
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"filters":{}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)

	assertEqual(t, w.Code, http.StatusOK)
	var res WidgetQueryResult
	if err := json.NewDecoder(w.Body).Decode(&res); err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected the tab's inline row, got %+v", res)
	}
}

func TestResolveWidgetJobs_TabFiltersRendered(t *testing.T) {
	d := &dashboard.Dashboard{
		Filters:    []dashboard.Filter{{Name: "region", Type: "text"}},
		Name:       "test",
		Connection: "conn",
		Queries: map[string]dashboard.Query{
			"orders_q": {SQL: "SELECT * FROM orders WHERE region = '{{ filters.region }}'"},
		},
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Type: dashboard.WidgetTypeTabs,
				Tabs: []dashboard.Widget{
					{Name: "Inline", Type: "table", SQL: "SELECT * FROM sales WHERE region = '{{ filters.region }}'"},
					{Name: "Named", Type: "table", QueryRef: "orders_q"},
				},
			}},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, map[string]any{"region": "US"})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(jobs))
	}
	for _, j := range jobs {
		assertContains(t, j.SQL, "region = 'US'")
		assertNotContains(t, j.SQL, "{{")
	}
}

func TestResolveWidgetJobs_SQLTableTopRows(t *testing.T) {
	// The dashboard model must not pull a SQL table with sort onto the semantic path.
	d := &dashboard.Dashboard{
		Name:       "test",
		Connection: "conn",
		Model:      "sales",
		Rows: []dashboard.Row{{
			Widgets: []dashboard.Widget{{
				Name:  "Top customers",
				Type:  "table",
				SQL:   "SELECT customer, revenue FROM orders",
				Sort:  []dashboard.SemanticSort{{Name: "revenue", Direction: "desc"}},
				Limit: 200,
			}},
		}},
	}

	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	assertEqual(t, jobs[0].SQL, "SELECT * FROM (\nSELECT customer, revenue FROM orders\n) AS dac_top ORDER BY revenue DESC LIMIT 200")

	// A sort name that is not a plain identifier is rejected, never put into SQL.
	d.Rows[0].Widgets[0].Sort[0].Name = `revenue"; DROP TABLE orders --`
	if _, err := ResolveWidgetJobs(d, nil); err == nil {
		t.Fatal("expected an error for an unsafe sort column")
	}
}

func TestWrapTopRows_StatementEnd(t *testing.T) {
	w := &dashboard.Widget{Limit: 5}
	for sql, inner := range map[string]string{
		"SELECT revenue FROM orders; -- explanation":    "SELECT revenue FROM orders",
		"SELECT revenue FROM orders; /* note */":        "SELECT revenue FROM orders",
		"SELECT revenue FROM orders /* a */ ;\n-- b\n;": "SELECT revenue FROM orders",
		"SELECT ';--' AS revenue; -- c":                 "SELECT ';--' AS revenue",
		"SELECT 'it\\'s; -- x' AS revenue;":             "SELECT 'it\\'s; -- x' AS revenue",
		// MySQL reads "--" without a following space as two minus signs.
		"SELECT 5--2 AS revenue": "SELECT 5--2 AS revenue",
	} {
		got, err := wrapTopRows(sql, w)
		if err != nil {
			t.Fatal(err)
		}
		assertEqual(t, got, "SELECT * FROM (\n"+inner+"\n) AS dac_top LIMIT 5")
	}
}

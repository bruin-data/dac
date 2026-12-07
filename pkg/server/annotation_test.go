package server

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bruin-data/dac/pkg/dashboard"
	"github.com/bruin-data/dac/pkg/query"
)

const annotatedDashboard = `name: Game
connection: warehouse
filters:
  - name: period
    type: date-range
    default: { start: "2026-11-01", end: "2026-11-30" }
annotations:
  releases:
    sql: |
      SELECT day, version, kind FROM releases
      WHERE day BETWEEN '{{ filters.period.start }}' AND '{{ filters.period.end }}'
    date: day
    label: version
    category: kind
    categories:
      release: { color: "#111827", dash: solid }
      rollout: { color: "#7C3AED", dash: dashed }
  unused:
    sql: SELECT 1
rows:
  - widgets:
      - { name: DAU, type: chart, chart: line, sql: SELECT 1, x: { field: day }, y: { field: dau }, annotations: [releases] }
      - { name: Revenue, type: chart, chart: bar, sql: SELECT 2, x: { field: day }, y: { field: rev }, annotations: [releases] }
`

func loadAnnotated(t *testing.T) *dashboard.Dashboard {
	t.Helper()
	d, err := dashboard.LoadDefinition([]byte(annotatedDashboard), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := dashboard.Validate(d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestResolveWidgetJobs_AnnotationJobPerUsedSource(t *testing.T) {
	d := loadAnnotated(t)
	jobs, err := ResolveWidgetJobs(d, d.DefaultFilters())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	if want := []string{"r0-w0", "r0-w1", "annotations:releases"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("job ids = %v, want %v", ids, want)
	}
	job := jobs[2]
	if job.Connection != "warehouse" || job.Annotation == nil {
		t.Fatalf("annotation job = %+v", job)
	}
	if !strings.Contains(job.SQL, "BETWEEN '2026-11-01' AND '2026-11-30'") {
		t.Errorf("annotation SQL did not get the dashboard filters:\n%s", job.SQL)
	}
}

func TestExecuteWidgetQuery_NormalizesAnnotations(t *testing.T) {
	d := loadAnnotated(t)
	jobs, err := ResolveWidgetJobs(d, d.DefaultFilters())
	if err != nil {
		t.Fatal(err)
	}
	backend := &mockBackend{result: &query.QueryResult{
		Columns: []query.ColumnInfo{{Name: "DAY"}, {Name: "VERSION"}, {Name: "KIND"}},
		Rows: [][]any{
			{"2026-11-13", "0.25.0 iOS", "release"},
			{"2026-11-10", "exp 125 Daily Challenge", "rollout"},
			{"2026-11-11", "hotfix", nil},
			{nil, "undated", "release"},
		},
	}}
	got := ExecuteWidgetQuery(context.Background(), backend, jobs[2])
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	var columns []string
	for _, c := range got.Columns {
		columns = append(columns, c.Name)
	}
	if want := []string{"date", "label", "category", "color", "dash"}; !reflect.DeepEqual(columns, want) {
		t.Errorf("columns = %v, want %v", columns, want)
	}
	want := [][]any{
		{"2026-11-13", "0.25.0 iOS", "release", "#111827", "solid"},
		{"2026-11-10", "exp 125 Daily Challenge", "rollout", "#7C3AED", "dashed"},
		{"2026-11-11", "hotfix", nil, nil, nil},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Errorf("rows = %v, want %v", got.Rows, want)
	}
}

func TestExecuteWidgetQuery_AnnotationMissingColumns(t *testing.T) {
	backend := &mockBackend{result: &query.QueryResult{Columns: []query.ColumnInfo{{Name: "date"}}, Rows: [][]any{{"2026-11-13"}}}}
	job := WidgetJob{ID: AnnotationJobID("releases"), SQL: "SELECT 1", Annotation: &dashboard.Annotation{SQL: "SELECT 1"}}
	got := ExecuteWidgetQuery(context.Background(), backend, job)
	if !strings.Contains(got.Error, `must return "date" and "label" columns`) {
		t.Fatalf("error = %q", got.Error)
	}
}

func TestExecuteWidgetQuery_InlineAnnotationData(t *testing.T) {
	d := &dashboard.Dashboard{
		Name: "Game",
		Annotations: map[string]dashboard.Annotation{"releases": {
			Data:            &dashboard.WidgetData{Columns: []string{"date", "label"}, Rows: [][]any{{"2026-11-13", "0.25.0"}}},
			AnnotationStyle: dashboard.AnnotationStyle{Color: "#111827"},
		}},
		Rows: []dashboard.Row{{Widgets: []dashboard.Widget{{Name: "DAU", Type: "chart", Chart: "line", SQL: "SELECT 1", Annotations: []string{"releases"}}}}},
	}
	jobs, err := ResolveWidgetJobs(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	backend := &mockBackend{result: &query.QueryResult{}}
	got := ExecuteWidgetQuery(context.Background(), backend, jobs[1])
	if want := [][]any{{"2026-11-13", "0.25.0", nil, "#111827", nil}}; !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows = %v, want %v", got.Rows, want)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("inline annotations ran %d queries", len(backend.calls))
	}
}

// A broken annotation source fails only its own job; widget queries still run.
func TestResolveWidgetJobs_BrokenAnnotationFailsOnlyItsJob(t *testing.T) {
	d := loadAnnotated(t)
	a := d.Annotations["releases"]
	a.SQL = "SELECT '{{ filters.period.start | nosuchfilter }}'"
	d.Annotations["releases"] = a
	jobs, err := ResolveWidgetJobs(d, d.DefaultFilters())
	if err != nil {
		t.Fatalf("ResolveWidgetJobs failed the whole dashboard: %v", err)
	}
	if len(jobs) != 3 || jobs[0].Error != "" || jobs[1].Error != "" {
		t.Fatalf("widget jobs = %+v", jobs)
	}
	wr := ExecuteWidgetQuery(context.Background(), &mockBackend{}, jobs[2])
	if !strings.Contains(wr.Error, `annotation "releases": template error`) {
		t.Fatalf("annotation result error = %q", wr.Error)
	}
}

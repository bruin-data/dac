package server

import (
	"strings"
	"testing"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"github.com/bruin-data/dac/pkg/dashboard"
	"gopkg.in/yaml.v3"
)

// A breakdown filter swaps the selected option's dimensions into the widget's
// dimensions and sort, next to fixed dimensions, keeping the real column names.
func TestSemanticBreakdownFilter(t *testing.T) {
	var d dashboard.Dashboard
	if err := yaml.Unmarshal([]byte(`
name: Breakdown
connection: warehouse
model: sales
filters:
  - name: geo
    type: breakdown
    default: Country
    options:
      - label: Country
        dimensions: [country]
      - label: Channel & Country
        dimensions: [channel, country]
      - label: Monthly
        dimensions: [created_at:month]
rows:
  - widgets:
      - name: Revenue
        type: table
        dimensions:
          - name: "{{ filters.geo }}"
          - name: country
        metrics: [revenue]
        sort:
          - name: "{{ filters.geo }}"
`), &d); err != nil {
		t.Fatal(err)
	}
	d.SetProjectContext("", map[string]*sem.Model{"sales": {
		Name:   "sales",
		Source: sem.Source{Table: "orders"},
		Dimensions: []sem.Dimension{
			{Name: "country", Type: "string"},
			{Name: "channel", Type: "string"},
			{Name: "created_at", Type: "time", Granularities: map[string]string{"month": "date_trunc('month', created_at)"}},
		},
		Metrics: []sem.Metric{{Name: "revenue", Expression: "sum(amount)"}},
	}}, nil)
	if err := dashboard.Validate(&d); err != nil {
		t.Fatal(err)
	}

	job, _, err := d.ResolveWidgetSemanticJob(&d.Rows[0].Widgets[0])
	if err != nil {
		t.Fatal(err)
	}
	sql, _, _, err := compileSemanticJob(job, map[string]any{"geo": "Channel & Country"})
	if err != nil {
		t.Fatal(err)
	}
	// country appears in both the option and the fixed list, so it groups once.
	for _, want := range []string{"SELECT channel AS channel, country AS country, sum(amount)", "GROUP BY 1, 2 ", "ORDER BY channel ASC, country ASC"} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL missing %q:\n%s", want, sql)
		}
	}
	sql, _, _, err = compileSemanticJob(job, map[string]any{"geo": "Monthly"})
	if err != nil || !strings.Contains(sql, "date_trunc('month', created_at) AS created_at, country AS country") {
		t.Errorf("monthly option: err=%v\n%s", err, sql)
	}

	if err := d.ValidateFilterValues(map[string]any{"geo": "region"}); err == nil {
		t.Error("expected a value outside the option labels to be rejected")
	}
}

// A metrics filter swaps the selected option's metrics into the widget's
// metrics next to a breakdown's dimensions.
func TestSemanticMetricsFilter(t *testing.T) {
	source := `
name: Metrics
connection: warehouse
model: sales
filters:
  - name: geo
    type: breakdown
    default: Country
    options:
      - label: Country
        dimensions: [country]
      - label: Monthly
        dimensions: [created_at:month]
  - name: view
    type: metric_picker
    default: Totals
    options:
      - label: Totals
        metrics: [revenue]
      - label: Detail
        metrics: [orders, revenue]
rows:
  - widgets:
      - name: Revenue
        type: table
        dimensions:
          - name: "{{ filters.geo }}"
        metrics: [orders, "{{ filters.view }}"]
`
	model := map[string]*sem.Model{"sales": {
		Name:   "sales",
		Source: sem.Source{Table: "orders"},
		Dimensions: []sem.Dimension{
			{Name: "country", Type: "string"},
			{Name: "created_at", Type: "time", Granularities: map[string]string{"month": "date_trunc('month', created_at)"}},
		},
		Metrics: []sem.Metric{
			{Name: "revenue", Expression: "sum(amount)"},
			{Name: "orders", Expression: "count(*)"},
		},
	}}
	load := func(source string) *dashboard.Dashboard {
		var d dashboard.Dashboard
		if err := yaml.Unmarshal([]byte(source), &d); err != nil {
			t.Fatal(err)
		}
		d.SetProjectContext("", model, nil)
		return &d
	}
	d := load(source)
	if err := dashboard.Validate(d); err != nil {
		t.Fatal(err)
	}
	job, _, err := d.ResolveWidgetSemanticJob(&d.Rows[0].Widgets[0])
	if err != nil {
		t.Fatal(err)
	}

	// orders is fixed and in Detail, so it is selected once, in its first place.
	sql, _, _, err := compileSemanticJob(job, map[string]any{"geo": "Monthly", "view": "Detail"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "SELECT date_trunc('month', created_at) AS created_at, count(*) AS orders, sum(amount) AS revenue FROM"; !strings.Contains(sql, want) {
		t.Errorf("SQL missing %q:\n%s", want, sql)
	}
	sql, _, _, err = compileSemanticJob(job, map[string]any{"geo": "Country", "view": "Totals"})
	if err != nil || !strings.Contains(sql, "SELECT country AS country, count(*) AS orders, sum(amount) AS revenue FROM") {
		t.Errorf("country totals: err=%v\n%s", err, sql)
	}

	if _, _, _, err := compileSemanticJob(job, map[string]any{"geo": "Country", "view": "orders"}); err == nil {
		t.Error("expected a value outside the option labels to fail the query")
	}
	if err := d.ValidateFilterValues(map[string]any{"view": "orders"}); err == nil {
		t.Error("expected a value outside the option labels to be rejected")
	}

	// Validation compiles options other than the default too.
	if err := dashboard.Validate(load(strings.Replace(source, "metrics: [orders, revenue]", "metrics: [orders, missing]", 1))); err == nil || !strings.Contains(err.Error(), `view="Detail"`) {
		t.Errorf("expected the Detail option's unknown metric to fail validation, got %v", err)
	}
	if err := dashboard.Validate(load(strings.Replace(source, "      - label: Totals\n", "      - label: Totals\n        dimensions: [country]\n", 1))); err == nil || !strings.Contains(err.Error(), "no dimensions") {
		t.Errorf("expected a metrics option with dimensions to fail validation, got %v", err)
	}
	if err := dashboard.Validate(load(strings.Replace(source, "        dimensions: [created_at:month]\n", "        dimensions: [created_at:month]\n        metrics: [revenue]\n", 1))); err == nil || !strings.Contains(err.Error(), "no metrics") {
		t.Errorf("expected a breakdown option with metrics to fail validation, got %v", err)
	}
	// A breakdown fills only dimensions and a metrics filter only metrics.
	if err := dashboard.Validate(load(strings.Replace(source, `"{{ filters.view }}"]`, `"{{ filters.geo }}"]`, 1))); err == nil || !strings.Contains(err.Error(), `filter "geo" is a breakdown`) {
		t.Errorf("expected a breakdown in metrics to fail validation, got %v", err)
	}
	if err := dashboard.Validate(load(strings.Replace(source, `- name: "{{ filters.geo }}"`, `- name: "{{ filters.view }}"`, 1))); err == nil || !strings.Contains(err.Error(), `filter "view" is a metric_picker`) {
		t.Errorf("expected a metrics filter in dimensions to fail validation, got %v", err)
	}
}

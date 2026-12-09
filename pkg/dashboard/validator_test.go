package dashboard

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------------------
// Validator tests
// ---------------------------------------------------------------------------

func TestValidate_ValidDashboard(t *testing.T) {
	d, err := LoadFile("../../testdata/dashboards/sales.yml")
	assertNoErr(t, err)

	err = Validate(d)
	assertNoErr(t, err)

	// A named SQL query without a model falls back to the widget model.
	d.Rows[0].Widgets[0].QueryRef = "sql_query"
	d.Rows[0].Widgets[0].Model = "sales"
	d.Queries = map[string]Query{"sql_query": {SQL: "select 1"}}
	err = Validate(d)
	assertNoErr(t, err)

	// Semantic model context never makes an empty note id valid.
	d.Rows[0].Widgets[0].Notes = []string{""}
	err = Validate(d)
	assertValidationContains(t, err, "note \"\" not found")
}

func TestValidate_WidgetIDs(t *testing.T) {
	for _, test := range []struct {
		name string
		ids  []string
		bad  bool
	}{
		{"distinct", []string{"one", "two"}, false},
		{"case sensitive", []string{"one", "One"}, false},
		{"absent", []string{"", ""}, false},
		{"duplicate", []string{"shared", "shared"}, true},
		{"zero", []string{"0", "0"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, separateRows := range []bool{false, true} {
				d := &Dashboard{Name: "test", Rows: []Row{{}}}
				for i, id := range test.ids {
					if separateRows && i > 0 {
						d.Rows = append(d.Rows, Row{})
					}
					row := &d.Rows[len(d.Rows)-1]
					row.Widgets = append(row.Widgets, Widget{ID: id, Name: "Context", Type: WidgetTypeText, Content: "x"})
				}
				err := Validate(d)
				if test.bad {
					assertValidationContains(t, err, "duplicate widget id")
				} else {
					assertNoErr(t, err)
				}
			}
		})
	}
}

func TestValidate_WidgetCrossFilter(t *testing.T) {
	for _, tt := range []struct {
		name     string
		mappings []CrossFilterMapping
		problem  string
	}{
		{"automatic", nil, ""},
		{"mapped field", []CrossFilterMapping{{Field: "customer_region", Filter: "region"}}, ""},
		{"multiple dimensions", []CrossFilterMapping{{Field: "customer_region", Filter: "region"}, {Field: "sales_channel", Filter: "channel"}}, ""},
		{"dotted result field", []CrossFilterMapping{{Field: "customers.region", Filter: "region"}}, ""},
		{"multiple fields one filter", []CrossFilterMapping{{Field: "region", Filter: "region"}, {Field: "customer_region", Filter: "region"}}, ""},
		{"empty list", []CrossFilterMapping{}, "at least one"},
		{"missing field", []CrossFilterMapping{{Filter: "region"}}, "non-empty"},
		{"missing filter", []CrossFilterMapping{{Field: "customer_region"}}, "non-empty"},
		{"unknown filter", []CrossFilterMapping{{Field: "customer_region", Filter: "missing"}}, "unknown filter"},
		{"duplicate field", []CrossFilterMapping{{Field: "customer_region", Filter: "region"}, {Field: "customer_region", Filter: "channel"}}, "duplicate crossFilter field"},
		{"table to date range", []CrossFilterMapping{{Field: "created_at", Filter: "period"}}, "cannot target date-range"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := &Dashboard{Name: "Mappings", Filters: []Filter{{Name: "region", Type: "select"}, {Name: "channel", Type: "select"}, {Name: "period", Type: "date-range"}}, Rows: []Row{{Widgets: []Widget{{Name: "Results", Type: WidgetTypeTable, SQL: "SELECT 1", CrossFilter: tt.mappings}}}}}
			if tt.problem == "" {
				assertNoErr(t, Validate(d))
			} else {
				assertValidationContains(t, Validate(d), tt.problem)
			}
		})
	}
	d := &Dashboard{Name: "Local mappings", Filters: []Filter{{Name: "region", Type: "select"}, {Name: "channel", Type: "select"}}, Rows: []Row{{Widgets: []Widget{
		{Name: "A", Type: WidgetTypeTable, SQL: "SELECT customer_region", CrossFilter: []CrossFilterMapping{{Field: "customer_region", Filter: "region"}}},
		{Name: "B", Type: WidgetTypeTable, SQL: "SELECT customer_region", CrossFilter: []CrossFilterMapping{{Field: "customer_region", Filter: "channel"}}},
	}}}}
	assertNoErr(t, Validate(d))
	d.Rows[0].Widgets[0].Type = WidgetTypeMetric
	assertValidationContains(t, Validate(d), "only supported on interactive")
	d.Rows[0].Widgets[0].Type = WidgetTypeTable
	child := d.Rows[0].Widgets[0]
	d.Rows[0].Widgets[0] = Widget{Type: WidgetTypeTabs, Tabs: []Widget{child}}
	assertNoErr(t, Validate(d))
	d.Rows[0].Widgets[0].CrossFilter = []CrossFilterMapping{}
	assertValidationContains(t, Validate(d), "set it on each tab")
}

func TestValidate_ChartCrossFilterSupport(t *testing.T) {
	d := &Dashboard{Filters: []Filter{{Name: "category", Type: "select"}}}
	for chart := range validChartTypes {
		t.Run(chart, func(t *testing.T) {
			widget := &Widget{Type: WidgetTypeChart, Chart: chart, CrossFilter: []CrossFilterMapping{{Field: "category", Filter: "category"}}}
			errs := validateWidgetCrossFilter("chart", widget, d)
			if chart == "histogram" || chart == "gauge" {
				if len(errs) == 0 {
					t.Fatal("summary/range chart must reject explicit dimension-click mappings")
				}
			} else if len(errs) != 0 {
				t.Fatalf("dimension chart must accept mappings: %v", errs)
			}
		})
	}
}

func TestValidate_ChartCrossFilterDateRange(t *testing.T) {
	d := &Dashboard{Filters: []Filter{{Name: "period", Type: "date-range"}}}
	dateCharts := map[string]bool{"line": true, "area": true, "calendar": true, "candlestick": true, "sparkline": true, "xmr": true}
	for chart := range validChartTypes {
		if chart == "histogram" || chart == "gauge" {
			continue
		}
		t.Run(chart, func(t *testing.T) {
			widget := &Widget{Type: WidgetTypeChart, Chart: chart, X: &AxisEncoding{Field: "day"}, CrossFilter: []CrossFilterMapping{{Field: "day", Filter: "period"}}}
			errs := validateWidgetCrossFilter("chart", widget, d)
			if dateCharts[chart] && len(errs) != 0 {
				t.Fatalf("date chart must accept date-range mappings: %v", errs)
			}
			if !dateCharts[chart] && len(errs) == 0 {
				t.Fatal("non-date chart must reject date-range mappings")
			}
			// Only the x field emits a date range; any other field would never fire.
			widget.CrossFilter = []CrossFilterMapping{{Field: "region", Filter: "period"}}
			if errs := validateWidgetCrossFilter("chart", widget, d); len(errs) == 0 {
				t.Fatal("non-x field must not target a date-range filter")
			}
		})
	}
}

func TestValidate_Notes(t *testing.T) {
	base := func(notes []Note, refs []string) *Dashboard {
		return &Dashboard{
			Name:  "test",
			Notes: notes,
			Rows: []Row{
				{Widgets: []Widget{{Name: "w", Type: WidgetTypeText, Content: "hi", Notes: refs}}},
			},
		}
	}

	// Non-select dimensions do not require a semantic model.
	err := Validate(base([]Note{{ID: "note1", Dimensions: []NoteDimension{
		{Name: "app", Type: "text", Required: true},
		{Name: "country", Type: "text", Multiselect: true},
		{Name: "active", Type: "boolean"},
		{Name: "day", Type: "date", Multiselect: true},
		{Name: "period", Type: "date-range", Required: true},
		{Name: "count", Type: "number", Multiselect: true},
		{Name: "comment", Type: "text", Multiselect: true},
	}}}, []string{"note1"}))
	assertNoErr(t, err)
	// An untyped dimension is a select, so it needs a dashboard model.
	err = Validate(base([]Note{{ID: "n", Dimensions: []NoteDimension{{Name: "x", Multiselect: true}}}}, nil))
	assertValidationContains(t, err, `note "n" dimension "x": select requires a dashboard semantic model`)
	err = Validate(base([]Note{{ID: "n", Dimensions: []NoteDimension{{Name: "x", Type: "unknown"}}}}, nil))
	assertValidationContains(t, err, `note "n" dimension "x": unknown type "unknown"`)
	err = Validate(base([]Note{{ID: "n", Dimensions: []NoteDimension{{Name: "x", Type: "date-range", Multiselect: true}}}}, nil))
	assertValidationContains(t, err, "multiselect is not supported for type date-range")
	err = Validate(base([]Note{{ID: "n", Dimensions: []NoteDimension{{Name: "x", Type: "boolean", Multiselect: true}}}}, nil))
	assertValidationContains(t, err, "multiselect is not supported for type boolean")

	// Dashboard select dimensions use the dashboard model, including aliases,
	// rather than an individual widget's model.
	selectDashboard := base([]Note{{ID: "n", Dimensions: []NoteDimension{
		{Name: "region", Type: "select", Required: true, Multiselect: true},
	}}}, []string{"n"})
	selectDashboard.Rows[0].Widgets[0].Model = "marketing"
	selectDashboard.SetProjectContext("", map[string]*sem.Model{
		"sales": {
			Name:       "sales",
			Source:     sem.Source{Table: "public.sales"},
			Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
			Joins:      []sem.Join{{Name: "customers", Relationship: "many_to_one", ForeignKey: "customer_id"}},
		},
		"customers": {
			Name:       "customers",
			Source:     sem.Source{Table: "public.customers"},
			PrimaryKey: "customer_id",
			Dimensions: []sem.Dimension{{Name: "country", Type: "string"}},
		},
		"marketing": {Name: "marketing"},
	}, nil)
	assertValidationContains(t, Validate(selectDashboard), "select requires a dashboard semantic model")
	selectDashboard.Model = "primary"
	selectDashboard.Models = map[string]string{"primary": "sales"}
	assertNoErr(t, Validate(selectDashboard))
	selectDashboard.Notes[0].Dimensions[0].Name = "customers.country"
	assertNoErr(t, Validate(selectDashboard))
	selectDashboard.Notes[0].Dimensions[0].Name = "country"
	assertNoErr(t, Validate(selectDashboard))
	selectDashboard.Notes[0].Dimensions[0].Name = "missing"
	assertValidationContains(t, Validate(selectDashboard), `semantic model "sales": dimension not found: missing`)
	selectDashboard.Notes[0].Dimensions[0].Type = ""
	assertValidationContains(t, Validate(selectDashboard), `semantic model "sales": dimension not found: missing`)
	selectDashboard.Notes[0].Dimensions[0].Name = "region"
	assertNoErr(t, Validate(selectDashboard))
	selectDashboard.Model = "unknown"
	assertValidationContains(t, Validate(selectDashboard), `semantic model "unknown" not found`)

	// Missing id.
	err = Validate(base([]Note{{Dimensions: []NoteDimension{{Name: "app", Type: "text"}}}}, nil))
	assertValidationContains(t, err, "note 1: id is required")

	// dimensions is required, but an empty list is valid.
	err = Validate(base([]Note{{ID: "missing_dimensions"}}, nil))
	assertValidationContains(t, err, `note "missing_dimensions": dimensions is required`)
	err = Validate(base([]Note{{ID: "dashboard_context", Dimensions: []NoteDimension{}}}, nil))
	assertNoErr(t, err)

	// Duplicate id.
	err = Validate(base([]Note{{ID: "n"}, {ID: "n"}}, nil))
	assertValidationContains(t, err, "note \"n\": duplicate id")

	// Missing and duplicate dimension names.
	err = Validate(base([]Note{{ID: "n", Dimensions: []NoteDimension{{Name: "app", Type: "text"}, {Name: "app", Type: "text"}, {Type: "text"}}}}, nil))
	assertValidationContains(t, err, "note \"n\": duplicate dimension \"app\"")
	assertValidationContains(t, err, "note \"n\" dimension 3: name is required")

	// Reference to unknown note.
	err = Validate(base([]Note{{ID: "note1"}}, []string{"ghost"}))
	assertValidationContains(t, err, "note \"ghost\" not found")

	// Semantic widgets may reference notes from their model.
	d := base(nil, []string{"semantic_note"})
	d.Model = "sales"
	d.SetProjectContext("", map[string]*sem.Model{
		"sales": {
			Name:   "sales",
			Source: sem.Source{Table: "sales"},
			Notes:  []sem.Note{{ID: "semantic_note", Dimensions: []sem.NoteDimension{}}},
		},
	}, nil)
	err = Validate(d)
	assertNoErr(t, err)

	// A semantic model does not make unknown note ids valid.
	d.Rows[0].Widgets[0].Notes = []string{"ghost"}
	err = Validate(d)
	assertValidationContains(t, err, "note \"ghost\" not found")
	d.Rows[0].Widgets[0].Notes = []string{"semantic_note"}

	// A named SQL query without a model falls back to the widget model.
	d.Rows[0].Widgets[0].QueryRef = "sql_query"
	d.Rows[0].Widgets[0].Model = "sales"
	d.Queries = map[string]Query{"sql_query": {SQL: "select 1"}}
	err = Validate(d)
	assertNoErr(t, err)

	// A named semantic query uses its own model context. When its model is
	// omitted, both query execution and note validation fall back to the
	// dashboard model rather than the widget model.
	d = base(nil, []string{"sales_note"})
	d.Model = "sales"
	d.Rows[0].Widgets[0].Type = WidgetTypeTable
	d.Rows[0].Widgets[0].Content = ""
	d.Rows[0].Widgets[0].QueryRef = "semantic_query"
	d.Rows[0].Widgets[0].Model = "marketing"
	d.Queries = map[string]Query{
		"semantic_query": {Metrics: []string{"revenue"}},
	}
	d.SetProjectContext("", map[string]*sem.Model{
		"sales": {
			Name:    "sales",
			Source:  sem.Source{Table: "sales"},
			Metrics: []sem.Metric{{Name: "revenue", Expression: "SUM(revenue)"}},
			Notes:   []sem.Note{{ID: "sales_note", Dimensions: []sem.NoteDimension{}}},
		},
		"marketing": {
			Name:    "marketing",
			Source:  sem.Source{Table: "marketing"},
			Metrics: []sem.Metric{{Name: "revenue", Expression: "SUM(revenue)"}},
			Notes:   []sem.Note{{ID: "marketing_note", Dimensions: []sem.NoteDimension{}}},
		},
	}, nil)
	err = Validate(d)
	assertNoErr(t, err)

	d.Rows[0].Widgets[0].Notes = []string{"marketing_note"}
	err = Validate(d)
	assertValidationContains(t, err, `note "marketing_note" not found`)

	// An empty named-query key must not capture a direct semantic widget with
	// no query reference; its notes still resolve from the widget model.
	d.Rows[0].Widgets[0].QueryRef = ""
	d.Rows[0].Widgets[0].MetricRefs = []string{"revenue"}
	d.Queries = map[string]Query{
		"": {Metrics: []string{"revenue"}},
	}
	err = Validate(d)
	assertNoErr(t, err)

	// Semantic model context never makes an empty note id valid.
	d.Rows[0].Widgets[0].Notes = []string{""}
	err = Validate(d)
	assertValidationContains(t, err, "note \"\" not found")
}

func TestValidate_SemanticNoteDimensionsResolveLikeQueryDimensions(t *testing.T) {
	orders := &sem.Model{
		Name:       "orders",
		Source:     sem.Source{Table: "orders"},
		Joins:      []sem.Join{{Name: "customers", Relationship: "many_to_one", ForeignKey: "customer_id"}},
		Dimensions: []sem.Dimension{{Name: "status", Type: "string"}},
		Notes: []sem.Note{
			{ID: "joined", Dimensions: []sem.NoteDimension{{Name: "customers.region", Type: "select"}, {Name: "status", Type: "select"}}},
			{ID: "broken", Dimensions: []sem.NoteDimension{{Name: "customers.segment", Type: "select"}}},
		},
	}
	customers := &sem.Model{
		Name:       "customers",
		Source:     sem.Source{Table: "customers"},
		PrimaryKey: "customer_id",
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
	}

	d := dashboardWith(Widget{Name: "w", Type: WidgetTypeText, Content: "x", Model: "orders", Notes: []string{"joined"}})
	d.SetProjectContext("", map[string]*sem.Model{"orders": orders, "customers": customers}, nil)
	assertNoErr(t, Validate(d))

	d.Rows[0].Widgets[0].Notes = []string{"broken"}
	assertValidationContains(t, Validate(d), `row 1, widget 1 ("w"): semantic model "orders": note "broken": dimension not found: customers.segment`)

	// Tabs validate the semantic notes they reference too.
	d = dashboardWith(Widget{
		Type: WidgetTypeTabs,
		Tabs: []Widget{{Name: "Orders", Type: WidgetTypeText, Content: "x", Model: "orders", Notes: []string{"broken"}}},
	})
	d.SetProjectContext("", map[string]*sem.Model{"orders": orders, "customers": customers}, nil)
	assertValidationContains(t, Validate(d), `tab 1 ("Orders"): semantic model "orders": note "broken": dimension not found: customers.segment`)
}

// ---------------------------------------------------------------------------
// Widget-internal tabs
// ---------------------------------------------------------------------------

func tabbedChartWidget() Widget {
	return Widget{
		Name: "Sales",
		Type: WidgetTypeTabs,
		Tabs: []Widget{
			{
				Name:  "Revenue",
				Type:  WidgetTypeChart,
				Chart: "bar",
				Data:  &WidgetData{Columns: []string{"month", "revenue"}, Rows: [][]any{{"Jan", 1}}},
				X:     &AxisEncoding{Field: "month"},
				Y:     &AxisEncoding{Field: "revenue"},
			},
			{
				Name:  "Orders",
				Type:  WidgetTypeChart,
				Chart: "bar",
				Data:  &WidgetData{Columns: []string{"month", "orders"}, Rows: [][]any{{"Jan", 1}}},
				X:     &AxisEncoding{Field: "month"},
				Y:     &AxisEncoding{Field: "orders"},
			},
		},
	}
}

func dashboardWith(w Widget) *Dashboard {
	return &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{w}}}}
}

func TestValidate_WidgetTabs_Valid(t *testing.T) {
	assertNoErr(t, Validate(dashboardWith(tabbedChartWidget())))
}

func TestValidate_WidgetTabs_TabValidatedAsWidget(t *testing.T) {
	// Each tab is validated as a complete widget: a chart tab missing y fails.
	w := tabbedChartWidget()
	w.Tabs[1].Y = nil
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, `tab 2 ("Orders")`)
}

func TestValidate_WidgetTabs_TabRequiresType(t *testing.T) {
	// Tabs inherit nothing, so each needs its own type.
	w := tabbedChartWidget()
	w.Tabs[1].Type = ""
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, `tab 2 ("Orders"): type is required`)
}

func TestValidate_WidgetTabs_NoInheritance(t *testing.T) {
	// A chart set on the container is rejected, not passed down to tabs.
	w := tabbedChartWidget()
	w.Chart = "line"
	w.Tabs[1].Chart = ""
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, `"chart" is not allowed on a tabs widget`)
}

func TestValidate_WidgetTabs_ContainerHasDataSource(t *testing.T) {
	w := tabbedChartWidget()
	w.SQL = "SELECT 1"
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, `"sql" is not allowed on a tabs widget`)
}

func TestValidate_WidgetTabs_RequiresTypeTabs(t *testing.T) {
	w := tabbedChartWidget()
	w.Type = WidgetTypeChart
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, "a widget with tabs must be type: tabs")
}

func TestValidate_WidgetTabs_TabMissingName(t *testing.T) {
	for _, name := range []string{"", " \t "} {
		w := tabbedChartWidget()
		w.Tabs[0].Name = name
		err := Validate(dashboardWith(w))
		assertErr(t, err)
		assertValidationContains(t, err, "tab 1: name is required")
	}
}

func TestValidate_WidgetTabs_NestedRejected(t *testing.T) {
	w := tabbedChartWidget()
	w.Tabs[0].Tabs = []Widget{{Name: "inner"}}
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, "tabs cannot be nested")
}

func TestValidate_WidgetTabs_DuplicateName(t *testing.T) {
	w := tabbedChartWidget()
	w.Tabs[1].Name = w.Tabs[0].Name
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, "duplicate tab name")
}

func TestValidate_WidgetTabs_MixedTypesAllowed(t *testing.T) {
	w := tabbedChartWidget()
	w.Tabs[1].Type = WidgetTypeTable
	w.Tabs[1].Chart = ""
	assertNoErr(t, Validate(dashboardWith(w)))
}

func TestValidate_WidgetTabs_NameOptional(t *testing.T) {
	// The tab bar labels a tabs widget, so its own name may be omitted.
	w := tabbedChartWidget()
	w.Name = ""
	assertNoErr(t, Validate(dashboardWith(w)))
}

func TestValidate_TypeTabs_RequiresTabsList(t *testing.T) {
	w := Widget{Name: "Container", Type: WidgetTypeTabs}
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, "tabs widget requires a tabs list")
}

func TestValidate_MissingName(t *testing.T) {
	d := &Dashboard{
		Rows: []Row{
			{Widgets: []Widget{{Name: "w", Type: WidgetTypeText, Content: "hi"}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "name is required")
}

func TestValidate_MissingRows(t *testing.T) {
	d := &Dashboard{Name: "test"}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "at least one row is required")
}

func TestValidate_EmptyRow(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "at least one widget is required")
}

func TestValidate_WidgetMissingName(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{Type: WidgetTypeText, Content: "hi"}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "name is required")
}

func TestValidate_WidgetMissingType(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{Name: "w"}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "type is required")
}

func TestValidate_ColumnSumAbove12Wraps(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{
				{Name: "a", Type: WidgetTypeText, Content: "hi", Col: 8},
				{Name: "b", Type: WidgetTypeText, Content: "hi", Col: 6},
			}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_FilterCol(t *testing.T) {
	rows := []Row{{Widgets: []Widget{{Name: "w", Type: WidgetTypeText, Content: "x"}}}}
	for _, col := range []int{0, 13} {
		d := &Dashboard{Name: "test", Rows: rows, Filters: []Filter{{Name: "region", Type: "text", Col: &col}}}
		err := Validate(d)
		assertErr(t, err)
		assertValidationContains(t, err, "col must be an integer from 1 to 12")
	}
	for _, col := range []int{1, 12} {
		d := &Dashboard{Name: "test", Rows: rows, Filters: []Filter{{Name: "region", Type: "text", Col: &col}}}
		assertNoErr(t, Validate(d))
	}
	assertNoErr(t, Validate(&Dashboard{Name: "test", Rows: rows, Filters: []Filter{{Name: "region", Type: "text"}}}))
}

func TestValidate_TextWidgetMissingContent(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{Name: "w", Type: WidgetTypeText}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "content is required")
}

func TestValidate_ChartWidgetMissingChartType(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{Name: "w", Type: WidgetTypeChart, SQL: "SELECT 1"}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "chart type is required")
}

func TestValidate_VegaLiteChart(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "Layered", Type: WidgetTypeChart, Chart: "vega-lite", SQL: "SELECT 1 AS value",
			Spec: map[string]any{
				"data": map[string]any{"name": "dac"},
				"layer": []any{
					map[string]any{"mark": "line"},
					map[string]any{"mark": "point"},
				},
			},
		}}}},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_VegaLiteChartRequiresSpec(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "Layered", Type: WidgetTypeChart, Chart: "vega-lite", SQL: "SELECT 1 AS value",
		}}}},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "spec is required for vega-lite charts")
}

func TestValidate_VegaLiteChartRejectsRemoteData(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "Remote", Type: WidgetTypeChart, Chart: "vega-lite", SQL: "SELECT 1 AS value",
			Spec: map[string]any{
				"mark": "line",
				"data": map[string]any{"url": "https://example.com/data.json"},
			},
		}}}},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "spec.data must be { name: dac }")
	assertValidationContains(t, err, "data.url is not allowed")
}

func TestValidate_VegaLiteSpecOnlyOnVegaLiteCharts(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "Line", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1 AS x, 2 AS y",
			X: &AxisEncoding{Field: "x"}, Y: &AxisEncoding{Field: "y"},
			Spec: map[string]any{"mark": "line"},
		}}}},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "spec is only valid on vega-lite charts")
}

func TestValidate_StackedRequiresColor(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "bar", SQL: "SELECT 1",
				X: &AxisEncoding{Field: "month"}, Y: &AxisEncoding{Field: "revenue"},
				Stacked: true,
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "stacked requires color")
}

func TestValidate_StackedOnlyOnBarCharts(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "area", SQL: "SELECT 1",
				X: &AxisEncoding{Field: "month"}, Y: &AxisEncoding{Field: "revenue"},
				Stacked: true, Color: &ColorEncoding{Field: "region"},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "stacked is only valid on bar charts")
}

func TestValidate_StackedBarWithColor(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "bar", SQL: "SELECT 1",
				X: &AxisEncoding{Field: "month"}, Y: &AxisEncoding{Field: "revenue"},
				Stacked: true, Color: &ColorEncoding{Field: "region"},
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_ShowValuesOnlyOnHeatmap(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "bar", SQL: "SELECT 1",
				X: &AxisEncoding{Field: "month"}, Y: &AxisEncoding{Field: "revenue"},
				ShowValues: true,
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "showValues is only valid on heatmap charts")
}

func TestValidate_ShowValuesOnHeatmap(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "heatmap", SQL: "SELECT 1",
				X: &AxisEncoding{Field: "day"}, Y: &AxisEncoding{Field: "region"},
				Value: &ValueEncoding{Field: "orders"}, ShowValues: true,
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_ColorScale(t *testing.T) {
	heatmap := func(cs *ColorScale, chart string) *Dashboard {
		return &Dashboard{
			Name: "test",
			Rows: []Row{
				{Widgets: []Widget{{
					Name: "w", Type: WidgetTypeChart, Chart: chart, SQL: "SELECT 1",
					X: &AxisEncoding{Field: "day"}, Y: &AxisEncoding{Field: "region"},
					Value: &ValueEncoding{Field: "orders"}, ColorScale: cs,
				}}},
			},
		}
	}

	cases := []struct {
		name  string
		chart string
		scale *ColorScale
		want  string // "" means valid
	}{
		{"auto min/max", "heatmap", &ColorScale{BackgroundColor: []string{"red", "white", "green"}}, ""},
		{"pinned anchors", "heatmap", &ColorScale{BackgroundColor: []string{"red", "white", "green"}, Range: []float64{-500, 0, 500}, Unit: "absolute"}, ""},
		{"percentile", "heatmap", &ColorScale{BackgroundColor: []string{"white", "indigo"}, Range: []float64{10, 90}, Unit: "percentile"}, ""},
		{"one color", "heatmap", &ColorScale{BackgroundColor: []string{"red"}}, "at least 2 colors"},
		{"anchor count mismatch", "heatmap", &ColorScale{BackgroundColor: []string{"red", "green"}, Range: []float64{0, 1, 2}}, "one anchor per color"},
		{"bad unit", "heatmap", &ColorScale{BackgroundColor: []string{"red", "green"}, Unit: "quantile"}, "must be absolute, percent or percentile"},
		{"wrong chart", "bar", &ColorScale{BackgroundColor: []string{"red", "green"}}, "only valid on heatmap charts"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(heatmap(tc.scale, tc.chart))
			if tc.want == "" {
				assertNoErr(t, err)
				return
			}
			assertErr(t, err)
			assertValidationContains(t, err, tc.want)
		})
	}
}

func TestValidate_DualAxisValid(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "combo", SQL: "SELECT 1",
				Lines: []string{"conversion_rate"},
				X:     &AxisEncoding{Field: "month"},
				Y:     &AxisEncoding{Field: []string{"revenue"}},
				Y2:    &AxisEncoding{Field: []string{"conversion_rate"}, Format: ".1%"},
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_DualAxisUnsupportedChart(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "pie", SQL: "SELECT 1",
				Label: "region", Value: &ValueEncoding{Field: "revenue"},
				Y2: &AxisEncoding{Field: []string{"conversion_rate"}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "y2 is only supported on line, area, bar, and combo charts")
}

func TestValidate_DualAxisColumnOverlap(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1",
				X:  &AxisEncoding{Field: "month"},
				Y:  &AxisEncoding{Field: []string{"revenue", "orders"}},
				Y2: &AxisEncoding{Field: []string{"orders"}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "also appears on the left y axis")
}

func TestValidate_DualAxisRequiresField(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1",
				X:  &AxisEncoding{Field: "month"},
				Y:  &AxisEncoding{Field: []string{"revenue"}},
				Y2: &AxisEncoding{Title: "Orders"}, // no field
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "y2.field is required")
}

func TestValidate_DualAxisTypeMustBeNumber(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1",
				X:  &AxisEncoding{Field: "month"},
				Y:  &AxisEncoding{Field: []string{"revenue"}},
				Y2: &AxisEncoding{Field: []string{"orders"}, Type: "category"},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "y2.type must be number")
}

func TestValidate_DualAxisRejectsHorizontalBar(t *testing.T) {
	horizontal := true
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "bar", SQL: "SELECT 1",
				X:          &AxisEncoding{Field: "month"},
				Y:          &AxisEncoding{Field: []string{"revenue"}},
				Y2:         &AxisEncoding{Field: []string{"orders"}},
				Horizontal: &horizontal,
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "y2 cannot be combined with horizontal bars")
}

func TestValidate_DualAxisRejectsColor(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1",
				X:     &AxisEncoding{Field: "month"},
				Y:     &AxisEncoding{Field: []string{"revenue"}},
				Y2:    &AxisEncoding{Field: []string{"orders"}},
				Color: &ColorEncoding{Field: "region"},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "y2 cannot be combined with color")
}

func TestValidate_PivotValid(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, product, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:    []PivotField{{Field: "region", Order: "asc", ShowTotals: true}},
					Columns: []PivotField{{Field: "product"}},
					Values:  []PivotValue{{Field: "sales", Summarize: "sum", Label: "Total Sales", Format: []FormatLayer{{BackgroundColor: []interface{}{"#FECACA", "#BBF7D0"}, Range: []float64{0, 100}, Unit: "absolute", ScaleBy: "row"}}}},
				},
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_PivotFormatValidated(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:   []PivotField{{Field: "region"}},
					Values: []PivotValue{{Field: "sales", Format: []FormatLayer{{If: "bogus_op", Value: 1}}}},
				},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot.values[0].format[0].if: unknown operator")
}

func TestValidate_PivotScaleBy(t *testing.T) {
	pivotWith := func(l FormatLayer) *Dashboard {
		return &Dashboard{
			Name: "test",
			Rows: []Row{{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:   []PivotField{{Field: "region"}},
					Values: []PivotValue{{Field: "sales", Format: []FormatLayer{l}}},
				},
			}}}},
		}
	}
	// row/column on a gradient is fine.
	assertNoErr(t, Validate(pivotWith(FormatLayer{BackgroundColor: []interface{}{"red", "green"}, ScaleBy: "column"})))
	// An unknown value is rejected.
	assertValidationContains(t, Validate(pivotWith(FormatLayer{BackgroundColor: []interface{}{"red", "green"}, ScaleBy: "diagonal"})), "scaleBy: unknown value")
	// scaleBy on a flat (non-gradient) fill is rejected.
	assertValidationContains(t, Validate(pivotWith(FormatLayer{BackgroundColor: "green", ScaleBy: "row"})), "scaleBy: requires a gradient")
	// scaleBy on an ordinary table column is rejected — it's pivot-only.
	tbl := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT sales FROM orders",
		Columns: []TableColumn{{Name: "sales", Format: []FormatLayer{{BackgroundColor: []interface{}{"red", "green"}, ScaleBy: "row"}}}},
	}}}}}
	assertValidationContains(t, Validate(tbl), "scaleBy: only valid on pivot value formats")
}

func TestValidate_TableColumnBorder(t *testing.T) {
	tbl := func(border string) *Dashboard {
		return &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
			Name: "w", Type: WidgetTypeTable, SQL: "SELECT sales FROM orders",
			Columns: []TableColumn{{Name: "sales", Border: border}},
		}}}}}
	}
	for _, v := range []string{"left", "right", "both"} {
		assertNoErr(t, Validate(tbl(v)))
	}
	assertValidationContains(t, Validate(tbl("top")), "border: must be left, right, or both")

	// border is table-only — rejected on pivot_table widgets.
	pivot := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
		Pivot:   &PivotConfig{Rows: []PivotField{{Field: "region"}}, Values: []PivotValue{{Field: "sales"}}},
		Columns: []TableColumn{{Name: "sales", Border: "left"}},
	}}}}}
	assertValidationContains(t, Validate(pivot), "border: not supported on pivot tables")
}

func TestValidate_TableColumnFrozen(t *testing.T) {
	// frozen is accepted on plain tables.
	tbl := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT sales FROM orders",
		Columns: []TableColumn{{Name: "sales", Frozen: boolPtr(true)}},
	}}}}}
	assertNoErr(t, Validate(tbl))

	// frozen is table-only — rejected on pivot_table widgets.
	pivot := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
		Pivot:   &PivotConfig{Rows: []PivotField{{Field: "region"}}, Values: []PivotValue{{Field: "sales"}}},
		Columns: []TableColumn{{Name: "sales", Frozen: boolPtr(true)}},
	}}}}}
	assertValidationContains(t, Validate(pivot), "frozen: not supported on pivot tables")
}

func TestValidate_ImageWidget(t *testing.T) {
	// Data-driven: a query source plus src naming the image URL column.
	ok := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeImage, SQL: "SELECT photo, address FROM listings", Src: "photo", Title: "address", Fit: "cover",
	}}}}}
	assertNoErr(t, Validate(ok))

	// src (the image URL column) is required.
	noSrc := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeImage, SQL: "SELECT photo FROM listings",
	}}}}}
	assertValidationContains(t, Validate(noSrc), "src (image URL column) is required for image widgets")

	// No query source → error (data-driven, like a table).
	noSource := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeImage, Src: "photo",
	}}}}}
	if Validate(noSource) == nil {
		t.Fatal("expected an error for an image widget without a query source")
	}

	// fit must be contain or cover.
	badFit := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeImage, SQL: "SELECT photo FROM listings", Src: "photo", Fit: "stretch",
	}}}}}
	assertValidationContains(t, Validate(badFit), "fit must be contain or cover")
}

func TestValidate_TableColumnType(t *testing.T) {
	// image and sparkline types are accepted on plain tables.
	tbl := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT photo, trend FROM listings",
		Columns: []TableColumn{
			{Name: "photo", Type: "image"},
			{
				Name: "trend", Type: "sparkline",
				X: &AxisEncoding{Field: "date", Type: "date", Format: "%b %d"},
				Y: &AxisEncoding{Field: "revenue", Type: "number", Format: "$,.0f", BeginAtZero: boolPtr(true)},
			},
		},
	}}}}}
	assertNoErr(t, Validate(tbl))

	missingEncodings := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT trend FROM listings",
		Columns: []TableColumn{{Name: "trend", Type: "sparkline"}},
	}}}}}
	assertValidationContains(t, Validate(missingEncodings), "x: is required when type is sparkline")
	assertValidationContains(t, Validate(missingEncodings), "y: is required when type is sparkline")

	badEncoding := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT trend FROM listings",
		Columns: []TableColumn{{Name: "trend", Type: "sparkline", Y: &AxisEncoding{Field: "revenue", Type: "date"}}},
	}}}}}
	assertValidationContains(t, Validate(badEncoding), "y.type: must be number")

	sparkX := &AxisEncoding{Field: "date"}
	sparkY := &AxisEncoding{Field: "revenue"}
	formatOnSparkline := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT trend FROM listings",
		Columns: []TableColumn{{Name: "trend", Type: "sparkline", X: sparkX, Y: sparkY, Format: []FormatLayer{{If: "less_than", Value: 1, BackgroundColor: "red"}}}},
	}}}}}
	assertValidationContains(t, Validate(formatOnSparkline), "format and like are not supported on sparkline columns")

	likeSparkline := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT trend, total FROM listings",
		Columns: []TableColumn{{Name: "trend", Type: "sparkline", X: sparkX, Y: sparkY}, {Name: "total", Like: "trend"}},
	}}}}}
	assertValidationContains(t, Validate(likeSparkline), `like: cannot reference sparkline column "trend"`)

	compareSparkline := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT trend, total FROM listings",
		Columns: []TableColumn{
			{Name: "trend", Type: "sparkline", X: sparkX, Y: sparkY},
			{Name: "total", Format: []FormatLayer{{If: "greater_than", Value: map[string]any{"column": "trend"}, BackgroundColor: "red"}}},
		},
	}}}}}
	assertValidationContains(t, Validate(compareSparkline), `value: cannot compare against sparkline column "trend"`)

	encodingOnText := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT status FROM listings",
		Columns: []TableColumn{{Name: "status", Type: "text", X: &AxisEncoding{Field: "date"}}},
	}}}}}
	assertValidationContains(t, Validate(encodingOnText), "x/y: only supported when type is sparkline")

	// an unknown type is rejected.
	bad := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypeTable, SQL: "SELECT photo FROM listings",
		Columns: []TableColumn{{Name: "photo", Type: "video"}},
	}}}}}
	assertValidationContains(t, Validate(bad), "type: must be text, image, or sparkline")

	// type: image is table-only — rejected on pivot_table widgets.
	pivot := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, photo FROM listings",
		Pivot:   &PivotConfig{Rows: []PivotField{{Field: "region"}}, Values: []PivotValue{{Field: "photo"}}},
		Columns: []TableColumn{{Name: "photo", Type: "image"}},
	}}}}}
	assertValidationContains(t, Validate(pivot), "type: image not supported on pivot tables")

	pivot.Rows[0].Widgets[0].Columns = []TableColumn{{Name: "photo", Type: "sparkline"}}
	assertValidationContains(t, Validate(pivot), "type: sparkline not supported on pivot tables")

	// type: text is the default rendering and stays valid on pivot tables.
	pivotText := &Dashboard{Name: "test", Rows: []Row{{Widgets: []Widget{{
		Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
		Pivot:   &PivotConfig{Rows: []PivotField{{Field: "region"}}, Values: []PivotValue{{Field: "sales"}}},
		Columns: []TableColumn{{Name: "sales", Type: "text"}},
	}}}}}
	assertNoErr(t, Validate(pivotText))
}

func TestValidate_FilterTab(t *testing.T) {
	// A filter's tab must match a tab used by some row.
	base := func(filterTab string) *Dashboard {
		return &Dashboard{
			Name: "test",
			Rows: []Row{{Tab: "Overview", Widgets: []Widget{{
				Name: "w", Type: WidgetTypeTable, SQL: "SELECT 1",
			}}}},
			Filters: []Filter{{Name: "region", Type: "text", Tab: filterTab}},
		}
	}
	// Matches an existing row tab — ok.
	assertNoErr(t, Validate(base("Overview")))
	// No tab (global) — ok.
	assertNoErr(t, Validate(base("")))
	// References a tab no row uses — rejected.
	assertValidationContains(t, Validate(base("Breakdown")), `tab "Breakdown" does not match any row tab`)
	// A dashboard with no tabbed rows can't have a tab-scoped filter.
	untabbed := base("Overview")
	untabbed.Rows[0].Tab = ""
	assertValidationContains(t, Validate(untabbed), `tab "Overview" does not match any row tab`)
}

func TestValidate_PivotOnlyOnTables(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypeChart, Chart: "line", SQL: "SELECT 1",
				X:     &AxisEncoding{Field: "month"},
				Y:     &AxisEncoding{Field: []string{"revenue"}},
				Pivot: &PivotConfig{Values: []PivotValue{{Field: "revenue"}}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot is only valid on pivot_table widgets")
}

func TestValidate_PivotRequiresValues(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region FROM orders",
				Pivot: &PivotConfig{Rows: []PivotField{{Field: "region"}}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot.values must list at least one value")
}

func TestValidate_PivotFieldOnBothAxes(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:    []PivotField{{Field: "region"}},
					Columns: []PivotField{{Field: "region"}},
					Values:  []PivotValue{{Field: "sales"}},
				},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "can't be in both rows and columns")
}

func TestValidate_PivotDuplicateFieldInAxis(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:   []PivotField{{Field: "region"}, {Field: "region"}},
					Values: []PivotValue{{Field: "sales"}},
				},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "is listed more than once")
}

func TestValidate_PivotRequiresPivotType(t *testing.T) {
	// A pivot config on a plain table is rejected — it must be a pivot_table.
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "w", Type: WidgetTypeTable, SQL: "SELECT region, sales FROM orders",
			Pivot: &PivotConfig{Values: []PivotValue{{Field: "sales"}}},
		}}}},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot is only valid on pivot_table widgets")
}

func TestValidate_PivotTableNeedsPivot(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{{Widgets: []Widget{{
			Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region FROM orders",
		}}}},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot_table widgets need a pivot")
}

func TestValidate_PivotInvalidSummarize(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT sales FROM orders",
				Pivot: &PivotConfig{Values: []PivotValue{{Field: "sales", Summarize: "total"}}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "summarize \"total\" is invalid")
}

func TestValidate_PivotInvalidOrder(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "w", Type: WidgetTypePivotTable, SQL: "SELECT region, sales FROM orders",
				Pivot: &PivotConfig{
					Rows:   []PivotField{{Field: "region", Order: "ascending"}},
					Values: []PivotValue{{Field: "sales"}},
				},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "pivot.rows[0].order must be asc or desc")
}

func TestValidate_FilterTypes(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Filters: []Filter{
			{Name: "region", Type: "select"},
			{Name: "date_range", Type: "date-range"},
			{Name: "as_of_date", Type: "date"},
			{Name: "min_revenue", Type: "number"},
			{Name: "search", Type: "text"},
		},
		Rows: []Row{
			{Widgets: []Widget{{Name: "w", Type: WidgetTypeText, Content: "hi"}}},
		},
	}
	assertNoErr(t, Validate(d))

	d.Filters = append(d.Filters, Filter{Name: "bad", Type: "boolean"})
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, `unknown filter type "boolean"`)
}

func TestValidate_ProjectSemanticDashboard(t *testing.T) {
	d, err := LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	assertNoErr(t, err)

	err = Validate(d)
	assertNoErr(t, err)
}

func TestValidate_ProjectSemanticDashboardMissingModel(t *testing.T) {
	d, err := LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	assertNoErr(t, err)

	d.Model = "missing_model"
	err = Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "semantic model \"missing_model\" not found")
}

func TestValidate_InvalidExternalSemanticModelOnlyFailsReferencedDashboard(t *testing.T) {
	projectDir := t.TempDir()

	dashboardsDir := filepath.Join(projectDir, "dashboards")
	semanticDir := filepath.Join(projectDir, "semantic")
	assertNoErr(t, os.MkdirAll(dashboardsDir, 0o755))
	assertNoErr(t, os.MkdirAll(semanticDir, 0o755))

	regularDashboard := `schema: https://getbruin.com/schemas/dac/dashboard/v1
name: Regular Dashboard
rows:
  - widgets:
      - name: Notes
        type: text
        content: Hello
`
	semanticDashboard := `schema: https://getbruin.com/schemas/dac/dashboard/v1
name: Semantic Dashboard
model: broken_sales
rows:
  - widgets:
      - name: Revenue
        type: metric
        metric: revenue
`
	invalidModel := `schema: v1
name: broken_sales
source:
  table: sales
dimensions:
  - name: revenue
    type: string
metrics:
  - name: revenue
    expression: sum(amount)
`

	assertNoErr(t, os.WriteFile(filepath.Join(dashboardsDir, "regular.yml"), []byte(regularDashboard), 0o644))
	assertNoErr(t, os.WriteFile(filepath.Join(dashboardsDir, "semantic.yml"), []byte(semanticDashboard), 0o644))
	assertNoErr(t, os.WriteFile(filepath.Join(semanticDir, "broken-sales.yml"), []byte(invalidModel), 0o644))

	dashboards, err := LoadDir(projectDir)
	assertNoErr(t, err)

	regular := FindByName(dashboards, "Regular Dashboard")
	if regular == nil {
		t.Fatal("expected regular dashboard to load")
	}
	assertNoErr(t, Validate(regular))

	semanticDash := FindByName(dashboards, "Semantic Dashboard")
	if semanticDash == nil {
		t.Fatal("expected semantic dashboard to load")
	}

	err = Validate(semanticDash)
	assertErr(t, err)
	assertValidationContains(t, err, `semantic model "broken_sales" is invalid`)
}

// ---------------------------------------------------------------------------
// Inline data widgets
// ---------------------------------------------------------------------------

func TestValidate_InlineDataTableNoQuery(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Recent", Type: WidgetTypeTable, Col: 12,
				Data: &WidgetData{
					Columns: []string{"id", "amount"},
					Rows:    [][]any{{1, 10.5}, {2, 20}},
				},
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_InlineDataChart(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Revenue", Type: WidgetTypeChart, Chart: "bar", Col: 6,
				Data: &WidgetData{
					Columns: []string{"quarter", "revenue"},
					Rows:    [][]any{{"Q1", 100}, {"Q2", 200}},
				},
				X: newAxisField("quarter"),
				Y: newAxisFields([]string{"revenue"}),
			}}},
		},
	}
	assertNoErr(t, Validate(d))
}

func TestValidate_InlineDataRowArityMismatch(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Recent", Type: WidgetTypeTable, Col: 12,
				Data: &WidgetData{
					Columns: []string{"id", "amount"},
					Rows:    [][]any{{1}},
				},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "expected 2 to match columns")
}

func TestValidate_InlineDataConflictsWithSQL(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Recent", Type: WidgetTypeTable, Col: 12,
				SQL:  "SELECT 1",
				Data: &WidgetData{Columns: []string{"id"}, Rows: [][]any{{1}}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "data cannot be combined with sql")
}

func TestValidate_InlineDataInvalidOnText(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Notes", Type: WidgetTypeText, Content: "hi",
				Data: &WidgetData{Columns: []string{"id"}, Rows: [][]any{{1}}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "data is only valid on metric, chart, table, pivot_table, or image widgets")
}

func TestValidate_InlineDataEmptyColumns(t *testing.T) {
	d := &Dashboard{
		Name: "test",
		Rows: []Row{
			{Widgets: []Widget{{
				Name: "Recent", Type: WidgetTypeTable, Col: 12,
				Data: &WidgetData{Columns: []string{}, Rows: [][]any{}},
			}}},
		},
	}
	err := Validate(d)
	assertErr(t, err)
	assertValidationContains(t, err, "data.columns is required and must be non-empty")
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func assertValidationContains(t *testing.T, err error, substr string) {
	t.Helper()
	var ve *ValidationError
	if errors.As(err, &ve) {
		for _, e := range ve.Errors {
			if strings.Contains(e, substr) {
				return
			}
		}
		t.Errorf("expected validation error containing %q, got errors: %v", substr, ve.Errors)
		return
	}
	if strings.Contains(err.Error(), substr) {
		return
	}
	t.Errorf("expected error containing %q, got: %v", substr, err)
}

func TestValidate_WidgetTabs_TabNotesUseTabModel(t *testing.T) {
	// A tab's notes resolve against the tab's own semantic model, not the
	// dashboard default.
	d := dashboardWith(Widget{
		Type: WidgetTypeTabs,
		Tabs: []Widget{{Name: "Orders", Type: WidgetTypeText, Content: "x", Model: "orders", Notes: []string{"launch"}}},
	})
	d.Model = "sales"
	d.SetProjectContext("", map[string]*sem.Model{
		"sales":  {Name: "sales"},
		"orders": {Name: "orders", Source: sem.Source{Table: "orders"}, Notes: []sem.Note{{ID: "launch", Dimensions: []sem.NoteDimension{}}}},
	}, nil)
	assertNoErr(t, Validate(d))

	d.Rows[0].Widgets[0].Tabs[0].Notes = []string{"ghost"}
	assertValidationContains(t, Validate(d), `tab 1 ("Orders"): note "ghost" not found`)
}

func TestValidate_WidgetTabs_ContainerNotesRejected(t *testing.T) {
	w := tabbedChartWidget()
	w.Notes = []string{"n"}
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, `"notes" is not allowed on a tabs widget`)
}

func TestValidate_WidgetHeightType(t *testing.T) {
	w := tabbedChartWidget()
	w.Height = 480
	assertNoErr(t, Validate(dashboardWith(w)))
	// TSX `height={expanded && 480}` evaluates to false.
	w.Height = false
	err := Validate(dashboardWith(w))
	assertErr(t, err)
	assertValidationContains(t, err, "height must be a number of pixels or a CSS length")
}

func TestFilterOptionDefinitions(t *testing.T) {
	model := []byte(`name: sales
source: {table: sales}
dimensions:
  - {name: region, type: string}
metrics:
  - {name: revenue, expression: "sum(amount)"}
`)
	for _, tc := range []struct {
		name, options string
		valid         bool
	}{
		{"query metric", `query: SELECT region, sum(amount) AS total FROM sales GROUP BY region
      metric: {field: total, format: "$,.0f"}`, true},
		{"query structured format", `query: SELECT region, sum(amount) AS total FROM sales GROUP BY region
      metric: {field: total, format: {type: currency, currency: TRY, decimals: 0}}`, true},
		{"model metric", `dimension: region
      metric: revenue`, true},
		{"dimension only", `dimension: region`, true},
		{"filter model override is unsupported", `model: sales
      dimension: region
      metric: revenue`, false},
		{"missing model metric", `dimension: region
      metric: missing`, false},
		{"missing dimension", `dimension: missing
      metric: revenue`, false},
		{"query metric name", `query: SELECT region FROM sales
      metric: revenue`, false},
		{"model result encoding", `dimension: region
      metric: {field: revenue}`, true},
		{"model format override", `dimension: region
      metric: {field: revenue, format: "$,.0f"}`, true},
		{"model structured format override", `dimension: region
      metric: {field: revenue, format: {type: currency, currency: TRY, decimals: 0}}`, true},
		{"invalid currency", `dimension: region
      metric: {field: revenue, format: {currency: INVALID}}`, false},
		{"invalid precision", `dimension: region
      metric: {field: revenue, format: {decimals: -1}}`, false},
		{"unknown format property", `dimension: region
      metric: {field: revenue, format: {currncy: TRY}}`, false},
		{"missing model metric field", `dimension: region
      metric: {field: missing}`, false},
		{"options predicates are unsupported", `dimension: region
      filters: []`, false},
		{"mixed sources", `dimension: region
      query: SELECT region FROM sales`, false},
		{"static metric configuration", `values: [Europe]
      metric: {field: revenue}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("name: Test\nmodel: sales\nfilters:\n  - name: region\n    type: select\n    options:\n      " + tc.options + "\nrows:\n  - widgets:\n      - {name: Help, type: text, content: example}\n")
			err := ValidateDefinition(raw, map[string][]byte{"sales": model})
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
	if err := ValidateDefinition([]byte("name: Test\nfilters:\n  - name: region\n    type: select\n    options: {dimension: region}\nrows:\n  - widgets:\n      - {name: Help, type: text, content: example}\n"), nil); err == nil {
		t.Fatal("expected missing model error")
	}
}

func TestTSXFilterMetrics(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "semantic"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "semantic", "sales.yml"), []byte("name: sales\nsource: {table: sales}\ndimensions: [{name: region, type: string}]\nmetrics: [{name: revenue, expression: 'sum(amount)'}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, options string
		valid         bool
	}{
		{"sql", `{query: "SELECT region, sum(amount) AS total FROM sales GROUP BY region", metric: {field: "total", format: "$,.0f"}}`, true},
		{"model", `{dimension: "region", metric: "revenue"}`, true},
		{"model format override", `{dimension: "region", metric: {field: "revenue", format: "$,.0f"}}`, true},
		{"sql structured format", `{query: "SELECT region, sum(amount) AS total FROM sales GROUP BY region", metric: {field: "total", format: {type: "currency", currency: "TRY", decimals: 0}}}`, true},
		{"model structured format", `{dimension: "region", metric: {field: "revenue", format: {type: "currency", currency: "TRY", decimals: 0}}}`, true},
		{"invalid format type", `{dimension: "region", metric: {field: "revenue", format: true}}`, false},
		{"invalid currency", `{dimension: "region", metric: {field: "revenue", format: {currency: "INVALID"}}}`, false},
		{"invalid precision", `{dimension: "region", metric: {field: "revenue", format: {decimals: -1}}}`, false},
		{"unknown format property", `{dimension: "region", metric: {field: "revenue", format: {currncy: "TRY"}}}`, false},
		{"bad metric shape", `{dimension: "region", metric: true}`, false},
		{"unknown metric key", `{dimension: "region", metric: {field: "revenue", fromat: "$"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(dir, "test.dashboard.tsx")
			content := `export default <Dashboard name="TSX" model="sales"><Filter name="region" type="select" options={` + tc.options + `} /><Row><Text name="Help" content="example" /></Row></Dashboard>;`
			if err := os.WriteFile(file, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			d, err := LoadTSXFile(file)
			if err == nil {
				err = Validate(d)
			}
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
			if tc.valid && strings.Contains(tc.name, "structured format") {
				_, format := ParseDisplayFormat(d.Filters[0].Options.Metric.Format, "")
				if format == nil || format.Currency != "TRY" || format.Decimals == nil || *format.Decimals != 0 {
					t.Fatalf("TSX format lost: %+v", d.Filters[0].Options.Metric)
				}
			}
		})
	}
}

func TestFilterMetricFormatRoundTrip(t *testing.T) {
	for _, source := range []string{
		`total_sales`,
		`{field: total_sales, format: "$,.0f"}`,
		`{field: total_sales, format: .2}`,
		`{field: total_sales, format: {type: currency, currency: TRY, decimals: 0}}`,
	} {
		t.Run(source, func(t *testing.T) {
			var metric FilterOptionMetric
			assertNoErr(t, yaml.Unmarshal([]byte(source), &metric))
			for _, useJSON := range []bool{false, true} {
				var data []byte
				var err error
				var got FilterOptionMetric
				if useJSON {
					data, err = json.Marshal(metric)
					assertNoErr(t, err)
					err = json.Unmarshal(data, &got)
				} else {
					data, err = yaml.Marshal(metric)
					assertNoErr(t, err)
					err = yaml.Unmarshal(data, &got)
				}
				assertNoErr(t, err)
				wantJSON, err := json.Marshal(metric)
				assertNoErr(t, err)
				gotJSON, err := json.Marshal(got)
				assertNoErr(t, err)
				if string(gotJSON) != string(wantJSON) {
					t.Fatalf("format changed: %s -> %s", wantJSON, gotJSON)
				}
			}
			if strings.Contains(source, "TRY") {
				_, format := ParseDisplayFormat(metric.Format, "")
				if format == nil || format.Currency != "TRY" || format.Decimals == nil || *format.Decimals != 0 {
					t.Fatalf("zero precision lost: %+v", metric)
				}
			} else if strings.Contains(source, "format: .2") && metric.Format != ".2" {
				t.Fatalf("unquoted d3 spec changed: %#v", metric.Format)
			}
		})
	}
}

func TestResolveWidgetSemanticJob_SQLWidgetSort(t *testing.T) {
	d, err := LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	assertNoErr(t, err)
	sort := []SemanticSort{{Name: "revenue", Direction: "desc"}}

	// Sort alone orders a SQL widget's own query, even with a dashboard model.
	_, handled, err := d.ResolveWidgetSemanticJob(&Widget{Name: "Top", Type: "table", SQL: "select 1 as revenue", Sort: sort, Limit: 5})
	assertNoErr(t, err)
	if handled {
		t.Fatal("a SQL widget with only sort should stay on the SQL path")
	}

	// Other semantic fields still make it semantic, as before.
	_, handled, err = d.ResolveWidgetSemanticJob(&Widget{Name: "Rev", Type: "table", SQL: "select 1", MetricRefs: []string{"revenue"}, Sort: sort})
	assertNoErr(t, err)
	if !handled {
		t.Fatal("a widget with metrics should stay semantic")
	}
}

func TestResolveWidgetSemanticJob_NamedQueryTopRows(t *testing.T) {
	d, err := LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	assertNoErr(t, err)

	// The table's own sort and limit replace the named query's (revenue desc, 5).
	job, handled, err := d.ResolveWidgetSemanticJob(&Widget{Name: "Top", Type: "table", QueryRef: "completed_by_country",
		Sort: []SemanticSort{{Name: "country", Direction: "asc"}}, Limit: 2})
	assertNoErr(t, err)
	if !handled || len(job.Query.Sort) != 1 || job.Query.Sort[0].Name != "country" || job.Query.Sort[0].Direction != "asc" || job.Query.Limit != 2 {
		t.Fatalf("expected the table's sort and limit, got %+v", job)
	}

	// A table without its own keeps the named query's.
	job, _, err = d.ResolveWidgetSemanticJob(&Widget{Name: "All", Type: "table", QueryRef: "completed_by_country"})
	assertNoErr(t, err)
	if len(job.Query.Sort) != 1 || job.Query.Sort[0].Name != "revenue" || job.Query.Limit != 5 {
		t.Fatalf("expected the named query's sort and limit, got %+v", job.Query)
	}
}

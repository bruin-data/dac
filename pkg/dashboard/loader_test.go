package dashboard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"gopkg.in/yaml.v3"
)

func TestLoadDefinition_SemanticContextAndEncodings(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		Metrics:    []sem.Metric{{Name: "revenue", Expression: "SUM(amount)"}},
	}
	data := []byte(`
name: Sales
model: s
models: {s: sales}
notes:
  - id: rollout
    dimensions: [{name: region, type: select}]
queries:
  totals: {dimensions: [{name: region}], metrics: [revenue]}
rows:
  - widgets:
      - {name: Revenue, type: chart, chart: bar, query: totals, notes: [rollout]}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	assertNoErr(t, Validate(d))
	if d.FilePath != "" || d.Schema == "" {
		t.Fatalf("unexpected metadata: path=%q schema=%q", d.FilePath, d.Schema)
	}
	w := d.Rows[0].Widgets[0]
	if w.XField() != "region" || strings.Join(w.YFields(), ",") != "revenue" {
		t.Fatalf("semantic encodings were not derived: %+v", w)
	}
	_, err = LoadDefinition([]byte(`{"name":"Broken"}`), nil)
	assertErr(t, err)
	withoutModels, err := LoadDefinition(data, nil)
	assertNoErr(t, err)
	assertErr(t, Validate(withoutModels))
}

func TestLoadDefinition_MatchesFileLoading(t *testing.T) {
	for _, path := range []string{"../../testdata/dashboards/sales.yml"} {
		data, err := os.ReadFile(path)
		assertNoErr(t, err)
		file, err := LoadFile(path)
		assertNoErr(t, err)
		memory, err := LoadDefinition(data, nil)
		assertNoErr(t, err)
		if fmt.Sprint(Validate(file)) != fmt.Sprint(Validate(memory)) {
			t.Fatalf("validation differs for %s", path)
		}
	}
}

func TestLoadDefinition_WidgetCrossFilter(t *testing.T) {
	definition := `name: Mappings
filters:
  - {name: region, type: select}
  - {name: channel, type: select}
rows:
  - widgets:
      - name: Results
        type: table
        sql: SELECT customer_region, sales_channel FROM sales
        crossFilter:
          - {field: customer_region, filter: region}
          - {field: sales_channel, filter: channel}
`
	d, err := LoadDefinition([]byte(definition), nil)
	assertNoErr(t, err)
	assertNoErr(t, Validate(d))
	mappings := d.Rows[0].Widgets[0].CrossFilter
	if len(mappings) != 2 || mappings[0].Field != "customer_region" || mappings[0].Filter != "region" || mappings[1].Filter != "channel" {
		t.Fatalf("lost widget mappings: %+v", mappings)
	}
	data, err := json.Marshal(d)
	assertNoErr(t, err)
	if !strings.Contains(string(data), `"crossFilter":[{"field":"customer_region","filter":"region"}`) {
		t.Fatalf("API lost widget mappings: %s", data)
	}
	for _, config := range []string{`true`, `{dimensions: [customer_region]}`, `[]`, `[{}]`, `[{field: 123, filter: region}]`, `[{field: customer_region, filter: region, extra: x}]`} {
		t.Run(config, func(t *testing.T) {
			invalid := strings.Replace(definition, "crossFilter:\n          - {field: customer_region, filter: region}\n          - {field: sales_channel, filter: channel}", "crossFilter: "+config, 1)
			_, err := LoadDefinition([]byte(invalid), nil)
			assertErr(t, err)
		})
	}
	legacy := strings.Replace(definition, "- {name: region, type: select}", "- {name: region, type: select, crossFilter: {dimensions: [customer_region]}}", 1)
	_, err = LoadDefinition([]byte(legacy), nil)
	assertErr(t, err)
}

func TestLoadDir_LoadsAllDashboards(t *testing.T) {
	dashboards, err := LoadDir("../../testdata/dashboards")
	assertNoErr(t, err)

	// 6 YAML + 2 TSX = 8
	if len(dashboards) != 8 {
		t.Fatalf("expected 8 dashboards, got %d", len(dashboards))
	}
}

func TestLoadFile_SalesYAML(t *testing.T) {
	d, err := LoadFile("../../testdata/dashboards/sales.yml")
	assertNoErr(t, err)

	if d.Name != "Sales Analytics" {
		t.Errorf("expected name %q, got %q", "Sales Analytics", d.Name)
	}
	if d.Connection != "local_duckdb" {
		t.Errorf("expected connection %q, got %q", "local_duckdb", d.Connection)
	}
	if len(d.Filters) != 2 {
		t.Errorf("expected 2 filters, got %d", len(d.Filters))
	}
	if len(d.Rows) != 5 {
		t.Errorf("expected 5 rows, got %d", len(d.Rows))
	}
}

func TestLoadFile_ResolvesExternalSQLFiles(t *testing.T) {
	d, err := LoadFile("../../testdata/dashboards/sales.yml")
	assertNoErr(t, err)

	q, ok := d.Queries["revenue_by_month"]
	if !ok {
		t.Fatal("expected query 'revenue_by_month' to exist")
	}
	if q.SQL == "" {
		t.Fatal("expected revenue_by_month SQL to be resolved from file, got empty string")
	}
	if !strings.Contains(q.SQL, "DATE_TRUNC") {
		t.Errorf("expected resolved SQL to contain DATE_TRUNC, got:\n  %s", q.SQL)
	}
}

func TestLoadDir_NonexistentDirectory(t *testing.T) {
	_, err := LoadDir("../../testdata/nonexistent")
	assertErr(t, err)
}

func TestLoadFile_NonexistentFile(t *testing.T) {
	_, err := LoadFile("../../testdata/dashboards/nonexistent.yml")
	assertErr(t, err)
}

func TestLoadFile_DefaultsDashboardSchemaToV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dashboard.yml")
	assertNoErr(t, os.WriteFile(path, []byte(`name: Missing Schema
rows:
  - widgets:
      - name: Notes
        type: text
        content: Hello
`), 0o644))

	d, err := LoadFile(path)
	assertNoErr(t, err)
	if d.Schema != "https://getbruin.com/schemas/dac/dashboard/v1" {
		t.Fatalf("expected default schema v1, got %q", d.Schema)
	}
}

func TestLoadFile_KeepsFilterTab(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dashboard.yml")
	assertNoErr(t, os.WriteFile(path, []byte(`name: Tabbed
filters:
  - name: region
    type: text
    tab: Overview
rows:
  - tab: Overview
    widgets:
      - name: Notes
        type: text
        content: Hello
`), 0o644))

	d, err := LoadFile(path)
	assertNoErr(t, err)
	if len(d.Filters) != 1 || d.Filters[0].Tab != "Overview" {
		t.Fatalf("expected filter tab %q, got %+v", "Overview", d.Filters)
	}
}

func TestLoadDir_ProjectRootLoadsDashboardsAndSemanticModels(t *testing.T) {
	dashboards, err := LoadDir("../../testdata/project")
	assertNoErr(t, err)

	if len(dashboards) != 2 {
		t.Fatalf("expected 2 dashboards from project root, got %d", len(dashboards))
	}

	d := FindByName(dashboards, "Semantic Sales")
	if d == nil {
		t.Fatal("expected Semantic Sales dashboard")
	}

	model, modelName, err := d.ResolveSemanticModel("")
	assertNoErr(t, err)
	if model == nil || modelName != "sales" {
		t.Fatalf("expected default model sales, got %q", modelName)
	}
}

func TestLoadFile_ProjectSemanticDashboardAutoSetsXY(t *testing.T) {
	d, err := LoadFile("../../testdata/project/dashboards/semantic-sales.yml")
	assertNoErr(t, err)

	trend := d.Rows[1].Widgets[0]
	if trend.XField() != "order_date" {
		t.Fatalf("expected semantic chart x to default to dimension name, got %q", trend.XField())
	}
	if ys := trend.YFields(); len(ys) != 1 || ys[0] != "revenue" {
		t.Fatalf("expected semantic chart y to default to metrics, got %v", ys)
	}

	byCountry := d.Rows[1].Widgets[1]
	if byCountry.XField() != "country" {
		t.Fatalf("expected named semantic query x to default to dimension name, got %q", byCountry.XField())
	}
	if ys := byCountry.YFields(); len(ys) != 1 || ys[0] != "revenue" {
		t.Fatalf("expected named semantic query y to default to metrics, got %v", ys)
	}
}

func TestLoadDir_InvalidSemanticModelsDoNotBlockRegularDashboards(t *testing.T) {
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
	assertNoErr(t, os.WriteFile(filepath.Join(dashboardsDir, "regular.yml"), []byte(regularDashboard), 0o644))

	invalidModel := `schema: v1
name: broken_sales
source:
  table: sales
dimensions:
  - name: region
    type: string
metrics:
  - name: region
    expression: count(*)
`
	assertNoErr(t, os.WriteFile(filepath.Join(semanticDir, "broken-sales.yml"), []byte(invalidModel), 0o644))

	dashboards, err := LoadDir(projectDir)
	assertNoErr(t, err)

	if len(dashboards) != 1 {
		t.Fatalf("expected 1 dashboard, got %d", len(dashboards))
	}

	if dashboards[0].Name != "Regular Dashboard" {
		t.Fatalf("expected regular dashboard to load, got %q", dashboards[0].Name)
	}
}

func TestLoadDefinition_InheritedModelFormats(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		Metrics: []sem.Metric{
			{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "TRY"}},
			{Name: "refunds", Expression: "SUM(refund)", Format: &sem.Format{Type: "currency", Currency: "lira"}},
			{Name: "fees", Expression: "SUM(fee)", Format: &sem.Format{Type: "currency", Currency: "try"}},
		},
	}
	data := []byte(`
name: Sales
model: sales
rows:
  - widgets:
      - {name: Revenue, type: metric, metric: revenue}
      - {name: Refunds, type: metric, metric: refunds}
      - {name: Fees, type: metric, metric: fees}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err) // An invalid model format must not block the dashboard load.
	revenue, ok := d.Rows[0].Widgets[0].Value.Format.(SemanticFormat)
	if !ok || revenue.Currency != "TRY" || revenue.Decimals != nil {
		t.Fatalf("revenue should inherit TRY with Intl default decimals, got %#v", d.Rows[0].Widgets[0].Value.Format)
	}
	if value := d.Rows[0].Widgets[1].Value; value != nil {
		t.Fatalf("invalid model format should not be inherited, got %#v", value)
	}
	if fees, ok := d.Rows[0].Widgets[2].Value.Format.(SemanticFormat); !ok || fees.Currency != "TRY" {
		t.Fatalf("lowercase model currency should be normalized, got %#v", d.Rows[0].Widgets[2].Value.Format)
	}
	// Models that loaded before formats were read must keep validating.
	assertNoErr(t, Validate(d))
}

func TestLoadDefinition_InheritedValueFollowsY(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}, {Name: "channel", Type: "string"}},
		Metrics: []sem.Metric{
			{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "TRY"}},
			{Name: "orders", Expression: "COUNT(*)"},
		},
	}
	data := []byte(`
name: Sales
model: sales
rows:
  - widgets:
      - {name: Orders, type: chart, chart: pie, dimension: region, metrics: [revenue, orders], y: {field: orders}}
      - {name: Revenue, type: chart, chart: pie, dimension: region, metrics: [revenue, orders]}
      - {name: Heat, type: chart, chart: heatmap, x: {field: region}, y: {field: channel}, dimensions: [{name: region}, {name: channel}], metrics: [revenue]}
      - {name: Dollars, type: chart, chart: pie, dimension: region, metrics: [revenue], y: {field: revenue, format: "$,.0f"}}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	if value := d.Rows[0].Widgets[0].Value; value != nil {
		t.Fatalf("an explicit y must not be overridden by the first metric, got %#v", value)
	}
	value := d.Rows[0].Widgets[1].Value
	if value == nil || value.Field != "revenue" {
		t.Fatalf("expected revenue value encoding, got %#v", value)
	}
	if format, ok := value.Format.(SemanticFormat); !ok || format.Currency != "TRY" {
		t.Fatalf("revenue should inherit TRY, got %#v", value.Format)
	}
	if heat := d.Rows[0].Widgets[2].Value; heat == nil || heat.Field != "revenue" {
		t.Fatalf("a heatmap's value should come from its metric, not its y dimension, got %#v", heat)
	}
	if dollars := d.Rows[0].Widgets[3].Value; dollars == nil || dollars.Format != "$,.0f" {
		t.Fatalf("an explicit y format must win over the model default, got %#v", dollars)
	}
}

func TestLoadDefinition_InheritedAxisFormats(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}, {Name: "channel", Type: "string"}},
		Metrics: []sem.Metric{
			{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "TRY"}},
			{Name: "margin", Expression: "AVG(margin)", Format: &sem.Format{Type: "percentage"}},
		},
	}
	data := []byte(`
name: Sales
model: sales
rows:
  - widgets:
      - name: Partial
        type: chart
        chart: line
        dimension: region
        metrics: [revenue, margin]
        y: {field: [revenue, margin], format: {fields: {margin: {type: percentage, decimals: 1}}}}
      - name: Vega
        type: chart
        chart: vega-lite
        dimensions: [{name: region}, {name: channel}]
        metrics: [revenue]
        spec: {mark: rect, encoding: {color: {field: revenue, type: quantitative}}}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	partial := d.Rows[0].Widgets[0].Y.Format
	if _, revenue := ParseDisplayFormat(partial, "revenue"); revenue == nil || revenue.Currency != "TRY" {
		t.Fatalf("a partial fields map should keep the model format for unlisted fields, got %#v", partial)
	}
	if _, margin := ParseDisplayFormat(partial, "margin"); margin == nil || margin.Decimals == nil || *margin.Decimals != 1 {
		t.Fatalf("an explicit field format must win over the model default, got %#v", partial)
	}
	vega := d.Rows[0].Widgets[1].Y
	if vega == nil {
		t.Fatal("a vega-lite chart with plural dimensions should carry model formats on y")
	}
	if _, revenue := ParseDisplayFormat(vega.Format, "revenue"); revenue == nil || revenue.Currency != "TRY" {
		t.Fatalf("vega-lite revenue should inherit TRY, got %#v", vega.Format)
	}
	assertNoErr(t, Validate(d))
}

// A metrics filter reference on y or in table columns still carries the model
// formats of the metrics it can select.
func TestLoadDefinition_MetricsFilterFormats(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		Metrics: []sem.Metric{
			{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "TRY"}},
			{Name: "margin", Expression: "AVG(margin)", Format: &sem.Format{Type: "percentage"}},
			{Name: "orders", Expression: "COUNT(*)"},
		},
	}
	data := []byte(`
name: Sales
model: sales
filters:
  - name: view
    type: metric_picker
    default: Money
    options:
      - {label: Money, metrics: [revenue, orders]}
      - {label: Margin, metrics: [margin]}
  - name: geo
    type: breakdown
    default: Region
    options:
      - {label: Region, dimensions: [region]}
rows:
  - widgets:
      - name: Chart
        type: chart
        chart: line
        dimension: region
        metrics: ["{{ filters.view }}"]
        y: {field: "{{ filters.view }}"}
      - name: Table
        type: table
        dimensions: [{name: region}]
        metrics: ["{{ filters.view }}"]
        columns: [{name: region}, {name: "{{ filters.view }}", align: right}]
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	y := d.Rows[0].Widgets[0].Y.Format
	if _, revenue := ParseDisplayFormat(y, "revenue"); revenue == nil || revenue.Currency != "TRY" {
		t.Errorf("y should carry revenue's TRY format, got %#v", y)
	}
	if _, margin := ParseDisplayFormat(y, "margin"); margin == nil || margin.Type != "percentage" {
		t.Errorf("y should carry margin's percentage format, got %#v", y)
	}
	// The reference column stays one column, which the browser expands in the
	// selected order, and carries a format per metric it can select.
	columns := d.Rows[0].Widgets[1].Columns
	if len(columns) != 2 || columns[1].Name != "{{ filters.view }}" || columns[1].Align != "right" {
		t.Fatalf("columns should stay as written, got %#v", columns)
	}
	number := columns[1].Number
	if _, revenue := ParseDisplayFormat(number, "revenue"); revenue == nil || revenue.Currency != "TRY" {
		t.Errorf("reference column should carry revenue's TRY format, got %#v", number)
	}
	if _, margin := ParseDisplayFormat(number, "margin"); margin == nil || margin.Type != "percentage" {
		t.Errorf("reference column should carry margin's percentage format, got %#v", number)
	}
	if _, orders := ParseDisplayFormat(number, "orders"); orders != nil {
		t.Errorf("orders has no model format, got %#v", orders)
	}
	// Legacy `number: currency` takes each metric's model currency, else dollars.
	legacy, err := LoadDefinition([]byte(strings.Replace(string(data), "align: right}", "align: right, number: currency}", 1)), map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	number = legacy.Rows[0].Widgets[1].Columns[1].Number
	for metric, currency := range map[string]string{"revenue": "TRY", "orders": "USD"} {
		if _, f := ParseDisplayFormat(number, metric); f == nil || f.Type != "currency" || f.Currency != currency {
			t.Errorf("%s should show as %s currency, got %#v", metric, currency, number)
		}
	}
	assertNoErr(t, Validate(d))
	// y takes a metrics filter and x a breakdown, never the other way round.
	for replacement, want := range map[string]string{
		`y: {field: "{{ filters.geo }}"}`:                                 `filter "geo" is a breakdown`,
		"x: {field: \"{{ filters.view }}\"}\n        y: {field: revenue}": `filter "view" is a metric_picker`,
	} {
		bad, err := LoadDefinition([]byte(strings.Replace(string(data), `y: {field: "{{ filters.view }}"}`, replacement, 1)), map[string]*sem.Model{"sales": model})
		assertNoErr(t, err)
		if err := Validate(bad); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %q, got %v", replacement, want, err)
		}
	}
}

func TestDisplayFormatKeepsUnquotedYAMLScalars(t *testing.T) {
	var w struct {
		Y      *AxisEncoding  `yaml:"y"`
		Value  *ValueEncoding `yaml:"value"`
		Column TableColumn    `yaml:"column"`
	}
	assertNoErr(t, yaml.Unmarshal([]byte("y: {field: revenue, format: .2}\nvalue: {field: revenue, format: 05}\ncolumn: {name: revenue, number: +.1}\n"), &w))
	if w.Y.Format != ".2" || w.Value.Format != "05" || w.Column.Number != "+.1" {
		t.Fatalf("unquoted d3 specs should stay strings, got %#v %#v %#v", w.Y.Format, w.Value.Format, w.Column.Number)
	}
}

func TestLoadDefinition_InheritedTableColumnsUseDashboardNames(t *testing.T) {
	models := map[string]*sem.Model{
		"orders": {
			Name: "orders", Source: sem.Source{Table: "orders"},
			Dimensions: []sem.Dimension{{Name: "status", Type: "string"}},
			Metrics:    []sem.Metric{{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "EUR"}}},
			Joins:      []sem.Join{{Name: "customers", Relationship: "many_to_one", ForeignKey: "customer_id"}},
		},
		"customers": {
			Name: "customers", Source: sem.Source{Table: "customers"}, PrimaryKey: "customer_id",
			Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		},
	}
	data := []byte(`
name: Orders
model: orders
rows:
  - widgets:
      - name: By region
        type: table
        dimensions: [{name: customers.region}]
        metrics: [revenue]
      - name: Uppercase
        type: table
        dimensions: [{name: status}]
        metrics: [revenue]
        columns: [{name: REVENUE}]
`)
	d, err := LoadDefinition(data, models)
	assertNoErr(t, err)
	columns := d.Rows[0].Widgets[0].Columns
	// The server renames the engine's customers_region alias back to the ref.
	if len(columns) != 2 || columns[0].Name != "customers.region" || columns[1].Name != "revenue" {
		t.Fatalf("expected dashboard column names, got %#v", columns)
	}
	if format, ok := columns[1].Number.(SemanticFormat); !ok || format.Currency != "EUR" {
		t.Fatalf("revenue should inherit EUR, got %#v", columns[1].Number)
	}
	if format, ok := d.Rows[0].Widgets[1].Columns[0].Number.(SemanticFormat); !ok || format.Currency != "EUR" {
		t.Fatalf("uppercase warehouse column should inherit EUR, got %#v", d.Rows[0].Widgets[1].Columns[0].Number)
	}
}

func TestTableColumnNormalizesEmptyNumber(t *testing.T) {
	var col TableColumn
	assertNoErr(t, yaml.Unmarshal([]byte("name: region\nnumber: \"\"\n"), &col))
	data, err := json.Marshal(col)
	assertNoErr(t, err)
	if strings.Contains(string(data), "number") {
		t.Fatalf("empty number should be omitted from JSON, got %s", data)
	}
	out, err := yaml.Marshal(col)
	assertNoErr(t, err)
	if strings.Contains(string(out), "number") {
		t.Fatalf("empty number should be omitted from YAML, got %s", out)
	}
}

func TestLoadDefinition_CurrencyShorthandNeedsModelCode(t *testing.T) {
	models := map[string]*sem.Model{
		"orders": {
			Name: "orders", Source: sem.Source{Table: "orders"},
			Dimensions: []sem.Dimension{{Name: "status", Type: "string"}},
			Metrics: []sem.Metric{
				{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Decimals: 2}},
				{Name: "profit", Expression: "SUM(profit)", Format: &sem.Format{Type: "currency", Currency: "EUR"}},
			},
		},
	}
	data := []byte(`
name: Orders
model: orders
rows:
  - widgets:
      - name: Table
        type: table
        dimensions: [{name: status}]
        metrics: [revenue, profit]
        columns: [{name: revenue, number: currency}, {name: profit, number: currency}]
`)
	d, err := LoadDefinition(data, models)
	assertNoErr(t, err)
	columns := d.Rows[0].Widgets[0].Columns
	if columns[0].Number != "currency" {
		t.Fatalf("a model without a currency code should keep the $ shorthand, got %#v", columns[0].Number)
	}
	if format, ok := columns[1].Number.(SemanticFormat); !ok || format.Currency != "EUR" || format.Type != "currency" {
		t.Fatalf("a model currency code should upgrade the shorthand, got %#v", columns[1].Number)
	}
}

func TestValidateDisplayFormatCurrencyCodes(t *testing.T) {
	for _, code := range []string{"TRY", "VES", "MRU"} {
		if err := validateDisplayFormat(map[string]any{"currency": code}); err != nil {
			t.Errorf("%s should be accepted: %v", code, err)
		}
	}
	for _, code := range []string{"try", "US$", "EURO"} {
		if err := validateDisplayFormat(map[string]any{"currency": code}); err == nil {
			t.Errorf("%s should be rejected", code)
		}
	}
}

// An inherited value must not satisfy "value is required": otherwise validation
// passes only when the model has formats.
func TestValidate_InheritedValueDoesNotSatisfyRequiredValue(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		Metrics:    []sem.Metric{{Name: "revenue", Expression: "SUM(amount)", Format: &sem.Format{Type: "currency", Currency: "TRY"}}},
	}
	data := []byte(`
name: Sales
model: sales
queries:
  total: {metrics: [revenue]}
rows:
  - widgets:
      - {name: Gauge, type: chart, chart: gauge, query: total}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	if d.Rows[0].Widgets[0].Value == nil {
		t.Fatal("the gauge should still carry the inherited format")
	}
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "value is required for gauge charts") {
		t.Fatalf("expected the authored value to be required, got %v", err)
	}
}

// An explicit y format covers the value it supplies even when no model metric has a format.
func TestLoadDefinition_ExplicitYFormatWithoutModelFormats(t *testing.T) {
	model := &sem.Model{
		Name: "sales", Source: sem.Source{Table: "sales"},
		Dimensions: []sem.Dimension{{Name: "region", Type: "string"}},
		Metrics:    []sem.Metric{{Name: "revenue", Expression: "SUM(amount)"}},
	}
	data := []byte(`
name: Sales
model: sales
rows:
  - widgets:
      - {name: Dollars, type: chart, chart: pie, dimension: region, metrics: [revenue], y: {field: revenue, format: "$,.0f"}}
      - {name: Plain, type: chart, chart: pie, dimension: region, metrics: [revenue]}
`)
	d, err := LoadDefinition(data, map[string]*sem.Model{"sales": model})
	assertNoErr(t, err)
	if value := d.Rows[0].Widgets[0].Value; value == nil || value.Format != "$,.0f" {
		t.Fatalf("the y format should cover the pie value, got %#v", value)
	}
	if value := d.Rows[0].Widgets[1].Value; value != nil {
		t.Fatalf("an unformatted widget should load unchanged, got %#v", value)
	}
	assertNoErr(t, Validate(d))
}

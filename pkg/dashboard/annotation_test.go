package dashboard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const annotatedDashboard = `name: Game
connection: warehouse
queries:
  releases:
    sql: SELECT day AS date, version AS label FROM releases
annotations:
  releases:
    query: releases
    categories:
      release: { color: "#111827", dash: solid }
  rollouts:
    sql: SELECT day, name, kind FROM rollouts
    date: day
    label: name
    category: kind
    dash: dashed
rows:
  - widgets:
      - { name: DAU, type: chart, chart: line, sql: SELECT 1, x: { field: day }, y: { field: dau } }
      - { name: Revenue, type: chart, chart: bar, sql: SELECT 1, x: { field: day }, y: { field: rev }, annotations: [rollouts] }
      - { name: Retention, type: chart, chart: area, sql: SELECT 1, x: { field: day }, y: { field: d1 }, annotations: [] }
      - { name: Countries, type: chart, chart: bar, horizontal: true, sql: SELECT 1, x: { field: country }, y: { field: dau } }
      - { name: Share, type: chart, chart: pie, sql: SELECT 1, label: country, value: { field: dau } }
      - { name: Table, type: table, sql: SELECT 1 }
`

func TestAnnotationsDefaultToEveryAnnotatedChart(t *testing.T) {
	d, err := LoadDefinition([]byte(annotatedDashboard), nil)
	assertNoErr(t, err)
	assertNoErr(t, Validate(d))

	want := map[string][]string{
		"DAU":       {"releases", "rollouts"},
		"Revenue":   {"rollouts"},
		"Retention": {},
		"Countries": nil,
		"Share":     nil,
		"Table":     nil,
	}
	for _, w := range d.Rows[0].Widgets {
		if got := w.Annotations; !slices.Equal(got, want[w.Name]) || (got == nil) != (want[w.Name] == nil) {
			t.Errorf("%s annotations = %#v, want %#v", w.Name, got, want[w.Name])
		}
	}
}

func TestAnnotationStyleAndColumns(t *testing.T) {
	d, err := LoadDefinition([]byte(annotatedDashboard), nil)
	assertNoErr(t, err)

	releases := d.Annotations["releases"]
	if got := releases.Style("release"); got != (AnnotationStyle{Color: "#111827", Dash: "solid"}) {
		t.Errorf("release style = %+v", got)
	}
	if got := releases.Style("other"); got != (AnnotationStyle{}) {
		t.Errorf("uncategorized style = %+v", got)
	}
	if date, label, category := releases.Columns(); date != "date" || label != "label" || category != "category" {
		t.Errorf("default columns = %s, %s, %s", date, label, category)
	}

	rollouts := d.Annotations["rollouts"]
	if got := rollouts.Style("exp"); got.Dash != "dashed" {
		t.Errorf("source-wide dash not applied: %+v", got)
	}
	if date, label, category := rollouts.Columns(); date != "day" || label != "name" || category != "kind" {
		t.Errorf("custom columns = %s, %s, %s", date, label, category)
	}

	sql, conn, err := releases.ResolvedQuery(d)
	assertNoErr(t, err)
	if sql != "SELECT day AS date, version AS label FROM releases" || conn != "warehouse" {
		t.Errorf("named query resolved to %q on %q", sql, conn)
	}
}

func TestValidateAnnotations(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"no source", "    query: releases\n", "", "exactly one of sql, query, or data"},
		{"two sources", "    query: releases\n", "    query: releases\n    sql: SELECT 1\n", "exactly one of sql, query, or data"},
		{"missing query", "    query: releases\n", "    query: nope\n", `query "nope" not found`},
		{"bad color", `color: "#111827"`, `color: black`, "/annotations/releases/categories/release/color"},
		{"bad dash", "    dash: dashed\n", "    dash: wavy\n", "/annotations/rollouts/dash"},
		{"unknown widget ref", "annotations: [rollouts]", "annotations: [deploys]", `annotation "deploys" is not defined`},
		{"unsupported chart", "chart: pie, sql", "chart: pie, annotations: [rollouts], sql", "annotations are only supported on"},
		{"horizontal bar", "horizontal: true, sql", "horizontal: true, annotations: [rollouts], sql", "annotations are only supported on"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := strings.Replace(annotatedDashboard, tc.from, tc.to, 1)
			if def == annotatedDashboard {
				t.Fatalf("replacement %q not found", tc.from)
			}
			d, err := LoadDefinition([]byte(def), nil)
			if err == nil {
				err = Validate(d)
			}
			assertValidationContains(t, err, tc.want)
		})
	}
}

// TSX definitions skip the schema, so the validator checks styles itself.
func TestValidateAnnotationStyles(t *testing.T) {
	d := &Dashboard{
		Name: "Game",
		Annotations: map[string]Annotation{"releases": {
			SQL:             "SELECT 1",
			AnnotationStyle: AnnotationStyle{Dash: "wavy"},
			Categories:      map[string]AnnotationStyle{"release": {Color: "black"}},
		}},
		Rows: []Row{{Widgets: []Widget{{Name: "Note", Type: WidgetTypeText, Content: "hi"}}}},
	}
	err := Validate(d)
	assertValidationContains(t, err, `annotation "releases": dash must be solid, dotted, dashed, or long-dash`)
	assertValidationContains(t, err, `annotation "releases" category "release": color must be a hex colour`)
}

func TestValidateAnnotationRejectsSemanticQuery(t *testing.T) {
	d := &Dashboard{
		Name:        "Game",
		Queries:     map[string]Query{"dau": {Metrics: []string{"dau"}}},
		Annotations: map[string]Annotation{"releases": {QueryRef: "dau"}},
		Rows:        []Row{{Widgets: []Widget{{Name: "Note", Type: WidgetTypeText, Content: "hi"}}}},
	}
	assertValidationContains(t, Validate(d), `query "dau" must be a SQL query`)
}

func TestValidateInlineAnnotationData(t *testing.T) {
	d := &Dashboard{
		Name: "Game",
		Annotations: map[string]Annotation{"releases": {Data: &WidgetData{
			Columns: []string{"date", "name"},
			Rows:    [][]any{{"2026-11-13", "0.25.0"}, {"2026-11-10"}},
		}}},
		Rows: []Row{{Widgets: []Widget{{Name: "Note", Type: WidgetTypeText, Content: "hi"}}}},
	}
	err := Validate(d)
	assertValidationContains(t, err, `data has no "label" column`)
	assertValidationContains(t, err, "data row 2 has 1 values, expected 2")
}

func TestLoadTSXFile_Annotations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game.dashboard.tsx")
	source := `export default (
      <Dashboard name="Game" connection="warehouse">
        <Annotation name="releases" sql="SELECT day AS date, version AS label, kind AS category FROM releases"
          categories={{ release: { color: "#111827", dash: "solid" }, rollout: { color: "#7C3AED", dash: "dashed" } }} />
        <Row>
          <Chart name="DAU" chart="line" sql="SELECT 1" x={{ field: "day" }} y={{ field: "dau" }} />
          <Chart name="Revenue" chart="line" sql="SELECT 1" x={{ field: "day" }} y={{ field: "rev" }} annotations={[]} />
        </Row>
      </Dashboard>
    )`
	assertNoErr(t, os.WriteFile(path, []byte(source), 0o600))
	d, err := LoadTSXFile(path)
	assertNoErr(t, err)
	assertNoErr(t, Validate(d))

	a := d.Annotations["releases"]
	if a.SQL == "" || a.Categories["rollout"] != (AnnotationStyle{Color: "#7C3AED", Dash: "dashed"}) {
		t.Fatalf("lost TSX annotation: %+v", a)
	}
	if got := d.Rows[0].Widgets[0].Annotations; !slices.Equal(got, []string{"releases"}) {
		t.Errorf("DAU annotations = %v", got)
	}
	if got := d.Rows[0].Widgets[1].Annotations; got == nil || len(got) != 0 {
		t.Errorf("opted-out chart annotations = %#v", got)
	}
}

func TestAnnotationConnectionOverridesNamedQuery(t *testing.T) {
	d := &Dashboard{
		Connection: "warehouse",
		Queries:    map[string]Query{"releases": {SQL: "SELECT 1", Connection: "analytics"}},
	}
	cases := []struct {
		a    Annotation
		want string
	}{
		{Annotation{QueryRef: "releases", Connection: "events"}, "events"},
		{Annotation{QueryRef: "releases"}, "analytics"},
		{Annotation{SQL: "SELECT 1"}, "warehouse"},
	}
	for _, tc := range cases {
		_, conn, err := tc.a.ResolvedQuery(d)
		assertNoErr(t, err)
		if conn != tc.want {
			t.Errorf("%+v ran on %q, want %q", tc.a, conn, tc.want)
		}
	}
}

func TestInlineAnnotationColumnsIgnoreCase(t *testing.T) {
	d := &Dashboard{
		Name:        "Game",
		Annotations: map[string]Annotation{"releases": {Data: &WidgetData{Columns: []string{"DATE", "Label"}, Rows: [][]any{{"2026-11-13", "0.25.0"}}}}},
		Rows:        []Row{{Widgets: []Widget{{Name: "Note", Type: WidgetTypeText, Content: "hi"}}}},
	}
	assertNoErr(t, Validate(d))
}

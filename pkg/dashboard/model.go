package dashboard

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"gopkg.in/yaml.v3"
)

// Widget type constants.
const (
	WidgetTypeMetric     = "metric"
	WidgetTypeChart      = "chart"
	WidgetTypeTable      = "table"
	WidgetTypePivotTable = "pivot_table"
	WidgetTypeText       = "text"
	WidgetTypeDivider    = "divider"
	WidgetTypeImage      = "image"
	WidgetTypeTabs       = "tabs"
)

// Dashboard represents a complete dashboard definition loaded from YAML.
type Dashboard struct {
	Schema      string            `yaml:"schema,omitempty" json:"schema,omitempty"`
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Connection  string            `yaml:"connection,omitempty" json:"connection,omitempty"`
	Model       string            `yaml:"model,omitempty" json:"model,omitempty"`
	Models      map[string]string `yaml:"models,omitempty" json:"models,omitempty"`
	Filters     []Filter          `yaml:"filters,omitempty" json:"filters,omitempty"`
	Queries     map[string]Query  `yaml:"queries,omitempty" json:"queries,omitempty"`
	Rows        []Row             `yaml:"rows" json:"rows"`
	Notes       []Note            `yaml:"notes,omitempty" json:"notes,omitempty"`
	// Annotations are named marker-line sources drawn on date-axis charts.
	Annotations map[string]Annotation `yaml:"annotations,omitempty" json:"annotations,omitempty"`

	// FilePath is the source file path, not serialized to JSON for API consumers.
	FilePath string `yaml:"-" json:"-"`

	// FileType indicates the source format: "yaml" or "tsx".
	FileType string `yaml:"-" json:"file_type,omitempty"`

	projectRoot     string                `yaml:"-" json:"-"`
	semanticModels  map[string]*sem.Model `yaml:"-" json:"-"`
	semanticInvalid map[string]error      `yaml:"-" json:"-"`
}

type Filter struct {
	Col      *int           `yaml:"col,omitempty" json:"col,omitempty"`
	Name     string         `yaml:"name" json:"name"`
	Type     string         `yaml:"type" json:"type"`
	Multiple bool           `yaml:"multiple,omitempty" json:"multiple,omitempty"`
	Tab      string         `yaml:"tab,omitempty" json:"tab,omitempty"` // scope filter to a row tab; empty = global
	Default  any            `yaml:"default,omitempty" json:"default,omitempty"`
	Options  *FilterOptions `yaml:"options,omitempty" json:"options,omitempty"`
}

// CrossFilterMapping connects a result dimension in one widget to a dashboard filter.
type CrossFilterMapping struct {
	Field  string `yaml:"field" json:"field"`
	Filter string `yaml:"filter" json:"filter"`
}

type FilterOptions struct {
	Values     []string            `yaml:"values,omitempty" json:"values,omitempty"`
	Query      string              `yaml:"query,omitempty" json:"query,omitempty"`
	Connection string              `yaml:"connection,omitempty" json:"connection,omitempty"`
	Presets    []string            `yaml:"presets,omitempty" json:"presets,omitempty"` // date-range: which presets to show
	Dimension  string              `yaml:"dimension,omitempty" json:"dimension,omitempty"`
	Metric     *FilterOptionMetric `yaml:"metric,omitempty" json:"metric,omitempty"`
	// Resolved display metadata never participates in filter values or SQL.
	MetricValues map[string]any  `yaml:"-" json:"metric_values,omitempty"`
	MetricFormat *SemanticFormat `yaml:"-" json:"metric_format,omitempty"`
	// Breakdown holds a breakdown filter's options; Values mirrors their labels.
	Breakdown []BreakdownOption `yaml:"-" json:"breakdown,omitempty"`
}

// BreakdownOption is one choice of a breakdown filter: the semantic dimensions
// a widget groups by when this label is selected.
type BreakdownOption struct {
	Label      string   `yaml:"label" json:"label"`
	Dimensions []string `yaml:"dimensions" json:"dimensions"` // "name" or "name:granularity"
}

// UnmarshalYAML reads a breakdown filter's option list as well as the usual mapping.
func (o *FilterOptions) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.SequenceNode {
		if err := node.Decode(&o.Breakdown); err != nil {
			return err
		}
		for _, option := range o.Breakdown {
			o.Values = append(o.Values, option.Label)
		}
		return nil
	}
	type plain FilterOptions
	return node.Decode((*plain)(o))
}

// FilterOptionMetric selects a SQL result column or model metric with an optional display format.
type FilterOptionMetric struct {
	Name   string `yaml:"-" json:"-"`
	Field  string `yaml:"field,omitempty" json:"field,omitempty"`
	Format any    `yaml:"format,omitempty" json:"format,omitempty"`
}

func (m *FilterOptionMetric) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		m.Name = node.Value
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("options.metric must be a model metric name or {field, format}")
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value != "field" && node.Content[i].Value != "format" {
			return fmt.Errorf("unknown options.metric field %q", node.Content[i].Value)
		}
	}
	var raw struct {
		Field  string    `yaml:"field"`
		Format yaml.Node `yaml:"format"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	format, err := decodeFormat(&raw.Format)
	if err != nil {
		return err
	}
	*m = FilterOptionMetric{Field: raw.Field, Format: format}
	return nil
}

func (m *FilterOptionMetric) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, &m.Name)
	}
	type encoding FilterOptionMetric
	return json.Unmarshal(data, (*encoding)(m))
}

func (m FilterOptionMetric) MarshalJSON() ([]byte, error) {
	if m.Name != "" {
		return json.Marshal(m.Name)
	}
	type encoding FilterOptionMetric
	return json.Marshal(encoding(m))
}

func (m FilterOptionMetric) MarshalYAML() (any, error) {
	if m.Name != "" {
		return m.Name, nil
	}
	type encoding FilterOptionMetric
	return encoding(m), nil
}

// Note is a top-level annotation matched to rows/points by its dimensions.
type Note struct {
	ID         string          `yaml:"id" json:"id"`
	Dimensions []NoteDimension `yaml:"dimensions" json:"dimensions"`
}

type NoteDimension struct {
	Name        string `yaml:"name" json:"name"`
	Type        string `yaml:"type,omitempty" json:"type,omitempty"`
	Required    bool   `yaml:"required,omitempty" json:"required,omitempty"`
	Multiselect bool   `yaml:"multiselect,omitempty" json:"multiselect,omitempty"`
}

// Annotation is a query-backed source of vertical marker lines on date-axis
// charts: one line per result row, styled by the row's category.
type Annotation struct {
	SQL        string      `yaml:"sql,omitempty" json:"sql,omitempty"`
	QueryRef   string      `yaml:"query,omitempty" json:"query,omitempty"`
	Connection string      `yaml:"connection,omitempty" json:"connection,omitempty"`
	Data       *WidgetData `yaml:"data,omitempty" json:"data,omitempty"`

	// Result column names; default to date, label and category.
	Date     string `yaml:"date,omitempty" json:"date,omitempty"`
	Label    string `yaml:"label,omitempty" json:"label,omitempty"`
	Category string `yaml:"category,omitempty" json:"category,omitempty"`

	Color      string                     `yaml:"color,omitempty" json:"color,omitempty"`
	Dash       string                     `yaml:"dash,omitempty" json:"dash,omitempty"`
	Categories map[string]AnnotationStyle `yaml:"categories,omitempty" json:"categories,omitempty"`
}

type AnnotationStyle struct {
	Color string `yaml:"color,omitempty" json:"color,omitempty"`
	Dash  string `yaml:"dash,omitempty" json:"dash,omitempty"`
}

// Annotation result columns, in the order the normalized result carries them.
const (
	AnnotationDate     = "date"
	AnnotationLabel    = "label"
	AnnotationCategory = "category"
	AnnotationColor    = "color"
	AnnotationDash     = "dash"
)

func (a *Annotation) Columns() (date, label, category string) {
	return cmp.Or(a.Date, AnnotationDate), cmp.Or(a.Label, AnnotationLabel), cmp.Or(a.Category, AnnotationCategory)
}

// Style returns the color and dash for a row of the given category.
func (a *Annotation) Style(category string) AnnotationStyle {
	s := a.Categories[category]
	return AnnotationStyle{Color: cmp.Or(s.Color, a.Color), Dash: cmp.Or(s.Dash, a.Dash)}
}

// ResolvedQuery returns the annotation's SQL and connection; both are empty for inline data.
func (a *Annotation) ResolvedQuery(d *Dashboard) (sql, connection string, err error) {
	if a.Data != nil {
		return "", "", nil
	}
	sql, connection = a.SQL, a.Connection
	if a.QueryRef != "" {
		q, ok := d.Queries[a.QueryRef]
		if !ok {
			return "", "", fmt.Errorf("query %q not found in queries map", a.QueryRef)
		}
		sql, connection = q.SQL, q.Connection
	}
	return sql, cmp.Or(connection, d.Connection), nil
}

// AnnotatedCharts are the chart types that draw annotation lines.
var AnnotatedCharts = map[string]bool{"line": true, "bar": true, "area": true, "combo": true}

// AcceptsAnnotations reports whether the widget is a chart that can draw annotation lines.
func (w *Widget) AcceptsAnnotations() bool {
	return w.Type == WidgetTypeChart && AnnotatedCharts[w.Chart] && (w.Horizontal == nil || !*w.Horizontal)
}

// Query represents a named query definition.
type Query struct {
	SQL        string                 `yaml:"sql,omitempty" json:"sql,omitempty"`
	Connection string                 `yaml:"connection,omitempty" json:"connection,omitempty"`
	Model      string                 `yaml:"model,omitempty" json:"model,omitempty"`
	Dimensions []SemanticDimensionRef `yaml:"dimensions,omitempty" json:"dimensions,omitempty"`
	Metrics    []string               `yaml:"metrics,omitempty" json:"metrics,omitempty"`
	Filters    []SemanticQueryFilter  `yaml:"filters,omitempty" json:"filters,omitempty"`
	Segments   []string               `yaml:"segments,omitempty" json:"segments,omitempty"`
	Sort       []SemanticSort         `yaml:"sort,omitempty" json:"sort,omitempty"`
	Limit      int                    `yaml:"limit,omitempty" json:"limit,omitempty"`
}

type Row struct {
	Tab     string   `yaml:"tab,omitempty" json:"tab,omitempty"`
	Height  any      `yaml:"height,omitempty" json:"height,omitempty"`
	Widgets []Widget `yaml:"widgets" json:"widgets"`
}

// Widget represents a single dashboard widget.
// Query resolution priority: query (named ref) > sql (inline) > data (static).
type Widget struct {
	ID          string `yaml:"id,omitempty" json:"id,omitempty"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Type        string `yaml:"type" json:"type"`
	Col         int    `yaml:"col,omitempty" json:"col,omitempty"`
	Height      any    `yaml:"height,omitempty" json:"height,omitempty"`

	CrossFilter []CrossFilterMapping `yaml:"crossFilter,omitempty" json:"crossFilter,omitempty"`

	// Query source (pick one)
	QueryRef  string `yaml:"query,omitempty" json:"query,omitempty"` // reference to queries map key
	SQL       string `yaml:"sql,omitempty" json:"sql,omitempty"`
	MetricRef string `yaml:"metric,omitempty" json:"metric,omitempty"` // reference to metrics map key
	Model     string `yaml:"model,omitempty" json:"model,omitempty"`

	// Inline static data — an alternative to a query source. A widget with
	// Data renders without a connection or SQL; encoding fields (x/y/value/
	// label/columns) reference the column names in Data. Used for hardcoded
	// or sample dashboards, e.g. before a warehouse is connected.
	Data *WidgetData `yaml:"data,omitempty" json:"data,omitempty"`

	// Connection override for inline queries
	Connection string `yaml:"connection,omitempty" json:"connection,omitempty"`

	// Declarative chart fields (use with source + metrics)
	Dimension   string                 `yaml:"dimension,omitempty" json:"dimension,omitempty"` // GROUP BY column
	Granularity string                 `yaml:"granularity,omitempty" json:"granularity,omitempty"`
	Dimensions  []SemanticDimensionRef `yaml:"dimensions,omitempty" json:"dimensions,omitempty"`
	MetricRefs  []string               `yaml:"metrics,omitempty" json:"metrics,omitempty"` // metric names to aggregate
	Filters     []SemanticQueryFilter  `yaml:"filters,omitempty" json:"filters,omitempty"`
	Segments    []string               `yaml:"segments,omitempty" json:"segments,omitempty"`
	Sort        []SemanticSort         `yaml:"sort,omitempty" json:"sort,omitempty"`
	Limit       int                    `yaml:"limit,omitempty" json:"limit,omitempty"` // LIMIT for dimensional queries

	// Chart fields
	Chart string         `yaml:"chart,omitempty" json:"chart,omitempty"` // built-in chart type, or vega-lite
	Spec  map[string]any `yaml:"spec,omitempty" json:"spec,omitempty"`   // vega-lite: visualization spec; DAC query data is injected as the named "dac" dataset
	X     *AxisEncoding  `yaml:"x,omitempty" json:"x,omitempty"`
	Y     *AxisEncoding  `yaml:"y,omitempty" json:"y,omitempty"`
	// Y2 is an optional second value axis on the right (line/area/bar/combo): a
	// y-column plots against it when listed in y2.field, all others stay on y.
	Y2         *AxisEncoding  `yaml:"y2,omitempty" json:"y2,omitempty"`
	Label      string         `yaml:"label,omitempty" json:"label,omitempty"` // for pie/funnel/treemap
	Value      *ValueEncoding `yaml:"value,omitempty" json:"value,omitempty"` // metric: the value; pie/funnel/heatmap/calendar/treemap/gauge: value column
	Color      *ColorEncoding `yaml:"color,omitempty" json:"color,omitempty"`
	Stacked    bool           `yaml:"stacked,omitempty" json:"stacked,omitempty"`
	Normalized bool           `yaml:"normalized,omitempty" json:"normalized,omitempty"`
	Horizontal *bool          `yaml:"horizontal,omitempty" json:"horizontal,omitempty"` // bar/funnel: horizontal layout; forest: defaults horizontal, set false for a vertical dot-and-whisker. Pointer so an explicit false survives JSON marshaling.
	Size       string         `yaml:"size,omitempty" json:"size,omitempty"`
	Source     string         `yaml:"source,omitempty" json:"source,omitempty"`         // sankey: source column
	Target     string         `yaml:"target,omitempty" json:"target,omitempty"`         // sankey: target column, gauge: target (max) column
	Bins       int            `yaml:"bins,omitempty" json:"bins,omitempty"`             // histogram: number of bins
	ShowValues bool           `yaml:"showValues,omitempty" json:"showValues,omitempty"` // heatmap: print each cell's value inside the cell
	ColorScale *ColorScale    `yaml:"colorScale,omitempty" json:"colorScale,omitempty"` // heatmap: custom color ramp, same keys as a table gradient
	Lines      []string       `yaml:"lines,omitempty" json:"lines,omitempty"`           // combo: which y series render as lines
	// Series holds per-series line style overrides keyed by y-column: {column: {color, curve, dash}}.
	Series map[string]SeriesStyle `yaml:"series,omitempty" json:"series,omitempty"`
	// Slices holds per-slice style overrides for label/value charts (pie/treemap/funnel), keyed by slice label: {label: {color}}.
	Slices   map[string]SliceStyle `yaml:"slices,omitempty" json:"slices,omitempty"`
	YMin     *BoundEncoding        `yaml:"yMin,omitempty" json:"yMin,omitempty"`         // xmr: min control limit column; line/bar/forest: CI lower bound (column or per-series map)
	YMax     *BoundEncoding        `yaml:"yMax,omitempty" json:"yMax,omitempty"`         // xmr: max control limit column; line/bar/forest: CI upper bound (column or per-series map)
	Open     string                `yaml:"open,omitempty" json:"open,omitempty"`         // candlestick: open price column
	High     string                `yaml:"high,omitempty" json:"high,omitempty"`         // candlestick: high price column
	Low      string                `yaml:"low,omitempty" json:"low,omitempty"`           // candlestick: low price column
	Close    string                `yaml:"close,omitempty" json:"close,omitempty"`       // candlestick: close price column
	RefLines []RefLine             `yaml:"refLines,omitempty" json:"refLines,omitempty"` // reference guide lines (axis + value + optional label)
	RefBands []RefBand             `yaml:"refBands,omitempty" json:"refBands,omitempty"` // shaded reference bands (axis + from/to + optional label)

	// Table fields
	Columns    []TableColumn `yaml:"columns,omitempty" json:"columns,omitempty"`
	GrandTotal any           `yaml:"grandTotal,omitempty" json:"grandTotal,omitempty"` // semantic tables: bool or {label, color, pin}
	Striped    any           `yaml:"striped,omitempty" json:"striped,omitempty"`       // tables: shade every other row; bool or {color}
	// Pivot turns a table's flat result set into a spreadsheet-style pivot,
	// computed and rendered client-side. Table widgets only — see PivotConfig.
	Pivot *PivotConfig `yaml:"pivot,omitempty" json:"pivot,omitempty"`

	// Text fields
	Content string `yaml:"content,omitempty" json:"content,omitempty"`

	// Image fields. The image widget is data-driven like a table: it runs a query
	// and renders one image per row. Src/Alt/Title/Caption name the columns to
	// read; Fit is a literal applied to every image.
	Src     string `yaml:"src,omitempty" json:"src,omitempty"`         // column with the image URL
	Alt     string `yaml:"alt,omitempty" json:"alt,omitempty"`         // column for alt text
	Title   string `yaml:"title,omitempty" json:"title,omitempty"`     // column for the heading
	Caption string `yaml:"caption,omitempty" json:"caption,omitempty"` // column for the markdown caption
	Fit     string `yaml:"fit,omitempty" json:"fit,omitempty"`         // contain (default) | cover

	// Notes lists ids defined by the dashboard or this widget's semantic model.
	Notes []string `yaml:"notes,omitempty" json:"notes,omitempty"`

	// Annotations names the dashboard annotation sources drawn on this chart.
	// Unset means all of them; an empty list means none.
	Annotations []string `yaml:"annotations,omitempty" json:"annotations,omitempty"`

	// Tabs holds the sub-views of a `type: tabs` container.
	Tabs []Widget `yaml:"tabs,omitempty" json:"tabs,omitempty"`

	// inheritedValue marks a value encoding added only to carry a format, so
	// validation still checks the value the author wrote.
	inheritedValue bool
}

// BoundEncoding is a CI bound (yMin/yMax): a single column name (scalar form) or a
// per-series map {series column: bound column} for multi-line CI bands.
type BoundEncoding struct {
	Field string            // scalar: a single bound column
	Map   map[string]string // per-series: {series column: bound column}
}

func (b *BoundEncoding) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Decode(&b.Field)
	case yaml.MappingNode:
		return node.Decode(&b.Map)
	default:
		return fmt.Errorf("yMin/yMax: must be a column name or a {series: column} map")
	}
}

func (b BoundEncoding) MarshalYAML() (any, error) {
	if len(b.Map) > 0 {
		return b.Map, nil
	}
	return b.Field, nil
}

func (b BoundEncoding) MarshalJSON() ([]byte, error) {
	if len(b.Map) > 0 {
		return json.Marshal(b.Map)
	}
	return json.Marshal(b.Field)
}

func (b *BoundEncoding) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		b.Field = s
		return nil
	}
	return json.Unmarshal(data, &b.Map)
}

// RefLine is a reference guide line on a chart's x or y axis.
type RefLine struct {
	Axis  string  `yaml:"axis" json:"axis"` // "x" | "y"
	Value float64 `yaml:"value" json:"value"`
	Label string  `yaml:"label,omitempty" json:"label,omitempty"`
	Color string  `yaml:"color,omitempty" json:"color,omitempty"`
}

// RefBand is a shaded reference band spanning from→to on a chart's x or y axis.
type RefBand struct {
	Axis  string  `yaml:"axis" json:"axis"` // "x" | "y"
	From  float64 `yaml:"from" json:"from"`
	To    float64 `yaml:"to" json:"to"`
	Label string  `yaml:"label,omitempty" json:"label,omitempty"`
	Color string  `yaml:"color,omitempty" json:"color,omitempty"`
}

type TableColumn struct {
	Name      string        `yaml:"name" json:"name"`
	Label     string        `yaml:"label,omitempty" json:"label,omitempty"`
	Type      string        `yaml:"type,omitempty" json:"type,omitempty"`           // cell rendering: text (default) | image | sparkline
	Number    any           `yaml:"number,omitempty" json:"number,omitempty"`       // value display: currency | number | d3-format spec
	X         *AxisEncoding `yaml:"x,omitempty" json:"x,omitempty"`                 // sparkline point x key/type/format
	Y         *AxisEncoding `yaml:"y,omitempty" json:"y,omitempty"`                 // sparkline point y key/type/format/domain
	Limit     int           `yaml:"limit,omitempty" json:"limit,omitempty"`         // model sparkline: last N points (max 100)
	Like      string        `yaml:"like,omitempty" json:"like,omitempty"`           // mirror another column's coloring + per-row value
	Hidden    bool          `yaml:"hidden,omitempty" json:"hidden,omitempty"`       // hide the column or its entire group block; set true only on a block's first member
	Align     string        `yaml:"align,omitempty" json:"align,omitempty"`         // text alignment override: left | center | right (applies to the header and body cells)
	Border    string        `yaml:"border,omitempty" json:"border,omitempty"`       // non-colour vertical group border on this column's edge: left | right | both
	Frozen    *bool         `yaml:"frozen,omitempty" json:"frozen,omitempty"`       // freeze the column or its entire block; only allowed on a block's first member
	Group     string        `yaml:"group,omitempty" json:"group,omitempty"`         // consecutive same-name columns form a block; collapsing hides the whole block
	Collapsed *bool         `yaml:"collapsed,omitempty" json:"collapsed,omitempty"` // initial block state; allowed only on its first member
	Format    []FormatLayer `yaml:"format,omitempty" json:"format,omitempty"`       // ordered conditional-format style layers; first match wins
}

// PivotConfig reshapes a pivot_table widget's flat result into a pivot table.
type PivotConfig struct {
	Rows    []PivotField `yaml:"rows,omitempty" json:"rows,omitempty"`
	Columns []PivotField `yaml:"columns,omitempty" json:"columns,omitempty"`
	Values  []PivotValue `yaml:"values,omitempty" json:"values,omitempty"`
}

// PivotField is one nested group-by level (rows or columns axis).
type PivotField struct {
	Field      string `yaml:"field" json:"field"`
	Order      string `yaml:"order,omitempty" json:"order,omitempty"` // asc | desc (default asc)
	ShowTotals bool   `yaml:"showTotals,omitempty" json:"showTotals,omitempty"`
}

// PivotValue is an aggregated measure. Format applies the same conditional-format
// layers as a table column, but scaled over this value's own leaf cells.
type PivotValue struct {
	Field     string        `yaml:"field" json:"field"`
	Summarize string        `yaml:"summarize,omitempty" json:"summarize,omitempty"` // default sum; see validPivotAggregations
	Label     string        `yaml:"label,omitempty" json:"label,omitempty"`
	Format    []FormatLayer `yaml:"format,omitempty" json:"format,omitempty"`
}

// UnmarshalYAML makes a column's `format` polymorphic for backward compatibility.
// Originally `format` was a scalar value-display shorthand (`format: currency`);
// that role is now `number`, and `format` is an ordered list of style layers. So
// a scalar `format` is read as the legacy value format and folded into Number
// (unless Number is set explicitly); a list is decoded as the style layers. Value
// display (`number`, or a scalar `format`) and coloring (`format: [...]`) coexist.
func (c *TableColumn) UnmarshalYAML(node *yaml.Node) error {
	// Decode the plain fields, capturing `format` as a raw node (a nested struct
	// with no UnmarshalYAML, so this doesn't recurse).
	var tmp struct {
		Name      string        `yaml:"name"`
		Label     string        `yaml:"label,omitempty"`
		Type      string        `yaml:"type,omitempty"`
		Number    yaml.Node     `yaml:"number,omitempty"`
		X         *AxisEncoding `yaml:"x,omitempty"`
		Y         *AxisEncoding `yaml:"y,omitempty"`
		Limit     int           `yaml:"limit,omitempty"`
		Like      string        `yaml:"like,omitempty"`
		Hidden    bool          `yaml:"hidden,omitempty"`
		Align     string        `yaml:"align,omitempty"`
		Border    string        `yaml:"border,omitempty"`
		Frozen    *bool         `yaml:"frozen,omitempty"`
		Group     string        `yaml:"group,omitempty"`
		Collapsed *bool         `yaml:"collapsed,omitempty"`
		Format    yaml.Node     `yaml:"format,omitempty"`
	}
	if err := node.Decode(&tmp); err != nil {
		return err
	}
	number, err := decodeFormat(&tmp.Number)
	if err != nil {
		return err
	}
	*c = TableColumn{Name: tmp.Name, Label: tmp.Label, Type: tmp.Type, Number: number, X: tmp.X, Y: tmp.Y, Limit: tmp.Limit, Like: tmp.Like, Hidden: tmp.Hidden, Align: tmp.Align, Border: tmp.Border, Frozen: tmp.Frozen, Group: tmp.Group, Collapsed: tmp.Collapsed}

	// Follow a YAML alias to its target, then: a scalar is the legacy value-display
	// shorthand (folds into `number`); a list is the style layers.
	f := &tmp.Format
	for f.Kind == yaml.AliasNode && f.Alias != nil {
		f = f.Alias
	}
	switch f.Kind {
	case yaml.ScalarNode:
		if emptyFormat(c.Number) {
			c.Number = formatOrNil(f.Value)
		}
	case yaml.SequenceNode:
		return f.Decode(&c.Format)
	}
	return nil
}

// Condition operators for conditional-formatting rules.
const (
	CondIsEmpty            = "is_empty"
	CondIsNotEmpty         = "is_not_empty"
	CondTextContains       = "text_contains"
	CondTextNotContains    = "text_does_not_contain"
	CondTextStartsWith     = "text_starts_with"
	CondTextEndsWith       = "text_ends_with"
	CondTextIsExactly      = "text_is_exactly"
	CondDateIs             = "date_is"
	CondDateBefore         = "date_before"
	CondDateAfter          = "date_after"
	CondGreaterThan        = "greater_than"
	CondGreaterThanOrEqual = "greater_than_or_equal"
	CondLessThan           = "less_than"
	CondLessThanOrEqual    = "less_than_or_equal"
	CondIsEqualTo          = "is_equal_to"
	CondIsNotEqualTo       = "is_not_equal_to"
	CondIsBetween          = "is_between"
	CondIsNotBetween       = "is_not_between"
)

// FormatLayer is one entry in a column's ordered `format` list; the first
// layer that matches a cell wins. A layer with `If` set is a condition (applies
// to matching cells). A layer without `If` always applies — a gradient (array
// backgroundColor, optional range/unit) or a flat fill (string backgroundColor);
// place it last as the fallback base.
type FormatLayer struct {
	If              string    `yaml:"if,omitempty" json:"if,omitempty"`
	Value           any       `yaml:"value,omitempty" json:"value,omitempty"`                     // scalar, [low, high], or {column: X}
	BackgroundColor any       `yaml:"backgroundColor,omitempty" json:"backgroundColor,omitempty"` // string (flat/single) | []string (gradient)
	Range           []float64 `yaml:"range,omitempty" json:"range,omitempty"`                     // gradient anchors, paired with Unit
	Unit            string    `yaml:"unit,omitempty" json:"unit,omitempty"`                       // absolute | percent | percentile
	TextColor       string    `yaml:"textColor,omitempty" json:"textColor,omitempty"`
	Bold            bool      `yaml:"bold,omitempty" json:"bold,omitempty"`
	Italic          bool      `yaml:"italic,omitempty" json:"italic,omitempty"`
	Underline       bool      `yaml:"underline,omitempty" json:"underline,omitempty"`
	Strikethrough   bool      `yaml:"strikethrough,omitempty" json:"strikethrough,omitempty"`
	ScaleBy         string    `yaml:"scaleBy,omitempty" json:"scaleBy,omitempty"` // pivot gradient domain: row | column (default whole grid)
}

// ColorScale is a heatmap's color ramp. It deliberately borrows the table
// gradient's keys (backgroundColor + range + unit) so an author who has written
// conditional formatting already knows this, and the frontend resolves both
// through the same code. Unlike a table gradient, which is scaled per column,
// this one is scaled across every cell in the grid.
type ColorScale struct {
	BackgroundColor []string  `yaml:"backgroundColor" json:"backgroundColor"` // at least 2 colors, low → high
	Range           []float64 `yaml:"range,omitempty" json:"range,omitempty"` // one anchor per color; omit for auto min/max
	Unit            string    `yaml:"unit,omitempty" json:"unit,omitempty"`   // absolute (default) | percent | percentile
}

// WidgetData holds inline result data for a widget so it can render without a
// connection. Columns are column names; each entry in Rows is positional and
// must have one value per column. This mirrors the {columns, rows} shape the
// frontend uses for executed query results.
type WidgetData struct {
	Columns []string `yaml:"columns" json:"columns"`
	Rows    [][]any  `yaml:"rows" json:"rows"`
}

type SemanticDimensionRef struct {
	Name        string `yaml:"name" json:"name"`
	Granularity string `yaml:"granularity,omitempty" json:"granularity,omitempty"`
}

type SemanticQueryFilter struct {
	Dimension  string `yaml:"dimension,omitempty" json:"dimension,omitempty"`
	Operator   string `yaml:"operator,omitempty" json:"operator,omitempty"`
	Value      any    `yaml:"value,omitempty" json:"value,omitempty"`
	Expression string `yaml:"expression,omitempty" json:"expression,omitempty"`
}

type SemanticSort struct {
	Name      string `yaml:"name" json:"name"`
	Direction string `yaml:"direction,omitempty" json:"direction,omitempty"`
}

// DefaultFilters returns a map of filter names to their default values.
// For date-range filters, string defaults like "last_30_days" are resolved
// to {start, end} maps so that query templating works correctly.
func (d *Dashboard) DefaultFilters() map[string]any {
	defaults := make(map[string]any)
	for _, f := range d.Filters {
		if f.Default != nil {
			val := f.Default
			if f.Type == "date-range" {
				if preset, ok := val.(string); ok {
					if resolved := ResolveDatePreset(preset); resolved != nil {
						val = resolved
					}
				}
			}
			if f.Type == "date" {
				if t, ok := val.(time.Time); ok {
					val = t.Format("2006-01-02")
				} else if expr, ok := val.(string); ok {
					if resolved := ResolveDateExpression(expr); resolved != "" {
						val = resolved
					}
				}
			}
			defaults[f.Name] = val
		}
	}
	return defaults
}

var DateExpressionPattern = regexp.MustCompile(`^(TODAY([+-]\d+)?|\d{4}-\d{2}-\d{2})$`)

func ResolveDateExpression(expr string) string {
	if !DateExpressionPattern.MatchString(expr) {
		return ""
	}
	if expr == "TODAY" {
		return time.Now().Format("2006-01-02")
	}
	if strings.HasPrefix(expr, "TODAY") {
		n, err := strconv.Atoi(expr[len("TODAY"):])
		if err != nil {
			return ""
		}
		return time.Now().AddDate(0, 0, n).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", expr); err != nil {
		return ""
	}
	return expr
}

// ResolveDatePreset converts a preset key like "last_30_days" into a
// map with "start" and "end" date strings. Returns nil if the key is unknown.
func ResolveDatePreset(key string) map[string]any {
	now := time.Now()
	today := now.Format("2006-01-02")

	switch key {
	case "today":
		return map[string]any{"start": today, "end": today}
	case "yesterday":
		d := now.AddDate(0, 0, -1).Format("2006-01-02")
		return map[string]any{"start": d, "end": d}
	case "last_7_days":
		return map[string]any{"start": now.AddDate(0, 0, -6).Format("2006-01-02"), "end": today}
	case "last_30_days":
		return map[string]any{"start": now.AddDate(0, 0, -29).Format("2006-01-02"), "end": today}
	case "last_90_days":
		return map[string]any{"start": now.AddDate(0, 0, -89).Format("2006-01-02"), "end": today}
	case "this_month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		end := start.AddDate(0, 1, -1)
		return map[string]any{"start": start.Format("2006-01-02"), "end": end.Format("2006-01-02")}
	case "last_month":
		start := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, now.Location())
		end := time.Date(now.Year(), now.Month(), 0, 0, 0, 0, 0, now.Location())
		return map[string]any{"start": start.Format("2006-01-02"), "end": end.Format("2006-01-02")}
	case "this_quarter":
		q := (int(now.Month()) - 1) / 3
		start := time.Date(now.Year(), time.Month(q*3+1), 1, 0, 0, 0, 0, now.Location())
		end := start.AddDate(0, 3, -1)
		return map[string]any{"start": start.Format("2006-01-02"), "end": end.Format("2006-01-02")}
	case "this_year":
		return map[string]any{"start": fmt.Sprintf("%d-01-01", now.Year()), "end": fmt.Sprintf("%d-12-31", now.Year())}
	case "year_to_date":
		return map[string]any{"start": fmt.Sprintf("%d-01-01", now.Year()), "end": today}
	case "all_time":
		return map[string]any{"start": "1970-01-01", "end": "2099-12-31"}
	default:
		return nil
	}
}

// DateRangeFilterName returns the name of the first date-range filter, or "".
func (d *Dashboard) DateRangeFilterName() string {
	for _, f := range d.Filters {
		if f.Type == "date-range" {
			return f.Name
		}
	}
	return ""
}

func (d *Dashboard) SetProjectContext(projectRoot string, semanticModels map[string]*sem.Model, semanticInvalid map[string]error) {
	d.projectRoot = projectRoot
	d.semanticModels = semanticModels
	d.semanticInvalid = semanticInvalid
}

func (d *Dashboard) ResolveSemanticModel(ref string) (*sem.Model, string, error) {
	name := strings.TrimSpace(ref)
	if name == "" {
		name = strings.TrimSpace(d.Model)
	}
	if actual, ok := d.Models[name]; ok {
		name = actual
	}
	if name == "" {
		return nil, "", nil
	}
	model, ok := d.semanticModels[name]
	if !ok {
		if err, invalid := d.semanticInvalid[name]; invalid {
			return nil, "", fmt.Errorf("semantic model %q is invalid: %w", name, err)
		}
		return nil, "", fmt.Errorf("semantic model %q not found", name)
	}
	return model, name, nil
}

func (q *Query) IsSemantic() bool {
	return q.Model != "" ||
		len(q.Dimensions) > 0 ||
		len(q.Metrics) > 0 ||
		len(q.Filters) > 0 ||
		len(q.Segments) > 0 ||
		len(q.Sort) > 0 ||
		q.Limit > 0
}

// HasInlineData reports whether the widget carries static inline data.
func (w *Widget) HasInlineData() bool {
	return w.Data != nil && len(w.Data.Columns) > 0
}

// HasTabs reports whether the widget holds internal tabs.
func (w *Widget) HasTabs() bool {
	return len(w.Tabs) > 0
}

// ResolvedTab returns tab k as a standalone widget.
func (w *Widget) ResolvedTab(k int) Widget {
	tab := w.Tabs[k]
	tab.Tabs = nil
	return tab
}

func (w *Widget) IsSemantic() bool {
	return w.Model != "" ||
		len(w.Dimensions) > 0 ||
		w.Dimension != "" ||
		w.Granularity != "" ||
		len(w.MetricRefs) > 0 ||
		len(w.Filters) > 0 ||
		len(w.Segments) > 0 ||
		len(w.Sort) > 0
}

// FindByName returns the dashboard with the given name from a slice, or nil.
func FindByName(dashboards []*Dashboard, name string) *Dashboard {
	for _, d := range dashboards {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// ResolvedQuery returns the SQL and connection for this widget, resolving named query references.
// Widgets with MetricRef are handled separately and should not call this method.
func (w *Widget) ResolvedQuery(dashboard *Dashboard) (sql, connection string, err error) {
	if w.HasInlineData() {
		return "", "", nil // static widgets carry their data inline; nothing to execute
	}

	if w.MetricRef != "" || len(w.MetricRefs) > 0 {
		return "", "", nil // metric-based widgets are resolved via the metrics system
	}

	switch {
	case w.QueryRef != "":
		q, ok := dashboard.Queries[w.QueryRef]
		if !ok {
			return "", "", &QueryNotFoundError{Name: w.QueryRef, Widget: w.Name}
		}
		conn := q.Connection
		if conn == "" {
			conn = dashboard.Connection
		}
		return q.SQL, conn, nil

	case w.SQL != "":
		conn := w.Connection
		if conn == "" {
			conn = dashboard.Connection
		}
		return w.SQL, conn, nil

	default:
		if w.Type == WidgetTypeText || w.Type == WidgetTypeDivider {
			return "", "", nil
		}
		return "", "", &NoQueryError{Widget: w.Name}
	}
}

// SeriesStyle is a per-series style override, grouped under Widget.Series and
// keyed by the y-column the style applies to.
type SeriesStyle struct {
	Color string `yaml:"color,omitempty" json:"color,omitempty"` // #hex; unset uses the palette
	Curve string `yaml:"curve,omitempty" json:"curve,omitempty"` // smooth | straight | stepline (falls back to y.curve)
	Dash  string `yaml:"dash,omitempty" json:"dash,omitempty"`   // solid | dotted | dashed | long-dash (falls back to y.dash)
}

// SliceStyle is a per-slice style override for label/value charts, grouped under
// Widget.Slices and keyed by the slice's displayed label.
type SliceStyle struct {
	Color string `yaml:"color,omitempty" json:"color,omitempty"` // #hex; unset uses the palette
	Label string `yaml:"label,omitempty" json:"label,omitempty"` // display name; unset uses the raw data label
}

type AxisEncoding struct {
	Field  any    `yaml:"field" json:"field"`
	Type   string `yaml:"type,omitempty" json:"type,omitempty"`
	Title  string `yaml:"title,omitempty" json:"title,omitempty"`
	Format any    `yaml:"format,omitempty" json:"format,omitempty"`
	// BeginAtZero anchors a line/area chart's value axis at 0 (opt-in).
	BeginAtZero *bool `yaml:"beginAtZero,omitempty" json:"beginAtZero,omitempty"`
	// Markers toggles point markers on line/area charts (default on; false hides).
	Markers *bool `yaml:"markers,omitempty" json:"markers,omitempty"`
	// Curve is the chart-wide line interpolation: smooth | straight | stepline.
	Curve string `yaml:"curve,omitempty" json:"curve,omitempty"`
	// Dash is the chart-wide dash pattern every series inherits: dotted | dashed | long-dash (empty = solid).
	Dash string `yaml:"dash,omitempty" json:"dash,omitempty"`
}

func (a *AxisEncoding) FieldString() string {
	if a == nil || a.Field == nil {
		return ""
	}
	switch v := a.Field.(type) {
	case string:
		return v
	case []string:
		if len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

func (a *AxisEncoding) FieldList() []string {
	if a == nil || a.Field == nil {
		return nil
	}
	switch v := a.Field.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []string:
		return v
	}
	return nil
}

func (w *Widget) XField() string { return w.X.FieldString() }

func (w *Widget) YFields() []string { return w.Y.FieldList() }

func (w *Widget) Y2Fields() []string { return w.Y2.FieldList() }

const axisEncodingHint = "axis encoding: must be an object with a field key, e.g. x: { field: month } or y: { field: [revenue, cost] }"

func (a *AxisEncoding) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s", axisEncodingHint)
	}
	type axisFields struct {
		Field       yaml.Node `yaml:"field"`
		Type        string    `yaml:"type,omitempty"`
		Title       string    `yaml:"title,omitempty"`
		Format      yaml.Node `yaml:"format,omitempty"`
		BeginAtZero *bool     `yaml:"beginAtZero,omitempty"`
		Markers     *bool     `yaml:"markers,omitempty"`
		Curve       string    `yaml:"curve,omitempty"`
		Dash        string    `yaml:"dash,omitempty"`
	}
	var tmp axisFields
	if err := node.Decode(&tmp); err != nil {
		return err
	}
	format, err := decodeFormat(&tmp.Format)
	if err != nil {
		return err
	}
	a.Type = tmp.Type
	a.Title = tmp.Title
	a.Format = format
	a.BeginAtZero = tmp.BeginAtZero
	a.Markers = tmp.Markers
	a.Curve = tmp.Curve
	a.Dash = tmp.Dash
	switch tmp.Field.Kind {
	case yaml.ScalarNode:
		var s string
		if err := tmp.Field.Decode(&s); err != nil {
			return err
		}
		a.Field = s
	case yaml.SequenceNode:
		var list []string
		if err := tmp.Field.Decode(&list); err != nil {
			return err
		}
		a.Field = list
	case 0:
		return fmt.Errorf("axis encoding: field is required")
	default:
		return fmt.Errorf("axis encoding: field must be a string or list of strings")
	}
	return nil
}

func (a *AxisEncoding) MarshalYAML() (any, error) {
	if a == nil {
		return nil, nil
	}
	return struct {
		Field       any    `yaml:"field"`
		Type        string `yaml:"type,omitempty"`
		Title       string `yaml:"title,omitempty"`
		Format      any    `yaml:"format,omitempty"`
		BeginAtZero *bool  `yaml:"beginAtZero,omitempty"`
		Markers     *bool  `yaml:"markers,omitempty"`
		Curve       string `yaml:"curve,omitempty"`
		Dash        string `yaml:"dash,omitempty"`
	}{a.Field, a.Type, a.Title, formatOrNil(a.Format), a.BeginAtZero, a.Markers, a.Curve, a.Dash}, nil
}

func (a *AxisEncoding) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%s", axisEncodingHint)
	}
	var raw struct {
		Field       json.RawMessage `json:"field"`
		Type        string          `json:"type,omitempty"`
		Title       string          `json:"title,omitempty"`
		Format      any             `json:"format,omitempty"`
		BeginAtZero *bool           `json:"beginAtZero,omitempty"`
		Markers     *bool           `json:"markers,omitempty"`
		Curve       string          `json:"curve,omitempty"`
		Dash        string          `json:"dash,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	a.Type = raw.Type
	a.Title = raw.Title
	a.Format = raw.Format
	a.BeginAtZero = raw.BeginAtZero
	a.Markers = raw.Markers
	a.Curve = raw.Curve
	a.Dash = raw.Dash
	fieldStr := strings.TrimSpace(string(raw.Field))
	if fieldStr == "" || fieldStr == "null" {
		return fmt.Errorf("axis encoding: field is required")
	}
	if fieldStr[0] == '[' {
		var list []string
		if err := json.Unmarshal(raw.Field, &list); err != nil {
			return err
		}
		a.Field = list
		return nil
	}
	var s string
	if err := json.Unmarshal(raw.Field, &s); err != nil {
		return fmt.Errorf("axis encoding: field must be a string or list of strings")
	}
	a.Field = s
	return nil
}

func (a *AxisEncoding) MarshalJSON() ([]byte, error) {
	if a == nil {
		return []byte("null"), nil
	}
	return json.Marshal(struct {
		Field       any    `json:"field"`
		Type        string `json:"type,omitempty"`
		Title       string `json:"title,omitempty"`
		Format      any    `json:"format,omitempty"`
		BeginAtZero *bool  `json:"beginAtZero,omitempty"`
		Markers     *bool  `json:"markers,omitempty"`
		Curve       string `json:"curve,omitempty"`
		Dash        string `json:"dash,omitempty"`
	}{a.Field, a.Type, a.Title, formatOrNil(a.Format), a.BeginAtZero, a.Markers, a.Curve, a.Dash})
}

func newAxisField(s string) *AxisEncoding {
	if s == "" {
		return nil
	}
	return &AxisEncoding{Field: s}
}

func newAxisFields(list []string) *AxisEncoding {
	if len(list) == 0 {
		return nil
	}
	return &AxisEncoding{Field: list}
}

type ValueEncoding struct {
	Field  string `yaml:"field" json:"field"`
	Type   string `yaml:"type,omitempty" json:"type,omitempty"`
	Format any    `yaml:"format,omitempty" json:"format,omitempty"`
}

func (v *ValueEncoding) FieldString() string {
	if v == nil {
		return ""
	}
	return v.Field
}

func (w *Widget) ValueField() string { return w.Value.FieldString() }

const valueEncodingHint = "value encoding: must be an object with a field key, e.g. value: { field: revenue }"

func (v *ValueEncoding) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s", valueEncodingHint)
	}
	type valueFields struct {
		Field  string    `yaml:"field"`
		Type   string    `yaml:"type,omitempty"`
		Format yaml.Node `yaml:"format,omitempty"`
	}
	var tmp valueFields
	if err := node.Decode(&tmp); err != nil {
		return err
	}
	if tmp.Field == "" {
		return fmt.Errorf("value encoding: field is required")
	}
	format, err := decodeFormat(&tmp.Format)
	if err != nil {
		return err
	}
	v.Field = tmp.Field
	v.Type = tmp.Type
	v.Format = format
	return nil
}

func (v *ValueEncoding) MarshalYAML() (any, error) {
	if v == nil {
		return nil, nil
	}
	return struct {
		Field  string `yaml:"field"`
		Type   string `yaml:"type,omitempty"`
		Format any    `yaml:"format,omitempty"`
	}{v.Field, v.Type, formatOrNil(v.Format)}, nil
}

func (v *ValueEncoding) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%s", valueEncodingHint)
	}
	var raw struct {
		Field  string `json:"field"`
		Type   string `json:"type,omitempty"`
		Format any    `json:"format,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.Field == "" {
		return fmt.Errorf("value encoding: field is required")
	}
	v.Field = raw.Field
	v.Type = raw.Type
	v.Format = raw.Format
	return nil
}

func (v *ValueEncoding) MarshalJSON() ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	return json.Marshal(struct {
		Field  string `json:"field"`
		Type   string `json:"type,omitempty"`
		Format any    `json:"format,omitempty"`
	}{v.Field, v.Type, formatOrNil(v.Format)})
}

type ColorEncoding struct {
	Field string `yaml:"field" json:"field"`
}

func (c *ColorEncoding) FieldString() string {
	if c == nil {
		return ""
	}
	return c.Field
}

func (w *Widget) ColorField() string { return w.Color.FieldString() }

type QueryNotFoundError struct {
	Name   string
	Widget string
}

func (e *QueryNotFoundError) Error() string {
	return "widget \"" + e.Widget + "\": query \"" + e.Name + "\" not found in queries map"
}

type NoQueryError struct {
	Widget string
}

func (e *NoQueryError) Error() string {
	return "widget \"" + e.Widget + "\": no query or sql specified"
}

// GrandTotalEnabled reports whether a semantic table requests a totals query.
func (w *Widget) GrandTotalEnabled() bool {
	switch value := w.GrandTotal.(type) {
	case bool:
		return value
	case map[string]interface{}:
		return true
	default:
		return false
	}
}

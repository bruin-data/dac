package dashboard

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"gopkg.in/yaml.v3"
)

// ValidationError holds all validation issues for a dashboard.
type ValidationError struct {
	Dashboard string
	Errors    []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("dashboard %q has %d validation error(s):\n  - %s",
		e.Dashboard, len(e.Errors), strings.Join(e.Errors, "\n  - "))
}

type ValidationSetError struct {
	Errors []error
}

func (e *ValidationSetError) Error() string {
	if len(e.Errors) == 0 {
		return ""
	}
	var parts []string
	for _, err := range e.Errors {
		parts = append(parts, err.Error())
	}
	return strings.Join(parts, "\n\n")
}

// Validate checks a dashboard definition for correctness.
func Validate(d *Dashboard) error {
	var errs []string

	if d.Name == "" {
		errs = append(errs, "name is required")
	}

	if len(d.Rows) == 0 {
		errs = append(errs, "at least one row is required")
	}

	noteIDs := make(map[string]bool, len(d.Notes))
	for i, n := range d.Notes {
		if n.ID == "" {
			errs = append(errs, fmt.Sprintf("note %d: id is required", i+1))
			continue
		}
		if noteIDs[n.ID] {
			errs = append(errs, fmt.Sprintf("note %q: duplicate id", n.ID))
		}
		noteIDs[n.ID] = true
		if n.Dimensions == nil {
			errs = append(errs, fmt.Sprintf("note %q: dimensions is required", n.ID))
		}

		dimensionNames := make(map[string]bool, len(n.Dimensions))
		for j, dimension := range n.Dimensions {
			prefix := fmt.Sprintf("note %q dimension %d", n.ID, j+1)
			if dimension.Name == "" {
				errs = append(errs, fmt.Sprintf("%s: name is required", prefix))
				continue
			}
			prefix = fmt.Sprintf("note %q dimension %q", n.ID, dimension.Name)
			if dimensionNames[dimension.Name] {
				errs = append(errs, fmt.Sprintf("note %q: duplicate dimension %q", n.ID, dimension.Name))
			}
			dimensionNames[dimension.Name] = true

			// type is optional and defaults to select.
			validTypes := map[string]bool{"date": true, "date-range": true, "number": true, "boolean": true, "select": true, "text": true}
			if dimension.Type != "" && !validTypes[dimension.Type] {
				errs = append(errs, fmt.Sprintf("%s: unknown type %q", prefix, dimension.Type))
			}
			if dimension.Multiselect && (dimension.Type == "boolean" || dimension.Type == "date-range") {
				errs = append(errs, fmt.Sprintf("%s: multiselect is not supported for type %s", prefix, dimension.Type))
			}
		}
	}
	notes := &noteLookup{ids: noteIDs, engines: map[*sem.Model]*sem.Engine{}, errs: map[*sem.Model]error{}}

	widgetIDs := map[string]bool{}
	for i, row := range d.Rows {
		if len(row.Widgets) == 0 {
			errs = append(errs, fmt.Sprintf("row %d: at least one widget is required", i+1))
			continue
		}

		for j, w := range row.Widgets {
			prefix := fmt.Sprintf("row %d, widget %d (%q)", i+1, j+1, w.Name)
			if w.ID != "" {
				if widgetIDs[w.ID] {
					errs = append(errs, fmt.Sprintf("%s: duplicate widget id %q", prefix, w.ID))
				}
				widgetIDs[w.ID] = true
			}

			// A tabbed widget's tab bar labels it, so its own name is optional.
			if w.Name == "" && !w.HasTabs() {
				errs = append(errs, fmt.Sprintf("row %d, widget %d: name is required", i+1, j+1))
			}

			// TSX can pass any value, e.g. `height={expanded && 480}` → false.
			switch w.Height.(type) {
			case nil, string, int, int64, float64:
			default:
				errs = append(errs, fmt.Sprintf("%s: height must be a number of pixels or a CSS length", prefix))
			}

			if w.HasTabs() {
				errs = append(errs, validateWidgetTabs(prefix, &w, d, notes)...)
			} else {
				errs = append(errs, validateWidgetContent(prefix, &w, d)...)
			}

			errs = append(errs, validateWidgetNotes(prefix, &w, d, notes)...)
			errs = append(errs, validateWidgetAnnotations(prefix, &w, d)...)

			// A row's cols may exceed 12; widgets wrap onto the next line.
			if w.Col < 0 || w.Col > 12 {
				errs = append(errs, fmt.Sprintf("%s: col must be between 1 and 12, got %d", prefix, w.Col))
			}
		}
	}

	// Tabs declared on rows — a filter's `tab` must reference one.
	rowTabs := map[string]bool{}
	for _, r := range d.Rows {
		if r.Tab != "" {
			rowTabs[r.Tab] = true
		}
	}

	// Validate filters.
	for i, f := range d.Filters {
		prefix := fmt.Sprintf("filter %d (%q)", i+1, f.Name)
		for _, err := range validateFilterOptions(d, f) {
			errs = append(errs, prefix+": "+err)
		}
		if f.Col != nil && (*f.Col < 1 || *f.Col > 12) {
			errs = append(errs, fmt.Sprintf("%s: col must be an integer from 1 to 12", prefix))
		}
		if f.Name == "" {
			errs = append(errs, fmt.Sprintf("filter %d: name is required", i+1))
		}
		if f.Tab != "" && !rowTabs[f.Tab] {
			errs = append(errs, fmt.Sprintf("%s: tab %q does not match any row tab", prefix, f.Tab))
		}
		if f.Type == "" {
			errs = append(errs, fmt.Sprintf("%s: type is required", prefix))
		}
		validTypes := map[string]bool{"date": true, "date-range": true, "number": true, "select": true, "text": true, "breakdown": true, "metric_picker": true}
		if f.Type != "" && !validTypes[f.Type] {
			errs = append(errs, fmt.Sprintf("%s: unknown filter type %q", prefix, f.Type))
		}
		optionList := f.Type == "breakdown" || f.Type == "metric_picker"
		if optionList != (f.Options != nil && len(f.Options.Breakdown) > 0) || (optionList && f.Multiple) {
			errs = append(errs, fmt.Sprintf("%s: breakdown and metric_picker filters need a single-value options list of {label, dimensions} or {label, metrics}, and only they take one", prefix))
		} else if optionList {
			labels, bad := map[string]bool{}, false
			for _, option := range f.Options.Breakdown {
				// A breakdown option only picks dimensions; a metrics option only picks metrics.
				shape := len(option.Dimensions) > 0 && len(option.Metrics) == 0
				if f.Type == "metric_picker" {
					shape = len(option.Dimensions) == 0 && len(option.Metrics) > 0
				}
				if bad = option.Label == "" || labels[option.Label] || !shape; bad {
					break
				}
				labels[option.Label] = true
			}
			if bad && f.Type == "metric_picker" {
				errs = append(errs, fmt.Sprintf("%s: each metric_picker option needs a unique label and at least one metric, and no dimensions", prefix))
			} else if bad {
				errs = append(errs, fmt.Sprintf("%s: each breakdown option needs a unique label and at least one dimension, and no metrics", prefix))
			} else if label, _ := f.Default.(string); !labels[label] {
				errs = append(errs, fmt.Sprintf("%s: default is required and must be one of the option labels", prefix))
			}
		}
		if f.Type == "date" && f.Default != nil {
			switch v := f.Default.(type) {
			case string:
				if ResolveDateExpression(v) == "" {
					errs = append(errs, fmt.Sprintf("%s: invalid date default %q (must be TODAY, TODAY+/-N, or YYYY-MM-DD)", prefix, v))
				}
			case time.Time:
			default:
				errs = append(errs, fmt.Sprintf("%s: invalid date default %v (must be TODAY, TODAY+/-N, or YYYY-MM-DD)", prefix, f.Default))
			}
		}
	}

	if d.Model != "" {
		if _, _, err := d.ResolveSemanticModel(d.Model); err != nil {
			errs = append(errs, err.Error())
		}
	}
	for _, note := range d.Notes {
		for _, dimension := range note.Dimensions {
			if (dimension.Type != "" && dimension.Type != "select") || dimension.Name == "" {
				continue // A missing name is reported with the note's other checks.
			}
			prefix := fmt.Sprintf("note %q dimension %q", note.ID, dimension.Name)
			if strings.TrimSpace(d.Model) == "" {
				errs = append(errs, fmt.Sprintf("%s: select requires a dashboard semantic model", prefix))
				continue
			}
			model, modelName, err := d.ResolveSemanticModel(d.Model)
			if err != nil || model == nil {
				continue // The model resolution error is reported above.
			}
			if err := validateSemanticJob(&SemanticJob{
				Model:  model,
				Query:  sem.Query{Dimensions: []sem.DimensionRef{{Name: dimension.Name}}},
				Models: d.semanticModels,
			}); err != nil {
				errs = append(errs, fmt.Sprintf("%s: semantic model %q: %v", prefix, modelName, err))
			}
		}
	}
	for alias, modelName := range d.Models {
		if _, _, err := d.ResolveSemanticModel(alias); err != nil {
			errs = append(errs, fmt.Sprintf("models %q: %v", alias, err))
		}
		if modelName == "" {
			errs = append(errs, fmt.Sprintf("models %q: semantic model name is required", alias))
		}
	}
	errs = append(errs, validateAnnotations(d)...)
	for name, q := range d.Queries {
		if !q.IsSemantic() {
			continue
		}
		if err := validateSemanticNamedQuery(d, q); err != nil {
			errs = append(errs, fmt.Sprintf("query %q: %v", name, err))
		}
	}

	if len(errs) > 0 {
		return &ValidationError{Dashboard: d.Name, Errors: errs}
	}
	return nil
}

func validateFilterOptions(d *Dashboard, f Filter) []string {
	o := f.Options
	if o == nil {
		return nil
	}
	var errs []string
	if o.Metric != nil {
		if err := validateDisplayFormat(o.Metric.Format); err != nil {
			errs = append(errs, fmt.Sprintf("options.metric.format: %v", err))
		}
	}
	if (o.Dimension != "" || o.Metric != nil) && f.Type != "select" {
		errs = append(errs, "model options and metrics are only supported on select filters")
	}
	if o.Dimension != "" {
		if o.Query != "" || len(o.Values) > 0 {
			errs = append(errs, "options.dimension cannot be combined with query or values")
		}
		if o.Metric != nil && o.Metric.Name == "" && o.Metric.Field == "" {
			errs = append(errs, "model options.metric requires a metric name or field")
		}
		if len(errs) == 0 {
			job, err := d.ResolveFilterSemanticJob(o)
			if err == nil {
				err = validateSemanticJob(job)
			}
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
	} else {
		if o.Metric != nil && (o.Query == "" || len(o.Values) > 0 || o.Metric.Field == "" || o.Metric.Name != "") {
			errs = append(errs, "query options.metric requires options.query and a field; it cannot be combined with static values")
		}
	}
	return errs
}

// noteLookup holds the dashboard's note ids and caches one semantic engine per
// model, so notes shared across widgets don't rebuild the engine each time.
type noteLookup struct {
	ids     map[string]bool
	engines map[*sem.Model]*sem.Engine
	errs    map[*sem.Model]error
}

func (l *noteLookup) engine(model *sem.Model, models map[string]*sem.Model) (*sem.Engine, error) {
	if engine, ok := l.engines[model]; ok {
		return engine, l.errs[model]
	}
	engine, err := sem.NewEngineWithModels(model, models)
	l.engines[model] = engine
	l.errs[model] = err
	return engine, err
}

// validateWidgetNotes checks that every note a widget references exists on the
// dashboard or on the widget's semantic model. Semantic-model notes also have
// their dimensions resolved against the model, like semantic query dimensions.
func validateWidgetNotes(prefix string, w *Widget, d *Dashboard, notes *noteLookup) []string {
	var errs []string
	model := semanticModelForWidget(d, w)
	for _, id := range w.Notes {
		if id != "" && notes.ids[id] {
			continue
		}
		if id == "" || !semanticModelHasNote(model, id) {
			errs = append(errs, fmt.Sprintf("%s: note %q not found", prefix, id))
			continue
		}
		engine, err := notes.engine(model, d.semanticModels)
		if err == nil {
			err = engine.ValidateNote(id)
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: semantic model %q: %v", prefix, model.Name, err))
		}
	}
	return errs
}

func semanticModelForWidget(d *Dashboard, w *Widget) *sem.Model {
	ref := w.Model
	if query, ok := d.Queries[w.QueryRef]; w.QueryRef != "" && ok && query.IsSemantic() {
		ref = query.Model
	}
	model, _, err := d.ResolveSemanticModel(ref)
	if err != nil {
		return nil
	}
	return model
}

func semanticModelHasNote(model *sem.Model, id string) bool {
	if model == nil {
		return false
	}
	for _, note := range model.Notes {
		if note.ID == id {
			return true
		}
	}
	return false
}

func validateWidgetCrossFilter(prefix string, w *Widget, d *Dashboard) []string {
	if w.CrossFilter == nil {
		return nil
	}
	var errs []string
	supported := w.Type == WidgetTypeTable || w.Type == WidgetTypePivotTable
	if w.Type == WidgetTypeChart {
		switch w.Chart {
		case "bar", "line", "area", "pie", "scatter", "bubble", "combo",
			"boxplot", "funnel", "sankey", "heatmap", "calendar", "sparkline", "waterfall",
			"xmr", "dumbbell", "treemap", "radar", "candlestick", "forest", "vega-lite":
			supported = true
		}
	}
	if !supported {
		errs = append(errs, fmt.Sprintf("%s: crossFilter is only supported on interactive charts, tables and pivot tables", prefix))
	}
	if len(w.CrossFilter) == 0 {
		errs = append(errs, fmt.Sprintf("%s: crossFilter must contain at least one field/filter mapping", prefix))
	}
	filterTypes := map[string]string{}
	for _, filter := range d.Filters {
		filterTypes[filter.Name] = filter.Type
	}
	// Only date-axis charts can emit a date range; elsewhere the mapping would silently never fire.
	dateRangeSource := false
	if w.Type == WidgetTypeChart {
		switch w.Chart {
		case "line", "area", "calendar", "candlestick", "sparkline", "xmr":
			dateRangeSource = true
		}
	}
	// A breakdown x axis takes the first dimension of each option.
	xFields := map[string]bool{w.XField(): true}
	if m := breakdownRef.FindStringSubmatch(strings.TrimSpace(w.XField())); m != nil {
		for _, option := range d.breakdowns()[m[1]] {
			if len(option.Dimensions) > 0 {
				name, _, _ := strings.Cut(option.Dimensions[0], ":")
				xFields[name] = true
			}
		}
	}
	seen := map[string]bool{}
	for i, mapping := range w.CrossFilter {
		filterType, known := filterTypes[mapping.Filter]
		if strings.TrimSpace(mapping.Field) == "" || strings.TrimSpace(mapping.Filter) == "" {
			errs = append(errs, fmt.Sprintf("%s: crossFilter mapping %d requires non-empty field and filter names", prefix, i+1))
		} else if !known {
			errs = append(errs, fmt.Sprintf("%s: crossFilter references unknown filter %q", prefix, mapping.Filter))
		} else if filterType == "date-range" && supported && !dateRangeSource {
			errs = append(errs, fmt.Sprintf("%s: crossFilter cannot target date-range filter %q; only line, area, calendar, candlestick, sparkline and xmr charts select date ranges", prefix, mapping.Filter))
		} else if breakdownRef.MatchString(strings.TrimSpace(mapping.Field)) {
			errs = append(errs, fmt.Sprintf("%s: crossFilter field %q must be a result column; with a breakdown, add one mapping per dimension", prefix, mapping.Field))
		} else if filterType == "date-range" && dateRangeSource && !xFields[mapping.Field] {
			errs = append(errs, fmt.Sprintf("%s: crossFilter field %q cannot target date-range filter %q; only the x field selects date ranges", prefix, mapping.Field, mapping.Filter))
		}
		if seen[mapping.Field] {
			errs = append(errs, fmt.Sprintf("%s: duplicate crossFilter field %q; a field can map to only one filter in this widget", prefix, mapping.Field))
		}
		seen[mapping.Field] = true
	}
	return errs
}

// validateWidgetContent validates a widget's type-specific fields, spec, inline
// data, and pivot. Shared by top-level widgets and by each tab.
func validateWidgetContent(prefix string, w *Widget, d *Dashboard) []string {
	errs := validateWidgetFormats(prefix, w)
	errs = append(errs, validateWidgetCrossFilter(prefix, w, d)...)

	if w.Type == "" {
		errs = append(errs, fmt.Sprintf("%s: type is required", prefix))
	}

	// Validate widget type.
	switch w.Type {
	case WidgetTypeMetric:
		errs = append(errs, validateMetricWidget(prefix, w, d)...)
	case WidgetTypeChart:
		errs = append(errs, validateChartWidget(prefix, w, d)...)
	case WidgetTypeTable:
		// Table widgets just need a query source.
		errs = append(errs, validateQuerySource(prefix, w, d)...)
		validateTableColumns(prefix, w, &errs)
	case WidgetTypePivotTable:
		errs = append(errs, validateQuerySource(prefix, w, d)...)
		validateTableColumns(prefix, w, &errs)
		if w.Pivot == nil {
			errs = append(errs, fmt.Sprintf("%s: pivot_table widgets need a pivot", prefix))
		}
	case WidgetTypeText:
		if w.Content == "" {
			errs = append(errs, fmt.Sprintf("%s: content is required for text widgets", prefix))
		}
	case WidgetTypeDivider:
		// No required fields.
	case WidgetTypeImage:
		// Data-driven like a table: needs a query source, and src names the
		// column holding the image URL.
		errs = append(errs, validateQuerySource(prefix, w, d)...)
		if w.Src == "" {
			errs = append(errs, fmt.Sprintf("%s: src (image URL column) is required for image widgets", prefix))
		}
		if w.Fit != "" && w.Fit != "contain" && w.Fit != "cover" {
			errs = append(errs, fmt.Sprintf("%s: fit must be contain or cover", prefix))
		}
	case WidgetTypeTabs:
		// A tabs container is only meaningful with a tabs list (handled by
		// validateWidgetTabs); reaching here means the list is missing, or a tab
		// itself is type tabs (nesting).
		errs = append(errs, fmt.Sprintf("%s: a tabs widget requires a tabs list and cannot be nested", prefix))
	case "":
		// Already reported above.
	default:
		errs = append(errs, fmt.Sprintf("%s: unknown widget type %q (expected metric, chart, table, pivot_table, text, divider, image, or tabs)", prefix, w.Type))
	}

	if len(w.Spec) > 0 && (w.Type != WidgetTypeChart || w.Chart != "vega-lite") {
		errs = append(errs, fmt.Sprintf("%s: spec is only valid on vega-lite charts", prefix))
	}

	errs = append(errs, validateInlineData(prefix, w)...)

	validatePivot(prefix, w, &errs)
	if err := w.ValidateGrandTotal(d); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
	}
	if err := w.ValidateStriped(); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
	}
	if err := w.ValidateSparklineSeries(d); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
	}
	validateTableColumnGroups(prefix, w, &errs)

	return errs
}

// tabsContainerFields are the only fields a `type: tabs` container may set;
// everything else (data source, encodings, chart…) belongs on each tab.
var tabsContainerFields = map[string]bool{
	"id": true, "name": true, "description": true, "col": true, "height": true, "type": true, "tabs": true,
}

// validateWidgetTabs validates a `type: tabs` container. Tabs inherit nothing:
// each is validated as a complete widget with its own type. No nesting.
func validateWidgetTabs(prefix string, w *Widget, d *Dashboard, notes *noteLookup) []string {
	var errs []string
	if w.CrossFilter != nil && len(w.CrossFilter) == 0 {
		errs = append(errs, fmt.Sprintf("%s: crossFilter is not allowed on a tabs widget — set it on each tab", prefix))
	}

	if w.Type != WidgetTypeTabs {
		errs = append(errs, fmt.Sprintf("%s: a widget with tabs must be type: tabs (got %q)", prefix, w.Type))
	}

	// The container only groups tabs; any widget field set on it would be
	// silently ignored, so reject it and point at the tabs.
	if raw, err := yaml.Marshal(w); err == nil {
		fields := map[string]any{}
		if yaml.Unmarshal(raw, &fields) == nil {
			var extra []string
			for key := range fields {
				if !tabsContainerFields[key] {
					extra = append(extra, key)
				}
			}
			sort.Strings(extra)
			for _, key := range extra {
				errs = append(errs, fmt.Sprintf("%s: %q is not allowed on a tabs widget — set it on each tab", prefix, key))
			}
		}
	}

	seen := make(map[string]bool, len(w.Tabs))
	for k := range w.Tabs {
		tabPrefix := fmt.Sprintf("%s, tab %d (%q)", prefix, k+1, w.Tabs[k].Name)
		name := w.Tabs[k].Name
		if strings.TrimSpace(name) == "" {
			errs = append(errs, fmt.Sprintf("%s, tab %d: name is required", prefix, k+1))
		} else if seen[name] {
			errs = append(errs, fmt.Sprintf("%s: duplicate tab name %q — tab names must be unique within a widget", prefix, name))
		}
		seen[name] = true
		if w.Tabs[k].HasTabs() {
			errs = append(errs, fmt.Sprintf("%s: tabs cannot be nested", tabPrefix))
			continue
		}
		tab := w.ResolvedTab(k)
		errs = append(errs, validateWidgetContent(tabPrefix, &tab, d)...)
		// Notes live on each tab and resolve against that tab's semantic model.
		errs = append(errs, validateWidgetNotes(tabPrefix, &tab, d, notes)...)
		errs = append(errs, validateWidgetAnnotations(tabPrefix, &tab, d)...)
	}

	return errs
}

func ValidateAll(dashboards []*Dashboard) error {
	var errs []error
	for _, d := range dashboards {
		if err := Validate(d); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return &ValidationSetError{Errors: errs}
}

// validateInlineData checks a widget's static inline data, when present: it is
// only valid on data-bearing widget types, cannot be combined with a query
// source, and every row must line up with the declared columns.
func validateInlineData(prefix string, w *Widget) []string {
	if w.Data == nil {
		return nil
	}

	var errs []string

	switch w.Type {
	case WidgetTypeMetric, WidgetTypeChart, WidgetTypeTable, WidgetTypePivotTable, WidgetTypeImage:
	default:
		return append(errs, fmt.Sprintf("%s: data is only valid on metric, chart, table, pivot_table, or image widgets", prefix))
	}

	if w.SQL != "" || w.QueryRef != "" || w.IsSemantic() {
		errs = append(errs, fmt.Sprintf("%s: data cannot be combined with sql, query, or semantic fields", prefix))
	}

	if len(w.Data.Columns) == 0 {
		errs = append(errs, fmt.Sprintf("%s: data.columns is required and must be non-empty", prefix))
		return errs
	}

	seen := make(map[string]bool, len(w.Data.Columns))
	for _, c := range w.Data.Columns {
		if c == "" {
			errs = append(errs, fmt.Sprintf("%s: data.columns must not contain empty column names", prefix))
		} else if seen[c] {
			errs = append(errs, fmt.Sprintf("%s: data.columns has duplicate column %q", prefix, c))
		}
		seen[c] = true
	}

	for i, row := range w.Data.Rows {
		if len(row) != len(w.Data.Columns) {
			errs = append(errs, fmt.Sprintf("%s: data.rows[%d] has %d value(s), expected %d to match columns", prefix, i, len(row), len(w.Data.Columns)))
		}
	}

	return errs
}

func validateQuerySource(prefix string, w *Widget, d *Dashboard) []string {
	var errs []string
	if job, handled, err := d.ResolveWidgetSemanticJob(w); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
		return errs
	} else if handled {
		if err := validateSemanticJob(job); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
		}
		return append(errs, encodingRefErrors(prefix, w, job)...)
	}
	if w.QueryRef == "" && w.SQL == "" && !w.HasInlineData() {
		errs = append(errs, fmt.Sprintf("%s: one of query, sql, or data is required", prefix))
	}
	if w.QueryRef != "" {
		if _, ok := d.Queries[w.QueryRef]; !ok {
			errs = append(errs, fmt.Sprintf("%s: query %q not found in queries map", prefix, w.QueryRef))
		}
	}
	return errs
}

// encodingRefErrors reports filter references on the wrong axis: x and color
// take a breakdown's dimensions, y takes a metrics filter's metrics.
func encodingRefErrors(prefix string, w *Widget, job *SemanticJob) []string {
	var errs []string
	for _, f := range w.YFields() {
		if name, ok := job.breakdownRefName(f, false); ok {
			errs = append(errs, fmt.Sprintf("%s: y.field: filter %q is a breakdown; reference it in x.field", prefix, name))
		}
	}
	for _, f := range []string{w.XField(), w.Color.FieldString()} {
		if name, ok := job.breakdownRefName(f, true); ok {
			errs = append(errs, fmt.Sprintf("%s: x.field or color.field: filter %q is a metric_picker; reference it in y.field", prefix, name))
		}
	}
	return errs
}

func validateMetricWidget(prefix string, w *Widget, d *Dashboard) []string {
	var errs []string
	if job, handled, err := d.ResolveWidgetSemanticJob(w); err != nil {
		errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
		return errs
	} else if handled {
		if err := validateSemanticJob(job); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
		}
		return errs
	}
	if w.MetricRef != "" {
		errs = append(errs, fmt.Sprintf("%s: metric %q requires a semantic model; set model on the widget or dashboard", prefix, w.MetricRef))
		return errs
	}
	if w.ValueField() == "" {
		errs = append(errs, fmt.Sprintf("%s: value is required for metric widgets", prefix))
	}
	return errs
}

var validChartTypes = map[string]bool{
	"line": true, "bar": true, "area": true, "pie": true,
	"scatter": true, "bubble": true, "combo": true, "histogram": true,
	"boxplot": true, "funnel": true, "sankey": true, "heatmap": true,
	"calendar": true, "sparkline": true, "waterfall": true, "xmr": true,
	"dumbbell": true, "gauge": true, "treemap": true, "radar": true,
	"candlestick": true, "forest": true, "vega-lite": true,
}

func validateVegaLiteSpec(prefix string, w *Widget, d *Dashboard) []string {
	var errs []string
	if len(w.Spec) == 0 {
		errs = append(errs, fmt.Sprintf("%s: spec is required for vega-lite charts", prefix))
	} else {
		if !hasVegaLiteView(w.Spec) {
			errs = append(errs, fmt.Sprintf("%s: vega-lite spec must define mark, layer, facet, concat, hconcat, vconcat, or repeat", prefix))
		}
		if rawData, ok := w.Spec["data"]; ok {
			data, ok := rawData.(map[string]any)
			if !ok || data["name"] != "dac" {
				errs = append(errs, fmt.Sprintf("%s: vega-lite spec.data must be { name: dac } when provided", prefix))
			}
			if _, ok := data["values"]; ok {
				errs = append(errs, fmt.Sprintf("%s: vega-lite spec.data.values is not allowed; use the widget query or data field", prefix))
			}
		}
		if datasets, ok := w.Spec["datasets"].(map[string]any); ok {
			if _, reserved := datasets["dac"]; reserved {
				errs = append(errs, fmt.Sprintf("%s: vega-lite spec.datasets.dac is reserved for widget query data", prefix))
			}
		}
		if hasExternalVegaDataURL(w.Spec) {
			errs = append(errs, fmt.Sprintf("%s: vega-lite data.url is not allowed; load data through DAC queries", prefix))
		}
	}
	errs = append(errs, validateQuerySource(prefix, w, d)...)
	return errs
}

func hasVegaLiteView(spec map[string]any) bool {
	for _, key := range []string{"mark", "layer", "facet", "concat", "hconcat", "vconcat", "repeat"} {
		if _, ok := spec[key]; ok {
			return true
		}
	}
	return false
}

func hasExternalVegaDataURL(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "data" {
				if data, ok := child.(map[string]any); ok {
					if _, external := data["url"]; external {
						return true
					}
				}
			}
			if hasExternalVegaDataURL(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if hasExternalVegaDataURL(child) {
				return true
			}
		}
	}
	return false
}

// dualAxisCharts are the cartesian composed charts that can render a second
// (right-side) y axis via widget.y2.
var dualAxisCharts = map[string]bool{
	"line": true, "area": true, "bar": true, "combo": true,
}

// validCurves is the allowed set for y.curve and per-series y.curves values.
var validCurves = map[string]bool{"smooth": true, "straight": true, "stepline": true}

// validDashes is the allowed set for y.dash and per-series dash values
// ('solid' is a valid per-series override that forces a solid line).
var validDashes = map[string]bool{"solid": true, "dotted": true, "dashed": true, "long-dash": true}

// isHexColor reports whether s is a #rgb or #rrggbb colour.
func isHexColor(s string) bool {
	if (len(s) != 4 && len(s) != 7) || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// validateRefAnnotations checks widget.refLines / widget.refBands: axis must be
// x or y, and a band's range must be non-empty.
func validateRefAnnotations(prefix string, w *Widget) []string {
	var errs []string
	// Reference lines/bands only render on the cartesian charts that draw them;
	// on other types they would validate but silently do nothing.
	if len(w.RefLines) > 0 || len(w.RefBands) > 0 {
		switch w.Chart {
		case "line", "area", "bar", "forest":
		default:
			errs = append(errs, fmt.Sprintf("%s: refLines/refBands are only supported on line, area, bar and forest charts, got %q", prefix, w.Chart))
		}
	}
	// xmr control limits are a single column per bound; a per-series map would be
	// silently ignored by the renderer.
	if w.Chart == "xmr" {
		if w.YMin != nil && len(w.YMin.Map) > 0 {
			errs = append(errs, fmt.Sprintf("%s: xmr yMin must be a single column, not a per-series map", prefix))
		}
		if w.YMax != nil && len(w.YMax.Map) > 0 {
			errs = append(errs, fmt.Sprintf("%s: xmr yMax must be a single column, not a per-series map", prefix))
		}
	}
	for i, l := range w.RefLines {
		if l.Axis != "x" && l.Axis != "y" {
			errs = append(errs, fmt.Sprintf("%s: refLines[%d].axis must be \"x\" or \"y\", got %q", prefix, i, l.Axis))
		}
	}
	for i, b := range w.RefBands {
		if b.Axis != "x" && b.Axis != "y" {
			errs = append(errs, fmt.Sprintf("%s: refBands[%d].axis must be \"x\" or \"y\", got %q", prefix, i, b.Axis))
		}
		if b.From == b.To {
			errs = append(errs, fmt.Sprintf("%s: refBands[%d] from and to must differ", prefix, i))
		}
	}
	return errs
}

func validateAnnotations(d *Dashboard) []string {
	var errs []string
	for _, name := range slices.Sorted(maps.Keys(d.Annotations)) {
		a := d.Annotations[name]
		prefix := fmt.Sprintf("annotation %q", name)
		if strings.TrimSpace(name) == "" {
			errs = append(errs, "annotation: name is required")
		}
		sources := 0
		for _, set := range []bool{a.SQL != "", a.QueryRef != "", a.Data != nil} {
			if set {
				sources++
			}
		}
		if sources != 1 {
			errs = append(errs, fmt.Sprintf("%s: exactly one of sql, query, or data is required", prefix))
		}
		if q, ok := d.Queries[a.QueryRef]; a.QueryRef != "" && !ok {
			errs = append(errs, fmt.Sprintf("%s: query %q not found in queries map", prefix, a.QueryRef))
		} else if ok && (q.IsSemantic() || q.SQL == "") {
			errs = append(errs, fmt.Sprintf("%s: query %q must be a SQL query", prefix, a.QueryRef))
		}
		if a.Data != nil {
			errs = append(errs, validateInlineAnnotationData(prefix, &a)...)
		}
		errs = append(errs, validateAnnotationStyle(prefix, a.AnnotationStyle)...)
		for _, category := range slices.Sorted(maps.Keys(a.Categories)) {
			errs = append(errs, validateAnnotationStyle(fmt.Sprintf("%s category %q", prefix, category), a.Categories[category])...)
		}
	}
	return errs
}

func validateInlineAnnotationData(prefix string, a *Annotation) []string {
	date, label, _ := a.Columns()
	var errs []string
	for _, column := range []string{date, label} {
		if !slices.ContainsFunc(a.Data.Columns, func(name string) bool { return strings.EqualFold(name, column) }) {
			errs = append(errs, fmt.Sprintf("%s: data has no %q column", prefix, column))
		}
	}
	for i, row := range a.Data.Rows {
		if len(row) != len(a.Data.Columns) {
			errs = append(errs, fmt.Sprintf("%s: data row %d has %d values, expected %d", prefix, i+1, len(row), len(a.Data.Columns)))
		}
	}
	return errs
}

func validateAnnotationStyle(prefix string, s AnnotationStyle) []string {
	var errs []string
	if s.Color != "" && !isHexColor(s.Color) {
		errs = append(errs, fmt.Sprintf("%s: color must be a hex colour like #7C3AED", prefix))
	}
	if s.Dash != "" && !validDashes[s.Dash] {
		errs = append(errs, fmt.Sprintf("%s: dash must be solid, dotted, dashed, or long-dash", prefix))
	}
	return errs
}

func validateWidgetAnnotations(prefix string, w *Widget, d *Dashboard) []string {
	if len(w.Annotations) == 0 {
		return nil
	}
	var errs []string
	if !w.AcceptsAnnotations() {
		errs = append(errs, fmt.Sprintf("%s: annotations are only supported on line, area, vertical bar and combo charts", prefix))
	}
	for _, name := range w.Annotations {
		if _, ok := d.Annotations[name]; !ok {
			errs = append(errs, fmt.Sprintf("%s: annotation %q is not defined in the dashboard's annotations", prefix, name))
		}
	}
	return errs
}

func validateChartWidget(prefix string, w *Widget, d *Dashboard) []string {
	var errs []string
	if w.Chart == "" {
		errs = append(errs, fmt.Sprintf("%s: chart type is required", prefix))
		return errs
	}
	if !validChartTypes[w.Chart] {
		errs = append(errs, fmt.Sprintf("%s: unknown chart type %q", prefix, w.Chart))
		return errs
	}
	if w.Chart == "vega-lite" {
		return validateVegaLiteSpec(prefix, w, d)
	}
	errs = append(errs, validateRefAnnotations(prefix, w)...)

	// Chart-wide line style lives on y; per-series overrides live on the widget
	// (widget.series), keyed by y-column.
	if w.Y != nil {
		if w.Y.Curve != "" && !validCurves[w.Y.Curve] {
			errs = append(errs, fmt.Sprintf("%s: y.curve must be smooth, straight, or stepline", prefix))
		}
		if w.Y.Dash != "" && !validDashes[w.Y.Dash] {
			errs = append(errs, fmt.Sprintf("%s: y.dash must be solid, dotted, dashed, or long-dash", prefix))
		}
	}
	for col, st := range w.Series {
		if st.Curve != "" && !validCurves[st.Curve] {
			errs = append(errs, fmt.Sprintf("%s: series[%q].curve must be smooth, straight, or stepline", prefix, col))
		}
		if st.Dash != "" && !validDashes[st.Dash] {
			errs = append(errs, fmt.Sprintf("%s: series[%q].dash must be solid, dotted, dashed, or long-dash", prefix, col))
		}
		if st.Color != "" && !isHexColor(st.Color) {
			errs = append(errs, fmt.Sprintf("%s: series[%q].color must be a hex colour like #EC4899", prefix, col))
		}
	}

	// Per-slice overrides (widget.slices) for label/value charts, keyed by label.
	for label, st := range w.Slices {
		if st.Color != "" && !isHexColor(st.Color) {
			errs = append(errs, fmt.Sprintf("%s: slices[%q].color must be a hex colour like #EC4899", prefix, label))
		}
	}

	// Second value axis (right side). Only cartesian composed charts render two
	// y axes; a right-axis column must be numeric, non-empty, and disjoint from
	// the left axis. Stacking across two axes is undefined, so reject the combo.
	if w.Y2 != nil {
		if !dualAxisCharts[w.Chart] {
			errs = append(errs, fmt.Sprintf("%s: y2 is only supported on line, area, bar, and combo charts", prefix))
		}
		if len(w.Y2Fields()) == 0 {
			errs = append(errs, fmt.Sprintf("%s: y2.field is required when y2 is set", prefix))
		}
		if w.Y2.Type != "" && w.Y2.Type != "number" {
			errs = append(errs, fmt.Sprintf("%s: y2.type must be number", prefix))
		}
		if w.Y2.Curve != "" && !validCurves[w.Y2.Curve] {
			errs = append(errs, fmt.Sprintf("%s: y2.curve must be smooth, straight, or stepline", prefix))
		}
		if w.Y2.Dash != "" && !validDashes[w.Y2.Dash] {
			errs = append(errs, fmt.Sprintf("%s: y2.dash must be solid, dotted, dashed, or long-dash", prefix))
		}
		if w.Stacked {
			errs = append(errs, fmt.Sprintf("%s: stacked cannot be combined with y2 (a second axis)", prefix))
		}
		// A horizontal bar plots its values on the x axis, so a right y axis has
		// nothing to bind to; a color pivot splits one y series into categories,
		// which has no notion of a per-column axis. Reject both rather than
		// silently ignoring y2.
		if w.Chart == "bar" && w.Horizontal != nil && *w.Horizontal {
			errs = append(errs, fmt.Sprintf("%s: y2 cannot be combined with horizontal bars", prefix))
		}
		if w.Color != nil {
			errs = append(errs, fmt.Sprintf("%s: y2 cannot be combined with color (a category split); list the right-axis columns in y2.field instead", prefix))
		}
		left := make(map[string]bool, len(w.YFields()))
		for _, f := range w.YFields() {
			left[f] = true
		}
		for _, f := range w.Y2Fields() {
			if left[f] {
				errs = append(errs, fmt.Sprintf("%s: y2 column %q also appears on the left y axis; a column belongs to one axis", prefix, f))
			}
		}
	}

	// Dimensional chart: uses dimension + metrics from a semantic model
	// instead of x/y/sql.
	if w.Dimension != "" || len(w.MetricRefs) > 0 || len(w.Dimensions) > 0 || len(w.Filters) > 0 || len(w.Segments) > 0 || len(w.Sort) > 0 || w.Model != "" {
		if job, handled, err := d.ResolveWidgetSemanticJob(w); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
			return errs
		} else if handled {
			if err := validateSemanticJob(job); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", prefix, err))
			}
			return append(errs, encodingRefErrors(prefix, w, job)...)
		}

		errs = append(errs, fmt.Sprintf("%s: dimensional charts require a semantic model; set model on the widget or dashboard", prefix))
		return errs
	}

	// A value added only to carry an inherited format doesn't satisfy "value is
	// required": validation must not depend on whether the model has formats.
	valueField := w.ValueField()
	if w.inheritedValue {
		valueField = ""
	}

	switch w.Chart {
	case "pie", "funnel", "treemap":
		// label + value columns
		if w.Label == "" {
			errs = append(errs, fmt.Sprintf("%s: label is required for %s charts", prefix, w.Chart))
		}
		if valueField == "" {
			errs = append(errs, fmt.Sprintf("%s: value is required for %s charts", prefix, w.Chart))
		}

	case "gauge":
		// value column (current); target is optional
		if valueField == "" {
			errs = append(errs, fmt.Sprintf("%s: value is required for gauge charts", prefix))
		}

	case "candlestick":
		// x + open/high/low/close
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x is required for candlestick charts", prefix))
		}
		if w.Open == "" {
			errs = append(errs, fmt.Sprintf("%s: open is required for candlestick charts", prefix))
		}
		if w.High == "" {
			errs = append(errs, fmt.Sprintf("%s: high is required for candlestick charts", prefix))
		}
		if w.Low == "" {
			errs = append(errs, fmt.Sprintf("%s: low is required for candlestick charts", prefix))
		}
		if w.Close == "" {
			errs = append(errs, fmt.Sprintf("%s: close is required for candlestick charts", prefix))
		}

	case "sankey":
		// source + target + value columns
		if w.Source == "" {
			errs = append(errs, fmt.Sprintf("%s: source is required for sankey charts", prefix))
		}
		if w.Target == "" {
			errs = append(errs, fmt.Sprintf("%s: target is required for sankey charts", prefix))
		}
		if valueField == "" {
			errs = append(errs, fmt.Sprintf("%s: value is required for sankey charts", prefix))
		}

	case "heatmap":
		// x + y + value
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x is required for heatmap charts", prefix))
		}
		if len(w.YFields()) == 0 {
			errs = append(errs, fmt.Sprintf("%s: y is required for heatmap charts", prefix))
		}
		if valueField == "" {
			errs = append(errs, fmt.Sprintf("%s: value is required for heatmap charts", prefix))
		}

	case "calendar":
		// x (date) + value
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x (date column) is required for calendar charts", prefix))
		}
		if valueField == "" {
			errs = append(errs, fmt.Sprintf("%s: value is required for calendar charts", prefix))
		}

	case "histogram":
		// x (column to bin)
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x is required for histogram charts", prefix))
		}

	case "bubble":
		// x + y + size
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x is required for bubble charts", prefix))
		}
		if len(w.YFields()) == 0 {
			errs = append(errs, fmt.Sprintf("%s: y is required for bubble charts", prefix))
		}
		if w.Size == "" {
			errs = append(errs, fmt.Sprintf("%s: size is required for bubble charts", prefix))
		}

	default:
		// line, bar, area, scatter, combo, sparkline, waterfall, xmr, dumbbell, boxplot, radar
		// all need x + y
		if w.XField() == "" {
			errs = append(errs, fmt.Sprintf("%s: x is required for %s charts", prefix, w.Chart))
		}
		if len(w.YFields()) == 0 {
			errs = append(errs, fmt.Sprintf("%s: y is required for %s charts", prefix, w.Chart))
		}
	}

	if w.Color != nil {
		if w.Color.Field == "" {
			errs = append(errs, fmt.Sprintf("%s: color.field is required", prefix))
		}
		if w.Chart != "bar" && w.Chart != "line" && w.Chart != "area" {
			errs = append(errs, fmt.Sprintf("%s: color is only valid on bar, line, or area charts", prefix))
		}
		if len(w.YFields()) > 1 {
			errs = append(errs, fmt.Sprintf("%s: color with multiple y fields is not supported", prefix))
		}
	}
	if w.Stacked && w.Chart != "bar" {
		errs = append(errs, fmt.Sprintf("%s: stacked is only valid on bar charts", prefix))
	}
	if w.Stacked && w.Color == nil {
		errs = append(errs, fmt.Sprintf("%s: stacked requires color — return one row per category (long format) and set color: { field: <category column> }", prefix))
	}
	if w.Normalized && !w.Stacked {
		errs = append(errs, fmt.Sprintf("%s: normalized requires stacked: true", prefix))
	}
	if w.Normalized && w.Chart != "bar" {
		errs = append(errs, fmt.Sprintf("%s: normalized is only valid on bar charts", prefix))
	}
	if w.Horizontal != nil && *w.Horizontal && w.Chart != "bar" && w.Chart != "funnel" && w.Chart != "forest" {
		errs = append(errs, fmt.Sprintf("%s: horizontal is only valid on bar, funnel and forest charts", prefix))
	}
	if w.ShowValues && w.Chart != "heatmap" {
		errs = append(errs, fmt.Sprintf("%s: showValues is only valid on heatmap charts", prefix))
	}
	if cs := w.ColorScale; cs != nil {
		if w.Chart != "heatmap" {
			errs = append(errs, fmt.Sprintf("%s: colorScale is only valid on heatmap charts", prefix))
		}
		if len(cs.BackgroundColor) < 2 {
			errs = append(errs, fmt.Sprintf("%s: colorScale.backgroundColor needs at least 2 colors", prefix))
		}
		if len(cs.Range) > 0 && len(cs.Range) != len(cs.BackgroundColor) {
			errs = append(errs, fmt.Sprintf("%s: colorScale.range needs one anchor per color (%d colors, %d anchors)", prefix, len(cs.BackgroundColor), len(cs.Range)))
		}
		if cs.Unit != "" && cs.Unit != "absolute" && cs.Unit != "percent" && cs.Unit != "percentile" {
			errs = append(errs, fmt.Sprintf("%s: colorScale.unit must be absolute, percent or percentile", prefix))
		}
	}

	return errs
}

func validateSemanticNamedQuery(d *Dashboard, q Query) error {
	model, _, err := d.ResolveSemanticModel(q.Model)
	if err != nil {
		return err
	}
	if model == nil {
		return fmt.Errorf("semantic model is required")
	}
	return validateSemanticJob(&SemanticJob{
		Model:      model,
		Connection: q.Connection,
		Query:      semanticQueryFromNamedQuery(q),
		Models:     d.semanticModels,
		Breakdowns: d.breakdowns(),
	})
}

func validateSemanticJob(job *SemanticJob) error {
	engine, err := sem.NewEngineWithModels(job.Model, job.Models)
	if err != nil {
		return err
	}
	// A breakdown fills only dimensions and sort; a metrics filter only metrics.
	for _, m := range job.Query.Metrics {
		if name, ok := job.breakdownRefName(m, false); ok {
			return fmt.Errorf("metrics: filter %q is a breakdown; reference it in dimensions", name)
		}
	}
	for _, d := range job.Query.Dimensions {
		if name, ok := job.breakdownRefName(d.Name, true); ok {
			return fmt.Errorf("dimensions: filter %q is a metric_picker; reference it in metrics", name)
		}
	}
	for _, s := range job.Query.Sort {
		if name, ok := job.breakdownRefName(s.Name, true); ok {
			return fmt.Errorf("sort: filter %q is a metric_picker; sort by a metric instead", name)
		}
	}
	// Check every option of each referenced breakdown or metrics filter.
	for _, values := range job.optionSelections() {
		query, err := job.ExpandQuery(job.Query, values)
		if err != nil {
			return err
		}
		if _, err = engine.GenerateSQL(&query); err != nil {
			return selectionError(values, err)
		}
	}
	return nil
}

// selectionError names the filter options that produced err.
func selectionError(values map[string]any, err error) error {
	if len(values) == 0 {
		return err
	}
	var options []string
	for _, name := range slices.Sorted(maps.Keys(values)) {
		options = append(options, fmt.Sprintf("%s=%q", name, values[name]))
	}
	return fmt.Errorf("filter options %s: %w", strings.Join(options, ", "), err)
}

var validFormatOps = map[string]bool{
	CondIsEmpty: true, CondIsNotEmpty: true,
	CondTextContains: true, CondTextNotContains: true, CondTextStartsWith: true,
	CondTextEndsWith: true, CondTextIsExactly: true,
	CondDateIs: true, CondDateBefore: true, CondDateAfter: true,
	CondGreaterThan: true, CondGreaterThanOrEqual: true, CondLessThan: true,
	CondLessThanOrEqual: true, CondIsEqualTo: true, CondIsNotEqualTo: true,
	CondIsBetween: true, CondIsNotBetween: true,
}

// validPivotAggregations are the allowed pivot summarize functions.
var validPivotAggregations = map[string]bool{
	"sum": true, "counta": true, "count": true, "countunique": true,
	"average": true, "max": true, "min": true, "median": true,
	"product": true, "stdev": true, "stdevp": true, "var": true, "varp": true,
}

// validatePivot checks a pivot_table widget's pivot config.
func validatePivot(prefix string, w *Widget, errs *[]string) {
	p := w.Pivot
	if p == nil {
		return
	}
	if w.Type != WidgetTypePivotTable {
		*errs = append(*errs, fmt.Sprintf("%s: pivot is only valid on pivot_table widgets", prefix))
		return
	}
	validatePivotAxis(prefix, "rows", p.Rows, errs)
	validatePivotAxis(prefix, "columns", p.Columns, errs)
	// A field can't be on both axes (near-empty diagonal).
	rowFields := map[string]bool{}
	for _, f := range p.Rows {
		rowFields[f.Field] = true
	}
	for _, f := range p.Columns {
		if f.Field != "" && rowFields[f.Field] {
			*errs = append(*errs, fmt.Sprintf("%s: pivot field %q can't be in both rows and columns", prefix, f.Field))
		}
	}
	if len(p.Values) == 0 {
		*errs = append(*errs, fmt.Sprintf("%s: pivot.values must list at least one value", prefix))
	}
	for i, v := range p.Values {
		if v.Field == "" {
			*errs = append(*errs, fmt.Sprintf("%s: pivot.values[%d].field is required", prefix, i))
		}
		if v.Summarize != "" && !validPivotAggregations[v.Summarize] {
			*errs = append(*errs, fmt.Sprintf("%s: pivot.values[%d].summarize %q is invalid (expected one of sum, counta, count, countunique, average, max, min, median, product, stdev, stdevp, var, varp)", prefix, i, v.Summarize))
		}
		// A value's format uses the same layers as a table column.
		for j, layer := range v.Format {
			validateFormatLayer(fmt.Sprintf("%s: pivot.values[%d].format[%d]", prefix, i, j), layer, true, errs)
		}
	}
}

// validatePivotAxis checks one nested axis (rows or columns) of a pivot config.
func validatePivotAxis(prefix, axis string, fields []PivotField, errs *[]string) {
	seen := map[string]bool{}
	for i, f := range fields {
		if f.Field == "" {
			*errs = append(*errs, fmt.Sprintf("%s: pivot.%s[%d].field is required", prefix, axis, i))
		} else if seen[f.Field] {
			*errs = append(*errs, fmt.Sprintf("%s: pivot.%s field %q is listed more than once", prefix, axis, f.Field))
		} else {
			seen[f.Field] = true
		}
		if f.Order != "" && f.Order != "asc" && f.Order != "desc" {
			*errs = append(*errs, fmt.Sprintf("%s: pivot.%s[%d].order must be asc or desc", prefix, axis, i))
		}
	}
}

func validateTableColumnGroups(prefix string, w *Widget, errs *[]string) {
	previousGroup := ""
	for _, col := range w.Columns {
		cp := fmt.Sprintf("%s: column %q", prefix, col.Name)
		if col.Group == "" {
			if col.Collapsed != nil {
				*errs = append(*errs, cp+".collapsed: requires group")
			}
			previousGroup = ""
			continue
		}
		if w.Type != WidgetTypeTable {
			*errs = append(*errs, cp+".group: only supported on plain tables")
		}
		if strings.TrimSpace(col.Group) == "" {
			*errs = append(*errs, cp+".group: must not be blank")
		}
		if col.Group == previousGroup && col.Hidden {
			*errs = append(*errs, cp+".hidden: only allowed on the first column of its group block")
		}
		if col.Group == previousGroup && col.Collapsed != nil {
			*errs = append(*errs, cp+".collapsed: only allowed on the first column of its group block")
		}
		if col.Group == previousGroup && col.Frozen != nil {
			*errs = append(*errs, cp+".frozen: only allowed on the first column of its group block")
		}
		previousGroup = col.Group
	}
}

func validateTableColumns(prefix string, w *Widget, errs *[]string) {
	names := make(map[string]bool, len(w.Columns))
	sparklines := make(map[string]bool)
	for _, c := range w.Columns {
		names[c.Name] = true
		if c.Type == "sparkline" {
			sparklines[c.Name] = true
		}
	}
	for _, c := range w.Columns {
		cp := fmt.Sprintf("%s: column %q", prefix, c.Name)
		if c.Like != "" {
			if c.Like == c.Name {
				*errs = append(*errs, cp+".like: cannot reference itself")
			} else if !names[c.Like] {
				*errs = append(*errs, fmt.Sprintf("%s.like: references unknown column %q", cp, c.Like))
			} else if sparklines[c.Like] {
				*errs = append(*errs, fmt.Sprintf("%s.like: cannot reference sparkline column %q", cp, c.Like))
			}
		}
		if c.Align != "" && c.Align != "left" && c.Align != "center" && c.Align != "right" {
			*errs = append(*errs, fmt.Sprintf("%s.align: must be left, center, or right", cp))
		}
		if c.Border != "" {
			if w.Type == WidgetTypePivotTable {
				*errs = append(*errs, cp+".border: not supported on pivot tables")
			} else if c.Border != "left" && c.Border != "right" && c.Border != "both" {
				*errs = append(*errs, fmt.Sprintf("%s.border: must be left, right, or both", cp))
			}
		}
		if c.Frozen != nil && *c.Frozen && w.Type == WidgetTypePivotTable {
			*errs = append(*errs, cp+".frozen: not supported on pivot tables")
		}
		if c.Type != "" {
			if c.Type != "text" && c.Type != "image" && c.Type != "sparkline" {
				*errs = append(*errs, fmt.Sprintf("%s.type: must be text, image, or sparkline", cp))
			} else if c.Type != "text" && w.Type == WidgetTypePivotTable {
				*errs = append(*errs, fmt.Sprintf("%s.type: %s not supported on pivot tables", cp, c.Type))
			}
		}
		if (c.X != nil || c.Y != nil) && c.Type != "sparkline" {
			*errs = append(*errs, cp+".x/y: only supported when type is sparkline")
		}
		if c.Type == "sparkline" {
			validateSparklineEncoding(cp+".x", c.X, false, errs)
			validateSparklineEncoding(cp+".y", c.Y, true, errs)
			// A series has no single value to color by.
			if len(c.Format) > 0 || c.Like != "" {
				*errs = append(*errs, cp+": format and like are not supported on sparkline columns")
			}
		}
		for i, layer := range c.Format {
			lp := fmt.Sprintf("%s.format[%d]", cp, i)
			validateFormatLayer(lp, layer, false, errs)
			for _, ref := range formatValueColumns(layer.Value) {
				if sparklines[ref] {
					*errs = append(*errs, fmt.Sprintf("%s.value: cannot compare against sparkline column %q", lp, ref))
				}
			}
		}
	}
}

// formatValueColumns returns the column names a rule value references via
// `{column: X}`, either directly or inside a [low, high] pair.
func formatValueColumns(v any) []string {
	var refs []string
	add := func(item any) {
		if m, ok := item.(map[string]any); ok {
			if name, ok := m["column"].(string); ok {
				refs = append(refs, name)
			}
		}
	}
	if list, ok := v.([]any); ok {
		for _, item := range list {
			add(item)
		}
	} else {
		add(v)
	}
	return refs
}

func validateSparklineEncoding(prefix string, enc *AxisEncoding, y bool, errs *[]string) {
	if enc == nil {
		*errs = append(*errs, prefix+": is required when type is sparkline")
		return
	}
	if len(enc.FieldList()) != 1 {
		*errs = append(*errs, prefix+".field: must be one point field name")
	}
	if y {
		if enc.Type != "" && enc.Type != "number" {
			*errs = append(*errs, prefix+".type: must be number")
		}
	} else {
		if enc.Type != "" && enc.Type != "number" && enc.Type != "date" && enc.Type != "category" {
			*errs = append(*errs, prefix+".type: must be number, date, or category")
		}
		if enc.BeginAtZero != nil {
			*errs = append(*errs, prefix+".beginAtZero: only supported on y")
		}
	}
	if enc.Title != "" || enc.Markers != nil || enc.Curve != "" || enc.Dash != "" {
		*errs = append(*errs, prefix+": table sparklines support only field, type, format, and y.beginAtZero")
	}
}

// validateFormatLayer checks one entry of a column's `format` list. A layer is
// either a condition (`if` set) or a base gradient/flat fill (no `if`).
func validateFormatLayer(prefix string, l FormatLayer, pivot bool, errs *[]string) {
	if l.If != "" {
		if !validFormatOps[l.If] {
			*errs = append(*errs, fmt.Sprintf("%s.if: unknown operator %q", prefix, l.If))
		} else {
			switch l.If {
			case CondIsEmpty, CondIsNotEmpty:
				// No value expected.
			case CondIsBetween, CondIsNotBetween:
				if !isPairValue(l.Value) {
					*errs = append(*errs, fmt.Sprintf("%s: %q requires a two-element value list [low, high]", prefix, l.If))
				}
			default:
				if l.Value == nil {
					*errs = append(*errs, fmt.Sprintf("%s: %q requires a value", prefix, l.If))
				}
			}
		}
	}

	// A gradient is an array backgroundColor (needs >= 2 colors); a string is a flat/single fill.
	colors, isGradient := l.BackgroundColor.([]interface{})
	if isGradient && len(colors) < 2 {
		*errs = append(*errs, fmt.Sprintf("%s.backgroundColor: a gradient needs at least 2 colors (use a single string for a flat fill)", prefix))
	}

	// range/unit describe a gradient's anchors and only apply to a gradient.
	if len(l.Range) > 0 || l.Unit != "" {
		if !isGradient {
			*errs = append(*errs, fmt.Sprintf("%s.range: requires a gradient (a backgroundColor list)", prefix))
		} else {
			if l.Unit != "" && l.Unit != "absolute" && l.Unit != "percent" && l.Unit != "percentile" {
				*errs = append(*errs, fmt.Sprintf("%s.unit: unknown unit %q (expected absolute, percent, or percentile)", prefix, l.Unit))
			}
			if len(l.Range) > 0 && len(l.Range) != len(colors) {
				*errs = append(*errs, fmt.Sprintf("%s.range: has %d anchors but the gradient has %d colors (must match)", prefix, len(l.Range), len(colors)))
			}
			if l.Unit == "percent" || l.Unit == "percentile" {
				for _, v := range l.Range {
					if v < 0 || v > 100 {
						*errs = append(*errs, fmt.Sprintf("%s.range: %s anchors must be between 0 and 100", prefix, l.Unit))
						break
					}
				}
			}
		}
	}

	// scaleBy is a pivot gradient's normalisation domain; only pivot values read it.
	if l.ScaleBy != "" {
		if !pivot {
			*errs = append(*errs, fmt.Sprintf("%s.scaleBy: only valid on pivot value formats", prefix))
		} else if l.ScaleBy != "all" && l.ScaleBy != "row" && l.ScaleBy != "column" {
			*errs = append(*errs, fmt.Sprintf("%s.scaleBy: unknown value %q (expected all, row, or column)", prefix, l.ScaleBy))
		} else if !isGradient {
			*errs = append(*errs, fmt.Sprintf("%s.scaleBy: requires a gradient (a backgroundColor list)", prefix))
		}
	}

	if !l.Bold && !l.Italic && !l.Underline && !l.Strikethrough && l.TextColor == "" && l.BackgroundColor == nil {
		*errs = append(*errs, fmt.Sprintf("%s: a layer needs at least one style (backgroundColor, textColor, bold, italic, underline, strikethrough)", prefix))
	}
}

func isPairValue(v any) bool {
	arr, ok := v.([]interface{})
	return ok && len(arr) == 2
}

// ValidateSparklineSeries checks limit and each model sparkline's x and y.
func (w *Widget) ValidateSparklineSeries(d *Dashboard) error {
	if !slices.ContainsFunc(w.Columns, func(c TableColumn) bool { return c.Type == "sparkline" || c.Limit != 0 }) {
		return nil
	}
	var model *sem.Model
	var engine *sem.Engine
	var dims []sem.DimensionRef // without breakdowns, which vary by selection
	job, handled, err := d.ResolveWidgetSemanticJob(w)
	if err == nil && handled && !w.HasInlineData() && w.Type == WidgetTypeTable {
		if engine, err = sem.NewEngineWithModels(job.Model, job.Models); err != nil {
			return err
		}
		model = job.Model
		dims = slices.DeleteFunc(slices.Clone(job.Query.Dimensions), func(d sem.DimensionRef) bool { return strings.Contains(d.Name, "{{") })
	}
	// returned reports whether the table query may return a column, such as a metric that already builds an array.
	returned := func(name string) bool {
		return len(dims) < len(job.Query.Dimensions) ||
			slices.ContainsFunc(job.Query.Metrics, func(m string) bool {
				return strings.EqualFold(m, name) || slices.ContainsFunc(job.optionMetrics(m), func(o string) bool { return strings.EqualFold(o, name) })
			}) ||
			slices.ContainsFunc(dims, func(d sem.DimensionRef) bool {
				return strings.EqualFold(d.Name, name) || strings.HasSuffix(strings.ToLower(d.Name), "."+strings.ToLower(name))
			})
	}
	for _, c := range w.Columns {
		by, metric, ok := c.SeriesQuery(model)
		if c.Limit != 0 && (!ok || c.Limit < 0 || c.Limit > MaxSparklinePoints) {
			return fmt.Errorf("column %q: limit must be 1-%d, on a semantic table sparkline whose y.field is a model metric", c.Name, MaxSparklinePoints)
		}
		if !ok {
			if model != nil && c.Type == "sparkline" && !returned(c.Name) {
				return fmt.Errorf("column %q: sparkline needs y.field to be a model metric and x.field one dimension", c.Name)
			}
			continue
		}
		if _, err := engine.GenerateSeriesSQL(&sem.Query{Dimensions: dims, Metrics: []string{metric}}, by, []string{metric}, 0, false); err != nil {
			return fmt.Errorf("column %q: %w", c.Name, err)
		}
	}
	return nil
}

// ValidateStriped checks a table's striped option: a boolean or {color}.
func (w *Widget) ValidateStriped() error {
	switch value := w.Striped.(type) {
	case nil, bool:
	case map[string]interface{}:
		for key, v := range value {
			if key != "color" {
				return fmt.Errorf("unknown striped setting: %s", key)
			}
			if text, ok := v.(string); !ok || !isHexColor(text) {
				return fmt.Errorf("striped.color must be a hex colour like #F5FAFF")
			}
		}
	default:
		return fmt.Errorf("striped must be a boolean or {color}")
	}
	return nil
}

// ValidateGrandTotal checks the option and the metrics used by a semantic table.
func (w *Widget) ValidateGrandTotal(d *Dashboard) error {
	switch value := w.GrandTotal.(type) {
	case nil, bool:
	case map[string]interface{}:
		for key, v := range value {
			text, ok := v.(string)
			switch key {
			case "label":
				if !ok {
					return fmt.Errorf("grandTotal.label must be a string")
				}
			case "color":
				if !ok || !isHexColor(text) {
					return fmt.Errorf("grandTotal.color must be a hex colour like #FEF3C7")
				}
			case "pin":
				if text != "top" && text != "bottom" {
					return fmt.Errorf("grandTotal.pin must be top or bottom")
				}
			default:
				return fmt.Errorf("unknown grandTotal setting: %s", key)
			}
		}
	default:
		return fmt.Errorf("grandTotal must be a boolean or {label, color, pin}")
	}
	if !w.GrandTotalEnabled() {
		return nil
	}
	if w.Type != WidgetTypeTable {
		return fmt.Errorf("grandTotal is only supported on semantic-model plain tables")
	}
	job, handled, err := d.ResolveWidgetSemanticJob(w)
	if err != nil {
		return err
	}
	if !handled || w.HasInlineData() {
		return fmt.Errorf("grandTotal requires a semantic-model query; SQL and inline data are not supported")
	}
	if len(job.Query.Metrics) == 0 {
		return fmt.Errorf("grandTotal requires at least one semantic metric")
	}
	engine, err := sem.NewEngineWithModels(job.Model, job.Models)
	if err != nil {
		return err
	}
	for _, values := range job.optionSelections() {
		metrics, err := job.expandMetrics(job.Query.Metrics, values)
		if err != nil {
			return err
		}
		if _, err = engine.GenerateGrandTotalSQL(&sem.Query{Metrics: metrics}); err != nil {
			return selectionError(values, err)
		}
	}
	return nil
}

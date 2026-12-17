package dashboard

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	sem "github.com/bruin-data/bruin/semantic-engine"
)

type SemanticJob struct {
	Model      *sem.Model
	ModelName  string
	Connection string
	Query      sem.Query
	// Models is the full set of semantic models in the project, keyed by name.
	// It is passed to the engine so queries can reference dimensions on joined
	// models (e.g. "customers.country").
	Models map[string]*sem.Model
	// Breakdowns maps breakdown filter names to their options.
	Breakdowns map[string][]BreakdownOption
}

func (d *Dashboard) ResolveWidgetSemanticJob(w *Widget) (*SemanticJob, bool, error) {
	if w.QueryRef != "" {
		q, ok := d.Queries[w.QueryRef]
		if !ok || !q.IsSemantic() {
			return nil, false, nil
		}
		model, modelName, err := d.ResolveSemanticModel(q.Model)
		if err != nil {
			return nil, false, err
		}
		if model == nil {
			return nil, false, fmt.Errorf("named query %q does not specify a semantic model", w.QueryRef)
		}
		conn := q.Connection
		if conn == "" {
			conn = d.Connection
		}
		// A table's own top rows (sort, limit) win over the named query's, for that table only.
		query := semanticQueryFromNamedQuery(q)
		if len(w.Sort) > 0 {
			query.Sort = toSemanticSorts(w.Sort)
		}
		if w.Limit > 0 {
			query.Limit = w.Limit
		}
		return &SemanticJob{
			Model:      model,
			ModelName:  modelName,
			Connection: conn,
			Query:      query,
			Models:     d.semanticModels,
			Breakdowns: d.breakdowns(),
		}, true, nil
	}

	hasModelContext := w.Model != "" || d.Model != ""
	// On a SQL widget, sort orders its own query (top rows) and does not make
	// it semantic; the other semantic fields still do.
	usesDirectSemantic := hasModelContext && (w.MetricRef != "" ||
		len(w.Dimensions) > 0 || w.Dimension != "" || w.Granularity != "" ||
		len(w.MetricRefs) > 0 || len(w.Filters) > 0 || len(w.Segments) > 0 || (len(w.Sort) > 0 && w.SQL == ""))
	if !usesDirectSemantic {
		return nil, false, nil
	}

	model, modelName, err := d.ResolveSemanticModel(w.Model)
	if err != nil {
		return nil, false, err
	}
	if model == nil {
		return nil, false, fmt.Errorf("widget %q does not specify a semantic model", w.Name)
	}

	conn := w.Connection
	if conn == "" {
		conn = d.Connection
	}

	return &SemanticJob{
		Model:      model,
		ModelName:  modelName,
		Connection: conn,
		Query:      semanticQueryFromWidget(w),
		Models:     d.semanticModels,
		Breakdowns: d.breakdowns(),
	}, true, nil
}

func (d *Dashboard) breakdowns() map[string][]BreakdownOption {
	out := map[string][]BreakdownOption{}
	for _, f := range d.Filters {
		if (f.Type == "breakdown" || f.Type == "metric_picker") && f.Options != nil {
			out[f.Name] = f.Options.Breakdown
		}
	}
	return out
}

var breakdownRef = regexp.MustCompile(`^\{\{\s*filters\.(\w+)\s*\}\}$`)

// breakdownRefName returns the filter a name like "{{ filters.geo }}" refers to:
// a metrics filter when metrics is true, otherwise a breakdown filter. Any other
// name stays literal, so the engine rejects a reference to the wrong filter type.
func (j *SemanticJob) breakdownRefName(name string, metrics bool) (string, bool) {
	m := breakdownRef.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return "", false
	}
	// Validation keeps metrics options to metrics and breakdown options to dimensions.
	options := j.Breakdowns[m[1]]
	return m[1], len(options) > 0 && (len(options[0].Metrics) > 0) == metrics
}

// selectedOption returns the option selected for the filter that ref names.
// ok is false when ref is not a reference; an empty selection returns nil.
func (j *SemanticJob) selectedOption(ref string, metrics bool, values map[string]any) (option *BreakdownOption, ok bool, err error) {
	name, ok := j.breakdownRefName(ref, metrics)
	if !ok {
		return nil, false, nil
	}
	label, _ := values[name].(string)
	if label == "" {
		return nil, true, nil
	}
	i := slices.IndexFunc(j.Breakdowns[name], func(o BreakdownOption) bool { return o.Label == label })
	if i < 0 {
		return nil, true, fmt.Errorf("filter %q: %q is not an option", name, label)
	}
	return &j.Breakdowns[name][i], true, nil
}

// expandBreakdowns replaces each reference in dims with the selected option's
// dimensions, keeping list order and skipping duplicates. An empty selection
// drops the reference.
func (j *SemanticJob) expandBreakdowns(dims []sem.DimensionRef, values map[string]any) ([]sem.DimensionRef, error) {
	var out []sem.DimensionRef
	add := func(ref sem.DimensionRef) {
		if !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	for _, dim := range dims {
		option, ok, err := j.selectedOption(dim.Name, false, values)
		if err != nil {
			return nil, err
		}
		if !ok {
			add(dim)
			continue
		}
		if option == nil {
			continue
		}
		for _, d := range option.Dimensions {
			ref, err := sem.ParseDimensionRef(d)
			if err != nil {
				return nil, err
			}
			add(ref)
		}
	}
	return out, nil
}

// expandMetrics replaces each reference in metrics with the selected option's
// metrics, keeping list order and skipping duplicates. An empty selection
// drops the reference.
func (j *SemanticJob) expandMetrics(metrics []string, values map[string]any) ([]string, error) {
	var out []string
	add := func(metric string) {
		if !slices.Contains(out, metric) {
			out = append(out, metric)
		}
	}
	for _, metric := range metrics {
		option, ok, err := j.selectedOption(metric, true, values)
		if err != nil {
			return nil, err
		}
		if !ok {
			add(metric)
			continue
		}
		if option != nil {
			for _, m := range option.Metrics {
				add(m)
			}
		}
	}
	return out, nil
}

// optionMetrics lists every metric a metrics filter reference can select, or
// nil when field is not one.
func (j *SemanticJob) optionMetrics(field string) []string {
	name, ok := j.breakdownRefName(field, true)
	if !ok {
		return nil
	}
	var metrics []string
	for _, option := range j.Breakdowns[name] {
		for _, m := range option.Metrics {
			if !slices.Contains(metrics, m) {
				metrics = append(metrics, m)
			}
		}
	}
	return metrics
}

// optionSelections returns filter values that select every option of each
// breakdown or metrics filter the query references, one option at a time,
// with the other referenced filters on their first option.
func (j *SemanticJob) optionSelections() []map[string]any {
	var names []string
	add := func(ref string, metrics bool) {
		if name, ok := j.breakdownRefName(ref, metrics); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, m := range j.Query.Metrics {
		add(m, true)
	}
	for _, d := range j.Query.Dimensions {
		add(d.Name, false)
	}
	for _, s := range j.Query.Sort {
		add(s.Name, false)
	}
	base := map[string]any{}
	for _, name := range names {
		base[name] = j.Breakdowns[name][0].Label
	}
	selections := []map[string]any{base}
	for _, name := range names {
		for _, option := range j.Breakdowns[name][1:] {
			values := maps.Clone(base)
			values[name] = option.Label
			selections = append(selections, values)
		}
	}
	return selections
}

// SeriesQuery returns a model sparkline's x dimension and y metric; ok is false otherwise.
func (c TableColumn) SeriesQuery(model *sem.Model) (by sem.DimensionRef, metric string, ok bool) {
	xs, ys := c.X.FieldList(), c.Y.FieldList()
	if c.Type != "sparkline" || model == nil || len(xs) != 1 || len(ys) != 1 ||
		!slices.ContainsFunc(model.Metrics, func(m sem.Metric) bool { return m.Name == ys[0] }) ||
		slices.ContainsFunc(model.Metrics, func(m sem.Metric) bool { return strings.EqualFold(m.Name, c.Name) }) ||
		slices.ContainsFunc(model.Dimensions, func(d sem.Dimension) bool { return strings.EqualFold(d.Name, c.Name) }) {
		return sem.DimensionRef{}, "", false
	}
	name, granularity, _ := strings.Cut(xs[0], ":")
	return sem.DimensionRef{Name: strings.TrimSpace(name), Granularity: strings.TrimSpace(granularity)}, ys[0], true
}

func (c TableColumn) SeriesLimit() int {
	if c.Limit > 0 {
		return c.Limit
	}
	return MaxSparklinePoints
}

const MaxSparklinePoints = 100

// ExpandQuery expands breakdown and metrics filter references: in dimensions
// and sort to the selected option's dimensions, in metrics to its metrics.
func (j *SemanticJob) ExpandQuery(q sem.Query, values map[string]any) (sem.Query, error) {
	var err error
	if q.Dimensions, err = j.expandBreakdowns(q.Dimensions, values); err != nil {
		return q, err
	}
	if q.Metrics, err = j.expandMetrics(q.Metrics, values); err != nil {
		return q, err
	}
	sorts := q.Sort
	q.Sort = nil
	for _, s := range sorts {
		refs, err := j.expandBreakdowns([]sem.DimensionRef{{Name: s.Name}}, values)
		if err != nil {
			return q, err
		}
		for _, ref := range refs {
			q.Sort = append(q.Sort, sem.SortSpec{Name: ref.Name, Direction: s.Direction})
		}
	}
	return q, nil
}

func semanticQueryFromNamedQuery(q Query) sem.Query {
	return sem.Query{
		Dimensions: toSemanticDimensionRefs(q.Dimensions),
		Metrics:    append([]string(nil), q.Metrics...),
		Filters:    toSemanticFilters(q.Filters),
		Segments:   append([]string(nil), q.Segments...),
		Sort:       toSemanticSorts(q.Sort),
		Limit:      q.Limit,
	}
}

func semanticQueryFromWidget(w *Widget) sem.Query {
	dimensions := toSemanticDimensionRefs(w.Dimensions)
	if len(dimensions) == 0 && w.Dimension != "" {
		dimensions = []sem.DimensionRef{{
			Name:        w.Dimension,
			Granularity: w.Granularity,
		}}
	}

	metrics := append([]string(nil), w.MetricRefs...)
	if len(metrics) == 0 && w.MetricRef != "" {
		metrics = []string{w.MetricRef}
	}

	return sem.Query{
		Dimensions: dimensions,
		Metrics:    metrics,
		Filters:    toSemanticFilters(w.Filters),
		Segments:   append([]string(nil), w.Segments...),
		Sort:       toSemanticSorts(w.Sort),
		Limit:      w.Limit,
	}
}

func toSemanticDimensionRefs(refs []SemanticDimensionRef) []sem.DimensionRef {
	if len(refs) == 0 {
		return nil
	}
	out := make([]sem.DimensionRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, sem.DimensionRef{
			Name:        ref.Name,
			Granularity: ref.Granularity,
		})
	}
	return out
}

func toSemanticFilters(filters []SemanticQueryFilter) []sem.Filter {
	if len(filters) == 0 {
		return nil
	}
	out := make([]sem.Filter, 0, len(filters))
	for _, filter := range filters {
		out = append(out, sem.Filter{
			Dimension:  filter.Dimension,
			Operator:   filter.Operator,
			Value:      filter.Value,
			Expression: filter.Expression,
		})
	}
	return out
}

func toSemanticSorts(sortSpecs []SemanticSort) []sem.SortSpec {
	if len(sortSpecs) == 0 {
		return nil
	}
	out := make([]sem.SortSpec, 0, len(sortSpecs))
	for _, sort := range sortSpecs {
		out = append(out, sem.SortSpec{
			Name:      sort.Name,
			Direction: sort.Direction,
		})
	}
	return out
}

// ResolveFilterSemanticJob uses the same engine and model aliases as widgets.
func (d *Dashboard) ResolveFilterSemanticJob(options *FilterOptions) (*SemanticJob, error) {
	w := &Widget{
		Dimension:  options.Dimension,
		Connection: options.Connection,
		Sort:       []SemanticSort{{Name: options.Dimension, Direction: "asc"}},
	}
	if options.Metric != nil {
		w.MetricRef = cmp.Or(options.Metric.Name, options.Metric.Field)
	}
	job, _, err := d.ResolveWidgetSemanticJob(w)
	if err == nil && job == nil {
		err = fmt.Errorf("options.dimension requires a semantic model")
	}
	return job, err
}

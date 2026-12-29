---
name: create-dashboard
description: Create DAC dashboards by writing YAML or TSX dashboard definition files. Use when the user wants to create, modify, review, or understand DAC dashboards, widgets, filters, SQL queries, semantic models, or CLI validation workflows.
argument-hint: "[dashboard request]"
version: 18
---

# Create Dashboard

Use this skill to create or modify DAC dashboard projects.

DAC projects define dashboards as code and run queries through Bruin connections. Dashboards can use direct SQL or the semantic layer. Semantic widgets reference models, dimensions, metrics, and segments; DAC compiles them to SQL in the backend.

## Validation Workflow — Read Before Editing

`dac check` runs every widget's query against the live database and scales with total widget count. Pick the cheapest tool that proves the change is correct:

| Change you just made | Run this | Why |
|---|---|---|
| UI-only — `chart` type, `col`, labels, `value` formatting, colors, text/markdown, divider/image, theme, row order | nothing | No query changed. `dac serve` live-reloads instantly in the browser. |
| One widget's SQL, `query:` ref, or column mapping | `dac query --dir ./dashboards --dashboard "X" --widget "Y"` | Executes only that one query. |
| Filters, named queries, metrics/dimensions wiring, `col` sums, new widget skeletons | `dac validate --dir ./dashboards` | Structural check, no SQL executed. |
| End-of-task sweep, or many widgets changed at once | `dac check --dir ./dashboards` | Full execution. Slow — only run once when you think you're done. |

Default to no command for UI tweaks, `dac query --widget` for per-widget SQL checks, and `dac check` for final sweeps.

## Workflow

Follow this order unless the user asks for something narrower:

1. Inspect the data before charting — row counts, nulls, distributions, duplicates, outliers, join behavior.
2. Choose YAML by default; use TSX only when the dashboard needs loops, variables, reusable components, or generated layouts.
3. Build the smallest dashboard that answers the question well.
4. Use the validation workflow above to choose the cheapest correct check: no command for UI-only edits, `dac validate` for structure, `dac query` for one widget, and `dac check` only for final sweeps or broad changes.
5. Serve locally with `dac serve --port 8321` and always give the user `http://localhost:8321`.
6. Visually review the rendered dashboard before calling it done.

## Core Dashboard Rules

### Start from the analytical question

- A dashboard should answer a question or test a hypothesis, not just restate raw data.
- Prefer 2 to 4 strong charts over many weak ones.
- Use a table instead of a chart when the dataset is small enough to read directly.
- Chart descriptions should quantify the finding when possible: correlation, ratio, change, rank, spread, or sample size.

### Match the chart type to the task

- Line for change over time, bar for ranked comparison, scatter for relationships, histogram for distributions, table for exact lookup.
- Do not use a trendy chart type when a simpler one answers the question more clearly.
- If the chart requires too much explanation to decode, choose a simpler encoding.

### Make each chart self-explanatory

Every analytical chart should include:

- A clear title stating what is shown: entity, metric, units, and time range where relevant.
- A short description stating the takeaway and its magnitude.
- A source and methodology note with limitations or caveats.
- Explicit units on axes, labels, metrics, or surrounding text.
- A visible legend or an explicit explanation of what each encoding means.

A strong default pattern is:

1. Text widget for title and description
2. Chart widget
3. Text widget for sources, tools, and limitations

Use this pattern whenever the chart itself cannot carry enough context cleanly.

## Truthful Visualization Defaults

- Bar and area charts should start the quantitative axis at zero.
- Do not use pie charts by default; use sorted bars instead.
- Do not use 3D charts.
- Do not use dual y-axes by default. Only use them when the comparison truly depends on shared time alignment and the scales are clearly labeled.
- Log scales must be labeled and justified in the title or description.
- Sort categorical bars by value unless there is a natural order such as time or ordered tiers.
- Do not make claims stronger than the data supports. Small samples and partial coverage must be called out in the description or limitations.
- Keep comparison charts on consistent scales when users are meant to compare magnitudes across panels or time windows.
- Show benchmarks and thresholds explicitly when they matter to interpretation, such as targets, averages, budgets, or 50% reference lines.
- Clearly distinguish actuals, forecasts, targets, and uncertainty ranges in labels and surrounding text.

## Accessibility And Readability

- Use a colorblind-safe palette by default.
- Never rely on color alone. Pair color with shape, stroke pattern, labels, or position.
- Multi-series charts need a legend or an explicit encoding key in surrounding text.
- Tooltips must remain interpretable: readable field names, sensible numeric formats, and units where needed.
- Avoid pre-truncating labels in SQL. Keep the full value available for tooltips.
- If labels, ticks, or legends collide, fix the layout or change the chart type. Do not ship cramped charts.
- If the data is dense or overplotted, aggregate, facet, bin, or reduce categories instead of shipping an unreadable chart.
- Prefer direct labels when there are only a few series and that makes the chart easier to read than a distant legend.

## Project Layout

```text
my-dac-project/
  .bruin.yml
  dashboards/
    sales.yml
    sales.dashboard.tsx
    queries/
      revenue.sql
  semantic/
    sales.yml
  themes/
    brand.yml
```

Use `dashboards/` for dashboard files and `semantic/` for semantic model YAML files. Regular SQL dashboards do not need semantic models.

Dashboard files:

- `*.yml` and `*.yaml` are YAML dashboards.
- `*.dashboard.tsx` files are TSX dashboards.
- Other TSX files can be helpers, but are not auto-discovered as dashboards.

## Commands

```shell
dac init my-dashboards
dac validate --dir my-dashboards
dac check --dir my-dashboards
dac serve --dir my-dashboards --open
dac query --dir my-dashboards --dashboard "Sales" --widget "Revenue"
```

Use the validation workflow above when deciding between no command, `dac validate`, `dac query`, and `dac check`. Always surface `http://localhost:8321` to the user after starting the server.

## Connection Config

DAC reads Bruin connections from `.bruin.yml`.

```yaml
default_environment: default

environments:
  default:
    connections:
      duckdb:
        - name: local_duckdb
          path: data/analytics.duckdb
          read_only: true
```

Prefer `read_only: true` for DuckDB dashboards unless the project explicitly needs writes.

## YAML Dashboard

```yaml
name: Sales
description: Revenue and customer activity
connection: local_duckdb

filters:
  - name: region
    type: select
    default: All
    options:
      values: [All, North America, Europe, APAC]
  - name: date_range
    type: date-range
    default: last_30_days

rows:
  - widgets:
      - name: Revenue
        type: metric
        sql: |
          SELECT SUM(amount) AS value
          FROM sales
          WHERE created_at >= '{{ filters.date_range.start }}'
            AND created_at <= '{{ filters.date_range.end }}'
          {% if filters.region != 'All' %}
            AND region = '{{ filters.region }}'
          {% endif %}
        value:
          field: value
          type: number
          format: "$,.2f"
        col: 3
```

Widget types are `metric`, `chart`, `table`, `pivot_table`, `text`, `divider`, `image`, and `tabs` (see Widget Tabs).

### Number and Currency Formats

Use a string or object in `value.format`, `x/y/y2.format`, or table `columns[].number`:

```yaml
value:
  field: revenue
  format: {currency: TRY, decimals: 2}
```

For `1234.5`, this shows `₺1,234.50` in English or `₺1.234,50` in Turkish.
The viewer's locale controls separators and symbol placement.

- `currency: TRY` implies `type: currency`. Use `type: number` or `decimal` for plain numbers; `{type: percentage, decimals: 0}` displays `0.12` as `12%` in English.
- `decimals: 0` removes fractional digits. Allowed: 0–100; omit for Intl defaults. Model metrics currently treat zero as unset, so set zero on the widget when whole numbers are required.
- Currency codes must have three uppercase letters, e.g. `TRY`, `EUR`, `USD`; validation checks their shape. Model metric codes are case-insensitive (`usd` becomes `USD`), and a model format that is still invalid is ignored. If no symbol is available, the code is shown, e.g. `VES 1,234.50`. `{type: currency}` without a code shows a plain number.
- Omit the widget format to use the model's format. Set it explicitly to override the model; SQL widgets can use objects without a model.
- Chart axis ticks show object formats compactly (`₺1.2M`); tooltips, metric values and table cells show them in full.
- Pivot values keep their field's format for `sum`, `average`, `min`, `max`, `median`, `stdev` and `stdevp`. Counts show whole numbers; `var`, `varp` and `product` show plain numbers.
- Existing strings work: `",.2f"`, `"$,.2f"`, `".1%"`; dates use strings such as `"%b %Y"`. Table `number: currency` keeps `$` unless the model supplies a currency code. Table `format: [...]` still controls colors.

For different formats on the same axis:

```yaml
y:
  field: [revenue, margin]
  format:
    fields:
      revenue: {currency: TRY, decimals: 2}
      margin: {type: percentage, decimals: 1}
```

Fields left out of `fields` keep their model format.

Pass formats as data; never interpolate them into SQL, JavaScript, or HTML.
Run `dac validate` after editing YAML or TSX formats.

### Table Columns and Conditional Formatting

A `table` column takes `name`, `label`, `number` (value format: `number`, `currency`, a d3-format string, or a structured number/currency format object), `align` (`left`/`center`/`right` — overrides the type-inferred alignment of the header and body cells, e.g. to right-align a text value like `£177K`), `like`, `hidden`, `frozen`, `group`, `collapsed`, and `format`. `format` is an **ordered list of layers**; for each cell the **first layer that matches wins**. A scalar `format` string (e.g. `format: currency`) is also accepted as a legacy alias for `number` — prefer `number` in new dashboards.

- With `if` (+ `value`), the layer styles only the cells that match. `value` is a scalar, `[low, high]` for `is_between`/`is_not_between`, `{ column: <name> }` to compare against another column in the same row, or omitted for empty checks. Operators: `is_empty`, `is_not_empty`, `text_contains`/`text_does_not_contain`/`text_starts_with`/`text_ends_with`/`text_is_exactly`, `date_is`/`date_before`/`date_after` (by day, or exact instant with a time), `greater_than`/`greater_than_or_equal`/`less_than`/`less_than_or_equal`, `is_equal_to`/`is_not_equal_to`, `is_between`/`is_not_between`.
- With no `if`, the layer styles every cell — a **gradient** (`backgroundColor` is a list of 2+ colors; optional `range` list + `unit` = `absolute`/`percent`/`percentile`, omit `range` for auto min/max) or a **flat fill** (`backgroundColor` is a string). Put it last as the fallback.
- Styles on any layer: `backgroundColor`, `textColor`, `bold`, `italic`, `underline`, `strikethrough`.
- `like`: mirror another column's coloring, driven by that column's per-row value, while keeping this column's own `number`.
- `hidden: true`: hide the column, or the entire group when set on its first member. Group members retain their data for formatting and exports. Setting `true` on a later member is a validation error.
- `frozen: true`: freeze the column (or its whole group block) to the left so it stays visible while scrolling. Optional. Frozen columns render first, in their listed order (plain tables only; not `pivot_table`). On grouped columns, only the block's first member may set `frozen` (even `false` elsewhere is invalid).
- `group: <name>`: assign the same name to consecutive columns to create a collapsible group. Each block is independent, even when names repeat. Use on plain `table` columns.
- `collapsed: true`: start the block collapsed. Optional, defaults to `false`. Allowed only on the block's first member and requires `group`.

Each layer is a YAML object, so `- { backgroundColor: [red, white, green], range: [-25, 0, 25], unit: absolute }` and the same keys written as an indented block are identical — use whichever reads better.

Colors are **named** (`red green blue indigo cyan purple pink amber`, plus `white`/`black`, aliases `positive`/`negative`/`warning`) or hex. Named colors adapt to light and dark.

Worked example:

```yaml
name: Regions

rows:
  - widgets:
      - name: Regions
        type: table
        col: 12
        sql: SELECT revenue, growth, score, status, actual, target, bonus, health FROM regions
        columns:
          - name: revenue
            number: currency
            format:
              - { backgroundColor: [red, white, green] }                # gradient, auto min→max
          - name: growth
            number: number
            format:
              - { backgroundColor: [blue, white, amber], range: [-25, 0, 25], unit: absolute }   # fixed anchors; unit also percent/percentile
          - name: score
            number: number
            format:                                                     # conditions, first match wins
              - { if: greater_than_or_equal, value: 80, backgroundColor: green }
              - { if: is_between, value: [50, 79], backgroundColor: amber }
              - { if: less_than, value: 50, textColor: red, strikethrough: true }
          - name: status
            format:
              - { if: text_contains, value: urgent, backgroundColor: amber, bold: true }
              - { if: is_empty, backgroundColor: "#F3F4F6", italic: true }   # flat fill (string)
          - name: actual
            number: number
            format:                                                     # cross-column, same row
              - { if: greater_than, value: { column: target }, backgroundColor: green }
          - name: target
            hidden: true                                                # in the result for the rule above, not rendered
          - name: bonus
            number: currency
            like: score                                                 # mirror score's colors, keep own number
          - name: health
            number: number
            format:                                                     # a condition wins over the gradient base below
              - { if: is_equal_to, value: 0, backgroundColor: red, bold: true }
              - { backgroundColor: [red, white, green] }                # base, last (always matches)
```

**Pivot tables.** A `pivot_table` widget reshapes its flat result set into a spreadsheet-style pivot, computed client-side. `rows`/`columns` are nested group-by levels (each item: `field`, `order` `asc`/`desc`, `showTotals` — outer levels add per-group subtotals, the innermost level adds the Grand Total row/column), `values` are the aggregated measures (each item: `field`, `summarize` default `sum`, `label`, and optional `format` — the same conditional-formatting layers as a table column, applied to this value's leaf cells and scaled per value). `summarize` is one of: `sum`, `counta`, `count`, `countunique`, `average`, `max`, `min`, `median`, `product`, `stdev`, `stdevp`, `var`, `varp`. `pivot` is only valid on `pivot_table` widgets (which require a pivot), `values` must be non-empty, and a field can't be in both `rows` and `columns`. Row filtering is the dashboard's job — use the dashboard's `filters`.

```yaml
- name: Sales by Region and Product
  type: pivot_table
  sql: SELECT region, product, sales FROM orders
  pivot:
    rows: [ { field: region, showTotals: true } ]
    columns: [ { field: product } ]
    values:
      - field: sales
        summarize: sum
        label: Total Sales
        format:
          - backgroundColor: ["#FECACA", "#FEF08A", "#BBF7D0"]   # gradient over the cells
```

## Filters

Dashboard filters are UI controls. SQL dashboards use filter values through Jinja templates.

Supported filter types:

- `select`
- `date-range`
- `date`
- `number`
- `text`
- `breakdown` (semantic widgets only)
- `metric_picker` (semantic widgets only)

A `breakdown` filter lets viewers pick what semantic widgets group by. Its `options` is a list of `{ label, dimensions }` (`created_at:month` sets a granularity) and `default` (an option label) is required. Write `"{{ filters.<name> }}"` in a widget's `dimensions`, `sort`, `x.field`, `color.field` or a table column `name`; it becomes the selected option's real dimension names. See `docs/dashboards/filters.md#breakdown`.

A `metric_picker` filter lets viewers pick which metrics semantic widgets show. Its `options` is a list of `{ label, metrics }` and `default` is required. Write `"{{ filters.<name> }}"` in a widget's `metrics`, `y.field` or a table column `name`; it becomes the selected option's metric names. See `docs/dashboards/filters.md#metric-picker`.

Date range presets include `today`, `yesterday`, `last_7_days`, `last_30_days`, `last_90_days`, `this_month`, `last_month`, `this_quarter`, `this_year`, `year_to_date`, and `all_time`.

Both single and multiple `select` filters show a searchable dropdown, so you can type to find an option quickly when the list is long.

To show a metric beside each select option, SQL and model filters use `options.metric: { field: total_sales, format: "$,.0f" }`. Model filters can also use `options: { dimension: region, metric: total_sales }` to inherit the model format. Metrics are display-only. See `docs/dashboards/filters.md` for details.

Set `tab: <name>` on a filter to move it into that tab's own filter bar (shown only while the tab is active) instead of the global bar at the top. Use it when a filter is only relevant to one tab's widgets. The `tab` must match a tab some row uses — `dac validate` and Bruin Cloud reject an unmatched tab.

Select filters support `multiple: true` for multi-select. The value is a list — render with `join` in Jinja and guard the empty case:

```sql
{% if filters.status and filters.status | length > 0 %}
  AND status IN ('{{ filters.status | join("','") }}')
{% endif %}
```

Filter values are kept in the URL query string, so you can share a filtered dashboard as a link. Each filter becomes one query parameter named after it, for example `?region=Europe&date_range=last_30_days`. When a select has `multiple: true` each value is a repeated parameter (`?region=Europe&region=APAC`), and a `date-range` is either a preset key or `start..end`. Anything read from the URL is checked against the filter's type and options, and ignored if it doesn't match.

### Cross Filtering

Click chart/table/pivot dimensions to update same-named filters. Put explicit mappings on each widget when names differ; this list replaces automatic matching:

```yaml
crossFilter:
  - field: customer_region
    filter: region
  - field: sales_channel
    filter: channel
```

`field` is a returned dimension; `filter` is an existing dashboard filter. In TSX, use `crossFilter={[{ field: "customer_region", filter: "region" }]}` on the widget. Receiving queries use `filters.<name>`. All charts except histogram/gauge support dimension clicks, including Vega-Lite marks with directly encoded scalar fields. Heatmap cells and Sankey links can select both dimensions. Drag line/area charts to select dates; calendar, candlestick, sparkline and XmR points select one day. Click again to undo; **Reset filters** restores defaults. For multi-select, use `multiple: true` and `default: []`.

## Current Viewer (`bruin.user_email`)

`{{ bruin.user_email }}` is the email of the signed-in user viewing the dashboard — a Bruin Cloud runtime feature that resolves per viewer, so one dashboard can show each person only their own rows:

```sql
SELECT * FROM orders WHERE owner_email = '{{ bruin.user_email }}'
```

Locally there is no signed-in user, so the value comes from the `BRUIN_USER_EMAIL` environment variable (empty if unset). To preview a user-scoped dashboard as a specific person, pass it inline: `BRUIN_USER_EMAIL=someone@example.com dac serve`. In Bruin Cloud this becomes dynamic per signed-in viewer.

## Named Queries

Use named queries when multiple widgets share the same SQL or semantic query.

```yaml
queries:
  revenue_by_region:
    sql: |
      SELECT region, SUM(amount) AS revenue
      FROM sales
      GROUP BY 1

rows:
  - widgets:
      - name: Revenue by Region
        type: chart
        chart: bar
        query: revenue_by_region
        x: { field: region }
        y: { field: [revenue] }
        col: 6
```

A chart's `x` and `y` are axis encoding objects with a required `field` (bare column names like `x: region` are invalid). `field` may be a single column or a list. On line/area (and combo), `y` also takes `beginAtZero: true` (anchor the value axis at 0), `markers: false` (hide point dots), `curve` (`smooth`/`straight`/`stepline` — chart-wide interpolation; use `straight` for period totals), and `dash` (chart-wide dash pattern every series inherits: `dotted`/`dashed`/`long-dash`; omit for solid). Per-series style overrides go in a **widget-level `series`** map (a sibling of `x`/`y`, not inside `y`), keyed by y-column: `series: {column: {color: "#EC4899", curve: straight, dash: dashed}}` — each key falls back to the chart-wide default / palette; store only genuine differences. Label/value charts (`pie`/`treemap`/`funnel`) style per **slice** instead, via a sibling **`slices`** map keyed by the slice's data label: `slices: {Enterprise: {color: "#8B5CF6", label: "Enterprise (2026)"}}` — `color` overrides the palette, `label` renames the displayed slice; both optional.

Add a second (right-hand) value axis with `y2` when two series live on different scales (e.g. revenue `$` and conversion `%`) and one would otherwise be squashed flat. A y-column plots against the right axis when it is listed in `y2.field`; all other series stay on the left `y` axis. `y2` is a full axis encoding (same `title`/`format`/`beginAtZero`/`curve`/`dash` keys as `y`) and each axis formats its ticks and tooltip values independently. Supported on `line`/`area`/`bar`/`combo`; a column belongs to exactly one axis, `y2.type` must be `number`, and `y2` cannot combine with `stacked`, `horizontal` bars, or `color`. Axis (`y` vs `y2`) and shape (bar vs line via `lines`) are independent — the classic combo is revenue bars on the left with a rate line on the right: `chart: combo`, `lines: [conversion_rate]`, `y: {field: [revenue], format: "$,.0f"}`, `y2: {field: [conversion_rate], format: ".1%"}`.

The `funnel` chart shows conversion through ordered stages: one bar per stage with its share of the top of the funnel and the step-to-step conversion. Use `label` (stage) and `value` (count), and order rows top-of-funnel first in SQL. `horizontal: true` lays the stages left-to-right, and bar labels honor `value.format` (e.g. `"$,.0f"` for a revenue funnel).

Confidence intervals use `yMin`/`yMax` (the lower/upper bound columns): on `line`/`area` they shade a CI **band** behind the estimate line; on `bar` they become **error-bar caps**; the `forest` chart draws a point estimate + horizontal CI per category (grey when the interval spans 0, `horizontal: false` for a vertical dot-and-whisker). `y` is the estimate only. `yMin`/`yMax` are a single column, or a per-series map `{seriesColumn: boundColumn}` for multi-line bands. Compute the bounds in SQL (e.g. `effect ± 1.96*stderr`). Reference guides: `refLines: [{ axis: x|y, value, label? }]` (dashed line, e.g. a 0 "no-effect" mark) and `refBands: [{ axis: x|y, from, to, label? }]` (a shaded range, e.g. a ±MDE band).

### Annotations (event lines)

Use dashboard-level `annotations` for release / rollout / incident markers on time-series charts. Each source is a SQL query (`sql`, or `query` naming a SQL query) or inline `data` that returns a `date` and `label` column, plus an optional `category`. Every row becomes a vertical line on every date-axis `line`/`area`/vertical `bar`/`combo` chart, with the label in the hover tooltip. Rename columns with `date`/`label`/`category`, and style with `color`/`dash` or per-category `categories: {release: {color: "#111827", dash: solid}}`. The query gets the dashboard filters, so restrict it to the date-range filter. A widget can pick sources with `annotations: [name]` or opt out with `annotations: []`. Don't repeat sources on each widget, and don't fake events with `refLines`, which only take literal numbers.

```yaml
annotations:
  launches:
    sql: |
      SELECT released_on AS date, title AS label, kind AS category
      FROM releases
      WHERE released_on BETWEEN '{{ filters.period.start }}' AND '{{ filters.period.end }}'
    categories:
      release: { color: "#111827", dash: solid }
      rollout: { color: "#7C3AED", dash: dashed }
```

TSX: `<Annotation name="launches" sql="..." categories={{...}} />`.

### Vega-Lite charts

Use `chart: vega-lite` with a `spec` object for advanced layered, faceted, concatenated, or transformed visualizations. DAC still owns the query and injects its result as the named `dac` dataset:

```yaml
- name: Revenue with confidence interval
  type: chart
  chart: vega-lite
  sql: SELECT month, revenue, lower_ci, upper_ci FROM monthly_revenue ORDER BY month
  spec:
    data: { name: dac }
    encoding:
      x: { field: month, type: temporal }
    layer:
      - mark: { type: area, opacity: 0.14 }
        encoding:
          y: { field: lower_ci, type: quantitative }
          y2: { field: upper_ci }
      - mark: { type: line, strokeWidth: 2 }
        encoding:
          y: { field: revenue, type: quantitative }
```

`spec.data` is optional and defaults to `{ name: dac }`. If provided, it must use that name. Do not use `data.url` or define `datasets.dac`; load primary data through `sql`, `query`, semantic fields, or the widget's illustrative inline `data`. DAC supplies theme and responsive-size defaults, while explicit Vega-Lite `config`, `width`, `height`, and `autosize` values override them.

Metric fields in the spec that have a widget or model format (a semantic widget's `y` format, inherited from the model when omitted) use it automatically: axes and legends show it compactly (`₺1.2M`), tooltips and text marks in full. Counts, variances, products and normalized stacks keep Vega-Lite's defaults. A `format` or `formatType` set in the spec wins: on the field, its `axis` or `legend`, in `config` (including `config.numberFormat`).

Every query is an inline `sql:` block or a named `query:` reference — YAML widgets do not take file paths. In TSX, `include("queries/revenue.sql")` reads a `.sql` file into an inline query at load time.

## Inline (Static) Data

A `metric`, `chart`, or `table` widget can carry its values inline with `data` instead of a query. A widget with `data` renders **without a connection or SQL** — `columns` are the column names and `rows` is one positional list per row. The encoding fields (`x`, `y`, `value`, `label`, `columns`) reference the column names.

```yaml
rows:
  - widgets:
      - name: Revenue by Quarter
        type: chart
        chart: bar
        col: 6
        data:
          columns: [quarter, revenue]
          rows:
            - [Q1, 12000]
            - [Q2, 15500]
            - [Q3, 14200]
            - [Q4, 18900]
        x: { field: quarter, type: category }
        y: { field: [revenue], type: number, format: "$,.0f" }
```

**Use this only when there is genuinely no data connection** — e.g. a brand-new project where `.bruin.yml` has no connections, a hardcoded illustrative example, or a layout mockup. **When a connection exists, always use `sql:`, `query:`, or a semantic widget instead.** Inline data is frozen: it never refreshes, ignores filters, and goes stale. Do not paste real query results into `data` to "cache" them, and do not present made-up numbers as real — tell the user inline values are illustrative until a warehouse is connected.

Rules:

- `data` is mutually exclusive with `sql`, `query`, and semantic fields (`model`, `dimension`, `metrics`, …). Setting both fails validation.
- Every row must have exactly one value per column.
- Not valid on `text`, `image`, or `divider` widgets.
- A dashboard built entirely from `data` widgets needs no top-level `connection`.

## Widget Tabs

A `type: tabs` widget switches between sub-views in place inside one widget box. Each entry in its `tabs` list is a **complete widget** — its own `type`, `chart`, data source (`sql`/`query`/`data`/semantic), and encodings — with `name` as the tab label.

```yaml
- name: Sales          # optional — the tab bar labels the widget
  type: tabs
  col: 12
  tabs:
    - name: Revenue
      type: chart
      chart: bar
      sql: SELECT month, revenue FROM marts.sales ORDER BY 1
      x: { field: month, type: date }
      y: { field: revenue, type: number }
    - name: Orders
      type: chart
      chart: line
      sql: SELECT month, orders FROM marts.sales ORDER BY 1
      x: { field: month, type: date }
      y: { field: orders, type: number }
    - name: Details
      type: table
      sql: SELECT month, revenue, orders FROM marts.sales ORDER BY 1
```

Rules:

- A widget with `tabs` must be `type: tabs`, and a `type: tabs` widget must have `tabs`.
- The container only takes `type`, `name`, `description`, `col`, `height`, `id`, and `tabs`. Put everything else (data source, `chart`, encodings) on each tab — setting it on the container fails validation. 
- Every tab needs a `type` and a `name`; tab names must be unique within the widget. Tabs cannot be nested.
- In TSX, use `<WidgetTabs name="Sales">` with one child widget per tab (the child's `name` is the tab label).
- Use widget tabs to pack related views into one widget; use row-level `tab:` to group whole rows into dashboard tabs.
- To run one tab's query: `dac query --dashboard "Sales" --widget "Sales / Revenue"` (or the bare tab name when it's unique, or the tab id like `r0-w1::Revenue`).

## Semantic Models

Semantic models live in `semantic/*.yml`.

```yaml
name: sales
label: Sales
source:
  table: marts.sales

dimensions:
  - name: created_at
    type: time
    granularities:
      month: date_trunc('month', created_at)
  - name: region
    type: string
  - name: channel
    type: string

metrics:
  - name: revenue
    expression: sum(amount)
    format:
      type: currency
      currency: USD
      decimals: 0
  - name: orders
    expression: count(*)
  - name: average_order_value
    expression: "{revenue} / nullif({orders}, 0)"

segments:
  - name: online
    filter: "channel = 'online'"
```

Metrics are aggregate SQL expressions or expressions over other metrics using `{metric_name}` references. Dimensions are the only fields valid for semantic filters.

A metric `filter` applies a SQL predicate to that metric only. A filtered metric must be one aggregate call with one argument, such as `sum(amount)`. To round or combine filtered values, reference the filtered metric from a derived metric; derived and window metrics cannot have a `filter`, and `dac validate` rejects other shapes:

```yaml
metrics:
  - name: online_revenue
    expression: sum(amount)
    filter: "channel = 'online'"
  - name: online_revenue_rounded
    expression: "round({online_revenue}, 2)"   # not round(sum(amount), 2) with a filter
```

Keep dashboard filters out of semantic models. A model holds definitions every dashboard and question can reuse; the slice one dashboard shows (a date range, a country, one app) goes in the widget's `filters` or `segments` (the named query's when the widget uses `query:`, since its own are not merged), and switching what a widget groups by or shows goes in a `breakdown` or `metric_picker` filter. Never write `{{ filters.* }}` or `{% if filters.* %}` anywhere in a model: source, dimensions, metrics or segments. A metric `filter` or segment is only for a condition that is part of what the number means everywhere, like `channel = 'online'` for online revenue. When asked for one slice of a number ("Turkey revenue over the last 30 days"), use the general metric (`revenue`) and put the slice on the widget; never bake a relative date window (`CURRENT_DATE`, `INTERVAL`) into a model.

### Joins

A model can join to other models so a query can group, filter, or sort by dimensions on a related model. Declare a `joins` block on the model and a `primary_key` on the join target, then reference joined dimensions as `relation.dimension`.

```yaml
# semantic/orders.yml
name: orders
source:
  table: marts.orders
primary_key: order_id
joins:
  - name: customers          # relation name; also the target model name unless `model:` is set
    relationship: many_to_one
    foreign_key: customer_id # column on this model pointing at customers.primary_key
dimensions:
  - name: category
    type: string
metrics:
  - name: revenue
    expression: sum(amount)
```

```yaml
# semantic/customers.yml
name: customers
source:
  table: marts.customers
primary_key: customer_id
dimensions:
  - name: country
    type: string
```

A widget or named query on `orders` then references the joined dimension by `relation.dimension`:

```yaml
- name: Revenue by Country
  type: chart
  chart: bar
  dimension: customers.country   # dimension from the joined customers model
  metrics: [revenue]
```

Relationships: `one_to_one`, `many_to_one`, `one_to_many`, `many_to_many`. Use `target_key` to override the joined column, or `sql` for a custom join condition.

## Semantic Dashboard

```yaml
name: Semantic Sales
connection: local_duckdb
model: sales

filters:
  - name: region
    type: select
    default: North America
    options:
      values: [North America, Europe, APAC]

rows:
  - widgets:
      - name: Revenue
        type: metric
        metric: revenue
        filters:
          - dimension: region
            operator: equals
            value: "{{ filters.region }}"
        value:
          field: revenue
          type: number
          format: "$,.0f"
        col: 3

      - name: Revenue by Month
        type: chart
        chart: area
        dimension: created_at
        granularity: month
        metrics: [revenue]
        sort:
          - name: created_at
            direction: asc
        col: 9
```

A widget can set `model` directly, or inherit the dashboard-level `model`. For multiple models, use a dashboard-level `models` map and reference the model alias on widgets or named queries.

Semantic filter operators include `equals`, `not_equals`, `gt`, `gte`, `lt`, `lte`, `in`, `not_in`, `between`, `is_null`, and `is_not_null`.

## TSX Dashboard

Use TSX when the dashboard needs variables, loops, reusable components, conditionals, or generated layouts.

```tsx
export default (
  <Dashboard name="Semantic Sales" connection="local_duckdb" model="sales">
    <Filter
      name="region"
      type="select"
      default="North America"
      options={{ values: ["North America", "Europe", "APAC"] }}
    />

    <Row>
      <Metric
        name="Revenue"
        metric="revenue"
        filters={[
          { dimension: "region", operator: "equals", value: "{{ filters.region }}" },
        ]}
        value={{ field: "revenue", type: "number", format: "$,.0f" }}
        col={3}
      />
      <Chart
        name="Revenue by Month"
        chart="area"
        dimension="created_at"
        granularity="month"
        metrics={["revenue"]}
        sort={[{ name: "created_at", direction: "asc" }]}
        col={9}
      />
    </Row>
  </Dashboard>
)
```

TSX supports the same dashboard model as YAML. Keep semantic logic declarative; do not manually compile semantic metrics to SQL in TSX.

## Deprecated Fields

These fields were removed from the DAC schema. Never emit them in new dashboards. **If you encounter any of them while reading or editing an existing dashboard, refactor them to the current form** — preserving the original column, formatting, and labels — and re-run `dac validate` to confirm the dashboard still loads.

| Deprecated | Replacement |
|---|---|
| Chart `x: col` / `y: [col]` (bare column names) | `x: { field: col }` / `y: { field: [col] }` — axis encoding objects with a required `field` |
| Widget or named-query `file: path.sql` | Inline `sql:` or a named `query:` reference. In TSX, `include("path.sql")` reads a `.sql` file into inline SQL at load time |
| Metric widget `column`, `prefix`, `suffix`, `format` (flat fields) | `value: { field: <column>, type: number, format: "<d3-format>" }` |
| Dashboard inline `semantic:` block (`source` / `metrics` / `dimensions`) | Define the model in `semantic/*.yml` and reference it with `model:` |

## Authoring Rules

- Keep dashboard files focused on presentation and query intent.
- Prefer semantic widgets when metrics or dimensions are reused.
- Use direct SQL for one-off custom queries or non-semantic dashboards.
- Use inline `data` only when there is no connection; prefer `sql`/`query`/semantic whenever one exists, since inline data never refreshes.
- Validate both YAML and TSX dashboards after changes.
- Do not require semantic models for regular SQL dashboards.
- Do not put secrets in dashboard files; use Bruin connection config.

## Practical DAC Constraints

- Only use supported schema properties. Do not invent widget options and assume DAC will honor them.
- SQL output columns should be plain identifiers. Prefer `snake_case`.
- If a chart type has weak legend support, compensate with nearby text that explains the encodings.
- Choose chart types that DAC renders clearly instead of assuming chart-level customization exists.
- Keep semantic logic declarative; do not manually reimplement semantic metrics in TSX unless there is no alternative.

## Review Checklist

Before declaring the dashboard done:

1. `dac validate` passes.
2. `dac check` passes.
3. `dac serve --port 8321` is running and the user has the `http://localhost:8321` URL.
4. Chart titles state what is shown, not just the conclusion.
5. Descriptions state the takeaway with numbers when possible.
6. Sources, methodology, and limitations are present where needed.
7. Legends or encoding explanations are explicit.
8. Units are visible.
9. Labels, ticks, legends, and footnotes are readable with no collisions.
10. Tooltips show understandable names and formats.

If a chart is truthful but unreadable, it is not done. If it is attractive but misleading, it is wrong.

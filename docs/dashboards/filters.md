# Filters

Filters add interactive controls to dashboards. Users can change filter values in the browser, and all queries that reference those filters re-execute automatically.

## Filter Types

DAC supports seven filter types:

### Select

A dropdown with predefined or query-driven options.

```yaml
filters:
  - name: region
    type: select
    default: "All"
    options:
      values: ["All", "North America", "Europe", "APAC"]
```

Multi-select:

```yaml
  - name: status
    type: select
    multiple: true
    default: ["active", "pending"]
    options:
      values: ["active", "pending", "completed", "cancelled"]
```

Query-driven options:

```yaml
  - name: customer
    type: select
    options:
      query: SELECT DISTINCT customer_name FROM orders ORDER BY 1
      connection: my_db
```

Use either static `options.values` or query-driven `options.query`. Static values take precedence when provided.

The query's first column supplies the dropdown options. `options.connection` defaults to the dashboard's connection.

Dropdown options can depend on other filters, such as showing cities for the selected region. Reference them as `filters.<name>` and the options reload when those filters change:

```yaml
  - name: city
    type: select
    options:
      query: SELECT DISTINCT city FROM orders WHERE region = '{{ filters.region }}' ORDER BY 1
```

#### Metrics beside options

For SQL options with exactly two result columns, the first supplies choices and the second automatically supplies their metric. Set `options.metric` to choose a column or its display format:

```yaml
options:
  query: |
    SELECT region, SUM(amount) AS total_sales
    FROM sales GROUP BY region
  metric:
    field: total_sales
    format:
      type: currency
      currency: TRY
      decimals: 0
```

The dropdown shows `Europe  ₺530`; selecting it still submits `Europe`. `format` accepts a d3 string such as `"$,.0f"` or a number, currency or percentage object, including `decimals: 0`. Return one SQL column for plain options. Queries with three or more columns require an explicit `metric` to display one.

For a [semantic model](/dashboards/semantic-layer), reference its dimension and metric instead:

```yaml
model: sales
filters:
  - name: region
    type: select
    options:
      dimension: region
      metric:
        field: total_sales
        format: "$,.0f"
```

Filter options use the dashboard's model and the same query engine as widgets. Use `metric: total_sales` to inherit its format, or `{field, format}` to override the display format for this filter. Use one option source: `values`, `query`, or `dimension`. SQL option queries can reference other controls explicitly; model options do not change with other filters.

### Date Range

A date picker with start and end dates. Supports presets for common ranges.

```yaml
  - name: date_range
    type: date-range
    default: last_30_days
```

With specific presets:

```yaml
  - name: date_range
    type: date-range
    default: last_90_days
    options:
      presets:
        - today
        - last_7_days
        - last_30_days
        - last_90_days
        - this_year
```

The picker matches the date range filter in Bruin Cloud dashboards. It opens a **Date range** panel with:

- **Quick ranges** on the left, with a search box. Without `options.presets`, it lists `today`, `yesterday`, `last_7_days`, `last_30_days`, `last_90_days`, `this_month`, `this_quarter`, `this_year`, and `all_time`.
- **Include today**, which is available for the `last_N_days` presets. Unchecking it ends the range yesterday instead of today; the button keeps the preset's name.
- **From** and **To** inputs that accept `YYYY-MM-DD` or `DD.MM.YYYY`, and a calendar. Click a start date, then an end date; picking a start after the current end clears the end.

Every complete range applies immediately and the panel stays open until you close it, click outside, or press Escape. Presets resolve in the viewer's local time zone.

### Date

A single plain date input. The current value is a `YYYY-MM-DD` string.

```yaml
  - name: as_of_date
    type: date
    default: "2025-01-31"
```

### Number

A plain numerical input. Numeric values are sent to queries as numbers.

```yaml
  - name: min_order_value
    type: number
    default: 100
```

### Text

A free-form text input.

```yaml
  - name: search
    type: text
    default: ""
```

### Breakdown

A dropdown that picks what [semantic](/dashboards/semantic-layer) widgets group by. Each option has a `label` and the model `dimensions` it groups by; write `created_at:month` to pick a time granularity. `default` is required.

```yaml
filters:
  - name: breakdown
    type: breakdown
    default: Region
    options:
      - label: Region
        dimensions: [region]
      - label: Region & Channel
        dimensions: [region, channel]
      - label: Monthly
        dimensions: [created_at:month]

rows:
  - widgets:
      - name: Revenue
        type: chart
        chart: bar
        dimensions:
          - name: "{{ filters.breakdown }}"
        metrics: [revenue]
        sort:
          - name: "{{ filters.breakdown }}"
        x:
          field: "{{ filters.breakdown }}"
        y:
          field: revenue
```

::: v-pre
The `{{ filters.breakdown }}` entry in `dimensions` (and `sort`) becomes the selected option's dimensions, in order; fixed dimensions can sit next to it, and a repeated dimension is grouped once. Result columns keep the real dimension names, so notes and cross-filters see `region` and `channel`, not `breakdown`. In charts, `x` takes the option's first dimension; on bar, line and area charts with a single `y` field and no `color` or `y2`, `color` takes its second. `dac validate` checks every option against each widget's model; a value that is not an option label returns HTTP 400. Breakdowns work only for semantic widgets, not SQL queries. In table `columns`, a `name: "{{ filters.breakdown }}"` entry becomes one column per selected dimension. Columns written for an option's dimensions (`name: region`, `label: Bölge`) keep their own label and format and show only while that dimension is selected. For cross-filtering, add one mapping per dimension (`field: region`, `field: channel`); a mapping fires only while its column is in the result.
:::

An option can also list `metrics` that widgets show while it is selected, for metrics that only make sense in some groupings. For example, weekly DAU is a daily average, not a sum:

```yaml
filters:
  - name: breakdown
    type: breakdown
    default: Day
    options:
      - label: Day
        dimensions: [day]
        metrics: [dau_total]
      - label: Week
        dimensions: [day:week]
        metrics: [avg_dau]

rows:
  - widgets:
      - name: DAU
        type: chart
        chart: line
        dimensions:
          - name: "{{ filters.breakdown }}"
        metrics: ["{{ filters.breakdown }}"]
```

::: v-pre
In `metrics` and `y.field`, `{{ filters.breakdown }}` becomes the selected option's metrics, and a table column `name: "{{ filters.breakdown }}"` becomes one column per selected dimension and metric.
:::

### Metrics

A dropdown that picks which metrics [semantic](/dashboards/semantic-layer) widgets show. Each option has a `label` and the model `metrics` it shows. `default` is required.

```yaml
filters:
  - name: show_predictions
    type: metrics
    default: "No"
    options:
      - label: "No"
        metrics: [roas_d7_observed]
      - label: "Yes"
        metrics: [roas_d7_actual, roas_d7_predicted]

rows:
  - widgets:
      - name: ROAS D7
        type: chart
        chart: line
        dimensions: [day]
        metrics: ["{{ filters.show_predictions }}"]
        x:
          field: day
        y:
          field: "{{ filters.show_predictions }}"
        series:
          roas_d7_predicted: { dash: dashed }
```

::: v-pre
The `{{ filters.show_predictions }}` entry in `metrics` and `y.field` becomes the selected option's metrics, in order; fixed metrics can sit next to it, and a repeated metric is selected once. In table `columns`, a `name: "{{ filters.show_predictions }}"` entry becomes one column per selected metric, and columns written for an option's metrics show only while that metric is selected. `dac validate` checks every option against each widget's model; a value that is not an option label returns HTTP 400. Metrics filters work only for semantic widgets, and cross-filters never target them.
:::

## Filter Widths

Set optional `col` (an integer from 1 to 12) to control a filter's width on the same 12-column grid used by widgets:

```yaml
filters:
  - name: region
    type: select
    col: 4
    options:
      values: [All, Europe, Americas, APAC]
```

In TSX, use `<Filter name="region" type="text" col={4} />`. A span of 4 occupies four of the 12 columns in `dac serve`.

When any filter in a visible filter bar sets `col`, that bar uses the grid; filters without `col` take three columns. If no filter sets `col`, the bar keeps its compact, content-sized layout. Global and tab-scoped bars determine their layout independently.

## Scoping a Filter to a Tab

By default a filter renders in the bar at the top of the dashboard and applies everywhere. Set `tab` to a tab name (matching a row's `tab`, see [Layout → Tabs](/dashboards/layout)) to move that filter into that tab's own filter bar — it then shows only while that tab is active:

```yaml
filters:
  - name: region          # global — always visible at the top
    type: select
    options:
      values: ["All", "North America", "Europe", "APAC"]

  - name: cohort          # only on the "Breakdown" tab
    type: select
    tab: Breakdown
    options:
      values: ["new", "returning"]
```

A filter's `tab` must match a tab some row uses — `dac validate` and Bruin Cloud reject an unmatched tab. Filter values share one namespace regardless of scope, and a filter change refreshes every widget on the dashboard.

## Available Date Presets

| Preset | Description |
|--------|-------------|
| `today` | Current day |
| `yesterday` | Previous day |
| `last_7_days` | Past 7 days including today |
| `last_30_days` | Past 30 days including today |
| `last_90_days` | Past 90 days including today |
| `this_month` | First to last day of current month |
| `last_month` | First to last day of previous month |
| `this_quarter` | First to last day of current quarter |
| `this_year` | January 1 to December 31 of current year |
| `year_to_date` | January 1 to today |
| `all_time` | 1970-01-01 to 2099-12-31 |

## Cross Filtering

Click a chart, table, or pivot dimension to update a filter. Names match by default. Add `crossFilter` to a widget to use only its explicit field/filter pairs:

```yaml
rows:
  - widgets:
      - name: Sales Breakdown
        type: table
        sql: SELECT customer_region, sales_channel FROM sales
        crossFilter:
          - field: customer_region
            filter: region
          - field: sales_channel
            filter: channel
```

`field` is the returned dimension; `filter` names an existing dashboard filter. A field must be used by the chart and present in its results; missing or unused fields do not emit selections. Mappings apply only to their widget, including individual widget tabs. Receiving queries use `filters.<name>` to narrow results.

For multi-select, use `multiple: true` and `default: []` on the filter. Drag across line/area charts to select dates; calendar, candlestick, sparkline and XmR points can select one day. Only those charts can target a `date-range` filter, and only through their `x` field; `dac validate` rejects any other date-range mapping. All chart types except histogram and gauge support dimension clicks; Vega-Lite requires a directly encoded scalar field on the clicked mark. See [chart behavior](/dashboards/widgets#cross-filtering). Click the **filter icon with a small × badge** beside a widget title to clear that widget's selections and restore its previous filter values; other widgets' selections remain. Click again or click empty chart space also undoes a selection. **Reset filters** restores defaults. Clicks in other widgets add to or remove from a multi-select without moving its origin. Manual changes replace that filter's widget selection; definition reloads and external URL changes forget click origins. Pivot totals and static exports are non-interactive.

## Sharing Filter State via URL

Filter values are reflected in the page's URL query string. Each filter is one query parameter keyed by its `name`:

```
/dashboards/sales?region=Europe&date_range=2025-01-01..2025-03-31
```

- **Multi-select** values use repeated parameters: `?region=Europe&region=APAC`. Values may contain commas.
- **Date-range** values use `start..end`: `?date_range=2025-01-01..2025-03-31`.
- Opening a link applies the URL values on load; queries run with them immediately.

A few behaviors worth noting:

- **Defaults stay out of the URL.** The URL only captures values the viewer actively changes, keeping links clean. A link with no parameter for a filter uses that filter's current `default` from the YAML.
- **Invalid values are ignored.** URL values are validated before use, so a filter falls back to its default when the value doesn't fit its type. For `select` with a static `options.values` list, values that aren't real options are discarded (per-value for multi-select; if none are valid, the default is used). `date` and `date-range` values must be `YYYY-MM-DD` dates (`date-range` written as `start..end`); anything else is rejected. `number` values must parse as a number.

## Using Filters in Queries

Filter values are validated on the server and rendered into SQL via [Jinja templating](/dashboards/queries). Access them with `filters.<filter_name>`:

### Select Filters

```sql
SELECT * FROM orders
WHERE region = '{{ filters.region }}'
```

With an "All" option:

```sql
SELECT * FROM orders
{% if filters.region != 'All' %}
WHERE region = '{{ filters.region }}'
{% endif %}
```

Multi-select (`multiple: true`) — the value is a list, render it with `join`:

```sql
SELECT * FROM orders
{% if filters.status and filters.status | length > 0 %}
WHERE status IN ('{{ filters.status | join("','") }}')
{% endif %}
```

### Date Range Filters

Date range filters provide `.start` and `.end` properties:

```sql
SELECT * FROM orders
WHERE created_at >= '{{ filters.date_range.start }}'
  AND created_at <= '{{ filters.date_range.end }}'
```

Date range values are whole dates (`YYYY-MM-DD`). For a `TIMESTAMP` column, make the end exclusive and one day later so the whole end day is included:

```sql
WHERE created_at >= TIMESTAMP '{{ filters.date_range.start }}'
  AND created_at <  TIMESTAMP '{{ filters.date_range.end }}' + INTERVAL 1 DAY
```

`examples/basic-yaml/dashboards/support-tickets.yml` shows this on a timestamp column.

### Date Filters

```sql
SELECT * FROM orders
WHERE created_at::date = DATE '{{ filters.as_of_date }}'
```

### Number Filters

```sql
SELECT * FROM orders
WHERE order_value >= {{ filters.min_order_value }}
```

### Text Filters

```sql
SELECT * FROM orders
WHERE customer_name LIKE '%{{ filters.search }}%'
```

## Filter Fields Reference

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | Filter identifier, used in `filters.<name>` |
| `type` | string | Yes | `select`, `date-range`, `date`, `number`, `text`, or `breakdown` |
| `col` | integer | No | Filter width on a 12-column grid, from 1 to 12 |
| `multiple` | bool | No | Allow multiple selections (select only) |
| `tab` | string | No | Scope the filter to a row tab; shown only on that tab. Omit for the global bar |
| `default` | any | No | Initial value. String preset for date-range, `YYYY-MM-DD` string for date, number for number, array for multi-select |
| `options` | object | No | Filter options configuration |
| `options.values` | string[] | No | Static list of options (select) |
| `options.query` | string | No | SQL whose first column populates options (select); skipped when `options.values` is non-empty |
| `options.connection` | string | No | Connection for the options query; defaults to the dashboard connection |
| `options.dimension` | string | No | Model dimension supplying query-generated choices; excludes `query` and `values` |
| `options.metric` | string or object | No | Model metric name, or `{field, format?}` for a SQL column or model metric with optional format override |
| `options.presets` | string[] | No | Which date presets to show (date-range) |
| `options` (list) | object[] | Yes (breakdown) | Breakdown options: `label` and `dimensions` (`name` or `name:granularity`) |

## Server Validation and SQL Safety

Batch, streaming, and individual widget queries validate request values and resolved defaults before executing widget SQL. CLI queries and exports use the same validation. Invalid values return HTTP 400. Unknown filter names, wrong JSON types, invalid calendar dates, reversed date ranges, and selections outside a static `options.values` list are rejected. Number filters require finite JSON numbers, not numeric strings. An empty string or `null` for a single-value filter means the input was cleared and is passed through as empty, so guard optional filters with `{% if filters.<name> %}`. Multi-selects require arrays of strings; date ranges require exactly `start` and `end`. Selects with non-empty static values enforce that list even when a query is also supplied. Query-driven and model-backed (`options.dimension`) selects without a non-empty static list accept strings; their option results are not used as a server-side allowlist.

Text, date, and select values must be interpolated inside ordinary single-quoted SQL literals, as shown above. Only numeric outputs can appear unquoted. Filters cannot supply table names, column names, comments, or arbitrary SQL fragments. Jinja conditionals and loops still work, as does the documented multi-select `join("','")` pattern.

DAC escapes apostrophes in SQL template values such as `Summer's End`, including multi-select `IN` / `NOT IN` values. BigQuery uses backslash escaping; Postgres, Redshift, Snowflake, MySQL, SQL Server, DuckDB, and SQLite use doubled apostrophes. SQL templates reject apostrophes for unknown connection types; use `--config` if DAC cannot resolve the connection type.

SQL string placeholders must use ordinary single quotes. Backslashes and control characters in values, dynamic identifiers, SQL fragments, and ambiguous literal/comment syntax remain unsupported. These rules also apply after Jinja transformations, in named queries, widget tabs, and templated semantic expressions.

Structured semantic filters keep their value types: scalar operators take one value, `in` / `not_in` take a flat list, and `between` takes two bounds. The semantic engine quotes strings for the connection's dialect. Omitted filters use dashboard defaults; date presets are resolved and numeric select/text defaults are converted to strings before validation.

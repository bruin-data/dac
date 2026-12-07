# Annotations

Annotations draw vertical marker lines on time-series charts, such as app store releases or experiment rollouts, so a step in a metric can be matched to the event behind it. Each source is its own query; every row it returns becomes one line on the x axis, styled by its category. Hovering near a line shows its label in the chart tooltip.

```yaml
name: Game KPIs
connection: warehouse

filters:
  - name: period
    type: date-range
    default: last_90_days

annotations:
  launches:
    sql: |
      SELECT released_on AS date, title AS label, kind AS category
      FROM analytics.releases
      WHERE released_on BETWEEN '{{ filters.period.start }}' AND '{{ filters.period.end }}'
    categories:
      release: { color: "#111827", dash: solid }
      rollout: { color: "#7C3AED", dash: dashed }

rows:
  - widgets:
      - name: DAU
        type: chart
        chart: line
        sql: |
          SELECT day, dau FROM analytics.daily_kpis
          WHERE day BETWEEN '{{ filters.period.start }}' AND '{{ filters.period.end }}'
        x: { field: day }
        y: { field: dau }
```

If the query returns `(2026-11-13, "0.25.0 iOS", release)` and `(2026-11-10, "exp 125 Daily Challenge", rollout)`, the DAU chart, and every other date-axis chart on the dashboard, shows a solid near-black line on 13 Nov and a dashed purple line on 10 Nov.

## Where lines appear

Every `annotations` source is drawn on every `line`, `area`, vertical `bar` and `combo` chart whose x values are dates. You define it once, not on each widget. A chart with a non-date x axis (countries, plans) draws nothing. x values count as dates when every one is a `YYYY-MM` or `YYYY-MM-DD` string or an ISO timestamp, the same rule the chart uses for date labels. Bare years and epoch numbers don't count. Time zones are ignored: `2026-11-13T00:00:00+01:00` and `2026-11-13 00:00:00 UTC` both land on 13 Nov, like the date `2026-11-13`.

To choose sources for one chart, list them on the widget. To leave a chart out, use an empty list:

```yaml
- name: Ad revenue
  type: chart
  chart: bar
  annotations: [launches]   # only this source
  # ...

- name: Session length
  type: chart
  chart: line
  annotations: []           # no annotations
  # ...
```

On a chart grouped by week or month, an annotation sits on the bucket that contains its date, and the tooltip adds the exact date. Annotations outside the chart's date range are not drawn. A chart with a single date can't tell how long its bucket is: one month if the date is the 1st, otherwise every annotation from that date on.

## Source fields

| Field | Type | Description |
|-------|------|-------------|
| `sql` | string | Annotation query. Templated with the dashboard filters, like widget SQL |
| `query` | string | Name of a SQL query in `queries`, instead of `sql` |
| `data` | object | Inline `{columns, rows}`, instead of a query. Useful for a handful of fixed events |
| `connection` | string | Connection override. Defaults to the named query's, then the dashboard's |
| `date` | string | Column holding the event date or timestamp. Default `date` |
| `label` | string | Column holding the text shown on hover. Default `label` |
| `category` | string | Optional column whose value picks the style from `categories`. Default `category` |
| `color` | string | Hex colour for rows without a category style. Default: the theme's muted text colour |
| `dash` | string | `solid` (default), `dotted`, `dashed` or `long-dash` for rows without a category style |
| `categories` | map | Per-category `{ color, dash }`, keyed by the category value |

Set exactly one of `sql`, `query` or `data`. The column names are matched case-insensitively. Rows with an empty date are skipped.

Pick colours that read on both the light and dark themes. Pure black disappears on the dark theme, so prefer a dark grey such as `#111827`.

## Filters

An annotation query receives the same filter values as the charts. Restrict it to the date range filter, as above, so it doesn't read the whole table. The charts already hide anything outside their own range.

Any filter can narrow the annotations. For example, a select filter can choose which kinds to show:

```yaml
filters:
  - name: markers
    type: select
    multiple: true
    options: { values: [release, rollout] }
    default: [release, rollout]

annotations:
  launches:
    sql: |
      SELECT released_on AS date, title AS label, kind AS category
      FROM analytics.releases
      WHERE kind IN ('{{ filters.markers | join("','") }}')
```

## Showing and hiding

While at least one chart on screen draws annotation lines, the dashboard header shows an annotations button (two vertical lines). It hides or shows every annotation line for the current viewer without re-running any chart query. Press `A` to do the same from the keyboard. The choice resets on reload.

## Validation

`dac validate` checks that each source sets exactly one of `sql`, `query` or `data`, that named queries exist and are SQL, that colours and dash styles are valid, and that widgets list only defined sources on supported charts. `dac check` and `dac validate --with-database` run each source's query alongside the widget queries, labelled `Annotation <name>`. A query that doesn't return its date and label columns fails with an error naming them. On the dashboard, a chart whose annotation source fails still renders, with a small warning mark in its top-right corner; hover it to see the source and the error.

## TSX

Declare a source with `<Annotation>` and choose sources per chart with the `annotations` prop. See [TSX format](/dashboards/tsx#annotation).

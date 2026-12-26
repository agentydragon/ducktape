# Tana Search Materialization

Compare a saved search's stored results with the results of evaluating its expression
against the same Tana JSON export. These commands print to stdout and leave the export file intact.

```bash
bb run //tana/export:materialize_searches_bin -- "$PWD/export.json" --list
bb run //tana/export:materialize_searches_bin -- "$PWD/export.json" --search-id SEARCH_ID
bb run //tana/export:materialize_searches_bin -- "$PWD/export.json" --all
```

Use `--list` to find the ID. The report prints the parsed expression, both result counts,
and up to ten missing and ten extra nodes. The comparison uses node IDs and ignores result
ordering.

Re-evaluation supports tags, field values, case-insensitive name substrings, AND/OR/NOT,
and event and meeting types. It follows view-embedded definitions, applies `searchContextNode`,
resolves `PARENT` from the containing node, and skips trash and deleted nodes. Comparisons use
node IDs and ignore ordering. `FROM CALENDAR`, `<DATE OVERLAPS>`, and `<Event status>` currently
produce no matches.

See the [saved-search export format](search_node_analysis.md) for the fields and system IDs used.

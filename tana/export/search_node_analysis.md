# Saved search export format

[`parse_search_expression`](../query/search/parser.py) and [`materialize_search`](../query/search/materializer.py) define the subset of exported search data this toolkit re-evaluates. The [search command](SEARCH_README.md) compares that result with the export's stored children; it does not update the export.

## Fields used

- A search node has `props._docType: "search"`; `children` holds stored result node IDs.
- `props._metaNodeId` points to metadata containing the search expression. The parser finds a tuple whose first child is `SYS_A15`, either under the metadata node or inside a `viewDef` child.
- `props.searchContextNode` scopes evaluation to that node and its descendants. `props._ownerId` supplies the containing node used to resolve a `PARENT` field value to its name.

## Expressions re-evaluated

- `SYS_A41`, `SYS_A42`, and `SYS_A43` are AND, OR, and NOT.
- `SYS_T103` and `SYS_T98` select event and meeting nodes. Other system types are not supported.
- A node with supertags is treated as a tag search; a named node without supertags is a case-insensitive substring search.
- A tuple whose first child names a field becomes a field-value search. Multiple top-level components are combined with AND.
- `FROM CALENDAR`, `<DATE OVERLAPS>`, and `<Event status>` currently produce no matches.

Evaluation skips trash and deleted nodes by default. The command compares stored and evaluated results by node ID and ignores ordering; this is not a reconstruction of Tana's view layout, sorting, or table associations.

The [search-node fixture](../testdata/search_node/LkFZLMTHylYl.json) and [materializer tests](test_materialize_searches.py) show the supported exported shapes.

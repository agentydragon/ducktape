# JavaScript inventories

[Generate a host feature report](host_inventory.mjs) for a file or directory. After
[setting up Node](../acorn/README.md#run-directly-with-node), run from `devinfra/js/debundle/`:

```sh
mkdir -p .tmp-inventory
node estree/inventory/host_inventory.mjs scan /path/to/bundle > .tmp-inventory/hosts.json
node estree/inventory/host_inventory.mjs render .tmp-inventory/hosts.json > .tmp-inventory/hosts.md
```

The scanner reads function bodies even if they never run. It can miss aliases and computed keys.
The JSON includes application names. The Markdown report omits unrecognized globals and member
paths by default. Use `render --full` to include them.

The [model generator tests](../../model/gen_validity_test.mjs) use the
[syntax inventory](syntax_inventory.mjs) to check which JavaScript forms they exercise.

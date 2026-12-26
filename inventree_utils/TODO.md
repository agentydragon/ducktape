# TODO

- Replace `rai_plugin_layer`'s host `python3`/`tar` extraction genrule with a reproducible layer. Choose the packaging design, normalize archive timestamps and ownership, then verify uncached builds emit byte-identical tar files and run `bbr test //inventree_utils/rai_plugin:test_image` to check discovery and import in the pinned image.

## Supplier parts

- Populate missing `SupplierPart` links and images and normalize existing URLs.
- When a stock item has exactly one candidate `SupplierPart`, ask for
  confirmation before linking them.

# InvenTree tools

[Beautifier commands](beautifier/cli.py) update parts in the selected instance.

```bash
bb run //inventree_utils/beautifier:beautifier_bin -- fix-lcsc-links
```

`fix-lcsc-links` shortens recognized LCSC URLs. `upload-lcsc-images` requires
exactly one LCSC supplier record to source a missing part image. `assign-jellybean` fills
“Jellybean P/N”. [SupplierPart work](TODO.md) is separate.

## Stock labels

[`deploy_template`](tasks.py) uploads the
[WIP template](labels/smd_1x1_stockitem_wip.html) to “Rai stock item - 1x1 SMD snap box”
**before** rendering. The current sample uses fixed IDs and overwrites
`all_parts_labels.pdf`. The [other template](labels/smd_1x1_stockitem.html)
has QR and barcode examples.

The [InvenTree helper](https://github.com/inventree/InvenTree/blob/7362305296146e98c8f528b6e40c43f4757d3941/src/backend/InvenTree/report/templatetags/barcode.py#L98)
passes barcode options to the
[writer](https://github.com/WhyNotHugo/python-barcode/blob/2f96373fb25939b8fa98e1a9537a0ecfe26eb708/barcode/writer.py).
The compact label trial used `{% barcode qr_data margin_top=0 margin_bottom=0 module_height=2 %}`.
For QR, the template uses `border=0` and shows an `error_correction="L"` variant.

## Plugin deployment

The [parked HelmRelease](../cluster/parked/inventree/app/helmrelease.yaml)
requires `raiplugin`. [Image publishing and revival](../cluster/parked/inventree/TODO.md)

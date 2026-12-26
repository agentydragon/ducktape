# `py_image_layer` awk escape warning

```text
awk: cmd. line:8: warning: escape sequence `\.' treated as plain `.'
```

In [rules_py 1.13.0](https://github.com/aspect-build/rules_py/blob/v1.13.0/py/private/py_image_layer.bzl#L52-L93)
the wheel exclusion emits `$1 ~ "\.whl$"` in awk. The
[repository patch](../../third_party/aspect_rules_py/image_layer_tags.patch)
only forwards rule attributes.

GNU awk 5.4.1 drops the backslash while reading the string. The resulting
regular expression accepts any character before `whl`. A minimal probe:

```sh
printf '%s\n' a.whl xwhl | awk '$1 ~ "\.whl$"'
```

Both lines match. With `$1 ~ "[.]whl$"`, only `a.whl` matches. Use that
form for the upstream wheel filter. The default `.runfiles` groups already
emit two backslashes into the awk string. The probe establishes a suffix
mismatch. Whether an image loses a real file depends on its manifest.

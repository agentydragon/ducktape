"""Read the imports of Debundle's Lean modules when Bazel loads their packages."""

_KINDS = {
    "import": "private",
    "meta import": "meta",
    "public import": "public",
    "public meta import": "public_meta",
}

def _imports(text):
    """Collect the imports in a Lean file's header, by kind."""
    imports = {}
    comment = False
    for line in text.split("\n"):
        line = line.strip()
        if comment or line.startswith("/-"):
            comment = "-/" not in line
            continue
        if not line or line == "module" or line.startswith("--"):
            continue
        prefix, separator, module = line.partition("import ")
        if not separator or prefix + "import" not in _KINDS:
            break
        module = module.partition("--")[0].removeprefix("all ").strip()
        imports.setdefault(_KINDS[prefix + "import"], []).append(module)
    return imports

def _lean_imports_impl(rctx):
    root = rctx.path(rctx.attr.root).dirname
    modules = {}

    # Each entry is a directory, its package, and its path within that package.
    level = [(root, rctx.attr.root.package, "")]
    for _ in range(32):
        below = []
        for directory, package, inside in level:
            for entry in directory.readdir():
                if entry.is_dir:
                    if entry.basename in ["fixtures", "node_modules"]:
                        continue
                    path = "{}{}/".format(inside, entry.basename)
                    if entry.get_child("BUILD.bazel").exists:
                        below.append((entry, "{}/{}{}".format(package, inside, entry.basename), ""))
                    else:
                        below.append((entry, package, path))
                elif entry.basename.endswith(".lean"):
                    # `rules_lean` derives the same name from the path.
                    module = (inside + entry.basename).removesuffix(".lean").replace("/", ".")
                    if module in modules:
                        fail("Lean module {} is in both {} and {}".format(module, modules[module]["package"], package))
                    modules[module] = {"package": package} | _imports(rctx.read(entry))
        level = below
    if level:
        fail("Lean sources are nested too deeply under {}".format(root))

    rctx.file("BUILD.bazel", "")
    rctx.file("modules.bzl", "MODULES = {}\n".format(json.encode_indent(modules)))

lean_imports = repository_rule(
    implementation = _lean_imports_impl,
    attrs = {"root": attr.label(mandatory = True, doc = "The BUILD file of the topmost package to scan.")},
    doc = "Map each Lean module under a package to its Bazel package and its imports, for `lean_modules`.",
)

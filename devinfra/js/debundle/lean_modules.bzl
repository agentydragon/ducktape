"""Declare Lean targets, taking dependencies from the sources' imports."""

load("@debundle_lean_imports//:modules.bzl", "MODULES")
load("@rules_lean//lean:defs.bzl", "lean_library", _lean_proof_test = "lean_proof_test")

# Modules whose source is not in this tree. A handwritten `lean_library` declares each generated one.
_OTHER_MODULES = {
    "EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Table": Label("//devinfra/js/debundle:EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Table"),
    "EsmSplit.CoreJS.Runtime.Web.Window.Standard": Label("//devinfra/js/debundle:EsmSplit.CoreJS.Runtime.Web.Window.Standard"),
    "Hash.Sha256.Fast": Label("@lean4_hash//:fast"),
    "Hash.Sha256.Hex": Label("@lean4_hash//:hex"),
    "Selector.Globals": Label("//devinfra/js/debundle/selectors:Selector.Globals"),
}

_TOOLCHAIN = ["Init", "Lean", "Std"]

def _targets(modules):
    targets = []
    for module in modules:
        if module in MODULES:
            targets.append(Label("//{}:{}".format(MODULES[module]["package"], module)))
        elif module in _OTHER_MODULES:
            targets.append(_OTHER_MODULES[module])
        elif module.partition(".")[0] not in _TOOLCHAIN:
            fail("No target owns Lean module {}. List generated and external modules in lean_modules.bzl.".format(module))
    return targets

def lean_modules(srcs, testonly = None, visibility = None):
    """Declare a `lean_library` for each module, named after the module."""
    for src in srcs:
        module = src.removesuffix(".lean").replace("/", ".")
        imports = MODULES[module]
        public = imports.get("public", [])
        lean_library(
            name = module,
            testonly = testonly,
            srcs = [src],
            meta_deps = _targets(imports.get("meta", [])),
            module_system = True,
            private_deps = _targets([name for name in imports.get("private", []) if name not in public]),
            public_meta_deps = _targets(imports.get("public_meta", [])),
            visibility = visibility,
            deps = _targets(public),
        )

def lean_proof_test(name, modules, **kwargs):
    """Audit the axioms of `modules`."""
    _lean_proof_test(name = name, modules = modules, deps = _targets(modules), **kwargs)

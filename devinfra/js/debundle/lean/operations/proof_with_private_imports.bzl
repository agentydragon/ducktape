"""Test-only proof modules that need the implementation of an opaque dependency."""

load("@rules_lean//lean:defs.bzl", "LeanInfo")
load("@rules_lean//lean:toolchain.bzl", "LEAN_TOOLCHAIN_TYPE")

def _proof_module_impl(ctx):
    tc = ctx.toolchains[LEAN_TOOLCHAIN_TYPE]
    deps = [dep[LeanInfo] for dep in ctx.attr.deps]
    private = [name for dep in deps for name in dep.direct_modules]
    imports = {}
    extra = []
    for name, olean, server, body, _, _ in depset(transitive = [dep.import_parts for dep in deps]).to_list():
        parts = [olean]
        if name in private:
            parts += [server, body]
            extra += [server, body]
        imports[name] = [[part.path for part in parts]]
    name = ctx.attr.module
    setup = ctx.actions.declare_file(ctx.label.name + ".setup.json")
    ctx.actions.write(setup, json.encode({
        "dynlibs": [],
        "importArts": imports,
        "isModule": True,
        "name": name,
        "options": {},
        "plugins": [],
    }))
    stem = ctx.label.name + "/" + name.replace(".", "/")
    outs = [ctx.actions.declare_file(stem + ext) for ext in [".olean", ".olean.server", ".olean.private", ".ir.sig", ".ir"]]
    ctx.actions.run(
        executable = tc.lean,
        arguments = ["--error=hasSorry", "--setup", setup.path, "-o", outs[0].path, ctx.file.src.path],
        inputs = depset([ctx.file.src, setup] + extra, transitive = [tc.lean_files] + [dep.public_oleans for dep in deps]),
        outputs = outs,
        mnemonic = "LeanProofModule",
    )
    return [
        DefaultInfo(files = depset(outs)),
        LeanInfo(
            direct_modules = [name],
            exported_meta_parts = depset(),
            import_parts = depset([(name,) + tuple(outs)], transitive = [dep.import_parts for dep in deps]),
            module_oleans = depset([(name, outs[0])], transitive = [dep.module_oleans for dep in deps]),
            objects = depset(),
            oleans = depset(outs, transitive = [dep.oleans for dep in deps]),
            public_oleans = depset([outs[0]], transitive = [dep.public_oleans for dep in deps]),
        ),
    ]

# Produced only for kernel checking and lean_proof_test, never for linking.
proof_module_test_lib = rule(
    implementation = _proof_module_impl,
    attrs = {
        "deps": attr.label_list(providers = [LeanInfo]),
        "module": attr.string(mandatory = True),
        "src": attr.label(allow_single_file = [".lean"], mandatory = True),
    },
    toolchains = [LEAN_TOOLCHAIN_TYPE],
)

"""Hermetic Crossplane API method and deep-copy generation, shared by the Crossplane providers."""

load("@bazel_skylib//lib:shell.bzl", "shell")
load("@io_bazel_rules_go//go:def.bzl", "GoPath")
load(":gopath_codegen.bzl", "GO_TOOLCHAIN", "run_gopath_codegen")

_PROVIDER_CONFIG_OUTPUTS = [
    "zz_generated.pc.go",
    "zz_generated.pcu.go",
    "zz_generated.pculist.go",
]

def _provider_codegen_impl(ctx):
    names = [
        "zz_generated.deepcopy.go",
        "zz_generated.managed.go",
        "zz_generated.managedlist.go",
    ]
    if ctx.attr.provider_config:
        names += _PROVIDER_CONFIG_OUTPUTS
    outputs = [ctx.actions.declare_file(ctx.label.name + "/" + n) for n in names]
    run_gopath_codegen(
        ctx = ctx,
        gopath = ctx.attr.gopath[GoPath],
        outputs = outputs,
        tools = [ctx.attr.controller_gen[DefaultInfo].files_to_run, ctx.attr.angryjet[DefaultInfo].files_to_run],
        command = """
CONTROLLER_GEN="$PWD"/{controller_gen}
ANGRYJET="$PWD"/{angryjet}
OUTDIR="$PWD"/{outdir}
mkdir -p "$GOCACHE/gopath" "$OUTDIR"
cp -R "$GOPATH"/. "$GOCACHE/gopath/"
chmod -R u+w "$GOCACHE/gopath"
export GOPATH="$GOCACHE/gopath"
PKGDIR="$GOPATH/src/"{importpath}
"$CONTROLLER_GEN" object {paths} "output:dir=$PKGDIR"
"$ANGRYJET" generate-methodsets {importpath}
for f in {files}; do cp "$PKGDIR/$f" "$OUTDIR/$f"; done
""".format(
            controller_gen = shell.quote(ctx.executable.controller_gen.path),
            angryjet = shell.quote(ctx.executable.angryjet.path),
            outdir = shell.quote(outputs[0].dirname),
            importpath = shell.quote(ctx.attr.importpath),
            paths = shell.quote("paths=" + ctx.attr.importpath),
            files = " ".join([shell.quote(n) for n in names]),
        ),
        mnemonic = "CrossplaneAPICodegen",
        progress_message = "Generating Crossplane API methods for %{label}",
    )
    return [DefaultInfo(files = depset(outputs))]

provider_codegen = rule(
    implementation = _provider_codegen_impl,
    attrs = {
        "gopath": attr.label(mandatory = True, providers = [GoPath]),
        "importpath": attr.string(mandatory = True),
        # The provider's own isolated `go_deps` pin these tools, so each provider names them.
        "controller_gen": attr.label(mandatory = True, cfg = "exec", executable = True),
        "angryjet": attr.label(mandatory = True, cfg = "exec", executable = True),
        # Whether the package declares ProviderConfig types, for which angryjet emits the extra `pc` files.
        "provider_config": attr.bool(mandatory = True),
    },
    toolchains = [GO_TOOLCHAIN],
)

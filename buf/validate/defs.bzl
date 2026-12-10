"""Copy a public proto library's source into a package for TypeScript generation."""

load("@protobuf//bazel/common:proto_info.bzl", "ProtoInfo")

def _proto_source_impl(ctx):
    sources = ctx.attr.proto[ProtoInfo].direct_sources
    if len(sources) != 1:
        fail("expected exactly one proto source")
    output = ctx.actions.declare_file("validate.proto")
    ctx.actions.run_shell(
        inputs = sources,
        outputs = [output],
        command = 'cp "$1" "$2"',
        arguments = [sources[0].path, output.path],
    )
    return [DefaultInfo(files = depset([output]))]

proto_source = rule(
    implementation = _proto_source_impl,
    attrs = {"proto": attr.label(mandatory = True, providers = [ProtoInfo])},
)

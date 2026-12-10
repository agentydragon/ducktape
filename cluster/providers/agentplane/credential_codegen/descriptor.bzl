"""Compile a protobuf descriptor with source comments for the Crossplane projection."""

load("@protobuf//bazel/common:proto_info.bzl", "ProtoInfo")

def _descriptor_impl(ctx):
    info = ctx.attr.proto[ProtoInfo]
    if len(info.direct_sources) != 1:
        fail("expected one direct proto source")
    output = ctx.actions.declare_file(ctx.label.name + ".pb")
    roots = ["-I" + root for root in info.transitive_proto_path.to_list() if root != "."]
    ctx.actions.run(
        executable = ctx.executable._protoc,
        arguments = ["-I.", "--include_imports", "--include_source_info", "--descriptor_set_out=" + output.path] + roots + [info.direct_sources[0].path],
        inputs = info.transitive_sources,
        outputs = [output],
        mnemonic = "CredentialDescriptor",
    )
    return [DefaultInfo(files = depset([output]))]

credential_descriptor = rule(
    implementation = _descriptor_impl,
    attrs = {
        "proto": attr.label(mandatory = True, providers = [ProtoInfo]),
        "_protoc": attr.label(default = Label("//devinfra/python:protoc"), executable = True, cfg = "exec"),
    },
)

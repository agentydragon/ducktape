"""Generate a Go registration table alongside the Action executor."""

load("@protobuf//bazel/common:proto_info.bzl", "ProtoInfo")

def _actions(ctx):
    info = ctx.attr.proto[ProtoInfo]
    if len(info.direct_sources) != 1:
        fail("expected one service proto")
    out = ctx.actions.declare_file(ctx.label.name + ".go")
    roots = ["-I" + r for r in info.transitive_proto_path.to_list() if r != "."]

    # The service proto's Go package comes from its go_proto_library, not a `go_package` option: buf
    # lint wants one `go_package` per proto package, and Bazel splits some proto packages across Go
    # packages.
    mappings = ["M{}={}".format(info.direct_sources[0].path, ctx.attr.importpath)] + [
        "M{}={}".format(src.path, src.path)
        for src in info.transitive_sources.to_list()
        if not src.path.startswith("external/") and src not in info.direct_sources
    ]
    ctx.actions.run(
        executable = ctx.executable._protoc,
        arguments = [
            "-I.",
            "--plugin=protoc-gen-actions=" + ctx.executable._plugin.path,
            "--actions_out=" + out.dirname,
            "--actions_opt=" + ",".join(["output=" + out.basename] + mappings),
        ] + roots + [info.direct_sources[0].path],
        inputs = info.transitive_sources,
        tools = [ctx.executable._plugin],
        outputs = [out],
        mnemonic = "GenerateActions",
        use_default_shell_env = True,
    )
    return DefaultInfo(files = depset([out]))

action_bindings = rule(
    implementation = _actions,
    attrs = {
        # The `importpath` of the service proto's go_proto_library.
        "importpath": attr.string(mandatory = True),
        "proto": attr.label(providers = [ProtoInfo], mandatory = True),
        "_plugin": attr.label(default = Label(":protoc_gen_actions"), executable = True, cfg = "exec"),
        "_protoc": attr.label(default = Label("//devinfra/python:protoc"), executable = True, cfg = "exec"),
    },
)

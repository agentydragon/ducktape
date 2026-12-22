def inline_workspace_source(extra_srcs = [], visibility = ["//cluster/cdk8s:__subpackages__"]):
    """Expose a GitOps module's native HCL to its cdk8s Inline Workspace."""
    native.filegroup(
        name = "inline_source",
        srcs = native.glob(["*.tf"]) + extra_srcs,
        visibility = visibility,
    )

"""Build Lean test executables and register those that run directly in Bazel."""

load("@rules_lean//lean:defs.bzl", "lean_binary")
load("@rules_shell//shell:sh_test.bzl", "sh_test")

def executable_test(name, module):
    """Run a Lean test module that needs no arguments or extra runfiles."""
    runner = name + "_runner"
    lean_binary(
        name = runner,
        testonly = True,
        deps = [":" + module],
    )
    sh_test(
        name = name,
        srcs = [Label("//devinfra/js/debundle:checked_split_test.sh")],
        args = ["$(rlocationpath :%s)" % runner],
        data = [":" + runner],
        use_bash_launcher = True,
    )

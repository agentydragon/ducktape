"""Local nested GNOME Shell for an extension distribution and desktop daemon."""

load("@aspect_bazel_lib//lib:jq.bzl", "jq")
load("@rules_shell//shell:sh_binary.bzl", "sh_binary")

def gnome_devkit(name, extension_zip, daemon, fixture_env, default_fixture = None, daemon_arg = "-", host_bus_env = "-"):
    uuid = name + "_uuid"
    jq(
        name = uuid,
        srcs = ["metadata.json"],
        out = uuid + ".txt",
        args = ["--exit-status", "--raw-output"],
        filter = '.uuid | select(test("^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+$"))',
    )
    data = [":" + uuid, extension_zip, daemon]
    fixture_arg = "-"
    if default_fixture:
        data.append(default_fixture)
        fixture_arg = "$(rlocationpath %s)" % default_fixture
    sh_binary(
        name = name,
        srcs = ["//gnome:devkit.sh"],
        args = [
            "$(rlocationpath :%s)" % uuid,
            "$(rlocationpath %s)" % extension_zip,
            "$(rlocationpath %s)" % daemon,
            fixture_env,
            fixture_arg,
            daemon_arg,
            host_bus_env,
        ],
        data = data,
        use_bash_launcher = True,
    )

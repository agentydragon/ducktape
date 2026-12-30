"""Macro: cdk8s_import — generate typed Python cdk8s constructs from a CRD YAML.

Wraps `cdk8s import` (cdk8s-cli), which generates jsii-backed constructs the same way
upstream cdk8s_plus_34 was generated for core Kubernetes types. Unlike the manifest
files under cluster/k8s (committed because Flux reads them from git), this is a
compile-time codegen dependency -- outputs are pure build artifacts, never committed.

"Generated bindings load and synthesize under Bazel" is a property of this mechanism,
not of any one CRD -- every Flux synth (//cluster/cdk8s:test_flux) proves it.
A caller importing another CRD doesn't need its own smoke test.
"""

load("@aspect_rules_js//js:defs.bzl", "js_run_binary")
load("@npm_ducktape//:cdk8s-cli/package_json.bzl", cdk8s_bin = "bin")
load("//devinfra/python:defs.bzl", "py_library")

_CRD_TAG = "cdk8s-imported-crd"

def imported_crds(name, visibility):
    """A filegroup of the CRDs every earlier `cdk8s_import` in this package was given.

    Call it once, after the package's last `cdk8s_import`. Schema validation of the rendered
    manifests reads these (//cluster/validation:test_kubeconform), so a kind the generator can
    emit always has the schema its bindings were generated from.
    """
    native.filegroup(
        name = name,
        srcs = sorted([
            ":" + rule["name"]
            for rule in native.existing_rules().values()
            if _CRD_TAG in rule["tags"]
        ]),
        visibility = visibility,
    )

def _outs(root, module_name, package_path, files):
    return [root + "/" + module_name + "/" + package_path + "/" + f for f in files]

def _extracted_crd(name, source, args):
    native.genrule(
        name = name,
        srcs = [source],
        outs = [name + ".yaml"],
        cmd = " ".join(["$(location //devinfra/k8s:extract_crd_bin)"] + args + ["$(location {})".format(source), "$@"]),
        tools = ["//devinfra/k8s:extract_crd_bin"],
        visibility = ["//visibility:private"],
    )
    return name

def cdk8s_import(
        name,
        crd,
        module_name,
        module_path,
        jsii_module_path = None,
        python_module_path = None,
        visibility = None,
        crd_name = None,
        crd_version = None,
        crd_go_key = None,
        crd_wrap_kind = None,
        crd_remove_paths = []):
    """Generate a py_library of typed cdk8s constructs from an upstream CRD YAML.

    Args:
        name:        Name of the output py_library target.
        crd:         Label of a CRD YAML (apiextensions.k8s.io CustomResourceDefinition), or
                      an upstream CRD bundle when crd_name is set. Usually an http_file target
                      (MODULE.bazel), never a vendored in-tree copy.
        crd_name:    Metadata name of the CRD to extract from a multi-document bundle. When
                      omitted, crd is passed directly to cdk8s import.
        crd_version: Optional CRD version to keep when extracting. Useful when the bundle lists
                      a deprecated version after its storage version.
        crd_go_key:  Read crd as a generated Go file and extract the raw-string map value under
                      this key (upstreams that embed CRDs in Go instead of publishing YAML).
        crd_wrap_kind: The crd_go_key value is only an `openAPIV3Schema` entry: wrap it in a
                      namespaced CRD of this kind, named crd_name (`<plural>.<group>`), serving
                      crd_version.
        crd_remove_paths: Optional dotted paths to remove from the extracted schema before
                      importing. Use only to work around cdk8s/jsii generator limitations; this
                      does not modify the installed CRD.
        module_name: A unique top-level Python package name for this import (the `NAME` half of
                      `cdk8s import NAME:=SPEC`). Required -- cdk8s's default naming reverse-DNSes
                      the CRD's `spec.group` into a bare top-level path (e.g. `io/fluxcd/...` for
                      group `kustomize.toolkit.fluxcd.io`), and `io` collides with the Python
                      stdlib `io` module (not a namespace package, so `import io.fluxcd...` fails).
                      Prefixing with a real module_name keeps the reverse-DNS path as a harmless
                      subpackage instead.
        module_path: The jsii-derived import path cdk8s assigns from the CRD's `spec.group`
                      (reverse-DNS, dots to slashes -- e.g. group `kustomize.toolkit.fluxcd.io`
                      and kind `Kustomization` import as `io/fluxcd/toolkit/kustomize`). Run
                      `cdk8s import NAME:=<crd> --language python -o imports` locally once to
                      find it; wrong values fail loudly (declared outs the action doesn't produce).
                      A group segment containing a dash (e.g. `external-secrets.io`) gets
                      underscored here (`io/external_secrets`) since it's also a Python package
                      path -- see jsii_module_path for the one place that dash survives.
        jsii_module_path: The same reverse-DNS path, but exactly as cdk8s names the `_jsii/*.jsii.tgz`
                      assembly tarball -- unlike the Python package directory, that name keeps a
                      dashed group segment as-is (an npm/jsii package name, not a Python one).
                      Defaults to module_path, which is correct whenever the group has no dashes;
                      pass the dashed variant explicitly when it does (checked the same way as
                      module_path: run `cdk8s import` locally once and read the actual filename
                      under `_jsii/`).
        python_module_path: The package path Python imports the constructs from. Defaults to
                      module_path; pass it only when a module_path segment is a Python keyword
                      (group `redis.redis.opstreelabs.in` imports as `in/opstreelabs/redis/redis`,
                      and `import x.in...` is a syntax error). The generated package is moved
                      there unchanged: its code imports only relatively and loads its jsii
                      assembly via `__name__`, so the directory it lives in is free to change.
        visibility:  Visibility of the output py_library target.
    """
    schema_crd = crd
    if crd_name != None:
        source = crd
        extract_args = ["--name", crd_name]
        if crd_go_key != None:
            extract_args.extend(["--go-key", crd_go_key])
        if crd_wrap_kind != None:
            extract_args.extend(["--wrap-kind", crd_wrap_kind])

        # What the cluster serves: every version, nothing removed. A wrapped schema entry has
        # only the version it is wrapped as.
        served_args = extract_args + (["--version", crd_version] if crd_wrap_kind != None else [])
        import_args = list(extract_args)
        if crd_version != None:
            import_args.extend(["--version", crd_version])
        for path in crd_remove_paths:
            import_args.extend(["--remove-path", path])

        crd = ":" + _extracted_crd("_" + name + "_crd", source, import_args)
        schema_crd = crd if import_args == served_args else ":" + _extracted_crd("_" + name + "_served_crd", source, served_args)
    elif crd_version != None or crd_go_key != None or crd_wrap_kind != None or crd_remove_paths:
        fail("cdk8s_import: crd_version/crd_go_key/crd_wrap_kind/crd_remove_paths require crd_name")

    native.filegroup(
        name = name + "_crd",
        srcs = [schema_crd],
        tags = [_CRD_TAG],
        visibility = ["//visibility:private"],
    )

    jsii_module_path = jsii_module_path if jsii_module_path != None else module_path
    python_module_path = python_module_path if python_module_path != None else module_path
    out_dir = "_" + name + "_imports"
    generate_dir = out_dir if python_module_path == module_path else "_" + name + "_generated"
    jsii_tarball = "_jsii/" + module_name + "_" + jsii_module_path.replace("/", "") + "@0.0.0.jsii.tgz"
    py_files = ["__init__.py", "_jsii/__init__.py"]
    data_files = ["py.typed", jsii_tarball]

    cdk8s_bin.cdk8s_binary(
        name = "_" + name + "_cdk8s_bin",
        # jsii-pacmak shells out to a real `npm pack` to build the _jsii/*.jsii.tgz
        # assembly tarball -- include_npm puts a real npm on PATH for it to find.
        include_npm = True,
        visibility = ["//visibility:private"],
    )

    js_run_binary(
        name = "_" + name + "_generate",
        srcs = [crd],
        # crd is an http_file (MODULE.bazel) in an external repo -- copy_to_bin can't
        # (and doesn't need to) copy it into the output tree first.
        copy_srcs_to_bin = False,
        outs = _outs(generate_dir, module_name, module_path, py_files + data_files),
        args = [
            "import",
            # js_binary tools default to running with cwd = bazel-out/<config>/bin (the
            # output tree root); $(location) expands to an exec-root-relative path, so
            # climb back out of bindir (3 levels) before descending into external/.
            "{}:=../../../$(location {})".format(module_name, crd),
            "--language",
            "python",
            "--no-check-upgrade",
            "--no-save",
            "-o",
            native.package_name() + "/" + generate_dir,
        ],
        tool = ":_" + name + "_cdk8s_bin",
    )

    if generate_dir != out_dir:
        generated = _outs(generate_dir, module_name, module_path, py_files + data_files)
        moved = _outs(out_dir, module_name, python_module_path, py_files + data_files)
        for i in range(len(generated)):
            native.genrule(
                name = "_{}_move_{}".format(name, i),
                srcs = [":" + generated[i]],
                outs = [moved[i]],
                cmd = "cp $< $@",
                visibility = ["//visibility:private"],
            )

    py_library(
        name = name,
        srcs = _outs(out_dir, module_name, python_module_path, py_files),
        data = _outs(out_dir, module_name, python_module_path, data_files),
        imports = [out_dir],
        deps = [
            "@pypi//cdk8s",
            "@pypi//constructs",
            "@pypi//jsii",
            "@pypi//publication",
            "@pypi//typing_extensions",
        ],
        visibility = visibility,
    )

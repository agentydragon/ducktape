"""Packaging shared by the in-repo Crossplane providers."""

load("@rules_oci//oci:defs.bzl", "oci_image")
load("@rules_pkg//pkg:tar.bzl", "pkg_tar")

def crossplane_provider_image(name, binary, crds, license_dir, package_meta = "package/crossplane.yaml", license_file = "LICENSE-APACHE-2.0", visibility = None):
    """The provider's Crossplane package and its runtime image, as one OCI image.

    Crossplane reads package.yaml (the package metadata followed by every CRD) from the flattened
    image filesystem and runs the same image as the provider's controller. Declare at most one per
    package: the helper targets (package_manifest, package_layer, binary_layer, license_layer) and the
    generated package.yaml have fixed names, which also keep the image's recorded build history, and
    so its digest, unchanged.

    Args:
        name: The image target.
        binary: The provider's Go binary, installed as /usr/local/bin/provider.
        crds: The target producing a directory of the provider's CRD YAML files.
        license_dir: Directory name under /usr/share/licenses for the license file.
        package_meta: The Crossplane package metadata (package/crossplane.yaml).
        license_file: The license of the code adapted from the Crossplane provider template.
        visibility: Visibility of the image.
    """
    native.genrule(
        name = "package_manifest",
        srcs = [package_meta, crds],
        outs = ["package.yaml"],
        cmd = 'cat $(location %s) > "$@"; for crd in $(location %s)/*.yaml; do printf "\\n---\\n" >> "$@"; cat "$$crd" >> "$@"; done' % (package_meta, crds),
    )

    pkg_tar(
        name = "package_layer",
        srcs = [":package_manifest"],
        package_dir = "/",
    )

    pkg_tar(
        name = "binary_layer",
        srcs = [binary],
        mode = "0755",
        package_dir = "/usr/local/bin",
    )

    pkg_tar(
        name = "license_layer",
        srcs = [license_file],
        package_dir = "/usr/share/licenses/" + license_dir,
    )

    oci_image(
        name = name,
        base = "@distroless_static_debian13_linux_amd64",
        entrypoint = ["/usr/local/bin/provider"],
        labels = {"org.opencontainers.image.source": "https://github.com/agentydragon/ducktape"},
        tars = [
            ":binary_layer",
            ":license_layer",
            ":package_layer",
        ],
        user = "65532:65532",
        visibility = visibility,
    )

"""The compiler and source identity of the LiteLLM Crossplane package."""

import argparse

ADAPTER_REVISION = "5cc2f4308916642f4342cfd61e6ffe1362570fb0"
GO_VERSION = "1.26.11"
PACKAGE_REGISTRY = "git.allegedly.works/ducktape-ci"
PACKAGE_TAG = f"v2.1.0-1.ducktape.{ADAPTER_REVISION[:12]}.go{GO_VERSION}"
PACKAGE_REFERENCE = f"{PACKAGE_REGISTRY}/provider-litellm:{PACKAGE_TAG}"


def main() -> None:
    fields = {
        "adapter_revision": ADAPTER_REVISION,
        "go_version": GO_VERSION,
        "package_registry": PACKAGE_REGISTRY,
        "package_tag": PACKAGE_TAG,
        "package_reference": PACKAGE_REFERENCE,
    }
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("field", choices=list(fields))
    print(fields[parser.parse_args().field])


if __name__ == "__main__":
    main()

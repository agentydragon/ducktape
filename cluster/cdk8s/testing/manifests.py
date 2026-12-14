from collections.abc import Iterable, Sequence
from pathlib import PurePosixPath
from typing import Any, cast

import yaml
from more_itertools import one


def find_resource(
    documents: Iterable[dict[str, Any]], kind: str, name: str, *, namespace: str | None = None
) -> dict[str, Any]:
    """The one document of `kind` named `name` (in `namespace`, if given); raises unless exactly one matches.

    A document without `metadata`, such as a `kustomization.yaml`, never matches.
    """
    matches = [
        doc
        for doc in documents
        if doc["kind"] == kind
        and doc.get("metadata", {}).get("name") == name
        and (namespace is None or doc["metadata"].get("namespace") == namespace)
    ]
    if len(matches) != 1:
        location = f" in namespace {namespace}" if namespace is not None else ""
        raise ValueError(f"Expected one {kind} named {name}{location}, found {len(matches)}")
    return matches[0]


def config_map_yaml(documents: Iterable[dict[str, Any]], name: str, key: str) -> dict[str, Any]:
    """The YAML mapping under `key` of the one ConfigMap named `name`."""
    return cast(dict[str, Any], yaml.safe_load(find_resource(documents, "ConfigMap", name)["data"][key]))


def mounted_config_text(documents: Sequence[dict[str, Any]], deployment: str, container: str, config_env: str) -> str:
    """Read the ConfigMap file named by a container's settings environment variable."""
    workload = find_resource(documents, "Deployment", deployment)
    pod = workload["spec"]["template"]["spec"]
    service = one(item for item in pod["containers"] if item["name"] == container)
    path = PurePosixPath(one(item["value"] for item in service["env"] if item["name"] == config_env))
    return mounted_config_file(documents, workload, service, path)


def mounted_config_file(
    documents: Sequence[dict[str, Any]], workload: dict[str, Any], container: dict[str, Any], path: PurePosixPath
) -> str:
    """Read a file directly inside a ConfigMap directory mounted by the Deployment's container."""
    pod = workload["spec"]["template"]["spec"]
    mount = one(item for item in container["volumeMounts"] if PurePosixPath(item["mountPath"]) == path.parent)
    volume = one(item for item in pod["volumes"] if item["name"] == mount["name"])
    config = find_resource(
        documents, "ConfigMap", volume["configMap"]["name"], namespace=workload["metadata"].get("namespace")
    )
    items = volume["configMap"].get("items")
    key = path.name if items is None else one(item["key"] for item in items if item["path"] == path.name)
    return cast(str, config["data"][key])


def mounted_config_yaml(
    documents: Sequence[dict[str, Any]], deployment: str, container: str, config_env: str
) -> dict[str, Any]:
    return cast(dict[str, Any], yaml.safe_load(mounted_config_text(documents, deployment, container, config_env)))

"""Kubernetes resource types and names for cdk8s-plus RBAC rules."""

from __future__ import annotations

import jsii
from cdk8s_plus_34 import ApiResource, IApiEndpoint, IApiResource


def as_api_resource(resource: ApiResource) -> IApiResource:
    """Expose a built-in or custom resource through the interface RBAC rules require."""
    endpoint = resource.as_api_resource()
    assert endpoint is not None
    return endpoint


def custom_resource(api_group: str, resource_type: str) -> IApiResource:
    return as_api_resource(ApiResource.custom(api_group=api_group, resource_type=resource_type))


@jsii.implements(IApiResource, IApiEndpoint)
class _NamedApiResource:
    """An IApiResource naming one object for a resourceNames-scoped RBAC rule."""

    def __init__(self, *, api_group: str, resource_type: str, resource_name: str) -> None:
        self._api_group = api_group
        self._resource_type = resource_type
        self._resource_name = resource_name

    def as_api_resource(self) -> IApiResource:
        return self

    def as_non_api_resource(self) -> str | None:
        return None

    @property
    def api_group(self) -> str:
        return self._api_group

    @property
    def resource_type(self) -> str:
        return self._resource_type

    @property
    def resource_name(self) -> str | None:
        return self._resource_name


def named_resource(api_group: str, resource_type: str, resource_name: str) -> _NamedApiResource:
    """Return the named API resource shape cdk8s-plus lacks for this RBAC rule."""
    return _NamedApiResource(api_group=api_group, resource_type=resource_type, resource_name=resource_name)

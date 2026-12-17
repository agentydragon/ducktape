"""Forgejo is being deleted with its data: its buckets, S3 identities and keys reclaim `Delete`, so
removing the `forgejo` Kustomization (deletionPolicy Delete) deletes the physical buckets and
revokes the keys instead of leaving them behind."""

from __future__ import annotations

from cdk8s import JsonPatch

from cluster.cdk8s.seaweedfs import s3


def delete_on_removal(storage: s3.PrivateBucket) -> None:
    for obj in (storage.bucket, storage.identity, storage.credentials):
        obj.add_json_patch(JsonPatch.add("/spec/reclaimPolicy", "Delete"))

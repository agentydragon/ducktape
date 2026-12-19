import { Anchor, Button, Card, Group, Stack, Text, Title } from "@mantine/core";
import { type JSX, useEffect, useState } from "react";
import { Link } from "react-router";
import type { Volume } from "../../../environments/v1/environment_service_pb";
import { TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { listVolumes } from "./client";
import { formatBytes } from "./resources";

export function volumeAvailable(v: Volume): boolean {
  return !v.environmentUid && !v.deleting && !!v.claimUid && ["Pending", "Bound"].includes(v.backingState);
}

export function useVolumes() {
  const [items, setItems] = useState<Volume[]>([]);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let active = true;
    setLoading(true);
    setError(null);
    void listVolumes()
      .then((volumes) => {
        if (active) setItems(volumes);
      })
      .catch((failure) => {
        if (active) setError(displayableError(failure));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [revision]);

  const refresh = () => setRevision((current) => current + 1);
  const listError =
    error === null ? null : (
      <Group gap="xs">
        <Text c="red" role="alert">
          Could not fetch volumes: {error}
        </Text>
        <Button variant="light" onClick={refresh}>
          Retry
        </Button>
      </Group>
    );
  return { items, loading, listError, refresh };
}

export function VolumesPage(): JSX.Element {
  const { items, loading, listError } = useVolumes();
  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Volumes
        </Title>
      </TopbarTitle>
      <Text size="sm">These volumes survive sandbox deletion. Storage owned by a sandbox is not listed here.</Text>
      {loading ? (
        <Text role="status">Loading volumes…</Text>
      ) : (
        (listError ??
        (items.length === 0 ? (
          <Text>No retained volumes.</Text>
        ) : (
          items.map((v) => (
            <Card withBorder key={v.request?.uid ?? v.claimUid} style={{ overflowWrap: "anywhere" }}>
              <Group justify="space-between">
                <Text fw={600}>
                  {v.request?.purpose === "HarnessStore" ? "Harness store" : v.request?.purpose} ·{" "}
                  {v.request && formatBytes(v.request.capacityBytes)} · {v.request?.storageClass}
                </Text>
                <Group gap="xs">
                  {v.deleting && <Text c="red">Deleting</Text>}
                  {v.environmentUid ? (
                    <Text>
                      Attached to{" "}
                      {v.environmentName ? (
                        <Anchor component={Link} to={"/sandboxes/" + encodeURIComponent(v.environmentName)}>
                          {v.environmentName}
                        </Anchor>
                      ) : (
                        v.environmentUid
                      )}
                    </Text>
                  ) : (
                    !v.deleting && <Text>{volumeAvailable(v) ? "Available" : "Unattached · Not ready"}</Text>
                  )}
                </Group>
              </Group>
              <Text size="sm">{v.request?.uid}</Text>
              <Text size="sm" c="dimmed">
                {v.request?.layout} · {v.backingState || "Unknown"}
              </Text>
              <details>
                <summary>Storage details</summary>
                <Text size="sm">
                  Claim: {v.namespace}/{v.claimName} · {v.claimUid || "No claim UID"}
                </Text>
                {v.environmentUid && <Text size="sm">Sandbox UID: {v.environmentUid}</Text>}
              </details>
            </Card>
          ))
        )))
      )}
    </Stack>
  );
}

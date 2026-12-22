import { Button, Group, Stack, Table, Text, Title } from "@mantine/core";
import { type JSX, useEffect, useState } from "react";

import { displayableError } from "../transport/client";
import { listRuntimeAssignments, type RuntimeAssignment } from "./client";

import { RuntimeAdmission } from "../../../controlplane/environments/v1/environment_service_pb";

export function RuntimeAssignments({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  const [items, setItems] = useState<RuntimeAssignment[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    void listRuntimeAssignments(controller.signal)
      .then(
        (assignments) => {
          if (controller.signal.aborted) return;
          setItems(assignments.items);
          setError(null);
        },
        (failure: unknown) => {
          if (!controller.signal.aborted) setError(displayableError(failure));
        }
      )
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [refresh]);

  return (
    <Stack gap="xs" mt="xl" aria-labelledby="runtime-assignments-title">
      <Group justify="space-between" align="center">
        <Title id="runtime-assignments-title" order={2} size="h5">
          Runtime assignments
        </Title>
        <Button variant="light" size="xs" loading={loading} onClick={() => setRefresh((value) => value + 1)}>
          Refresh
        </Button>
      </Group>
      <Text size="sm" c="dimmed">
        Runtime placement and admission reported by EnvironmentService.
      </Text>
      {error && (
        <Text c="red" role="alert">
          Could not load Runtime assignments: {error}
          {items !== null ? " Showing the last successful inventory." : ""}
        </Text>
      )}
      {items === null && loading && <Text role="status">Loading Runtime assignments…</Text>}
      {items !== null && items.length === 0 && !loading && !error && (
        <Text c="dimmed">No Runtime assignments are currently reported.</Text>
      )}
      {items !== null && items.length > 0 && (
        <Table.ScrollContainer minWidth={1050}>
          <Table aria-label="Runtime assignments">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Environment</Table.Th>
                <Table.Th>Runtime</Table.Th>
                <Table.Th>Generation</Table.Th>
                <Table.Th>Admission</Table.Th>
                <Table.Th>Expected peer URI</Table.Th>
                <Table.Th>Accepted boot ID</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {items.map((assignment) => (
                <Table.Tr key={assignment.environmentUid}>
                  <Table.Td>
                    <Stack gap={2}>
                      <Button
                        variant="subtle"
                        size="compact-sm"
                        px={0}
                        w="fit-content"
                        onClick={() => onOpen(assignment.environmentName)}
                      >
                        {assignment.environmentName || "Unnamed environment"}
                      </Button>
                      <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
                        {assignment.environmentUid}
                      </Text>
                    </Stack>
                  </Table.Td>
                  <Table.Td style={{ whiteSpace: "nowrap" }}>
                    {assignment.host ? `${assignment.host}:${assignment.port}` : "—"}
                    <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
                      {assignment.incarnationUid || "No incarnation UID"}
                    </Text>
                  </Table.Td>
                  <Table.Td>{assignment.generation.toString()}</Table.Td>
                  <Table.Td>{RuntimeAdmission[assignment.admission]}</Table.Td>
                  <Table.Td style={{ overflowWrap: "anywhere" }}>{assignment.expectedPeerUri || "—"}</Table.Td>
                  <Table.Td style={{ overflowWrap: "anywhere" }}>{assignment.acceptedBootId || "—"}</Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </Stack>
  );
}

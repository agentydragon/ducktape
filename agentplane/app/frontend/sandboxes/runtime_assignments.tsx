import { Button, Stack, Table, Text, Title } from "@mantine/core";
import type { JSX } from "react";
import { RuntimeAdmission, type RuntimeAssignment } from "../../../controlplane/environments/v1/environment_service_pb";
import { followConnect } from "../transport/connect";
import { environments } from "../transport/environments_client";
import { useStreamStatus } from "../transport/stream_status";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";

// Each stream keeps its own view by Environment UID, published at caught_up and after each later change.
// CLEANUP(added 2026-12-24): Remove the snapshot case once no EnvironmentService replica sends
// WatchRuntimeAssignments snapshot chunks. Such a replica sends the whole set before every caught_up, so on its
// stream a caught_up after no chunk is an empty set.
function followAssignments(handlers: ValueWatchHandlers<RuntimeAssignment[]>): () => void {
  let view = new Map<string, RuntimeAssignment>();
  let chunked = false;
  let replacing = false;
  let complete = false;
  const publish = (): void => handlers.onValue([...view.values()]);
  return followConnect((options) => environments.watchRuntimeAssignments({}, options), {
    onOpen: () => {
      view = new Map();
      chunked = false;
      replacing = false;
      complete = false;
      handlers.onOpen();
    },
    onConnection: handlers.onConnection,
    onFrame: ({ frame }) => {
      switch (frame.case) {
        case "snapshot":
          if (!replacing) {
            view = new Map();
            chunked = true;
            replacing = true;
          }
          for (const assignment of frame.value.assignments) view.set(assignment.environmentUid, assignment);
          break;
        case "upsert":
          if (chunked) throw new Error("Runtime assignment upsert on a snapshot stream");
          view.set(frame.value.environmentUid, frame.value);
          if (complete) publish();
          break;
        case "removed":
          if (chunked || !complete) throw new Error("Unexpected Runtime assignment removal");
          if (view.delete(frame.value.environmentUid)) publish();
          break;
        case "caughtUp":
          if (chunked && !replacing) view = new Map();
          replacing = false;
          complete = true;
          publish();
          break;
        default:
          throw new Error("Missing Runtime assignment watch frame");
      }
    },
  });
}

export function RuntimeAssignments({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  const { value: items, connection } = useWatchValue(followAssignments);
  const stale = connection.phase !== "live";
  useStreamStatus("Runtime assignments", connection);

  return (
    <Stack gap="xs" mt="xl" aria-labelledby="runtime-assignments-title">
      <Title id="runtime-assignments-title" order={2} size="h5">
        Runtime assignments
      </Title>
      <Text size="sm" c="dimmed">
        Runtime placement and admission reported by EnvironmentService.
      </Text>
      {items === null && <Text role="status">Loading Runtime assignments…</Text>}
      {items !== null && stale && (
        <Text role="status" c="dimmed">
          Last seen Runtime assignments
        </Text>
      )}
      {items?.length === 0 && !stale && <Text c="dimmed">No Runtime assignments are currently reported.</Text>}
      {items !== null && items.length > 0 && (
        <Table.ScrollContainer minWidth={1050}>
          <Table opacity={stale ? 0.65 : 1} aria-label="Runtime assignments">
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
                        disabled={stale}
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

import { Stack, Table, Text, Title } from "@mantine/core";
import type { JSX } from "react";
import { RuntimeAdmission, type RuntimeAssignment } from "../../controlplane/environments/api/environment_service_pb";
import { EnvironmentActions } from "./environment_menu";
import { environmentInventoryFresh, useOptionalEnvironmentsLive } from "./live";
import { EnvironmentLink } from "../references/links";
import { followConnect } from "../transport/connect";
import { environments } from "../transport/environments_client";
import { useStreamStatus } from "../transport/stream_status";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonText } from "../ui/placeholder";

// Each stream keeps its own view by Environment UID, published at caught_up and after each later change.
function followAssignments(handlers: ValueWatchHandlers<RuntimeAssignment[]>): () => void {
  let view = new Map<string, RuntimeAssignment>();
  let complete = false;
  const publish = (): void => handlers.onValue([...view.values()]);
  return followConnect((options) => environments.watchRuntimeAssignments({}, options), {
    onOpen: () => {
      view = new Map();
      complete = false;
      handlers.onOpen();
    },
    onConnection: handlers.onConnection,
    onFrame: ({ frame }) => {
      switch (frame.case) {
        case "upsert":
          view.set(frame.value.environmentUid, frame.value);
          if (complete) publish();
          break;
        case "removed":
          if (!complete) throw new Error("Runtime assignment removal before the opening caught up");
          if (view.delete(frame.value.environmentUid)) publish();
          break;
        case "caughtUp":
          complete = true;
          publish();
          break;
        default:
          throw new Error("Missing Runtime assignment watch frame");
      }
    },
  });
}

export function RuntimeAssignments(): JSX.Element {
  const { value: items, connection } = useWatchValue(followAssignments);
  const stale = connection.phase !== "live";
  const status = useStreamStatus("Runtime assignments", connection);
  const inventory = useOptionalEnvironmentsLive();

  return (
    <Stack gap="xs" mt="xl" aria-labelledby="runtime-assignments-title">
      <Title id="runtime-assignments-title" order={2} size="h5">
        Runtime assignments
      </Title>
      <Text size="sm" c="dimmed">
        Runtime placement and admission reported by EnvironmentService.
      </Text>
      {items === null ? (
        <Table.ScrollContainer minWidth={1050}>
          <Table aria-label="Runtime assignments">
            <AssignmentTableHead />
            <Placeholder
              waitingFor={status.name}
              since={status.connection.since}
              shape="table"
              columns={6}
              count={2}
              row={(width) => (
                <>
                  <Table.Td>
                    <SkeletonText size="sm" width={width} />
                  </Table.Td>
                  <Table.Td>
                    <SkeletonText width="70%" />
                    <SkeletonText size="xs" width="80%" />
                  </Table.Td>
                  {Array.from({ length: 4 }, (_, index) => (
                    <Table.Td key={index}>
                      <SkeletonText width={width} />
                    </Table.Td>
                  ))}
                </>
              )}
            />
          </Table>
        </Table.ScrollContainer>
      ) : (
        <LastSeen status={status}>
          {items.length === 0 ? (
            <Text c="dimmed">No Runtime assignments are currently reported.</Text>
          ) : (
            <Table.ScrollContainer minWidth={1050}>
              <Table aria-label="Runtime assignments">
                <AssignmentTableHead />
                <Table.Tbody>
                  {items.map((assignment) => {
                    const environment = inventory?.snapshot?.find(({ uid }) => uid === assignment.environmentUid);
                    const cells = (
                      <>
                        <Table.Td>
                          <EnvironmentLink
                            uid={assignment.environmentUid}
                            recordedName={assignment.environmentName}
                            size="sm"
                            inactive={stale}
                          />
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
                      </>
                    );
                    return environment ? (
                      <EnvironmentActions<HTMLTableRowElement>
                        key={assignment.environmentUid}
                        environment={environment}
                        fresh={!stale && !!inventory && environmentInventoryFresh(inventory)}
                      >
                        {(trigger) => <Table.Tr {...trigger}>{cells}</Table.Tr>}
                      </EnvironmentActions>
                    ) : (
                      <Table.Tr key={assignment.environmentUid}>{cells}</Table.Tr>
                    );
                  })}
                </Table.Tbody>
              </Table>
            </Table.ScrollContainer>
          )}
        </LastSeen>
      )}
    </Stack>
  );
}

function AssignmentTableHead(): JSX.Element {
  return (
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
  );
}

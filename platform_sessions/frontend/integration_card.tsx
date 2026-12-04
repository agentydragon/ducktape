import { Accordion, Anchor, Badge, Button, Card, Group, Modal, Stack, Table, Text, Title } from "@mantine/core";
import { useState, type JSX } from "react";
import {
  detailLabels,
  formatDetail,
  stateColor,
  type Integration,
  type ManualProbe,
  type SessionStatus,
} from "./session_model";
import { ExportCommand } from "./export_command";
import { RemoteBrowser } from "./remote_browser";

export function IntegrationCard({
  info,
  status,
  checking,
  importing,
  manualProbe,
  onVerify,
  onFinish,
  onBrowserStatusChange,
}: {
  info: Integration;
  status: SessionStatus | undefined;
  checking: boolean;
  importing: boolean;
  manualProbe: ManualProbe | undefined;
  onVerify: (integration: Integration) => Promise<void>;
  onFinish: (integration: Integration) => Promise<void>;
  onBrowserStatusChange: (integration: Integration) => void;
}): JSX.Element {
  const [browserOpen, setBrowserOpen] = useState(false);
  const closeBrowser = () => {
    setBrowserOpen(false);
    onBrowserStatusChange(info);
  };
  const current = status ?? { state: "checking", message: "Checking session…", details: [] };
  const recordedAt = current.details.find((detail) => detail.key === "checked_at")?.value;
  const showManualProbe =
    manualProbe &&
    (manualProbe.outcome === "unknown" ||
      !manualProbe.completedAt ||
      typeof recordedAt !== "string" ||
      Date.parse(manualProbe.completedAt) >= Date.parse(recordedAt));
  const manualBadges: Record<string, [string, string]> = {
    verified: ["ready", current.state === "ready" ? current.message : "Session verified"],
    "reauthentication required": ["reauth_required", "Session needs reauthentication"],
    "challenge required": ["challenge", "Provider security challenge"],
    "upstream unavailable": ["unavailable", "Provider unavailable"],
    unknown: ["outcome_unknown", "Check outcome unknown"],
    "no session": ["uninitialized", "No session configured"],
    failure: ["unavailable", "Check failed"],
  };
  const [badgeState, badgeMessage] = (showManualProbe && manualBadges[manualProbe.outcome]) || [
    current.state,
    current.message,
  ];
  return (
    <Card
      component="section"
      withBorder
      padding="lg"
      radius="md"
      flex="1 1 24rem"
      miw={0}
      aria-label={`${info.id} integration`}
    >
      <Stack gap="md">
        <Group justify="space-between" align="flex-start">
          <Title order={3} style={{ overflowWrap: "anywhere" }}>
            {info.id}
          </Title>
          <Badge
            color={stateColor(badgeState)}
            variant="light"
            h="auto"
            py={4}
            styles={{ label: { whiteSpace: "normal", overflowWrap: "anywhere" } }}
            aria-live="polite"
          >
            {badgeMessage}
          </Badge>
        </Group>
        {info.interactiveSignIn ? (
          <>
            <Button variant="default" onClick={() => setBrowserOpen(true)}>
              Open sign-in browser
            </Button>
            <Modal
              opened={browserOpen}
              onClose={closeBrowser}
              title={`Sign in to ${info.id}`}
              size="calc(100vw - 2rem)"
              centered
              lockScroll={false}
              closeOnEscape={false}
              closeOnClickOutside={false}
              withCloseButton={false}
            >
              {browserOpen ? (
                <RemoteBrowser
                  instance={info.id}
                  onClose={closeBrowser}
                  onFinished={() => onFinish(info)}
                  onDisconnected={() => onBrowserStatusChange(info)}
                />
              ) : null}
            </Modal>
          </>
        ) : null}
        {info.loginUrl ? (
          <Anchor href={info.loginUrl} target="_blank" rel="noopener noreferrer" aria-label={`Sign in to ${info.id}`}>
            {info.interactiveSignIn ? "Open provider site in a new tab" : "Sign in"}
          </Anchor>
        ) : null}
        {current.help ? (
          <Text c="dimmed" size="sm">
            {current.help}
          </Text>
        ) : null}
        {showManualProbe ? <Text aria-live="polite">{manualProbe.message}</Text> : null}
        {current.details.length > 0 ? (
          <Table aria-label={`${info.id} session details`}>
            <Table.Tbody>
              {current.details.map((detail) => (
                <Table.Tr key={detail.key}>
                  <Table.Th scope="row">{detailLabels[detail.key] ?? detail.key}</Table.Th>
                  <Table.Td>
                    {showManualProbe && detail.key === "outcome"
                      ? manualProbe.outcome
                      : showManualProbe && detail.key === "checked_at"
                        ? formatDetail({ ...detail, value: manualProbe.completedAt })
                        : showManualProbe && detail.key === "age_seconds"
                          ? "Not available"
                          : detail.key === "outcome" && typeof detail.value === "string"
                            ? detail.value.replaceAll("_", " ")
                            : formatDetail(detail)}
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        ) : null}
        <Button variant="default" onClick={() => void onVerify(info)} disabled={importing} loading={checking}>
          Check again
        </Button>
        {info.instructions.length > 0 ? (
          <Accordion variant="contained">
            <Accordion.Item value="instructions">
              <Accordion.Control>Export instructions</Accordion.Control>
              <Accordion.Panel>
                <Stack gap="sm">
                  {info.instructions.map((instruction, index) => (
                    <div key={`${index}-${instruction.text}`}>
                      <Text>{instruction.text}</Text>
                      {instruction.command ? <ExportCommand command={instruction.command} /> : null}
                    </div>
                  ))}
                </Stack>
              </Accordion.Panel>
            </Accordion.Item>
          </Accordion>
        ) : null}
      </Stack>
    </Card>
  );
}

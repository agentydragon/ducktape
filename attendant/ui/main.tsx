import "@mantine/core/styles.css";
import {
  Alert,
  Badge,
  Button,
  Container,
  Group,
  MantineProvider,
  Modal,
  NativeSelect,
  Paper,
  PasswordInput,
  Stack,
  Table,
  Text,
  Title,
} from "@mantine/core";
import IconDeviceDesktop from "@tabler/icons-react/dist/esm/icons/IconDeviceDesktop.mjs";
import IconDoorExit from "@tabler/icons-react/dist/esm/icons/IconDoorExit.mjs";
import IconFocus2 from "@tabler/icons-react/dist/esm/icons/IconFocus2.mjs";
import IconLogin from "@tabler/icons-react/dist/esm/icons/IconLogin.mjs";
import IconLogout from "@tabler/icons-react/dist/esm/icons/IconLogout.mjs";
import IconPlayerPause from "@tabler/icons-react/dist/esm/icons/IconPlayerPause.mjs";
import IconPlayerPlay from "@tabler/icons-react/dist/esm/icons/IconPlayerPlay.mjs";
import IconPlayerStop from "@tabler/icons-react/dist/esm/icons/IconPlayerStop.mjs";
import IconPlugConnected from "@tabler/icons-react/dist/esm/icons/IconPlugConnected.mjs";
import IconPlugOff from "@tabler/icons-react/dist/esm/icons/IconPlugOff.mjs";
import IconPower from "@tabler/icons-react/dist/esm/icons/IconPower.mjs";
import IconRefresh from "@tabler/icons-react/dist/esm/icons/IconRefresh.mjs";
import IconTrash from "@tabler/icons-react/dist/esm/icons/IconTrash.mjs";
import IconUserCircle from "@tabler/icons-react/dist/esm/icons/IconUserCircle.mjs";
import IconWindow from "@tabler/icons-react/dist/esm/icons/IconWindow.mjs";
import { useCallback, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";

import "./dashboard.css";
import { SecurityKey } from "./security_key";
import { CodeBlock } from "../../util/frontend/code_block";
import { RFB } from "../../util/frontend/rfb";

interface Profile {
  ready: boolean;
  controllerConnected: boolean;
  userScriptsAllowed: boolean | null;
  running: boolean;
  resetting: boolean;
  resetFailed: boolean;
  busy: boolean;
  paused: boolean;
  viewing: boolean;
}
interface Connection {
  profile: string;
  state: string;
  enabled: boolean;
  account: string | null;
  expected: string | null;
  metadata: Record<string, unknown>;
}
interface Viewer {
  prefix: string;
  profile: string;
  ticket: string;
  provider?: string;
}

interface DesktopProps {
  controllerConnected: boolean;
  viewer: Viewer;
  close: () => void;
  providers: [string, Connection][];
  act: (path: string) => Promise<void>;
}

function Desktop({ viewer, close, providers, act, controllerConnected }: DesktopProps) {
  const [selection, setSelection] = useState(viewer.provider ?? "");
  const selected = providers.find(([id]) => id === selection) ?? providers[0];
  const screen = useRef<HTMLDivElement>(null);
  const [connected, setConnected] = useState<WebSocket>();
  const [deadline, setDeadline] = useState<number>();
  const lastActivity = useRef(-Infinity);

  function exitDesktop() {
    if (connected?.readyState === WebSocket.OPEN) connected.send("exit");
    close();
  }

  function activity() {
    if (deadline !== undefined || connected?.readyState !== WebSocket.OPEN) return;
    const now = performance.now();
    if (now - lastActivity.current >= 1000) {
      connected.send("activity");
      lastActivity.current = now;
    }
  }

  useEffect(() => {
    if (!screen.current) return;
    const url = new URL(`${viewer.prefix}/profiles/${viewer.profile}/desktop`, location.href);
    url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    const socket = new WebSocket(url, [viewer.ticket]);
    // Handle the idle prompt before the security key and noVNC listeners,
    // including when local key forwarding is disabled.
    function receive(event: MessageEvent) {
      if (typeof event.data !== "string") return;
      const message = JSON.parse(event.data);
      if (message.type !== "idle") return;
      event.stopImmediatePropagation();
      setDeadline(Date.now() + message.seconds * 1000);
    }
    socket.addEventListener("message", receive, true);
    const rfb = new RFB(screen.current, socket);
    rfb.scaleViewport = true;
    rfb.addEventListener("connect", () => setConnected(socket));
    rfb.addEventListener("disconnect", close);
    return () => {
      socket.removeEventListener("message", receive, true);
      rfb.removeEventListener("disconnect", close);
      rfb.disconnect();
    };
  }, [viewer, close]);
  return (
    <Stack
      gap="xs"
      role="region"
      aria-label={`${viewer.profile} desktop`}
      onPointerDownCapture={activity}
      onPointerMoveCapture={activity}
      onKeyDownCapture={activity}
      onWheelCapture={activity}
      onPasteCapture={activity}
    >
      {deadline !== undefined && (
        <IdlePrompt
          deadline={deadline}
          close={exitDesktop}
          stay={() => {
            if (connected?.readyState !== WebSocket.OPEN || Date.now() >= deadline) return exitDesktop();
            connected.send("stay");
            setDeadline(undefined);
          }}
        />
      )}
      <Group justify="space-between" gap="xs">
        <Text fw={600}>
          {viewer.profile} · {connected ? "Desktop connected" : "Connecting…"}
        </Text>
        <Text size="sm">Exiting closes all tabs except managed provider tabs. Save your work first.</Text>
        <Button
          leftSection={<IconDoorExit size={16} aria-hidden="true" />}
          size="xs"
          variant="default"
          onClick={exitDesktop}
        >
          Exit desktop
        </Button>
      </Group>
      {connected && (
        <Group gap="xs" role="group" aria-label="Browser controls">
          <SecurityKey socket={connected} controllerConnected={controllerConnected} />
          {selected && (
            <>
              <NativeSelect
                aria-label="Provider"
                size="xs"
                data={providers.map(([id]) => id)}
                value={selected[0]}
                onChange={(event) => setSelection(event.currentTarget.value)}
              />
              <Button
                leftSection={<IconLogin size={16} aria-hidden="true" />}
                size="xs"
                disabled={!controllerConnected}
                onClick={() => void act(`/connections/${selected[0]}/login`)}
              >
                Open login page
              </Button>
              <Button
                leftSection={<IconFocus2 size={16} aria-hidden="true" />}
                size="xs"
                variant="default"
                disabled={!controllerConnected || !selected[1].enabled || selected[1].state === "permission_required"}
                onClick={() => void act(`/connections/${selected[0]}/focus`)}
              >
                Focus tab
              </Button>
            </>
          )}
          <Button
            leftSection={<IconWindow size={16} aria-hidden="true" />}
            size="xs"
            variant="default"
            disabled={!controllerConnected}
            onClick={() => void act(`/profiles/${viewer.profile}/window`)}
          >
            New window
          </Button>
        </Group>
      )}
      <div ref={screen} style={{ width: "100%", height: "min(70vh, 800px)", background: "#151619" }} />
    </Stack>
  );
}

function IdlePrompt({ deadline, close, stay }: { deadline: number; close: () => void; stay: () => void }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  // The server enforces the deadline even if this tab is suspended.
  const seconds = Math.max(0, Math.ceil((deadline - now) / 1000));
  return (
    <Modal
      opened
      centered
      title="Are you still there?"
      withCloseButton={false}
      closeOnClickOutside={false}
      closeOnEscape={false}
      onClose={close}
    >
      <Stack>
        <Text>
          The desktop will disconnect in {seconds} {seconds === 1 ? "second" : "seconds"}. Attendant will close all tabs
          except managed provider tabs.
        </Text>
        <Group justify="end">
          <Button variant="default" onClick={close}>
            Exit desktop
          </Button>
          <Button data-autofocus onClick={stay}>
            Stay connected
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}

type ProfileAction = "start" | "stop" | "reset";

interface ProfileControlsProps {
  name: string;
  profile: Profile;
  connections: string[];
  desktopOpen: boolean;
  act: (path: string) => Promise<void>;
}

function ProfileControls({ name, profile, connections, desktopOpen, act }: ProfileControlsProps) {
  const [confirming, setConfirming] = useState(false);
  const [pending, setPending] = useState<ProfileAction>();
  const blocked = !!pending || profile.busy || profile.viewing || desktopOpen || profile.resetting;
  const toggle = profile.running ? "stop" : "start";
  async function change(action: ProfileAction) {
    setConfirming(false);
    setPending(action);
    try {
      await act(`/profiles/${name}/${action}`);
    } finally {
      setPending(undefined);
    }
  }
  return (
    <Group gap="xs" role="group" aria-label={`${name} profile controls`}>
      <Button
        size="xs"
        variant="default"
        leftSection={
          profile.running ? (
            <IconPlayerStop size={16} aria-hidden="true" />
          ) : (
            <IconPlayerPlay size={16} aria-hidden="true" />
          )
        }
        loading={pending === toggle}
        disabled={blocked || profile.resetFailed}
        onClick={() => void change(toggle)}
      >
        {profile.running ? "Stop" : "Start"}
      </Button>
      <Button
        size="xs"
        variant="subtle"
        color="red"
        leftSection={<IconTrash size={16} aria-hidden="true" />}
        loading={pending === "reset" || profile.resetting}
        disabled={blocked}
        onClick={() => setConfirming(true)}
      >
        Delete profile data
      </Button>
      <Modal
        opened={confirming}
        onClose={() => setConfirming(false)}
        title={`Delete profile data for ${name}?`}
        centered
      >
        <Stack>
          <Text>
            This permanently erases all local Chrome data for <b>{name}</b>, including cookies, saved logins and
            browsing history.
          </Text>
          {connections.length > 0 && (
            <Text>
              Attendant will disable <b>{connections.join(", ")}</b>. Sign in again before enabling these providers.
            </Text>
          )}
          <Text>{profile.running ? "Chrome will restart with an empty profile." : "Chrome will stay stopped."}</Text>
          {blocked && <Text c="orange">Close the desktop and wait for active requests to finish.</Text>}
          <Group justify="end">
            <Button variant="default" data-autofocus onClick={() => setConfirming(false)}>
              Cancel
            </Button>
            <Button color="red" disabled={blocked} onClick={() => void change("reset")}>
              Delete data
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Group>
  );
}

function chromeStatus(profile: Profile) {
  if (profile.resetting) return "Deleting profile data";
  if (profile.resetFailed) return "Delete failed";
  if (!profile.running) return profile.ready ? "Stopping Chrome" : "Chrome stopped";
  return profile.ready ? "Chrome online" : "Starting Chrome";
}

interface Dashboard {
  profiles: Record<string, Profile>;
  connections: Record<string, Connection>;
}

function App({ initial }: { initial: Dashboard | null }) {
  const [token, setToken] = useState("");
  const oidc = initial !== null;
  const prefix = oidc ? "/owner" : "";
  const connected = oidc || Boolean(token);
  const [profiles, setProfiles] = useState(initial?.profiles ?? {});
  const [connections, setConnections] = useState(initial?.connections ?? {});
  const [error, setError] = useState("");
  const [refreshError, setRefreshError] = useState("");
  const [viewer, setViewer] = useState<Viewer>();
  const close = useCallback(() => setViewer(undefined), []);
  const api = useCallback(
    async (path: string, method = "GET") => {
      const response = await fetch(prefix + path, {
        method,
        signal: method === "GET" ? AbortSignal.timeout(15000) : undefined,
        headers: oidc ? {} : { Authorization: `Bearer ${token}` },
      });
      if (oidc && response.status === 401) {
        close();
        location.replace("/auth/signed-out");
      }
      if (!response.ok) throw new Error(`${path} failed (HTTP ${response.status})`);
      return response;
    },
    [token, oidc, prefix, close]
  );
  const refresh = useCallback(async () => {
    const [p, c] = await Promise.all([api("/profiles"), api("/connections")]);
    setProfiles(await p.json());
    setConnections(await c.json());
  }, [api]);
  useEffect(() => {
    if (!connected) return;
    let active = true;
    let timer: number;
    async function poll() {
      try {
        await refresh();
        setRefreshError("");
      } catch (e) {
        setRefreshError(`Could not refresh browser status. Retrying… ${String(e)}`);
      }
      if (active) timer = window.setTimeout(poll, 2500);
    }
    if (oidc) timer = window.setTimeout(poll, 2500);
    else void poll();
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [refresh, connected, oidc]);
  const act = useCallback(
    async (path: string, desktop?: string, provider?: string) => {
      try {
        setError("");
        if (desktop && viewer?.profile !== desktop) {
          const { ticket } = (await (await api(`/profiles/${desktop}/desktop`, "POST")).json()) as Viewer;
          setViewer({ prefix, profile: desktop, ticket, provider });
        }
        if (path) await api(path, "POST");
        await refresh();
      } catch (e) {
        setError(String(e));
      }
    },
    [api, refresh, viewer?.profile, prefix]
  );
  return (
    <Container size="xl" py="lg">
      <Stack>
        <Group justify="space-between">
          <Title order={1} size="h2">
            Attendant
          </Title>
          {oidc && (
            <form action="/auth/logout" method="post">
              <Button leftSection={<IconLogout size={16} aria-hidden="true" />} variant="subtle" type="submit">
                Sign out
              </Button>
            </form>
          )}
          {token && (
            <Button
              leftSection={<IconPlugOff size={16} aria-hidden="true" />}
              variant="subtle"
              onClick={() => {
                close();
                setToken("");
                setProfiles({});
                setConnections({});
                setError("");
              }}
            >
              Disconnect
            </Button>
          )}
        </Group>
        {error && (
          <Alert color="red" withCloseButton onClose={() => setError("")}>
            {error}
          </Alert>
        )}
        {connected && refreshError && <Alert color="orange">{refreshError}</Alert>}
        {connected && !Object.keys(profiles).length && <Text role="status">Loading browser profiles…</Text>}
        {!oidc && !token && (
          <form
            onSubmit={(event) => {
              event.preventDefault();
              setToken(String(new FormData(event.currentTarget).get("token")));
            }}
          >
            <Group align="end">
              <PasswordInput name="token" label="Owner token" required autoComplete="off" />
              <Button leftSection={<IconPlugConnected size={16} aria-hidden="true" />} type="submit">
                Connect
              </Button>
            </Group>
          </form>
        )}
        {connected &&
          Object.entries(profiles).map(([name, p]) => {
            const providers = Object.entries(connections).filter(([, c]) => c.profile === name);
            const desktopOpen = viewer?.profile === name;
            const resetBlocked = p.resetting || p.resetFailed;
            const online = p.running && p.ready && !resetBlocked;
            const controlled = online && p.controllerConnected;
            return (
              <Paper key={name} withBorder p="md">
                <Stack gap="sm">
                  <Group justify="space-between" gap="xs">
                    <Group gap="xs">
                      <Title order={2} size="h4">
                        {name}
                      </Title>
                      <Badge color={online ? "teal" : "gray"}>{chromeStatus(p)}</Badge>
                      {online && (
                        <Badge variant="light" color={controlled ? "blue" : "gray"}>
                          {controlled ? "Attendant connected" : "Attendant disconnected"}
                        </Badge>
                      )}
                      {p.busy && <Text size="sm">Request in flight</Text>}
                      {p.viewing && !desktopOpen && <Text size="sm">Desktop in use</Text>}
                    </Group>
                    <ProfileControls
                      name={name}
                      profile={p}
                      connections={providers.map(([id]) => id)}
                      desktopOpen={desktopOpen}
                      act={act}
                    />
                  </Group>
                  {p.resetFailed && !p.resetting && (
                    <Alert color="red">
                      Profile data could not be fully erased. Choose Delete profile data to retry.
                    </Alert>
                  )}
                  {controlled && p.userScriptsAllowed === false && providers.length > 0 && (
                    <Alert color="orange" title={`Allow user scripts for ${name}`}>
                      <Group gap="xs" role="group" aria-label={`${name} script permission`}>
                        <Text size="sm">
                          In remote Chrome, turn on <b>Allow User Scripts</b> for Attendant browser. Enabled providers
                          start automatically.
                        </Text>
                        <Button
                          size="xs"
                          variant="light"
                          leftSection={<IconWindow size={16} aria-hidden="true" />}
                          disabled={p.viewing && !desktopOpen}
                          onClick={() => void act(`/profiles/${name}/settings`, name)}
                        >
                          Open extension settings
                        </Button>
                      </Group>
                    </Alert>
                  )}
                  <Group role="group" aria-label={`${name} desktop controls`}>
                    {!desktopOpen && (
                      <Button
                        leftSection={<IconDeviceDesktop size={16} aria-hidden="true" />}
                        size="xs"
                        variant="light"
                        disabled={!online || p.viewing}
                        onClick={() => void act("", name)}
                      >
                        Open desktop
                      </Button>
                    )}
                    <Group gap="xs" wrap="nowrap" role="group" aria-label={`${name} requests`}>
                      <Text size="sm">{p.paused ? "Requests paused" : "Requests enabled"}</Text>
                      <Button
                        leftSection={
                          p.paused ? (
                            <IconPlayerPlay size={16} aria-hidden="true" />
                          ) : (
                            <IconPlayerPause size={16} aria-hidden="true" />
                          )
                        }
                        size="xs"
                        variant="default"
                        disabled={resetBlocked}
                        onClick={() => void act(`/profiles/${name}/${p.paused ? "resume" : "pause"}`)}
                      >
                        {p.paused ? "Resume" : "Pause"} requests
                      </Button>
                    </Group>
                  </Group>
                  <Table className="providers" aria-label={`${name} providers`} verticalSpacing="sm">
                    <Table.Thead>
                      <Table.Tr>
                        <Table.Th>Provider</Table.Th>
                        <Table.Th>Status</Table.Th>
                        <Table.Th>Details</Table.Th>
                        <Table.Th>Actions</Table.Th>
                      </Table.Tr>
                    </Table.Thead>
                    <Table.Tbody>
                      {providers.map(([id, c]) => {
                        const path = `/connections/${id}/`;
                        const hasMetadata = Object.keys(c.metadata).length > 0;
                        return (
                          <Table.Tr key={id}>
                            <Table.Th scope="row">{id}</Table.Th>
                            <Table.Td>
                              <Badge variant="light" color={c.state === "ready" ? "teal" : "orange"}>
                                {c.state.replaceAll("_", " ")}
                              </Badge>
                            </Table.Td>
                            <Table.Td className="details">
                              {c.expected && (
                                <Text size="sm">
                                  Expected {c.expected}
                                  {c.state === "account_mismatch" && `, observed ${c.account ?? "no ID"}`}
                                </Text>
                              )}
                              {hasMetadata && (
                                <div className="metadata">
                                  <CodeBlock
                                    text={JSON.stringify(c.metadata, null, 2)}
                                    language="json"
                                    surface="plain"
                                  />
                                </div>
                              )}
                              {!hasMetadata && !c.expected && "—"}
                            </Table.Td>
                            <Table.Td>
                              <Group gap={6}>
                                {!desktopOpen && (
                                  <Button
                                    leftSection={<IconUserCircle size={16} aria-hidden="true" />}
                                    size="xs"
                                    variant="light"
                                    disabled={!controlled || p.viewing}
                                    onClick={() => void act(path + "login", name, id)}
                                  >
                                    Sign in
                                  </Button>
                                )}
                                <Button
                                  leftSection={<IconRefresh size={16} aria-hidden="true" />}
                                  size="xs"
                                  variant="default"
                                  disabled={!c.enabled || !controlled || !p.userScriptsAllowed}
                                  onClick={() => void act(path + "retry")}
                                >
                                  Retry
                                </Button>

                                <Button
                                  leftSection={<IconPower size={16} aria-hidden="true" />}
                                  size="xs"
                                  variant="subtle"
                                  disabled={resetBlocked}
                                  onClick={() => void act(path + (c.enabled ? "disable" : "enable"))}
                                >
                                  {c.enabled ? "Disable" : "Enable"}
                                </Button>
                              </Group>
                            </Table.Td>
                          </Table.Tr>
                        );
                      })}
                    </Table.Tbody>
                  </Table>
                  {desktopOpen && (
                    <Desktop
                      controllerConnected={controlled}
                      key={viewer.ticket}
                      viewer={viewer}
                      close={close}
                      providers={providers}
                      act={act}
                    />
                  )}
                </Stack>
              </Paper>
            );
          })}
        {connected && (
          <Text size="sm" c="dimmed">
            Windows in the same profile share logins. Pause requests and wait for active calls to finish before
            switching accounts.
          </Text>
        )}
      </Stack>
    </Container>
  );
}

const root = document.getElementById("root")!;
const initial = JSON.parse(root.dataset.dashboard!) as Dashboard | null;
createRoot(root).render(
  <MantineProvider defaultColorScheme="auto">
    <App initial={initial} />
  </MantineProvider>
);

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
import IconPlugConnected from "@tabler/icons-react/dist/esm/icons/IconPlugConnected.mjs";
import IconPlugOff from "@tabler/icons-react/dist/esm/icons/IconPlugOff.mjs";
import IconPower from "@tabler/icons-react/dist/esm/icons/IconPower.mjs";
import IconRefresh from "@tabler/icons-react/dist/esm/icons/IconRefresh.mjs";
import IconUserCircle from "@tabler/icons-react/dist/esm/icons/IconUserCircle.mjs";
import IconWindow from "@tabler/icons-react/dist/esm/icons/IconWindow.mjs";
import { useCallback, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";

import "./dashboard.css";
import { SecurityKey } from "./security_key";
import { RFB } from "../../util/frontend/rfb";

interface Profile {
  ready: boolean;
  controllerConnected: boolean;
  manualLogin: string | null;
  resumeIn: number | null;
  attached: boolean;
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
}
interface Viewer {
  prefix: string;
  profile: string;
  ticket: string;
  provider?: string;
}

interface DesktopProps {
  manual: boolean;
  viewer: Viewer;
  close: () => void;
  providers: [string, Connection][];
  act: (path: string) => Promise<void>;
}

function Desktop({ viewer, close, providers, act, manual }: DesktopProps) {
  const [selection, setSelection] = useState(viewer.provider ?? "");
  const selected = providers.find(([id]) => id === selection) ?? providers[0];
  const screen = useRef<HTMLDivElement>(null);
  const [connected, setConnected] = useState<WebSocket>();
  useEffect(() => {
    if (!screen.current) return;
    const url = new URL(`${viewer.prefix}/profiles/${viewer.profile}/desktop`, location.href);
    url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    const socket = new WebSocket(url, [viewer.ticket]);
    const rfb = new RFB(screen.current, socket);
    rfb.scaleViewport = true;
    rfb.addEventListener("connect", () => setConnected(socket));
    rfb.addEventListener("disconnect", close);
    return () => {
      rfb.removeEventListener("disconnect", close);
      rfb.disconnect();
    };
  }, [viewer, close]);
  return (
    <Stack gap="xs" role="region" aria-label={`${viewer.profile} desktop`}>
      <Group justify="space-between" gap="xs">
        <Text fw={600}>
          {viewer.profile} · {connected ? "Desktop connected" : "Connecting…"}
        </Text>
        <Button leftSection={<IconDoorExit size={16} aria-hidden="true" />} size="xs" variant="default" onClick={close}>
          Exit desktop
        </Button>
      </Group>
      {connected && (
        <Group gap="xs" role="group" aria-label="Browser controls">
          <SecurityKey socket={connected} />
          {!manual && (
            <>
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
                    onClick={() => void act(`/connections/${selected[0]}/login`)}
                  >
                    Open login page
                  </Button>
                  <Button
                    leftSection={<IconFocus2 size={16} aria-hidden="true" />}
                    size="xs"
                    variant="default"
                    disabled={!selected[1].enabled}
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
                onClick={() => void act(`/profiles/${viewer.profile}/window`)}
              >
                New window
              </Button>
            </>
          )}
        </Group>
      )}
      <div ref={screen} style={{ width: "100%", height: "min(70vh, 800px)", background: "#151619" }} />
    </Stack>
  );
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
  const [confirmation, setConfirmation] = useState<{ profile: string; id: string }>();
  const [opening, setOpening] = useState<string>();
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
        setOpening(undefined);
        setError(String(e));
      }
    },
    [api, refresh, viewer?.profile, prefix]
  );
  useEffect(() => {
    if (opening && profiles[opening]?.manualLogin && profiles[opening].ready) {
      setOpening(undefined);
      void act("", opening);
    }
  }, [opening, profiles, act]);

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
            return (
              <Paper key={name} withBorder p="md">
                <Stack gap="sm">
                  <Group>
                    <Title order={2} size="h4">
                      {name}
                    </Title>
                    <Badge color={p.ready ? "teal" : "gray"}>{p.ready ? "Chrome online" : "Starting Chrome"}</Badge>
                    {p.manualLogin ? (
                      <Badge color="orange">Manual sign-in · {p.manualLogin}</Badge>
                    ) : (
                      <>
                        <Badge variant="light" color={p.controllerConnected ? "blue" : "gray"}>
                          {p.controllerConnected ? "Attendant connected" : "Attendant disconnected"}
                        </Badge>
                        <Text size="sm" c={p.attached ? "orange" : "dimmed"}>
                          {p.attached ? "External debugger attached" : "No external debugger"}
                        </Text>
                      </>
                    )}
                    {p.busy && <Text size="sm">Request in flight</Text>}
                    {viewer?.profile !== name && (
                      <Button
                        leftSection={<IconDeviceDesktop size={16} aria-hidden="true" />}
                        size="xs"
                        variant="light"
                        disabled={!p.ready || p.viewing}
                        onClick={() => void act("", name)}
                      >
                        Open desktop
                      </Button>
                    )}
                    {!p.manualLogin && (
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
                          onClick={() => void act(`/profiles/${name}/${p.paused ? "resume" : "pause"}`)}
                        >
                          {p.paused ? "Resume" : "Pause"} requests
                        </Button>
                      </Group>
                    )}
                  </Group>
                  {p.manualLogin && (
                    <Text size="sm" role="status">
                      {p.viewing
                        ? "Providers and debugging are off for this profile. Chrome restarts automatically after you leave."
                        : p.resumeIn !== null
                          ? `Providers resume in ${p.resumeIn}s. Open the desktop to continue signing in.`
                          : "Restarting Chrome…"}
                    </Text>
                  )}
                  <Table className="providers" aria-label={`${name} providers`} verticalSpacing="sm">
                    <Table.Thead>
                      <Table.Tr>
                        <Table.Th>Provider</Table.Th>
                        <Table.Th>Status</Table.Th>
                        <Table.Th>Account</Table.Th>
                        <Table.Th>Actions</Table.Th>
                      </Table.Tr>
                    </Table.Thead>
                    <Table.Tbody>
                      {providers.map(([id, c]) => {
                        const path = `/connections/${id}/`;
                        return (
                          <Table.Tr key={id}>
                            <Table.Th scope="row">{id}</Table.Th>
                            <Table.Td>
                              <Badge variant="light" color={c.state === "ready" ? "teal" : "orange"}>
                                {c.state.replaceAll("_", " ")}
                              </Badge>
                            </Table.Td>
                            <Table.Td className="account">
                              <Text size="sm">
                                {c.account ?? "—"}
                                {c.expected && c.account !== c.expected && ` (expected ${c.expected})`}
                              </Text>
                            </Table.Td>
                            <Table.Td>
                              <Group gap={6}>
                                {!p.manualLogin && viewer?.profile !== name && (
                                  <>
                                    <Button
                                      leftSection={<IconUserCircle size={16} aria-hidden="true" />}
                                      size="xs"
                                      variant="light"
                                      disabled={!p.controllerConnected || p.viewing}
                                      onClick={() => void act(path + "login", name, id)}
                                    >
                                      Sign in
                                    </Button>
                                    <Button
                                      leftSection={<IconLogin size={16} aria-hidden="true" />}
                                      size="xs"
                                      variant="default"
                                      disabled={!p.ready || p.viewing || p.attached || p.busy || !!opening}
                                      onClick={() => setConfirmation({ profile: name, id })}
                                    >
                                      Manual sign-in
                                    </Button>
                                  </>
                                )}
                                <Button
                                  leftSection={<IconRefresh size={16} aria-hidden="true" />}
                                  size="xs"
                                  variant="default"
                                  disabled={!c.enabled || !!p.manualLogin}
                                  onClick={() => void act(path + "retry")}
                                >
                                  Retry
                                </Button>

                                <Button
                                  leftSection={<IconPower size={16} aria-hidden="true" />}
                                  size="xs"
                                  variant="subtle"
                                  disabled={!!p.manualLogin}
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
                  {viewer?.profile === name && (
                    <Desktop
                      manual={!!p.manualLogin}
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
            Windows share a login. Pause requests and wait for active calls to finish before switching accounts.
          </Text>
        )}
      </Stack>
      <Modal
        opened={!!confirmation}
        onClose={() => setConfirmation(undefined)}
        title="Restart Chrome for manual sign-in?"
      >
        {confirmation && (
          <Stack>
            <Text>
              This closes all windows in <b>{confirmation.profile}</b> and pauses debugging and providers (
              {Object.entries(connections)
                .filter(([, c]) => c.profile === confirmation.profile)
                .map(([id]) => id)
                .join(", ")}
              ). You can still use a local security key.
            </Text>
            <Text>After you leave the desktop, Chrome restarts automatically and enabled providers resume.</Text>
            <Group justify="end">
              <Button variant="default" data-autofocus onClick={() => setConfirmation(undefined)}>
                Cancel
              </Button>
              <Button
                onClick={() => {
                  setConfirmation(undefined);
                  setOpening(confirmation.profile);
                  void act(`/connections/${confirmation.id}/manual-login`);
                }}
              >
                Restart for sign-in
              </Button>
            </Group>
          </Stack>
        )}
      </Modal>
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

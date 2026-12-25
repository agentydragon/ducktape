import "@mantine/core/styles.css";
import {
  Alert,
  Badge,
  Button,
  Container,
  Group,
  MantineProvider,
  Modal,
  Paper,
  PasswordInput,
  Stack,
  Text,
  Title,
} from "@mantine/core";
import { useCallback, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";

import { RFB } from "../../util/frontend/rfb";

interface Profile {
  ready: boolean;
  manualLogin: string | null;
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
}

function Desktop({ viewer, close }: { viewer: Viewer; close: () => void }) {
  const screen = useRef<HTMLDivElement>(null);
  const [connected, setConnected] = useState(false);
  useEffect(() => {
    if (!screen.current) return;
    const url = new URL(`${viewer.prefix}/profiles/${viewer.profile}/desktop`, location.href);
    url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    const rfb = new RFB(screen.current, url.href, { wsProtocols: [viewer.ticket] });
    rfb.scaleViewport = true;
    rfb.addEventListener("connect", () => setConnected(true));
    rfb.addEventListener("disconnect", close);
    return () => {
      rfb.removeEventListener("disconnect", close);
      rfb.disconnect();
    };
  }, [viewer, close]);
  return (
    <Stack gap="xs">
      <Group>
        <Text fw={600}>
          {viewer.profile} · {connected ? "Desktop connected" : "Connecting…"}
        </Text>
        <Button size="xs" variant="default" onClick={close}>
          Exit desktop
        </Button>
      </Group>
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
    async (path: string, desktop?: string) => {
      try {
        setError("");
        if (desktop && viewer?.profile !== desktop) {
          const { ticket } = (await (await api(`/profiles/${desktop}/desktop`, "POST")).json()) as Viewer;
          setViewer({ prefix, profile: desktop, ticket });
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
              <Button variant="subtle" type="submit">
                Sign out
              </Button>
            </form>
          )}
          {token && (
            <Button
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
              <Button type="submit">Connect</Button>
            </Group>
          </form>
        )}
        {connected &&
          Object.entries(profiles).map(([name, p]) => (
            <Paper key={name} withBorder p="md">
              <Stack gap="sm">
                <Group>
                  <Title order={2} size="h4">
                    {name}
                  </Title>
                  <Badge color={p.ready ? "teal" : "gray"}>{p.ready ? "Online" : "Starting"}</Badge>
                  <Text size="sm">
                    {p.attached && "CDP attached · "}
                    {p.busy && "Request in flight · "}
                    {p.manualLogin
                      ? `Manual sign-in for ${p.manualLogin}`
                      : p.paused
                        ? "Requests paused"
                        : "Requests enabled"}
                  </Text>
                  <Button size="xs" variant="light" disabled={!p.ready || p.viewing} onClick={() => void act("", name)}>
                    Open desktop
                  </Button>
                  {p.manualLogin ? (
                    <Button size="xs" disabled={p.viewing} onClick={() => void act(`/profiles/${name}/finish-login`)}>
                      Finish and restart Chrome
                    </Button>
                  ) : (
                    <>
                      <Button
                        size="xs"
                        variant="default"
                        disabled={!p.ready}
                        onClick={() => void act(`/profiles/${name}/window`, name)}
                      >
                        New window
                      </Button>
                      <Button
                        size="xs"
                        variant="default"
                        onClick={() => void act(`/profiles/${name}/${p.paused ? "resume" : "pause"}`)}
                      >
                        {p.paused ? "Resume" : "Pause"} requests
                      </Button>
                    </>
                  )}
                </Group>
                {p.manualLogin ? (
                  <Text size="sm">
                    Providers and debugging are off. Complete sign-in on the desktop, exit the desktop, then finish to
                    restart Chrome with the saved profile.
                  </Text>
                ) : (
                  Object.entries(connections)
                    .filter(([, c]) => c.profile === name)
                    .map(([id, c]) => {
                      const path = `/connections/${id}/`;
                      return (
                        <Group key={id}>
                          <Text fw={600}>{id}</Text>
                          <Badge variant="light" color={c.state === "ready" ? "teal" : "orange"}>
                            {c.state.replaceAll("_", " ")}
                          </Badge>
                          <Text size="sm">
                            {c.account}
                            {c.expected && c.account !== c.expected && ` (expected ${c.expected})`}
                          </Text>
                          <Button size="xs" disabled={!p.ready} onClick={() => void act(path + "login", name)}>
                            Sign in
                          </Button>
                          <Button
                            size="xs"
                            variant="light"
                            disabled={!p.ready || p.viewing || p.attached || p.busy}
                            onClick={() => setConfirmation({ profile: name, id })}
                          >
                            Manual sign-in
                          </Button>
                          <Button
                            size="xs"
                            variant="default"
                            disabled={!c.enabled}
                            onClick={() => void act(path + "retry")}
                          >
                            Retry
                          </Button>
                          <Button
                            size="xs"
                            variant="default"
                            disabled={!c.enabled}
                            onClick={() => void act(path + "focus", name)}
                          >
                            Focus tab
                          </Button>
                          <Button
                            size="xs"
                            variant="subtle"
                            onClick={() => void act(path + (c.enabled ? "disable" : "enable"))}
                          >
                            {c.enabled ? "Disable" : "Enable"}
                          </Button>
                        </Group>
                      );
                    })
                )}
              </Stack>
            </Paper>
          ))}
        <Modal
          opened={!!confirmation}
          onClose={() => setConfirmation(undefined)}
          title="Restart Chrome for manual sign-in?"
        >
          {confirmation && (
            <Stack>
              <Text>
                This closes all windows in {confirmation.profile}. Providers and debugging will stop until you finish
                signing in to {confirmation.id}.
              </Text>
              <Group justify="end">
                <Button variant="default" onClick={() => setConfirmation(undefined)}>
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
        {viewer && <Desktop key={viewer.ticket} viewer={viewer} close={close} />}
        {connected && (
          <Text size="sm" c="dimmed">
            Windows share a login. Pause requests and wait for active calls to finish before switching accounts.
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

import { Alert, Button, Group, Modal, Stack, Text } from "@mantine/core";
import IconKey from "@tabler/icons-react/dist/esm/icons/IconKey.mjs";
import { useEffect, useRef, useState } from "react";

interface KeyRequest {
  type: "get";
  session: string;
  profile: string;
  requestId: number;
  options: PublicKeyCredentialRequestOptionsJSON & {
    rpId: string;
    extensions: { remoteDesktopClientOverride: { origin: string; sameOriginWithAncestors: boolean } };
  };
}

type Message =
  | KeyRequest
  | { type: "canceled"; session: string; requestId: number }
  | { type: "ready"; profile: string }
  | { type: "unavailable" };

function validCaller({ options }: KeyRequest): boolean {
  const caller = options.extensions?.remoteDesktopClientOverride;
  if (!caller?.sameOriginWithAncestors || !options.rpId || !URL.canParse(caller.origin)) return false;
  const url = new URL(caller.origin);
  return (
    url.origin === caller.origin &&
    (url.protocol === "https:" || (url.protocol === "http:" && url.hostname === "localhost")) &&
    (url.hostname === options.rpId || url.hostname.endsWith("." + options.rpId))
  );
}

interface SecurityKeyProps {
  socket: WebSocket;
  profileCount: number;
}

export function SecurityKey({ socket, profileCount }: SecurityKeyProps): React.JSX.Element {
  const [state, setState] = useState<"off" | "connecting" | "ready">("connecting");
  const enabled = state !== "off";
  const active = useRef<KeyRequest | null>(null);
  const [request, setRequest] = useState<KeyRequest>();
  const [error, setError] = useState("");
  const signing = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);

  function cancel() {
    active.current = null;
    signing.current?.abort();
    signing.current = null;
    setRequest(undefined);
    setBusy(false);
  }

  useEffect(() => {
    const ready = new Set<string>();
    function receive(event: MessageEvent) {
      if (typeof event.data !== "string") return;
      // noVNC consumes only binary RFB frames on this desktop connection.
      event.stopImmediatePropagation();
      if (!enabled) return;
      const message = JSON.parse(event.data) as Message;
      switch (message.type) {
        case "ready":
          ready.add(message.profile);
          if (ready.size === profileCount) setState("ready");
          break;
        case "unavailable":
          cancel();
          setState("off");
          setError("The remote key extension is unavailable. Try again once Chrome has started.");
          break;
        case "canceled":
          if (active.current?.session === message.session && active.current.requestId === message.requestId) cancel();
          break;
        case "get":
          if (active.current || !validCaller(message)) {
            socket.send(
              JSON.stringify({
                type: "reply",
                session: message.session,
                requestId: message.requestId,
                responseJson: null,
              })
            );
            if (!active.current) setError("Blocked a key request with an unexpected site or frame.");
            break;
          }
          setError("");
          active.current = message;
          setRequest(message);
      }
    }
    socket.addEventListener("message", receive, true);
    socket.addEventListener("close", cancel);
    // The desktop can connect before Chrome starts the extension.
    const attach = enabled && profileCount > 0 && socket.readyState === WebSocket.OPEN;
    if (attach) socket.send(JSON.stringify({ type: "enable" }));
    return () => {
      if (attach && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: "disable" }));
      socket.removeEventListener("message", receive, true);
      socket.removeEventListener("close", cancel);
      cancel();
    };
  }, [socket, enabled, profileCount]);

  function reply(responseJson: string | null) {
    if (request && socket.readyState === WebSocket.OPEN) {
      socket.send(
        JSON.stringify({ type: "reply", session: request.session, requestId: request.requestId, responseJson })
      );
    }
    cancel();
  }

  async function sign(current: KeyRequest) {
    if (signing.current) return;
    const controller = new AbortController();
    signing.current = controller;
    setBusy(true);
    try {
      const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(current.options);
      const credential = await navigator.credentials.get({ publicKey, signal: controller.signal });
      if (!controller.signal.aborted) reply(credential ? JSON.stringify(credential) : null);
    } catch (e) {
      if (controller.signal.aborted) return;
      setError(
        "Local key request failed. Check the viewer's Chrome version and WebAuthenticationRemoteDesktopAllowedOrigins policy. " +
          String(e)
      );
      reply(null);
    }
  }

  return (
    <>
      <Button
        size="xs"
        variant={enabled ? "light" : "default"}
        leftSection={<IconKey size={16} aria-hidden="true" />}
        onClick={() => {
          setError("");
          cancel();
          setState(enabled ? "off" : "connecting");
        }}
      >
        {state === "ready" ? "Disable local key" : enabled ? "Cancel key connection" : "Enable local key"}
      </Button>
      {error && (
        <Alert color="red" withCloseButton onClose={() => setError("")}>
          {error}
        </Alert>
      )}
      {request && (
        <Modal opened onClose={() => reply(null)} title="Use your local security key?" centered>
          <Stack>
            <Text style={{ overflowWrap: "anywhere" }}>
              Profile <bdi>{request.profile}</bdi> · Remote site{" "}
              <bdi>{request.options.extensions.remoteDesktopClientOverride.origin}</bdi> requests sign-in for{" "}
              <bdi>{request.options.rpId}</bdi>.
            </Text>
            <Text size="sm">Continue only if you started this sign-in on the remote desktop.</Text>
            <Group justify="end">
              <Button variant="default" data-autofocus onClick={() => reply(null)}>
                Decline
              </Button>
              <Button loading={busy} onClick={() => void sign(request)}>
                Use local key
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </>
  );
}

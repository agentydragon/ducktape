import { Alert, Button, Group, Modal, Stack, Text } from "@mantine/core";
import IconKey from "@tabler/icons-react/dist/esm/icons/IconKey.mjs";
import { useEffect, useRef, useState } from "react";

interface KeyRequest {
  type: "get";
  requestId: number;
  options: PublicKeyCredentialRequestOptionsJSON & {
    rpId: string;
    extensions: { remoteDesktopClientOverride: { origin: string; sameOriginWithAncestors: boolean } };
  };
}

type Message = KeyRequest | { type: "canceled"; requestId: number } | { type: "ready" | "unavailable" };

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

export function SecurityKey({ socket }: { socket: WebSocket }): React.JSX.Element {
  const [state, setState] = useState<"off" | "connecting" | "ready">("off");
  const [request, setRequest] = useState<KeyRequest>();
  const [error, setError] = useState("");
  const signing = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);

  function cancel() {
    signing.current?.abort();
    signing.current = null;
    setRequest(undefined);
    setBusy(false);
  }

  useEffect(() => {
    function receive(event: MessageEvent) {
      if (typeof event.data !== "string") return;
      // noVNC consumes only binary RFB frames on this desktop connection.
      event.stopImmediatePropagation();
      const message = JSON.parse(event.data) as Message;
      switch (message.type) {
        case "ready":
          setState("ready");
          break;
        case "unavailable":
          cancel();
          setState("off");
          setError("The remote key extension is unavailable. Try again once Chrome has started.");
          break;
        case "canceled":
          cancel();
          break;
        case "get":
          if (!validCaller(message)) {
            socket.send(JSON.stringify({ type: "reply", requestId: message.requestId, responseJson: null }));
            setError("Blocked a key request with an unexpected site or frame.");
            break;
          }
          setError("");
          setRequest(message);
      }
    }
    socket.addEventListener("message", receive, true);
    socket.addEventListener("close", cancel);
    return () => {
      socket.removeEventListener("message", receive, true);
      socket.removeEventListener("close", cancel);
      signing.current?.abort();
    };
  }, [socket]);

  function reply(responseJson: string | null) {
    if (request && socket.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ type: "reply", requestId: request.requestId, responseJson }));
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

  const enabled = state !== "off";
  return (
    <>
      <Button
        size="xs"
        variant={enabled ? "light" : "default"}
        leftSection={<IconKey size={16} aria-hidden="true" />}
        onClick={() => {
          setError("");
          cancel();
          if (socket.readyState !== WebSocket.OPEN) return;
          socket.send(JSON.stringify({ type: enabled ? "disable" : "enable" }));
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
              Remote site <bdi>{request.options.extensions.remoteDesktopClientOverride.origin}</bdi> requests sign-in
              for <bdi>{request.options.rpId}</bdi>.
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

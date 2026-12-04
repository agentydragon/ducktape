import { Button, Group, Stack, Text } from "@mantine/core";
import { useEffect, useRef, useState, type JSX } from "react";
import { RFB } from "../../util/frontend/rfb";
import { endpoint } from "./session_model";

export function RemoteBrowser({
  instance,
  onClose,
  onFinished,
  onDisconnected,
}: {
  instance: string;
  onClose: () => void;
  onFinished: () => Promise<void>;
  onDisconnected: () => void;
}): JSX.Element {
  const display = useRef<HTMLDivElement>(null);
  const onDisconnectedRef = useRef(onDisconnected);
  onDisconnectedRef.current = onDisconnected;
  const [generation, setGeneration] = useState(0);
  const [connection, setConnection] = useState<"connecting" | "connected" | "disconnected">("connecting");
  const [finishing, setFinishing] = useState(false);
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => {
    const target = display.current;
    if (!target) return;
    setConnection("connecting");
    const url = new URL(`${endpoint(instance)}/interactive-sign-in/ws`, window.location.href);
    url.protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const rfb = new RFB(target, url.href);
    rfb.scaleViewport = true;
    rfb.resizeSession = false;
    const connected = () => {
      setConnection("connected");
      setMessage(null);
    };
    const disconnected = () => {
      setConnection("disconnected");
      setMessage("Browser connection ended. Reconnect to continue signing in.");
      onDisconnectedRef.current();
    };
    rfb.addEventListener("connect", connected);
    rfb.addEventListener("disconnect", disconnected);
    return () => {
      rfb.removeEventListener("connect", connected);
      rfb.removeEventListener("disconnect", disconnected);
      rfb.disconnect();
    };
  }, [instance, generation]);

  const finish = async () => {
    if (finishing) return;
    setFinishing(true);
    setMessage("Checking and saving the signed-in session…");
    try {
      await onFinished();
      onClose();
    } catch (error) {
      setMessage(error instanceof Error ? error.message : "Could not confirm sign-in. Check the session status.");
    } finally {
      setFinishing(false);
    }
  };

  return (
    <Stack gap="sm" aria-label={`${instance} remote browser`}>
      <Text size="sm" c="dimmed">
        Sign in within this browser, then finish to verify and save the session.
      </Text>
      <div
        ref={display}
        role="application"
        aria-label={`${instance} remote display`}
        style={{
          width: "100%",
          height: "clamp(240px, min(62dvh, 75vw), 760px)",
          overflow: "hidden",
          background: "#111",
        }}
      />
      <Text size="sm" role="status" aria-live="polite">
        {message ?? (connection === "connected" ? "Remote browser connected." : "Connecting to remote browser…")}
      </Text>
      <Group>
        {connection === "disconnected" ? (
          <Button variant="default" onClick={() => setGeneration((n) => n + 1)}>
            Reconnect
          </Button>
        ) : null}
        <Button onClick={() => void finish()} loading={finishing}>
          Finish sign-in
        </Button>
        <Button variant="default" onClick={onClose} disabled={finishing}>
          Close browser
        </Button>
      </Group>
    </Stack>
  );
}

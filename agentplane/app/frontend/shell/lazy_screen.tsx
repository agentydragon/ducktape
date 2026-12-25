import { Alert, Button, Stack, Text } from "@mantine/core";
import {
  Component,
  type ComponentType,
  type JSX,
  lazy,
  type LazyExoticComponent,
  type ReactNode,
  Suspense,
} from "react";

import { importChunk } from "../../../../util/frontend/chunk_load";
import { SuspensePlaceholder } from "../ui/placeholder";

/** A component fetched with its chunk the first time it renders, so the first load leaves it out. A failed fetch
 * fires `CHUNK_LOAD_FAILED` and then reaches the nearest `ScreenBoundary`. */
export function lazyChunk<P extends object>(
  load: () => Promise<ComponentType<P>>
): LazyExoticComponent<ComponentType<P>> {
  return lazy(async () => ({ default: await importChunk(load) }));
}

/** A `lazyChunk` screen that waits for its chunk under a placeholder named `name`. */
export function lazyScreen<P extends object>(
  name: string,
  load: () => Promise<ComponentType<P>>
): (props: P) => JSX.Element {
  const Screen = lazyChunk(load);
  return function LazyScreen(props) {
    return (
      <Suspense fallback={<SuspensePlaceholder waitingFor={name} shape="lines" count={4} />}>
        <Screen {...props} />
      </Suspense>
    );
  };
}

interface ScreenBoundaryProps {
  /** The routed path; a new one renders its screen again. */
  path: string;
  children: ReactNode;
}

interface ScreenBoundaryState {
  path: string;
  error: { cause: unknown } | null;
}

/** Keeps the shell, and with it the new-version notice, on screen when a screen fails to load or
 * render. A rollout removes the chunk names an older tab asks for. */
export class ScreenBoundary extends Component<ScreenBoundaryProps, ScreenBoundaryState> {
  override state: ScreenBoundaryState = { path: this.props.path, error: null };

  static getDerivedStateFromError(cause: unknown): Partial<ScreenBoundaryState> {
    return { error: { cause } };
  }

  static getDerivedStateFromProps(
    props: ScreenBoundaryProps,
    state: ScreenBoundaryState
  ): Partial<ScreenBoundaryState> | null {
    return props.path === state.path ? null : { path: props.path, error: null };
  }

  override render(): ReactNode {
    const { error } = this.state;
    if (error === null) return this.props.children;
    return (
      <Alert color="red" title="This view could not be shown">
        <Stack gap="xs" align="flex-start">
          <Text size="sm">{error.cause instanceof Error ? error.cause.message : String(error.cause)}</Text>
          <Button size="compact-sm" variant="light" onClick={() => window.location.reload()}>
            Reload
          </Button>
        </Stack>
      </Alert>
    );
  }
}

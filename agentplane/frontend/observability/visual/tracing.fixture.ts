import { ProxyTracerProvider, trace } from "@opentelemetry/api";
import { TracerProvider } from "@opentelemetry/sdk-trace";
import { initializeBrowserTracing } from "../tracing";

declare global {
  interface Window {
    browserTracing: { ready: Promise<void>; flush(): Promise<void> };
  }
}

window.browserTracing = {
  ready: initializeBrowserTracing(),
  /** Export the spans that have ended now, instead of after the batch processor's delay. */
  async flush() {
    const installed = trace.getTracerProvider();
    const provider = installed instanceof ProxyTracerProvider ? installed.getDelegate() : installed;
    if (!(provider instanceof TracerProvider)) throw new Error("browser tracing installed no SDK tracer provider");
    await provider.forceFlush();
  },
};

import { Code, ConnectError } from "@connectrpc/connect";

import { redirectToLogin } from "./operator_login";
import { parsedJson } from "./parsed_json";

/** `fetch`, except that a 401 sends the browser to the app login and never settles, so the page keeps
 * loading while the browser navigates away. */
export async function fetchWithLogin(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const response = await fetch(input, init);
  if (response.status === 401 && redirectToLogin()) return new Promise<never>(() => {});
  return response;
}

export type Fetcher = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

/** A non-2xx response when opening an HTTP event stream. */
export class HttpError extends Error {
  readonly status: number;

  constructor(
    response: Response,
    readonly body: unknown
  ) {
    super(`HTTP ${response.status}${response.statusText ? ` ${response.statusText}` : ""}: ${displayableError(body)}`);
    this.status = response.status;
  }

  static async fromResponse(response: Response): Promise<HttpError> {
    const text = await response.text();
    const body = parsedJson(text);
    return new HttpError(response, body === undefined ? text : body);
  }
}

export function displayableError(error: unknown): string {
  // A network drop can reach both fetch and Connect watches. Show the same reason once.
  if (error instanceof ConnectError && error.code === Code.Unknown && error.rawMessage) return error.rawMessage;
  if (error instanceof Error) return error.message;
  if (typeof error === "object" && error !== null) return JSON.stringify(error);
  return String(error);
}

export async function readIfFound<T>(read: () => Promise<T>): Promise<T | null> {
  try {
    return await read();
  } catch (error) {
    if (error instanceof ConnectError && error.code === Code.NotFound) return null;
    throw error;
  }
}

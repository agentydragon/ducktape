"""Gmail API client wrapper."""

import base64
import json
import re
import sys
from collections.abc import Callable, Collection
from dataclasses import dataclass
from datetime import UTC, datetime
from itertools import batched
from pathlib import Path
from typing import TypeGuard, cast

from googleapiclient.errors import HttpError
from tenacity import RetryCallState, Retrying, retry_if_result, stop_after_attempt, wait_exponential

from gmail_api.labels import CreateLabelRequest, GmailLabel, is_system_label
from gmail_api.service import build_gmail_service
from gmail_archiver.gmail_api_models import (
    CreateFilterRequest,
    GmailFilter,
    GmailMessageMinimal,
    GmailMessageWithHeaders,
)
from gmail_archiver.models import Email


def _is_rate_limit_error(exception: Exception | None) -> TypeGuard[HttpError]:
    return isinstance(exception, HttpError) and exception.resp.status in (429, 503)


@dataclass(frozen=True)
class _RateLimit:
    status: int
    body: object
    seconds: int | None = None
    timestamp: str | None = None


def _rate_limit(error: HttpError) -> _RateLimit:
    """Prefer Retry-After seconds to Gmail's timestamp in the error message."""
    status = error.resp.status
    try:
        body = json.loads(error.content.decode("utf-8"))
    except json.JSONDecodeError, UnicodeDecodeError:
        body = error.content.decode("utf-8", errors="replace")[:500]

    header = error.resp.get("retry-after") or error.resp.get("Retry-After")
    if header:
        try:
            return _RateLimit(status, body, int(header))
        except ValueError, TypeError:
            pass

    match body:
        case {"error": {"message": str(message)}}:
            if match := re.search(r"Retry after (\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z)", message):
                try:
                    delay = datetime.fromisoformat(match[1]) - datetime.now(UTC)
                except ValueError:
                    pass
                else:
                    return _RateLimit(status, body, max(0, int(delay.total_seconds())), match[1])
    return _RateLimit(status, body)


@dataclass
class _MessageBatchAttempt[T]:
    results: dict[str, T]
    errors: dict[str, tuple[Exception | None, str]]
    individual_retry_ids: set[str]


def _batch_limits(retry_state: RetryCallState) -> list[_RateLimit]:
    assert retry_state.outcome is not None
    return cast(list[_RateLimit], retry_state.outcome.result())


def _wait_for_message_batch(retry_state: RetryCallState) -> float:
    delays = [limit.seconds for limit in _batch_limits(retry_state) if limit.seconds is not None]
    return max(delays) if delays else wait_exponential(multiplier=2, max=60)(retry_state)


def _log_message_batch_retry(retry_state: RetryCallState) -> None:
    assert retry_state.next_action is not None
    limits = _batch_limits(retry_state)
    if retry_state.attempt_number == 1:
        first = limits[0]
        print("\n[i] Rate limit response details:", file=sys.stderr)
        print(f"    Status: {first.status}", file=sys.stderr)
        if first.timestamp:
            print(f"    Retry timestamp: {first.timestamp}", file=sys.stderr)
        body = json.dumps(first.body, indent=2) if isinstance(first.body, dict) else str(first.body)
        print(f"    Response body: {body}\n", file=sys.stderr)

    wait = retry_state.next_action.sleep
    detail = (
        f"server says retry after {wait}s"
        if any(limit.seconds is not None for limit in limits)
        else f"retrying batch in {wait:.1f}s"
    )
    print(f"⚠️  Rate limited (attempt {retry_state.attempt_number}), {detail}...", file=sys.stderr, flush=True)


class GmailClient:
    """Wrapper around Gmail API for email archival operations."""

    def __init__(self, token_file: Path):
        self.service = build_gmail_service(token_file)

    def list_messages_by_query(self, query: str, max_results: int | None = None) -> list[str]:
        return self._list_messages({"q": query}, max_results)

    def _list_messages(self, extra_params: dict, max_results: int | None = None) -> list[str]:
        message_ids: list[str] = []
        page_token = None

        while True:
            query_params = {"userId": "me", "maxResults": 100, **extra_params}
            if page_token:
                query_params["pageToken"] = page_token

            results = self.service.users().messages().list(**query_params).execute()
            message_ids.extend(msg["id"] for msg in results.get("messages", []))

            if max_results and len(message_ids) >= max_results:
                return message_ids[:max_results]

            if not (page_token := results.get("nextPageToken")):
                break

        return message_ids

    def get_messages_metadata_batch(
        self, message_ids: list[str], batch_size: int = 50
    ) -> tuple[list[GmailMessageWithHeaders], list[tuple[str, str]]]:
        """Fetch message metadata (headers only) using batch requests.

        Uses format=metadata to get headers without body content.
        Returns successful GmailMessageWithHeaders objects and per-message failures.
        """
        attempt = self._get_messages_batched(
            message_ids, batch_size, message_format="metadata", parse_response=GmailMessageWithHeaders.model_validate
        )
        return (
            [attempt.results[msg_id] for msg_id in message_ids if msg_id in attempt.results],
            [(msg_id, attempt.errors[msg_id][1]) for msg_id in message_ids if msg_id in attempt.errors],
        )

    def get_raw_message(self, message_id: str) -> bytes:
        msg = self.service.users().messages().get(userId="me", id=message_id, format="raw").execute()
        return base64.urlsafe_b64decode(msg["raw"])

    def get_messages_raw_batch(
        self, message_ids: list[str], batch_size: int, *, retry_failures: bool = True
    ) -> tuple[list[tuple[str, bytes]], list[tuple[str, str]]]:
        """Fetch raw message bytes using batch requests.

        Returns (successful_results, failed_results) where each is a list of (message_id, data) tuples.
        """
        attempt = self._get_messages_batched(
            message_ids,
            batch_size,
            message_format="raw",
            parse_response=lambda response: base64.urlsafe_b64decode(response["raw"]),
        )

        # Retry failed messages individually (only for non-rate-limit errors).
        if retry_failures and attempt.individual_retry_ids:
            print(
                f"Retrying {len(attempt.individual_retry_ids)} failed messages individually (non-rate-limit errors)...",
                file=sys.stderr,
            )

            for msg_id in message_ids:
                if msg_id not in attempt.individual_retry_ids:
                    continue
                try:
                    attempt.results[msg_id] = self.get_raw_message(msg_id)
                    attempt.errors.pop(msg_id, None)
                except Exception as e:
                    error_msg = f"Retry failed: {e!s}"
                    print(f"  Failed retry for {msg_id}: {error_msg[:100]}", file=sys.stderr)
                    attempt.errors[msg_id] = (None, error_msg)

        return (
            [(msg_id, attempt.results[msg_id]) for msg_id in message_ids if msg_id in attempt.results],
            [(msg_id, attempt.errors[msg_id][1]) for msg_id in message_ids if msg_id in attempt.errors],
        )

    def get_messages_batch(self, message_ids: list[str], batch_size: int) -> tuple[list[Email], list[tuple[str, str]]]:
        attempt = self._get_messages_batched(
            message_ids,
            batch_size,
            message_format="raw",
            parse_response=lambda response: Email.from_gmail_response(
                base64.urlsafe_b64decode(response["raw"]), GmailMessageMinimal.model_validate(response)
            ),
        )
        return (
            [attempt.results[msg_id] for msg_id in message_ids if msg_id in attempt.results],
            [(msg_id, attempt.errors[msg_id][1]) for msg_id in message_ids if msg_id in attempt.errors],
        )

    def _get_messages_batched[T](
        self, message_ids: list[str], batch_size: int, *, message_format: str, parse_response: Callable[[dict], T]
    ) -> _MessageBatchAttempt[T]:
        results: dict[str, T] = {}
        errors: dict[str, tuple[Exception | None, str]] = {}
        individual_retry_ids: set[str] = set()
        batches = iter(batched(message_ids, batch_size, strict=False))

        for batch in batches:
            pending_ids = list(batch)

            def fetch_pending_batch() -> list[_RateLimit]:
                nonlocal pending_ids
                current_attempt = self._get_message_batch(pending_ids, message_format, parse_response)

                for msg_id, response in current_attempt.results.items():
                    results[msg_id] = response
                    errors.pop(msg_id, None)
                    individual_retry_ids.discard(msg_id)
                for msg_id, error in current_attempt.errors.items():
                    errors[msg_id] = error
                    if msg_id in current_attempt.individual_retry_ids:
                        individual_retry_ids.add(msg_id)
                limited = {
                    msg_id: _rate_limit(exception)
                    for msg_id, (exception, _) in current_attempt.errors.items()
                    if _is_rate_limit_error(exception)
                }
                pending_ids = list(limited)
                return list(limited.values())

            exhausted = Retrying(
                retry=retry_if_result(bool),
                stop=stop_after_attempt(10),
                wait=_wait_for_message_batch,
                before_sleep=_log_message_batch_retry,
                retry_error_callback=_batch_limits,
            )(fetch_pending_batch)

            if exhausted:
                for remaining_batch in batches:
                    for msg_id in remaining_batch:
                        errors[msg_id] = (None, "Not fetched because an earlier batch exhausted rate-limit retries")
                break

        return _MessageBatchAttempt(results, errors, individual_retry_ids)

    def _get_message_batch[T](
        self, message_ids: list[str], message_format: str, parse_response: Callable[[dict], T]
    ) -> _MessageBatchAttempt[T]:
        results: dict[str, T] = {}
        errors: dict[str, tuple[Exception | None, str]] = {}
        individual_retry_ids: set[str] = set()

        batch_request = self.service.new_batch_http_request()
        for msg_id in message_ids:

            def callback(request_id, response, exception, *, requested_id: str = msg_id) -> None:
                if exception:
                    errors[requested_id] = (exception, str(exception))
                    if not _is_rate_limit_error(exception):
                        individual_retry_ids.add(requested_id)
                    return
                try:
                    results[requested_id] = parse_response(response)
                except Exception as e:
                    errors[requested_id] = (e, str(e))
                    individual_retry_ids.add(requested_id)

            batch_request.add(
                self.service.users().messages().get(userId="me", id=msg_id, format=message_format), callback=callback
            )

        batch_request.execute()

        for msg_id in message_ids:
            if msg_id not in results and msg_id not in errors:
                errors[msg_id] = (None, "Batch response did not contain a result")

        return _MessageBatchAttempt(results, errors, individual_retry_ids)

    def create_label(self, name: str) -> str:
        body = CreateLabelRequest(name=name).to_gmail()
        result = self.service.users().labels().create(userId="me", body=body).execute()
        return str(result["id"])

    def list_filters(self) -> list[GmailFilter]:
        """List all Gmail filters."""
        result = self.service.users().settings().filters().list(userId="me").execute()
        return [GmailFilter.model_validate(f) for f in result.get("filter", [])]

    def create_filter(self, filter_request: CreateFilterRequest) -> GmailFilter:
        """Create a Gmail filter."""
        result = self.service.users().settings().filters().create(userId="me", body=filter_request.to_gmail()).execute()
        return GmailFilter.model_validate(result)

    def delete_filter(self, filter_id: str) -> None:
        """Delete a Gmail filter by ID."""
        self.service.users().settings().filters().delete(userId="me", id=filter_id).execute()

    def list_labels_full(self) -> list[GmailLabel]:
        """List all labels with full metadata."""
        result = self.service.users().labels().list(userId="me").execute()
        return [GmailLabel.model_validate(lbl) for lbl in result.get("labels", [])]

    def delete_label(self, label_id: str) -> None:
        """Delete a label by ID."""
        self.service.users().labels().delete(userId="me", id=label_id).execute()

    def modify_labels_batch(
        self, message_ids: list[str], *, add_label_ids: Collection[str], remove_label_ids: Collection[str]
    ) -> None:
        """Add and remove label IDs (not names), at most 1000 messages per `batchModify` call (Gmail's limit)."""
        for batch in batched(message_ids, 1000, strict=False):
            body: dict[str, list[str]] = {"ids": list(batch)}
            if add_label_ids:
                body["addLabelIds"] = list(add_label_ids)
            if remove_label_ids:
                body["removeLabelIds"] = list(remove_label_ids)
            self.service.users().messages().batchModify(userId="me", body=body).execute()


class LabelMaps:
    """One command's Gmail labels. Preview reads the names, execution can create missing IDs."""

    def __init__(self, client: GmailClient) -> None:
        self._client = client
        labels = client.list_labels_full()
        self.by_id = {label.id: label.name for label in labels}
        self.by_name = {label.name: label.id for label in labels}

    def ensure_label(self, name: str) -> str:
        if is_system_label(name):
            return name
        if name not in self.by_name:
            try:
                label_id = self._client.create_label(name)
            except HttpError as error:
                # Another client may have created the label while the operator reviewed the diff.
                if error.resp.status != 409:
                    raise
                for label in self._client.list_labels_full():
                    if label.name == name:
                        label_id = label.id
                        break
                else:
                    raise
            self.by_name[name] = label_id
            self.by_id[label_id] = name
        return self.by_name[name]

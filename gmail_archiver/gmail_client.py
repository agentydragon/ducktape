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


@dataclass(frozen=True)
class _Failure:
    message: str
    retry_individually: bool = False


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
        return self._get_messages_batched(
            message_ids,
            batch_size,
            message_format="metadata",
            parse_response=lambda _, response: GmailMessageWithHeaders.model_validate(response),
        )

    def get_raw_message(self, message_id: str) -> bytes:
        msg = self.service.users().messages().get(userId="me", id=message_id, format="raw").execute()
        return base64.urlsafe_b64decode(msg["raw"])

    def get_messages_raw_batch(
        self, message_ids: list[str], batch_size: int, *, retry_failures: bool = True
    ) -> tuple[list[tuple[str, bytes]], list[tuple[str, str]]]:
        return self._get_messages_batched(
            message_ids,
            batch_size,
            message_format="raw",
            parse_response=lambda msg_id, response: (msg_id, base64.urlsafe_b64decode(response["raw"])),
            retry_one=(lambda msg_id: (msg_id, self.get_raw_message(msg_id))) if retry_failures else None,
        )

    def get_messages_batch(self, message_ids: list[str], batch_size: int) -> tuple[list[Email], list[tuple[str, str]]]:
        return self._get_messages_batched(
            message_ids,
            batch_size,
            message_format="raw",
            parse_response=lambda _, response: Email.from_gmail_response(
                base64.urlsafe_b64decode(response["raw"]), GmailMessageMinimal.model_validate(response)
            ),
        )

    def _get_messages_batched[T](
        self,
        message_ids: list[str],
        batch_size: int,
        *,
        message_format: str,
        parse_response: Callable[[str, dict], T],
        retry_one: Callable[[str], T] | None = None,
    ) -> tuple[list[T], list[tuple[str, str]]]:
        """Replace each ID's outcome on retry; present both lists in request order."""
        outcomes: dict[str, T | _Failure] = {}
        for batch in batched(message_ids, batch_size, strict=False):
            pending = list(batch)

            def fetch_pending_batch() -> list[_RateLimit]:
                nonlocal pending
                limits = self._fetch_batch(pending, message_format, parse_response, outcomes)
                pending = list(limits)
                return list(limits.values())

            exhausted = Retrying(
                retry=retry_if_result(bool),
                stop=stop_after_attempt(10),
                wait=_wait_for_message_batch,
                before_sleep=_log_message_batch_retry,
                retry_error_callback=_batch_limits,
            )(fetch_pending_batch)
            if exhausted:
                break

        if retry_one is not None:
            retry_ids = [
                key for key, value in outcomes.items() if isinstance(value, _Failure) and value.retry_individually
            ]
            if retry_ids:
                print(
                    f"Retrying {len(retry_ids)} failed messages individually (non-rate-limit errors)...",
                    file=sys.stderr,
                )
            for msg_id in retry_ids:
                try:
                    outcomes[msg_id] = retry_one(msg_id)
                except Exception as e:
                    failure = _Failure(f"Retry failed: {e}")
                    print(f"  Failed retry for {msg_id}: {failure.message[:100]}", file=sys.stderr)
                    outcomes[msg_id] = failure

        skipped = _Failure("Not fetched because an earlier batch exhausted rate-limit retries")
        results: list[T] = []
        errors: list[tuple[str, str]] = []
        for msg_id in message_ids:
            outcome = outcomes.get(msg_id, skipped)
            if isinstance(outcome, _Failure):
                errors.append((msg_id, outcome.message))
            else:
                results.append(outcome)
        return results, errors

    def _fetch_batch[T](
        self,
        message_ids: list[str],
        message_format: str,
        parse_response: Callable[[str, dict], T],
        outcomes: dict[str, T | _Failure],
    ) -> dict[str, _RateLimit]:
        limited: dict[str, _RateLimit] = {}
        batch_request = self.service.new_batch_http_request()
        for msg_id in message_ids:
            outcomes[msg_id] = _Failure("Batch response did not contain a result")

            def callback(request_id, response, exception, *, requested_id: str = msg_id) -> None:
                if _is_rate_limit_error(exception):
                    limited[requested_id] = _rate_limit(exception)
                    outcomes[requested_id] = _Failure(str(exception))
                elif exception:
                    outcomes[requested_id] = _Failure(str(exception), retry_individually=True)
                else:
                    try:
                        outcomes[requested_id] = parse_response(requested_id, response)
                    except Exception as e:
                        outcomes[requested_id] = _Failure(str(e), retry_individually=True)

            batch_request.add(
                self.service.users().messages().get(userId="me", id=msg_id, format=message_format), callback=callback
            )
        batch_request.execute()
        return limited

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

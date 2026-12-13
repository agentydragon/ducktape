"""Gmail CLI behavior with a synthetic mailbox."""

from datetime import UTC, datetime
from unittest.mock import Mock, call

import pytest
import pytest_bazel
from typer.testing import CliRunner

from gmail_api.labels import GmailLabel
from gmail_archiver import main
from gmail_archiver.gmail_api_models import GmailMessageWithHeaders
from gmail_archiver.gmail_client import GmailClient
from gmail_archiver.models import Email


@pytest.fixture
def client(monkeypatch: pytest.MonkeyPatch) -> Mock:
    client = Mock(spec=GmailClient)
    monkeypatch.setattr(main, "get_client", lambda token_file: client)
    return client


@pytest.mark.parametrize("mode", ["preview", "execute", "label-error"])
def test_autoclean_resolves_all_labels_before_modifying_messages(
    client: Mock, monkeypatch: pytest.MonkeyPatch, mode: str
) -> None:
    monkeypatch.setattr(main, "EmailTemplateExtractor", Mock())

    def search(query: str) -> list[str]:
        if "insurance/anthem/eob" in query:
            return ["eob"]
        if "care.onemedical.com" in query:
            return ["new", "duplicate"]
        return []

    def messages(ids: list[str], *, batch_size: int) -> tuple[list[Email], list[tuple[str, str]]]:
        return [
            Email(
                id=mid,
                label_ids=["INBOX"],
                internal_date=datetime(2020, 1, 2 if mid == "new" else 1, tzinfo=UTC),
                raw_bytes=b"Date: Wed, 1 Jan 2020 00:00:00 +0000\r\n\r\n",
            )
            for mid in ids
        ], []

    client.list_messages_by_query.side_effect = search
    client.get_messages_batch.side_effect = messages
    client.get_messages_metadata_batch.return_value = (
        [GmailMessageWithHeaders(id=mid, internal_date="0") for mid in ["new", "duplicate", "eob"]],
        [],
    )
    client.list_labels_full.return_value = [GmailLabel(id="L1", name="gmail-archiver/inbox-auto-cleaned")]
    client.create_label.return_value = "L2"
    if mode == "label-error":
        client.create_label.side_effect = RuntimeError("cannot create label")

    args = ["autoclean-inbox"]
    if mode != "preview":
        args.append("--no-dry-run")
    result = CliRunner().invoke(main.app, args)

    if mode == "label-error":
        assert isinstance(result.exception, RuntimeError)
        assert str(result.exception) == "cannot create label"
        client.modify_labels_batch.assert_not_called()
        return
    assert result.exit_code == 0, result.output
    if mode == "preview":
        assert "Would perform 2 label operation(s)" in result.output
        client.create_label.assert_not_called()
        client.modify_labels_batch.assert_not_called()
        return
    client.create_label.assert_called_once_with("gmail-archiver/one-medical-duplicates")
    assert client.modify_labels_batch.call_args_list == [
        call(["eob"], add_label_ids=["L1"], remove_label_ids=["INBOX"]),
        call(["duplicate"], add_label_ids=["L2"], remove_label_ids=["INBOX"]),
    ]


if __name__ == "__main__":
    pytest_bazel.main()

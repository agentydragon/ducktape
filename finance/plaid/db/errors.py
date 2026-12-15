"""Failures the Plaid link store reports to its callers."""


class SyncAlreadyRunningError(RuntimeError):
    """A sync is already in flight for this Item.

    A distinct type rather than a message the caller matches on: the web app answers 409 for this
    and only this, and a reworded string must not silently turn that into a 500.
    """

    def __init__(self, item_id: str) -> None:
        self.item_id = item_id
        super().__init__(f"sync already running for Plaid item {item_id}")


class SyncLeaseLostError(RuntimeError):
    """The run lost ownership while waiting for Plaid or the database."""


class AccountNotFoundError(LookupError):
    """The selected account is not part of the selected Plaid Item."""


class AccountNotDetachedError(RuntimeError):
    """The last complete account listing does not confirm that this account is detached."""


class AccountDeletionPreviewChangedError(RuntimeError):
    """The account or its mirrored data changed since deletion was previewed."""


class ItemSyncQueuedError(RuntimeError):
    """An Item sync is queued and can start after the current request."""

"""Fixed-interval polling for asynchronous Agentplane tests."""

from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed


def assertion_attempts(*, timeout: float, interval: float, reraise: bool = False) -> AsyncRetrying:
    """Retry failed assertions while surfacing transport and decoding errors immediately."""
    return AsyncRetrying(
        stop=stop_after_delay(timeout),
        wait=wait_fixed(interval),
        retry=retry_if_exception_type(AssertionError),
        reraise=reraise,
    )


def exception_attempts(*, timeout: float, interval: float) -> AsyncRetrying:
    """Retry any Exception and re-raise the last one on timeout."""
    return AsyncRetrying(stop=stop_after_delay(timeout), wait=wait_fixed(interval), reraise=True)

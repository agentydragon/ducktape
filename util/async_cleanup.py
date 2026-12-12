"""Wait for owned work to finish before propagating cancellation."""

import asyncio
from collections.abc import Awaitable


async def wait_until_done[T](task: asyncio.Future[T]) -> asyncio.CancelledError | None:
    """Return the first caller cancellation once task is done. The caller must still read task.result()."""
    cancellation = None
    while not task.done():
        try:
            # wait never cancels the child or raises its exceptions. A CancelledError
            # here belongs to the caller, even if cancellation was pending on entry.
            await asyncio.wait({task})
        except asyncio.CancelledError as error:
            cancellation = cancellation or error
    return cancellation


async def finish_before_cancellation[T](work: Awaitable[T]) -> T:
    """Finish work, raising its failure in preference to a deferred caller cancellation."""
    task = asyncio.ensure_future(work)
    cancellation = await wait_until_done(task)
    result = task.result()
    if cancellation is not None:
        raise cancellation
    return result

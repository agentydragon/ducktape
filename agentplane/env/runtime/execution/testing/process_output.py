"""Read one executor process across session resumes and proxy changes."""

from dataclasses import dataclass, field
from typing import cast
from uuid import uuid4

from agentplane.env.runtime.execution import executor_pb2, executor_pb2_grpc

# gazelle:include_dep @pypi//grpcio
# gazelle:include_dep @pypi//protobuf


@dataclass
class ProcessOutput:
    scope: executor_pb2.ExecutionScope
    execution_session_id: str
    process_id: str
    metadata: tuple[tuple[str, str], ...] = ()
    cursor: int | None = field(default=None, init=False)

    async def _read(self, client: executor_pb2_grpc.ExecutorStub, wait_ms: int) -> executor_pb2.ReadProcessResponse:
        request = executor_pb2.ReadProcessRequest(
            scope=self.scope,
            execution_session_id=self.execution_session_id,
            request_id=uuid4().hex,
            process_id=self.process_id,
            after_seq=self.cursor,
            max_bytes=1024,
            wait_ms=wait_ms,
        )
        response = cast(
            executor_pb2.ReadProcessResponse, await client.ReadProcess(request, metadata=self.metadata, timeout=5)
        )
        assert response.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED, response.status
        assert not response.HasField("failure"), response.failure
        # Zero means this read consumed nothing. Keep the cursor from the previous read.
        if response.next_seq:
            self.cursor = response.next_seq - 1
        return response

    async def expect_prefix(self, client: executor_pb2_grpc.ExecutorStub, expected: bytes) -> int:
        output = bytearray()
        while output != expected:
            response = await self._read(client, 500)
            assert not response.exited
            output.extend(b"".join(chunk.data for chunk in response.chunks))
            assert expected.startswith(output), output
        assert self.cursor is not None
        return self.cursor

    async def expect_idle(self, client: executor_pb2_grpc.ExecutorStub) -> None:
        response = await self._read(client, 100)
        assert not response.exited
        assert not response.chunks

    async def read_to_exit(self, client: executor_pb2_grpc.ExecutorStub) -> bytes:
        output = bytearray()
        while True:
            response = await self._read(client, 500)
            output.extend(b"".join(chunk.data for chunk in response.chunks))
            # Exit can precede the last output frame. Drain through an empty read after closure.
            if response.exited and response.closed and not response.chunks:
                assert response.HasField("exit_code"), response
                assert response.exit_code == 0, response
                return bytes(output)

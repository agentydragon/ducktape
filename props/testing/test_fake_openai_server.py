import httpx
import pytest
import pytest_bazel

from openai_utils.model import AssistantMessage, Model, ResponsesRequest, ResponsesResult
from props.testing.fake_openai_server import FakeOpenAIServer, result_to_sdk_response
from testing.asgi import bind_http_server


def test_mock_assistant_message_round_trip() -> None:
    message = AssistantMessage.text("hello")
    message.id = "msg_round_trip"
    response = result_to_sdk_response(ResponsesResult(id="resp_test", output=[message]))
    assert ResponsesResult.from_sdk(response).output == [message]


class RaisingOpenAIModel(Model):
    model = "raising-model"

    async def sample(self, req: ResponsesRequest) -> ResponsesResult:
        raise RuntimeError("mock failure")


async def test_mock_error_is_raised_after_http_server_stops() -> None:
    fake_openai = FakeOpenAIServer({RaisingOpenAIModel.model: RaisingOpenAIModel()})

    with bind_http_server() as endpoint:
        async with endpoint.serve_in_loop(fake_openai.create_app()) as origin:
            async with httpx.AsyncClient(base_url=origin) as client:
                response = await client.post("/v1/responses", json={"model": RaisingOpenAIModel.model, "input": []})

            assert response.status_code == 500

    with pytest.raises(RuntimeError, match="mock failure"):
        fake_openai.check_errors()


if __name__ == "__main__":
    pytest_bazel.main()

"""Run the LiteLLM proxy CLI with the provider on the Python path."""

from litellm_cli.main import proxy_server


def main() -> None:
    proxy_server()


if __name__ == "__main__":
    main()

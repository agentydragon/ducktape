"""Execution policy selected by the standard Environment deployment preset."""

from google.protobuf.duration_pb2 import Duration

from agentplane.env import config_pb2

STANDARD_MAX_OPEN_CONNECTIONS = 32
STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION = 64


def standard_execution_limits() -> config_pb2.ExecutionLimits:
    return config_pb2.ExecutionLimits(
        native=config_pb2.NativeExecutionLimits(
            environment_policy=config_pb2.NativeEnvironmentPolicy(
                core=config_pb2.NativeEnvironmentPolicy.Names(
                    names=[
                        "PATH",
                        "SHELL",
                        "TMPDIR",
                        "TEMP",
                        "TMP",
                        "HOME",
                        "LANG",
                        "LC_ALL",
                        "LC_CTYPE",
                        "LOGNAME",
                        "USER",
                    ]
                ),
                restricted=config_pb2.NativeEnvironmentPolicy.Names(
                    names=[
                        "CODEX_EXEC_SERVER_NOISE_AUTH_TOKEN",
                        "NODE_REPL_AUTH_TOKEN",
                        "CODEX_GUARDIAN_DECISIONS_API_KEY",
                        "OPENAI_FEDERATION_RULE_ID",
                        "OPENAI_IDENTITY_TOKEN_FILE",
                        "OPENAI_WORKLOAD_IDENTITY_CONTEXT",
                    ]
                ),
            ),
            max_sessions=256,
            max_processes_per_session=512,
            max_files_per_session=128,
            max_writes_per_process=4_096,
            max_processes=1_024,
            max_output_bytes_per_process=1_048_576,
            max_output_bytes=134_217_728,
            max_writes=65_536,
            max_read_bytes=1_048_576,
            max_stdin_queue_bytes_per_process=4_194_304,
            max_stdin_queue_bytes=67_108_864,
            max_stdin_queue_chunks_per_process=128,
            session_retention=Duration(seconds=3_600),
            process_retention=Duration(seconds=30),
            unary_processes=config_pb2.ProcessServiceLimits(
                start_wait=Duration(nanos=500_000_000),
                # Leave five seconds of the tool peer's 30-second request timeout for transport.
                max_wait=Duration(seconds=25),
                max_idle_timeout=Duration(seconds=15 * 60),
                max_output_bytes=8_192,
                retention=Duration(seconds=10 * 60),
            ),
        ),
        codex=config_pb2.CodexProtocolLimits(
            max_message_bytes=16_777_216,
            max_concurrent_requests=64,
            max_open_files=128,
            max_buffered_http_bytes=8_388_608,
            max_walk_depth=64,
            max_walk_directories=10_000,
            max_walk_entries=50_000,
            max_walk_response_bytes=4_194_304,
            max_discovery_roots=128,
            max_discovery_depth=6,
            max_discovery_directories=2_000,
            max_discovery_entries=20_000,
            max_discovery_file_bytes=1_048_576,
            max_discovery_bundle_bytes=16_777_216,
            max_read_file_bytes=536_870_912,
            max_read_directory_entries=50_000,
        ),
    )


def standard_executor_readiness() -> config_pb2.ExecutorReadiness:
    return config_pb2.ExecutorReadiness(
        ready_timeout=Duration(seconds=20),
        probe_timeout=Duration(seconds=2),
        probe_interval=Duration(nanos=100_000_000),
    )


def standard_executor_health() -> config_pb2.ExecutorHealth:
    return config_pb2.ExecutorHealth(failure_window=Duration(seconds=10), probe_timeout=Duration(seconds=3))


def standard_executor_shutdown() -> config_pb2.ExecutorShutdown:
    return config_pb2.ExecutorShutdown(fence_timeout=Duration(seconds=90), stop_grace=Duration(seconds=5))


def standard_codex_readiness() -> config_pb2.CodexReadiness:
    return config_pb2.CodexReadiness(
        executor_dependency_timeout=Duration(seconds=30),
        app_server_start_timeout=Duration(seconds=90),
        app_server_initialize_timeout=Duration(seconds=60),
    )

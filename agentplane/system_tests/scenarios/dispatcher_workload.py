"""Sandbox-origin Session Dispatcher requests over its workload SVID route."""

from __future__ import annotations

import json
import shlex
from uuid import uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.app.testing.client import Client
from agentplane.proto import session_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.agent import WORKING_DIRECTORY, Agent
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.sandbox import Sandboxes
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session_spec import environment_session_spec


async def sandbox_cli_denies_create_but_lists_its_identity_session(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Sandboxes,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
) -> None:
    view = await sandbox(f"systest-dispatcher-svid-{uuid4().hex[:8]}")
    assert view.kubernetes_diagnostics.HasField("pod")
    agent = await Agent.create(
        client,
        dispatcher,
        sandbox=view.target.name,
        sandbox_uid=view.target.uid,
        identity_name=view.identity_name,
        harness=harness,
        model=offered_model,
        instructions=f"SVID-SESSION-{uuid4()}",
    )

    session_id = str(uuid4())
    existing_session_id = str(agent.thread_id)
    spec = environment_session_spec(
        view.target.name, view.target.uid, harness=harness, model=offered_model, cwd=WORKING_DIRECTORY
    )
    identity = await sandbox_identity(cluster, view)
    create = shlex.join(
        [
            CLI,
            "--json",
            "session-dispatcher",
            "create",
            session_id,
            "--sandbox",
            view.target.name,
            "--sandbox-uid",
            view.target.uid,
            "--identity",
            identity.name,
            "--identity-uid",
            identity.uid,
            "--spec",
            json_format.MessageToJson(spec),
        ]
    )
    list_sessions = shlex.join([CLI, "--json", "session-dispatcher", "list"])
    command = "\n".join(
        (
            "set -eu",
            f"if created=$({create} 2>&1); then exit 1; fi",
            f"listed=$({list_sessions})",
            'printf \'%s\\n%s\\n\' "$created" "$listed"',
        )
    )

    model = scripted.model(view.kubernetes_diagnostics.pod.name, harness)
    turn = await model.run_shell(agent.run, command)
    outputs = [line for line in "\n".join(turn.tool_outputs).splitlines() if line.strip()]
    assert len(outputs) == 2, f"expected create refusal and list JSON outputs, got {turn.tool_outputs!r}"
    refused_create = json.loads(outputs[0])
    listed = json.loads(outputs[1])
    assert refused_create["error"]["code"] == "PERMISSION_DENIED", refused_create
    assert refused_create["error"]["source"] == "service", refused_create

    rows = listed["sessions"]
    assert not any(row["sessionId"] == session_id for row in rows), listed
    existing = one(row for row in rows if row["sessionId"] == existing_session_id)
    current_identity = existing["identity"]
    assert current_identity["name"] == view.identity_name
    assert current_identity["uid"]

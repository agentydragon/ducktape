use calls_proto::agentplane::code_mode::{
    Call, Committed, InvokeTool, LimitReason, Notify, call, call_result,
};
use cell_proto::agentplane::code_mode::Output;
use worker_proto::agentplane::code_mode::{
    CallToolRequest, CompleteRequest, LoadRequest, OutputRequest, StoreRequest, YieldOutputRequest,
    complete_request::Outcome,
};

use crate::Client;

pub enum Callback {
    Tool {
        namespace: Option<String>,
        name: String,
        arguments_json: Vec<u8>,
    },
    Notify(String),
    Output(Output),
    Yield,
    Load(String),
    Store {
        key: String,
        value_json: Vec<u8>,
    },
}

pub async fn send(mut client: Client, callback: Callback) -> anyhow::Result<Option<Vec<u8>>> {
    match callback {
        Callback::Tool {
            namespace,
            name,
            arguments_json,
        } => {
            call(
                &mut client,
                call::Request::InvokeTool(InvokeTool {
                    namespace,
                    name,
                    arguments_json,
                }),
            )
            .await
        }
        Callback::Notify(text) => call(&mut client, call::Request::Notify(Notify { text })).await,
        Callback::Output(output) => {
            client
                .output(OutputRequest {
                    output: Some(output),
                })
                .await?;
            Ok(None)
        }
        Callback::Yield => {
            client.yield_output(YieldOutputRequest {}).await?;
            Ok(None)
        }
        Callback::Load(key) => Ok(client
            .load(LoadRequest { key })
            .await?
            .into_inner()
            .value_json),
        Callback::Store { key, value_json } => {
            client.store(StoreRequest { key, value_json }).await?;
            Ok(None)
        }
    }
}

async fn call(client: &mut Client, request: call::Request) -> anyhow::Result<Option<Vec<u8>>> {
    let reply = client
        .call_tool(CallToolRequest {
            call: Some(Call {
                request: Some(request),
            }),
        })
        .await?
        .into_inner();
    match reply.result.and_then(|result| result.result) {
        Some(call_result::Result::ToolResultJson(json)) => Ok(Some(json)),
        Some(call_result::Result::Committed(_)) => Ok(None),
        Some(call_result::Result::Error(error) | call_result::Result::OutcomeUnknown(error)) => {
            anyhow::bail!("{error}")
        }
        None => anyhow::bail!("worker received no call result"),
    }
}

/// The task can finish only after all observable callbacks have drained.
pub async fn finish(
    mut client: Client,
    outcome: Result<(), String>,
    limit_reason: LimitReason,
) -> anyhow::Result<()> {
    let outcome = match outcome {
        Ok(()) => Outcome::Succeeded(Committed {}),
        Err(message) if !message.is_empty() => Outcome::Error(message),
        Err(_) => Outcome::Error("JavaScript execution failed".to_owned()),
    };
    client
        .complete(CompleteRequest {
            outcome: Some(outcome),
            limit_reason: limit_reason.into(),
        })
        .await?;
    Ok(())
}

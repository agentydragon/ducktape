//! The simulator makes one provider completion per player move.

use super::state::{GameResult, GameState, LogEntry, Player};
use super::tool_error::ToolCallError;
use chrono::Utc;
use rig::DynModel;
use rig::completion::{CompletionRequest, ToolDefinition};
use rig::message::{AssistantContent, Message, ToolChoice, ToolName};
use rig::operation::Completion;
use serde::Deserialize;
use serde_json::json;
use std::sync::Arc;
use tokio::sync::Mutex;

enum SimAction {
    Answer(String),
    CorrectAnswer,
    InvalidInput(String),
}

#[derive(Deserialize)]
struct AnswerArgs {
    response: String,
}

#[derive(Deserialize)]
struct InvalidInputArgs {
    reason: String,
}

pub(super) struct Simulator {
    pub(super) state: Mutex<GameState>,
    model: DynModel<Completion>,
    preamble: String,
    tools: [Arc<ToolDefinition>; 3],
}

impl Simulator {
    pub(super) fn new(model: DynModel<Completion>, preamble: &str, turn_limit: u32) -> Self {
        let tool = |name: &str, description: &str, parameters| {
            Arc::new(ToolDefinition::new(
                ToolName::new(name).expect("static simulator tool name"),
                description,
                parameters,
            ))
        };
        let tools = [
            tool(
                "answer",
                "Answer the player's yes/no question with yes, no, or sort_of.",
                json!({
                    "type": "object",
                    "properties": {
                        "response": {
                            "type": "string",
                            "enum": ["yes", "no", "sort_of"],
                            "description": "Your answer to the question"
                        }
                    },
                    "required": ["response"]
                }),
            ),
            tool(
                "correct_answer",
                "The player correctly guessed the secret.",
                json!({ "type": "object", "properties": {} }),
            ),
            tool(
                "invalid_input",
                "The player's input is not a valid yes/no question or guess. Does NOT consume a turn.",
                json!({
                    "type": "object",
                    "properties": {
                        "reason": {
                            "type": "string",
                            "description": "Brief explanation of why the input is invalid"
                        }
                    },
                    "required": ["reason"]
                }),
            ),
        ];
        Self {
            state: Mutex::new(GameState::new(turn_limit)),
            model,
            preamble: preamble.to_owned(),
            tools,
        }
    }

    async fn single_turn(
        &self,
        prompt: &str,
        history: Vec<Message>,
    ) -> anyhow::Result<Option<SimAction>> {
        let request = CompletionRequest::new(prompt)
            .preamble(&self.preamble)
            .messages(history)
            .tools(self.tools.iter().cloned())
            .tool_choice(ToolChoice::Required);
        let response = self.model.call(request).await?;
        if let Some(error) = response.error {
            anyhow::bail!("{error}");
        }

        let Some(call) = response
            .choice
            .into_iter()
            .find_map(|content| match content {
                AssistantContent::ToolCall(call) => Some(call),
                _ => None,
            })
        else {
            return Ok(None);
        };
        let args = serde_json::Value::Object(call.function.arguments);
        let action = match call.function.name.as_str() {
            "answer" => {
                let parsed: AnswerArgs = serde_json::from_value(args)
                    .map_err(|error| anyhow::anyhow!("Failed to parse answer args: {error}"))?;
                Some(SimAction::Answer(parsed.response))
            }
            "correct_answer" => Some(SimAction::CorrectAnswer),
            "invalid_input" => {
                let parsed: InvalidInputArgs = serde_json::from_value(args).map_err(|error| {
                    anyhow::anyhow!("Failed to parse invalid_input args: {error}")
                })?;
                Some(SimAction::InvalidInput(parsed.reason))
            }
            other => {
                log::warn!("Simulator called unknown tool: {other}");
                None
            }
        };
        Ok(action)
    }

    pub(super) async fn play(&self, player_message: &str) -> Result<String, ToolCallError> {
        // Rig can submit several moves together. Each must see the previous reply and remaining turns.
        let mut gs = self.state.lock().await;
        if gs.game_over {
            return Err(ToolCallError("game is already over".into()));
        }
        log::info!("Guesser: {player_message}");
        gs.log_entries.push(LogEntry {
            timestamp: Utc::now(),
            player: Player::Guesser,
            content: player_message.to_owned(),
        });
        let action = self
            .single_turn(player_message, gs.sim_history.clone())
            .await
            .map_err(|e| ToolCallError(format!("simulator error: {e}")))?;
        gs.sim_history.push(Message::user(player_message));

        match action {
            Some(SimAction::CorrectAnswer) => {
                gs.turns += 1;
                gs.game_over = true;
                gs.result = GameResult::Correct { turns: gs.turns };
                gs.sim_history.push(Message::assistant("correct_answer"));
                gs.log_entries.push(LogEntry {
                    timestamp: Utc::now(),
                    player: Player::Simulator,
                    content: "correct_answer".into(),
                });
                log::info!("Simulator: correct_answer on turn {}", gs.turns);
                Ok("Correct! You guessed it!".to_string())
            }
            Some(SimAction::Answer(ref response)) => {
                gs.turns += 1;
                if gs.turns >= gs.turn_limit {
                    gs.game_over = true;
                }
                gs.sim_history.push(Message::assistant(response));
                gs.log_entries.push(LogEntry {
                    timestamp: Utc::now(),
                    player: Player::Simulator,
                    content: response.clone(),
                });
                log::info!("Simulator: {response} (turn {})", gs.turns);
                Ok(response.clone())
            }
            Some(SimAction::InvalidInput(ref reason)) => {
                gs.invalid_input_count += 1;
                let msg = format!("Invalid input: {reason}");
                gs.sim_history.push(Message::assistant(&msg));
                gs.log_entries.push(LogEntry {
                    timestamp: Utc::now(),
                    player: Player::Simulator,
                    content: msg.clone(),
                });
                log::info!("Simulator: invalid_input ({reason}), turn not consumed");
                Ok(msg)
            }
            None => {
                gs.game_over = true;
                gs.log_entries.push(LogEntry {
                    timestamp: Utc::now(),
                    player: Player::Simulator,
                    content: "(no tool action)".into(),
                });
                log::warn!("Simulator produced no tool action");
                Err(ToolCallError("simulator produced no tool action".into()))
            }
        }
    }
}

#[cfg(test)]
mod provider_tests {
    use super::*;
    use axum::{Json, Router, routing::post};
    use rig::providers::{anthropic::AnthropicConfig, openai::OpenAIConfig};
    use serde_json::Value;
    use std::sync::atomic::{AtomicUsize, Ordering};

    async fn run_probe(
        path: &'static str,
        reply: Value,
        model: impl FnOnce(String) -> DynModel<Completion>,
    ) {
        let calls = Arc::new(AtomicUsize::new(0));
        let mock_calls = calls.clone();
        let listener = tokio::net::TcpListener::bind(("127.0.0.1", 0))
            .await
            .unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let router = Router::new().route(
            path,
            post(move |Json(body): Json<Value>| async move {
                assert!(body["tools"].is_array());
                assert!(!body["tools"].as_array().unwrap().is_empty());
                mock_calls.fetch_add(1, Ordering::Relaxed);
                Json(reply)
            }),
        );
        let server = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });

        let sim = Simulator::new(model(url), "Answer using exactly one available tool.", 1);
        let (first, extra) = tokio::time::timeout(std::time::Duration::from_secs(10), async {
            tokio::join!(biased; sim.play("Can it fly?"), sim.play("Is it a bird?"))
        })
        .await
        .unwrap();
        server.abort();
        assert_eq!(first.unwrap(), "yes");
        assert_eq!(extra.unwrap_err().0, "game is already over");
        assert_eq!(calls.load(Ordering::Relaxed), 1);
        let state = sim.state.lock().await;
        assert_eq!(state.log_entries.len(), 2);
        assert_eq!(state.log_entries[0].content, "Can it fly?");
        assert_eq!(state.log_entries[1].content, "yes");
        assert_eq!(state.turns, 1);
        assert_eq!(state.sim_history.len(), 2);
    }

    #[tokio::test]
    async fn openai_responses_preserves_tool_arguments() {
        let reply = json!({
            "id": "resp_rig_test", "object": "response", "created_at": 0,
            "status": "completed", "model": "gpt-5.4",
            "output": [{
                "type": "function_call", "id": "fc_rig_test", "call_id": "call_rig_test",
                "name": "answer", "arguments": "{\"response\":\"yes\"}", "status": "completed",
            }],
            "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
        });
        run_probe("/v1/responses", reply, |url| {
            OpenAIConfig::new("unused-test-key")
                .with_base_url(format!("{url}/v1"))
                .client()
                .responses("gpt-5.4")
                .erase()
        })
        .await;
    }

    #[tokio::test]
    async fn anthropic_messages_preserves_tool_arguments() {
        let reply = json!({
            "id": "msg_rig_test", "type": "message", "model": "claude-sonnet-4-6", "role": "assistant",
            "stop_reason": "tool_use", "stop_sequence": null,
            "usage": {"input_tokens": 1, "output_tokens": 1},
            "content": [{"type": "tool_use", "id": "toolu_rig_test", "name": "answer",
                        "input": {"response": "yes"}}],
        });
        run_probe("/v1/messages", reply, |url| {
            AnthropicConfig::new("unused-test-key")
                .with_base_url(url)
                .client()
                .completion("claude-sonnet-4-6")
                .erase()
        })
        .await;
    }
}

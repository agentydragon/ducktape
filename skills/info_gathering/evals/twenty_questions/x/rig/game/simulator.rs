//! Simulator side of the game: the simulator tools and single-turn invocation.

use super::state::{GameResult, LogEntry, Player, SharedGameState};
use super::tool_error::ToolCallError;
use chrono::Utc;
use rig::completion::Prompt;
use rig::message::{AssistantContent, Message};
use rig::tool::Tool;
use serde::Deserialize;
use serde_json::json;
use std::sync::{Arc, Mutex};

#[derive(Clone, Debug)]
pub(crate) enum SimAction {
    Answer(String),
    CorrectAnswer,
    InvalidInput(String),
}

pub(crate) type SharedAction = Arc<Mutex<Option<SimAction>>>;

// -- simulator answer tool --

#[derive(Deserialize)]
pub(crate) struct AnswerArgs {
    response: String,
}

pub(crate) struct SimAnswerTool {
    pub(crate) action: SharedAction,
}

impl Tool for SimAnswerTool {
    const NAME: &'static str = "answer";
    type Error = ToolCallError;
    type Args = AnswerArgs;
    type Output = String;

    fn description(&self) -> String {
        "Answer the player's yes/no question with yes, no, or sort_of.".to_string()
    }

    fn parameters(&self) -> serde_json::Value {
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
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        let resp = args.response.clone();
        let mut guard = self
            .action
            .lock()
            .map_err(|e| ToolCallError(e.to_string()))?;
        *guard = Some(SimAction::Answer(args.response));
        Ok(resp)
    }
}

// -- simulator correct_answer tool --

#[derive(Deserialize)]
pub(crate) struct CorrectAnswerArgs {}

pub(crate) struct SimCorrectAnswerTool {
    pub(crate) action: SharedAction,
}

impl Tool for SimCorrectAnswerTool {
    const NAME: &'static str = "correct_answer";
    type Error = ToolCallError;
    type Args = CorrectAnswerArgs;
    type Output = String;

    fn description(&self) -> String {
        "The player correctly guessed the secret.".to_string()
    }

    fn parameters(&self) -> serde_json::Value {
        json!({
            "type": "object",
            "properties": {}
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        _args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        let mut guard = self
            .action
            .lock()
            .map_err(|e| ToolCallError(e.to_string()))?;
        *guard = Some(SimAction::CorrectAnswer);
        Ok("correct".to_string())
    }
}

// -- simulator invalid_input tool --

#[derive(Deserialize)]
pub(crate) struct InvalidInputArgs {
    reason: String,
}

pub(crate) struct SimInvalidInputTool {
    pub(crate) action: SharedAction,
}

impl Tool for SimInvalidInputTool {
    const NAME: &'static str = "invalid_input";
    type Error = ToolCallError;
    type Args = InvalidInputArgs;
    type Output = String;

    fn description(&self) -> String {
        "The player's input is not a valid yes/no question or guess. Does NOT consume a turn."
            .to_string()
    }

    fn parameters(&self) -> serde_json::Value {
        json!({
            "type": "object",
            "properties": {
                "reason": {
                    "type": "string",
                    "description": "Brief explanation of why the input is invalid"
                }
            },
            "required": ["reason"]
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        let reason = args.reason.clone();
        let mut guard = self
            .action
            .lock()
            .map_err(|e| ToolCallError(e.to_string()))?;
        *guard = Some(SimAction::InvalidInput(args.reason));
        Ok(reason)
    }
}

/// Issue a single completion request to the simulator agent and extract the
/// tool call from the response.
pub(crate) async fn sim_single_turn(
    sim: &rig::agent::Agent,
    prompt: &str,
    history: Vec<Message>,
    sim_action: &SharedAction,
) -> anyhow::Result<()> {
    {
        let mut guard = sim_action.lock().unwrap();
        *guard = None;
    }

    let response = sim
        .prompt(prompt)
        .history(history)
        .extended_details()
        .await
        .map_err(|e| anyhow::anyhow!("Simulator completion error: {e}"))?;

    for content in response.content.iter() {
        match content {
            AssistantContent::ToolCall(tc) => {
                let name = &tc.function.name;
                let args = &tc.function.arguments;
                match name.as_str() {
                    "answer" => {
                        let parsed: AnswerArgs = serde_json::from_value(args.clone())
                            .map_err(|e| anyhow::anyhow!("Failed to parse answer args: {e}"))?;
                        let mut guard = sim_action.lock().unwrap();
                        *guard = Some(SimAction::Answer(parsed.response));
                    }
                    "correct_answer" => {
                        let mut guard = sim_action.lock().unwrap();
                        *guard = Some(SimAction::CorrectAnswer);
                    }
                    "invalid_input" => {
                        let parsed: InvalidInputArgs = serde_json::from_value(args.clone())
                            .map_err(|e| {
                                anyhow::anyhow!("Failed to parse invalid_input args: {e}")
                            })?;
                        let mut guard = sim_action.lock().unwrap();
                        *guard = Some(SimAction::InvalidInput(parsed.reason));
                    }
                    other => {
                        log::warn!("Simulator called unknown tool: {other}");
                    }
                }
                break;
            }
            _ => continue,
        }
    }

    Ok(())
}

/// Type-erased simulator invocation so the closure doesn't need M as a parameter.
pub(crate) async fn invoke_simulator_erased(
    sim: &rig::agent::Agent,
    game_state: &SharedGameState,
    sim_action: &SharedAction,
    player_message: &str,
) -> Result<String, ToolCallError> {
    let sim_history = {
        let gs = game_state
            .lock()
            .map_err(|e| ToolCallError(e.to_string()))?;
        gs.sim_history.clone()
    };

    sim_single_turn(sim, player_message, sim_history, sim_action)
        .await
        .map_err(|e| ToolCallError(format!("simulator error: {e}")))?;

    let action = {
        let guard = sim_action
            .lock()
            .map_err(|e| ToolCallError(e.to_string()))?;
        guard.clone()
    };

    let mut gs = game_state
        .lock()
        .map_err(|e| ToolCallError(e.to_string()))?;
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

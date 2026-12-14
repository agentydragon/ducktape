//! Guesser tools: `ask_yes_no_question`, `guess_answer` and the scratch-container `exec`.

use super::simulator::Simulator;
use super::tool_error::ToolCallError;
use crate::docker_exec::ScratchContainer;
use rig::tool::Tool;
use serde::Deserialize;
use serde_json::json;
use std::sync::Arc;

// -- ask_yes_no_question tool --

#[derive(Deserialize)]
pub(crate) struct AskYesNoQuestionArgs {
    question: String,
}

pub(super) struct AskYesNoQuestionTool(pub(super) Arc<Simulator>);

impl Tool for AskYesNoQuestionTool {
    const NAME: &'static str = "ask_yes_no_question";
    type Error = ToolCallError;
    type Args = AskYesNoQuestionArgs;
    type Output = String;

    fn description(&self) -> String {
        "Ask a yes/no question to narrow down the answer. Uses one turn.".to_string()
    }

    fn parameters(&self) -> serde_json::Value {
        json!({
            "type": "object",
            "properties": {
                "question": {
                    "type": "string",
                    "description": "A yes/no question about the secret"
                }
            },
            "required": ["question"]
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        self.0.play(&args.question).await
    }
}

// -- guess_answer tool --

#[derive(Deserialize)]
pub(crate) struct GuessAnswerArgs {
    answer: String,
}

pub(super) struct GuessAnswerTool(pub(super) Arc<Simulator>);

impl Tool for GuessAnswerTool {
    const NAME: &'static str = "guess_answer";
    type Error = ToolCallError;
    type Args = GuessAnswerArgs;
    type Output = String;

    fn description(&self) -> String {
        "Make a guess at the answer. Uses one turn.".to_string()
    }

    fn parameters(&self) -> serde_json::Value {
        json!({
            "type": "object",
            "properties": {
                "answer": {
                    "type": "string",
                    "description": "Your guess for the secret"
                }
            },
            "required": ["answer"]
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        self.0.play(&format!("My answer is: {}", args.answer)).await
    }
}

#[derive(Deserialize)]
pub(crate) struct ExecArgs {
    cmd: Vec<String>,
    #[serde(default)]
    cwd: Option<String>,
    #[serde(default = "default_timeout_ms")]
    timeout_ms: u64,
}

fn default_timeout_ms() -> u64 {
    30_000
}

pub(crate) struct ExecTool {
    pub(crate) scratch: Arc<ScratchContainer>,
}

impl Tool for ExecTool {
    const NAME: &'static str = "exec";
    type Error = ToolCallError;
    type Args = ExecArgs;
    type Output = String;

    fn description(&self) -> String {
        "Execute a command in a scratch container. Use this to run code, \
            test hypotheses, or compute things during the game. Does NOT use a turn."
            .to_string()
    }

    fn parameters(&self) -> serde_json::Value {
        json!({
            "type": "object",
            "properties": {
                "cmd": {
                    "type": "array",
                    "items": { "type": "string" },
                    "description": "Command and arguments to execute"
                },
                "cwd": {
                    "type": "string",
                    "description": "Working directory (optional)"
                },
                "timeout_ms": {
                    "type": "integer",
                    "description": "Timeout in milliseconds (default 30000)"
                }
            },
            "required": ["cmd"]
        })
    }

    async fn call(
        &self,
        _context: &mut rig::tool::ToolContext,
        args: Self::Args,
    ) -> Result<Self::Output, Self::Error> {
        let cmd_str = args
            .cmd
            .iter()
            .map(|a| shell_escape(a))
            .collect::<Vec<_>>()
            .join(" ");

        let full_cmd = match args.cwd {
            Some(ref dir) => format!("cd {} && {}", shell_escape(dir), cmd_str),
            None => cmd_str,
        };

        let timeout_secs = (args.timeout_ms as f64 / 1000.0).ceil() as u64;
        let timed_cmd = format!("timeout {timeout_secs} sh -c {}", shell_escape(&full_cmd));

        log::debug!("ExecTool: {timed_cmd}");

        let result = self
            .scratch
            .exec(&timed_cmd)
            .await
            .map_err(|e| ToolCallError(format!("exec failed: {e}")))?;

        Ok(format!(
            "exit_code: {}\n{}",
            result.exit_code, result.output
        ))
    }
}

/// Minimal shell escaping: wraps in single quotes, escaping existing single quotes.
fn shell_escape(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\\''"))
}

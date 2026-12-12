//! Transcript, run summary and per-game simulator state.

use chrono::Utc;
use rig::message::Message;
use serde::{Deserialize, Serialize};

#[derive(Clone, Copy, Serialize, Deserialize)]
pub enum Player {
    #[serde(rename = "guesser")]
    Guesser,
    #[serde(rename = "simulator")]
    Simulator,
}

#[derive(Serialize, Deserialize)]
pub struct LogEntry {
    pub timestamp: chrono::DateTime<Utc>,
    pub player: Player,
    pub content: String,
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(tag = "kind")]
pub enum GameResult {
    #[serde(rename = "correct")]
    Correct { turns: u32 },
    #[serde(rename = "timeout")]
    Timeout { limit: u32 },
}

#[derive(Serialize, Deserialize)]
pub struct RunSummary {
    pub eval_name: String,
    pub framework: String,
    pub model: String,
    pub api: String,
    pub turns: u32,
    pub invalid_input_count: u32,
    pub result: GameResult,
}

pub(crate) struct GameState {
    pub(crate) turns: u32,
    pub(crate) turn_limit: u32,
    pub(crate) invalid_input_count: u32,
    pub(crate) game_over: bool,
    pub(crate) result: GameResult,
    pub(crate) sim_history: Vec<Message>,
    pub(crate) log_entries: Vec<LogEntry>,
}

impl GameState {
    pub(super) fn log(&mut self, player: Player, content: &str) {
        self.log_entries.push(LogEntry {
            timestamp: Utc::now(),
            player,
            content: content.to_owned(),
        });
    }

    pub(super) fn record_reply(&mut self, content: &str) {
        self.sim_history.push(Message::assistant(content));
        self.log(Player::Simulator, content);
    }

    pub(crate) fn new(turn_limit: u32) -> Self {
        Self {
            turns: 0,
            turn_limit,
            invalid_input_count: 0,
            game_over: false,
            result: GameResult::Timeout { limit: turn_limit },
            sim_history: Vec::new(),
            log_entries: Vec::new(),
        }
    }
}

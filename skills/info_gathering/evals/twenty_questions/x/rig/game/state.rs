//! Logging and summary types, and the mutable state shared between guesser tools and the game loop.

use rig::message::Message;
use serde::{Deserialize, Serialize};
use std::sync::{Arc, Mutex};

#[derive(Clone, Copy, Serialize, Deserialize)]
pub enum Player {
    #[serde(rename = "guesser")]
    Guesser,
    #[serde(rename = "simulator")]
    Simulator,
}

#[derive(Serialize, Deserialize)]
pub struct LogEntry {
    pub timestamp: chrono::DateTime<chrono::Utc>,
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

// ---------------------------------------------------------------------------
// Shared game state
// ---------------------------------------------------------------------------

/// Mutable game state shared between guesser tools and the game loop.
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

pub(crate) type SharedGameState = Arc<Mutex<GameState>>;

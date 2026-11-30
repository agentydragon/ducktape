//! Core game loop for Twenty Questions using Rig.
//!
//! The guesser agent has `tool_choice=Required` and three tools:
//! `ask_yes_no_question`, `guess_answer`, and `exec` (scratch computation).
//!
//! The game tools (`ask_yes_no_question`, `guess_answer`) internally invoke the
//! simulator (a single LLM call with `answer`/`correct_answer`/`invalid_input`
//! tools) and return the result string to the guesser.
//!
//! The guesser also has access to a scratch container exec tool, backed by
//! a Docker container created before the game starts and cleaned up after.

mod guesser_tools;
mod prompts;
mod simulator;
mod state;
mod tool_error;
pub mod variant;

use crate::docker_exec::ScratchContainer;
use chrono::Utc;
use guesser_tools::{AskYesNoQuestionTool, ExecTool, GuessAnswerTool, SimCallback};
use prompts::{load_first_user_message, load_scratch_system_note, load_sim_prompt};
use rig::client::{AgentClientExt, CompletionClient, ProviderClient};
use rig::completion::Chat;
use rig::message::ToolChoice;
use runfiles::Runfiles;
use simulator::{
    SharedAction, SimAnswerTool, SimCorrectAnswerTool, SimInvalidInputTool, invoke_simulator_erased,
};
use state::{GameState, RunSummary, SharedGameState};
use std::fs;
use std::io::Write;
use std::path::Path;
use std::sync::{Arc, Mutex};
use variant::Variant;

const SCRATCH_IMAGE: &str = "ubuntu:24.04";

// ---------------------------------------------------------------------------
// Game config
// ---------------------------------------------------------------------------

struct GameConfig<'a> {
    eval_name: &'a str,
    model_name: &'a str,
    api: &'a str,
    first_message: &'a str,
    turn_limit: u32,
    calls_path: &'a Path,
    summary_path: &'a Path,
}

// ---------------------------------------------------------------------------
// Game loop
// ---------------------------------------------------------------------------

/// Run the 20 Questions game.
///
/// Creates a scratch container for the guesser's exec tool, builds both
/// agents, runs the game loop, and cleans up the container afterwards.
pub async fn run_game(
    model_name: &str,
    api: &str,
    variant: &Variant,
    output_dir: &Path,
) -> anyhow::Result<RunSummary> {
    let eval_name = format!("20q_rig_{}", variant.name);

    fs::create_dir_all(output_dir)?;
    let ts = Utc::now().format("%Y%m%d_%H%M%S");
    let calls_path = output_dir.join(format!("{eval_name}_{ts}_calls.jsonl"));
    let summary_path = output_dir.join(format!("{eval_name}_{ts}_summary.json"));

    let r = Runfiles::create().map_err(|e| anyhow::anyhow!("Failed to create runfiles: {e:?}"))?;

    let scratch_note = load_scratch_system_note(&r);
    let guesser_system = format!(
        "You are playing 20 Questions as the guesser. Ask strategic yes/no \
         questions to narrow down the answer. When confident, use the \
         guess_answer tool.\n\n{scratch_note}"
    );

    let sim_system = load_sim_prompt(&r, variant.turn_limit, variant.secret);

    let first_message = load_first_user_message(&r, variant.domain_description, variant.turn_limit);

    // Create the scratch container for the guesser's exec tool.
    log::info!("Creating scratch container ({SCRATCH_IMAGE})...");
    let scratch = Arc::new(ScratchContainer::create(SCRATCH_IMAGE).await?);
    log::info!("Scratch container ready: {}", scratch.container_id());

    let config = GameConfig {
        eval_name: &eval_name,
        model_name,
        api,
        first_message: &first_message,
        turn_limit: variant.turn_limit,
        calls_path: &calls_path,
        summary_path: &summary_path,
    };

    let result = match api {
        "openai" => {
            let client = rig::providers::openai::Client::from_env()?;
            run_with_client(
                &client,
                model_name,
                &guesser_system,
                &sim_system,
                &scratch,
                &config,
            )
            .await
        }
        "anthropic" => {
            let client = rig::providers::anthropic::Client::from_env()?;
            run_with_client(
                &client,
                model_name,
                &guesser_system,
                &sim_system,
                &scratch,
                &config,
            )
            .await
        }
        _ => anyhow::bail!("Unknown API provider: {api}. Use 'openai' or 'anthropic'."),
    };

    // Clean up the scratch container regardless of game outcome.
    log::info!("Cleaning up scratch container...");
    if let Err(e) = scratch.force_cleanup().await {
        log::warn!("Failed to clean up scratch container: {e}");
    }

    result
}

/// Build guesser and simulator agents from any provider client, then run the game loop.
async fn run_with_client<C: CompletionClient>(
    client: &C,
    model_name: &str,
    guesser_system: &str,
    sim_system: &str,
    scratch: &Arc<ScratchContainer>,
    config: &GameConfig<'_>,
) -> anyhow::Result<RunSummary>
where
    C::CompletionModel: 'static,
{
    // Shared state for capturing simulator tool calls.
    let sim_action: SharedAction = Arc::new(Mutex::new(None));

    // Shared game state for turn tracking.
    let game_state: SharedGameState = Arc::new(Mutex::new(GameState::new(config.turn_limit)));

    // Build the simulator agent (used internally by game tools).
    let sim = client
        .agent(model_name)
        .preamble(sim_system)
        .tool(SimAnswerTool {
            action: sim_action.clone(),
        })
        .tool(SimCorrectAnswerTool {
            action: sim_action.clone(),
        })
        .tool(SimInvalidInputTool {
            action: sim_action.clone(),
        })
        .tool_choice(ToolChoice::Required)
        .build();

    // Create the simulator callback that the guesser tools will invoke.
    // We wrap the simulator in an Arc so the closure can capture it.
    let sim = Arc::new(sim);
    let invoke_sim: SimCallback = {
        let sim = sim.clone();
        let game_state = game_state.clone();
        let sim_action = sim_action.clone();
        Arc::new(move |player_message: &str| {
            let sim = sim.clone();
            let game_state = game_state.clone();
            let sim_action = sim_action.clone();
            let msg = player_message.to_string();
            Box::pin(
                async move { invoke_simulator_erased(&sim, &game_state, &sim_action, &msg).await },
            )
        })
    };

    // Build the guesser agent with game tools and exec tool.
    // tool_choice=Required forces the guesser to always use a tool.
    let guesser = client
        .agent(model_name)
        .preamble(guesser_system)
        .default_max_turns(100)
        .tool(AskYesNoQuestionTool {
            game_state: game_state.clone(),
            invoke_sim: invoke_sim.clone(),
        })
        .tool(GuessAnswerTool {
            game_state: game_state.clone(),
            invoke_sim: invoke_sim.clone(),
        })
        .tool(ExecTool {
            scratch: scratch.clone(),
        })
        .tool_choice(ToolChoice::Required)
        .build();

    run_game_loop(&guesser, &game_state, config).await
}

/// Provider-agnostic game loop.
///
/// The guesser uses `Chat` with `tool_choice=Required`. Rig's agent loop
/// auto-executes tools (ask_yes_no_question, guess_answer, exec). The game
/// tools internally invoke the simulator and update shared game state.
async fn run_game_loop(
    guesser: &(impl Chat + Sync),
    game_state: &SharedGameState,
    config: &GameConfig<'_>,
) -> anyhow::Result<RunSummary> {
    // Send the first message to the guesser. The guesser's Chat loop will
    // auto-execute tool calls until it produces a text response or hits
    // max_turns. Each game tool call internally runs a simulator turn.
    let mut chat_history = Vec::new();
    let _guesser_response = guesser
        .chat(config.first_message, &mut chat_history)
        .await
        .map_err(|e| anyhow::anyhow!("Guesser error: {e}"))?;

    // Extract final state.
    let gs = game_state.lock().unwrap();

    // Write call log.
    let mut calls_file = fs::File::create(config.calls_path)?;
    for entry in &gs.log_entries {
        writeln!(calls_file, "{}", serde_json::to_string(entry)?)?;
    }

    let summary = RunSummary {
        eval_name: config.eval_name.to_string(),
        framework: "rig".into(),
        model: config.model_name.into(),
        api: config.api.into(),
        turns: gs.turns,
        invalid_input_count: gs.invalid_input_count,
        result: gs.result.clone(),
    };

    fs::write(config.summary_path, serde_json::to_string_pretty(&summary)?)?;
    log::info!(
        "Saved results to {}",
        config
            .summary_path
            .parent()
            .map(|p| p.display().to_string())
            .unwrap_or_else(|| ".".to_string())
    );

    Ok(summary)
}

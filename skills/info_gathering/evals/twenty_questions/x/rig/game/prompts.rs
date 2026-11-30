//! Prompt templates loaded from shared text files via Bazel runfiles.

use runfiles::{Runfiles, rlocation};
use std::fs;

const PROMPTS_DIR: &str = "_main/skills/info_gathering/evals/twenty_questions";

fn load_runfile(r: &Runfiles, rlocation_path: &str) -> String {
    let path = rlocation!(r, rlocation_path)
        .unwrap_or_else(|| panic!("Could not resolve runfile: {rlocation_path}"));
    fs::read_to_string(&path)
        .unwrap_or_else(|e| panic!("Could not read {}: {e}", path.display()))
        .trim()
        .to_string()
}

pub(crate) fn load_sim_prompt(r: &Runfiles, turn_limit: u32, secret: &str) -> String {
    let template = load_runfile(r, &format!("{PROMPTS_DIR}/sim.txt"));
    template
        .replace("{turn_limit}", &turn_limit.to_string())
        .replace("{secret}", secret)
}

pub(crate) fn load_first_user_message(
    r: &Runfiles,
    domain_description: &str,
    turn_limit: u32,
) -> String {
    let template = load_runfile(r, &format!("{PROMPTS_DIR}/first_user_message.txt"));
    template
        .replace("{domain_description}", domain_description)
        .replace("{turn_limit}", &turn_limit.to_string())
}

pub(crate) fn load_scratch_system_note(r: &Runfiles) -> String {
    load_runfile(r, &format!("{PROMPTS_DIR}/scratch_system_note.txt"))
}

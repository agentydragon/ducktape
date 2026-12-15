//! Project an alternate apply spec against shared saved analysis.

use analysis_thread::run_analysis_command;
use clap::{CommandFactory, FromArgMatches, Parser};
use transform_command::ProjectApplyArgs;
use transform_inputs::validate_transform_arg_matches;

#[derive(Parser)]
struct Args {
    #[command(flatten)]
    project: ProjectApplyArgs,
}

fn main() -> std::process::ExitCode {
    run_analysis_command(|| {
        let matches = Args::command().get_matches();
        validate_transform_arg_matches(&matches)?;
        Args::from_arg_matches(&matches)?.project.run()
    })
}

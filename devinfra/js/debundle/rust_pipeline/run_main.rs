use analysis_identity::ANALYSIS_ENGINE_SHA256;
use analysis_thread::run_analysis;

fn main() -> std::process::ExitCode {
    run_analysis(|| run_command::run_from_process(ANALYSIS_ENGINE_SHA256))
}

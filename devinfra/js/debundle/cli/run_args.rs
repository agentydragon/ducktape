//! Arguments used by the transform executable and by graph consumers parsing replay recipes.

use std::path::PathBuf;

use anyhow::Result;
use clap::{ArgMatches, Args as ClapArgs, CommandFactory, FromArgMatches, Parser};
use invocation::InvocationArgs;
use lowering::FullReportKind;
use transform_command::TransformArgs;

#[derive(Debug, Parser)]
#[command(
    name = "debundle-run",
    version,
    about = "Run the debundle transform pipeline from a flat or tree-shaped spec.",
    long_about = "Run the debundle transform pipeline from a flat or tree-shaped spec. The pipeline checks realizability before writing the transformed program. Rejection evidence is written to reports/tree/<chunk>/ for debundle gate list and debundle gate describe."
)]
pub struct DebundleRunArgs {
    #[command(flatten)]
    pub invocation: InvocationArgs,
    #[command(flatten)]
    pub run: RunArgs,
}

impl DebundleRunArgs {
    pub fn parse_matches(matches: &ArgMatches) -> Result<Self> {
        transform_inputs::validate_transform_arg_matches(matches)?;
        Ok(Self::from_arg_matches(matches)?)
    }
}

/// Inputs, output mode and report selection for the transform pipeline.
#[derive(Debug, ClapArgs)]
pub struct RunArgs {
    #[command(flatten)]
    pub transform: TransformArgs,
    /// Write OpenTelemetry metrics as JSONL to this file.
    #[arg(long, value_name = "PATH")]
    pub metrics_file: Option<PathBuf>,
    /// JSON {"modules":[{"chunk":"app","module":"features/view"}]}:
    /// retain only these modules after resolving the complete spec and its
    /// contracts. An empty list retains no named modules. Requires
    /// inline_in_entry, per_atomic_group, or coarse_atomic_groups for every
    /// materialized chunk.
    /// Omitted members keep their source names in entry or generated residual
    /// modules; normal gates and emission still run.
    #[arg(long, value_name = "JSON")]
    pub ownership_subset: Option<PathBuf>,
    /// Take the cross-module summaries and per-chunk facts from this analysis
    /// artifact (`debundle analyze`) instead of recomputing them. The run
    /// refuses an artifact computed by another engine, from other sources,
    /// or for another analysis projection, naming what differs.
    #[arg(long)]
    pub analysis: Option<PathBuf>,
    /// Internal Bazel action input, authoritative in place of authored YAML.
    /// Context flags identify report locations; they do not validate freshness.
    #[arg(long, hide = true, requires = "analysis", conflicts_with = "graphs")]
    pub apply_projection: Option<PathBuf>,
    /// Current root of paths stored by `spec project-apply`.
    #[arg(long, hide = true, requires = "apply_projection")]
    pub projection_root: Option<PathBuf>,
    /// Serialize complete dependency/program graphs for graph-backed queries.
    #[arg(long)]
    pub graphs: bool,
    /// Write reports under this output root, with no JS/assets. Uses the same
    /// canonical validators and requires a precomputed analysis artifact.
    #[arg(
        long,
        requires = "analysis",
        conflicts_with = "dry_run",
        value_name = "OUT_ROOT"
    )]
    pub reports_only: Option<PathBuf>,
    /// Stream all effect-conflict pairs and cells as per-chunk JSONL beside
    /// reports. An accepted dry-run suppresses reports and refuses this request.
    #[arg(long)]
    pub effect_conflicts_jsonl: bool,
    /// Export JSONL only for these materialized chunks (repeatable). Analysis
    /// and bounded reports still cover the full configured input.
    #[arg(long = "effect-conflicts-chunk", requires = "effect_conflicts_jsonl", value_parser = artifact::paths::normalize_module_path)]
    pub effect_conflicts_chunks: Vec<String>,
    /// Emit diagnostic evidence independently of full graphs (repeatable):
    /// translation_validation, export_reentry, or residual_atomic_groups.
    #[arg(long = "full-report", value_name = "KIND")]
    pub full_reports: Vec<FullReportKind>,
    /// Select only these full-report sinks; all summaries and checks stay exact.
    #[arg(long = "full-report-chunk", requires = "full_reports", value_parser = artifact::paths::normalize_module_path)]
    pub full_report_chunks: Vec<String>,
}

impl RunArgs {
    /// Parse canonical run flags without using the saved executable name.
    pub fn parse_replay(args: &[String]) -> Result<Self> {
        let argv = std::iter::once("debundle-run").chain(args.iter().map(String::as_str));
        let matches = DebundleRunArgs::command().try_get_matches_from(argv)?;
        Ok(DebundleRunArgs::parse_matches(&matches)?.run)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn replay_parses_package_root_and_metrics_options() {
        let argv = [
            "--spec",
            "spec.yaml",
            "--packages-root",
            "/tmp/packages",
            "--metrics-file",
            "run.jsonl",
        ]
        .map(str::to_owned);
        let run = RunArgs::parse_replay(&argv).expect("parse run flags");
        assert_eq!(run.metrics_file, Some("run.jsonl".into()));
        let cli = run.transform.context.resolve().expect("resolve cli");
        assert_eq!(cli.packages_root, Some("/tmp/packages".into()));
    }
}

//! Execution of the standalone debundle transform pipeline.

use std::io::{self, Write};
use std::path::Path;
use std::process::ExitCode;

use anyhow::Result;
use clap::CommandFactory;
use pipeline::{
    GATE_REJECTED_EXIT_CODE, GateRejected, RunArtifacts, RunOutput, TransformRunOptions,
    run_transform_with_projection,
};
use run_args::{DebundleRunArgs, RunArgs};

pub fn run_from_process(analysis_engine_sha256: &'static str) -> ExitCode {
    let raw_argv = std::env::args_os().collect::<Vec<_>>();
    let command = DebundleRunArgs::command();
    let matches = command.clone().get_matches_from(raw_argv.clone());
    let args = DebundleRunArgs::parse_matches(&matches).unwrap_or_else(|error| {
        command
            .clone()
            .error(clap::error::ErrorKind::ArgumentConflict, error.to_string())
            .exit()
    });
    let stdout = io::stdout();
    let mut stdout = stdout.lock();
    let mut stderr = io::stderr();
    let result = (|| {
        if args
            .invocation
            .report(&command, &matches, &raw_argv, &mut stdout)?
        {
            return Ok(());
        }
        run(args.run, analysis_engine_sha256, &mut stderr, &mut stdout)
    })();
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) if command_output::report_output_broken_pipe(&error) => ExitCode::SUCCESS,
        Err(error) => {
            let code = if error.downcast_ref::<GateRejected>().is_some() {
                GATE_REJECTED_EXIT_CODE
            } else {
                1
            };
            command_output::report_cli_error(&mut stderr, &error, code)
        }
    }
}

fn run(
    args: RunArgs,
    analysis_engine_sha256: &'static str,
    stderr: &mut (dyn Write + Send),
    output: &mut dyn Write,
) -> Result<()> {
    let RunArgs {
        transform: mut args,
        metrics_file,
        ownership_subset,
        analysis,
        apply_projection,
        projection_root,
        graphs,
        reports_only,
        effect_conflicts_jsonl,
        effect_conflicts_chunks,
        full_reports,
        full_report_chunks,
    } = args;
    if let Some(root) = &reports_only {
        if let Some(out_root) = &args.context.source.tree.out_root {
            anyhow::ensure!(
                graph_provenance::absolute(root)? == graph_provenance::absolute(out_root)?,
                "--reports-only and --out-root must name the same output root"
            );
        }
        args.context.source.tree.out_root = Some(root.clone());
    }
    let artifacts = reports_only.map_or(RunArtifacts::Program, |out_root| {
        RunArtifacts::ReportsOnly { out_root }
    });
    let run_output = args.run_output()?;
    let keep_going = !args.fail_fast;
    let cli = args.context.resolve()?;
    let (ownership_subset, ownership_subset_input) = if let Some(path) = &ownership_subset {
        let (subset, bytes) = ownership_subset::OwnershipSubset::read_with_bytes(path)?;
        (
            Some(subset),
            Some(pipeline::OwnershipSubsetInput {
                path: path.clone(),
                bytes,
            }),
        )
    } else {
        (None, None)
    };
    command_diagnostics::run_with_metrics(stderr, metrics_file.as_deref(), |diagnostics| {
        run_transform_with_projection(
            &cli,
            TransformRunOptions {
                ownership_subset,
                ownership_subset_input,
                output: run_output,
                artifacts,
                graph_reports: if graphs {
                    lowering::GraphReportSelection::Full
                } else {
                    lowering::GraphReportSelection::None
                },
                keep_going,
                report_dir_override: None,
                list_template_identifiers: false,
                elimination: selector_resolve::Elimination::Allowed,
                effect_conflicts_jsonl,
                effect_conflicts_chunks: effect_conflicts_chunks.into_iter().collect(),
                full_reports: full_reports.into_iter().collect(),
                full_report_chunks: full_report_chunks.into_iter().collect(),
            },
            analysis
                .as_deref()
                .map(|path| pipeline::AnalysisArtifactInput {
                    path,
                    analysis_engine_sha256,
                }),
            apply_projection.as_deref(),
            projection_root.as_deref().unwrap_or_else(|| Path::new(".")),
            diagnostics,
        )
    })?;
    if run_output == RunOutput::DryRun {
        command_output::write_line(
            output,
            format_args!("dry-run: transform pipeline checks passed; no outputs written"),
        )?;
    }
    Ok(())
}

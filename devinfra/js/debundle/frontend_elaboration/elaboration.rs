//! Resolve spec selectors and source-bound assumptions before graph planning.
//!
//! This target deliberately has no dependency on lowering. It returns the
//! exact joint selector result that both analysis projection and materializing
//! callers consume.

use analysis::facts::statement_facts::StructuralChunkSourceFacts;
use analysis_projection::{self, AnalysisProjection, AnalysisSpec, ChunkGraphInputs};
use analysis_vocabulary::execution_evidence::SourceLocator;
use analysis_vocabulary::inputs::{AnalysisAssumptions, SourceDeclaration};
use anyhow::{Result, ensure};
use artifact::{
    ChunkBundle, chunk_runtime_entry, ensure_commuting_statements_materialize, export_policies,
    normalized_chunk_ids, prune_artifact_to_chunk_ids,
};
use binding_contracts::collect_binding_contracts;
use graph_provenance::GraphProvenance;
use js_chunk::JsFile;
use selector_ownership::chunk_ast::ChunkAstAnalysis;
use selector_ownership::{
    FrontendChunkInput, MemberClaimProjection, PreparedChunk, solve_selectors,
};
use source_identity::ChunkId;
use source_sites::resolve_analysis_source_sites;
use spec::{
    ChunkExportPurity, ChunkRenames, DependencyGraphOptions, HostBehavior, IntrinsicsNeverWritten,
    LogicalModule, UnassignedMode,
};
use spec_resolution::{LogicalRequest, ResolvedChunk};
use std::collections::{BTreeMap, BTreeSet};

mod binding_contracts;
pub(crate) mod source_sites;

pub struct FrontendChunk<'a> {
    pub chunk_id: String,
    pub chunk_id_interned: ChunkId,
    pub runtime_file: &'a JsFile,
    pub runtime_ast: &'a js_ast::ParsedJsModule,
    pub ast_analysis: ChunkAstAnalysis,
    pub requests: Vec<LogicalRequest>,
    pub explicit_requests: Vec<LogicalRequest>,
    pub structural_analysis: StructuralChunkSourceFacts<'a>,
    pub resolution: selector_resolve::Resolution,
    pub placement_anchors: Option<selector_resolve::PlacementAnchors>,
    pub resolved_members: Vec<Vec<usize>>,
    pub member_claims: MemberClaimProjection,
    pub declared_assumptions: AnalysisAssumptions,
    pub source_only_initializer_bindings: BTreeSet<String>,
    pub external_initializer_contracts: BTreeMap<String, spec::InitializerExternalEffects>,
}

#[derive(Debug, Clone)]
pub struct ResolvedMemberSite {
    pub provider_chunk: String,
    pub module: String,
    pub name: String,
    pub declaration: Option<SourceDeclaration>,
}

impl FrontendChunk<'_> {
    pub fn resolved_member_sites(&self) -> Vec<ResolvedMemberSite> {
        let mut sites = Vec::new();
        for (request_index, request) in self.explicit_requests.iter().enumerate() {
            for (member_index, member) in request.members.iter().enumerate() {
                let binding = self
                    .member_claims
                    .claimed_members
                    .get(&(request_index, member_index))
                    .cloned();
                let declaration = binding.and_then(|binding| {
                    let id = js_ast::top_level_id(&binding, self.runtime_ast.top_level_mark);
                    if !self.member_claims.owned_bindings.contains(&binding) {
                        return None;
                    }
                    let statements = self.ast_analysis.declaration_by_name.get(&id)?;
                    if statements.len() != 1 {
                        return None;
                    }
                    Some(SourceDeclaration {
                        binding,
                        body_index: statements[0].0,
                    })
                });
                sites.push(ResolvedMemberSite {
                    provider_chunk: self.chunk_id.clone(),
                    module: request.target_path.clone(),
                    name: member.export_name.clone(),
                    declaration,
                });
            }
        }
        sites
    }
}

pub struct FrontendElaboration<'a> {
    pub chunks: Vec<FrontendChunk<'a>>,
    pub projection: AnalysisProjection<'a>,
    pub graph_inputs: BTreeMap<String, ChunkGraphInputs>,
    pub resolved_member_sites: BTreeMap<(String, String), Vec<ResolvedMemberSite>>,
}

pub struct FrontendSpecInputs<'a> {
    pub logical_modules: &'a BTreeMap<String, BTreeMap<String, LogicalModule>>,
    /// Freeze full-base selector identities only for placement-view consumers.
    pub placement_chunks: BTreeSet<String>,
    pub chunk_renames: &'a BTreeMap<String, ChunkRenames>,
    pub unassigned_mode: &'a BTreeMap<String, UnassignedMode>,
    pub chunk_analysis_options: &'a BTreeMap<String, DependencyGraphOptions>,
    pub graph_provenance: Option<&'a GraphProvenance>,
    pub chunk_export_purity: &'a BTreeMap<String, ChunkExportPurity>,
    pub host_behavior: &'a HostBehavior,
    pub intrinsics_never_written: Option<&'a IntrinsicsNeverWritten>,
    pub fail_fast: bool,
    pub elimination: selector_resolve::Elimination,
    pub diagnostics: &'a analysis::diagnostics::Diagnostics<'a>,
}

/// Build the canonical project-analysis artifact directly from source-level
/// inputs. This path performs selector resolution and premise collection but
/// never constructs output plans or enters lowering.
pub fn project_analysis(
    mut artifact: ChunkBundle,
    spec: &spec::TransformSpec,
    base: &AnalysisSpec,
    graph_provenance: Option<&GraphProvenance>,
    diagnostics: &analysis::diagnostics::Diagnostics,
) -> Result<AnalysisSpec> {
    if !spec.materialize_logical_modules.target_dir.is_empty() {
        paths::normalize_module_path(&spec.materialize_logical_modules.target_dir)?;
    }
    let chunk_ids = normalized_chunk_ids(spec.materialize_chunk_ids())?;
    ensure!(
        !chunk_ids.is_empty(),
        "project_analysis requires at least one chunk_id"
    );
    let selected: BTreeSet<&str> = chunk_ids.iter().map(String::as_str).collect();
    ensure_commuting_statements_materialize(&spec.chunk_analysis_options, &selected)?;
    let chunk_export_purity =
        export_policies::resolve_source_export_policies(&artifact, &spec.chunk_export_purity)?;
    if spec.materialize_logical_modules.prune_other_chunks {
        prune_artifact_to_chunk_ids(&mut artifact, &chunk_ids);
    }
    let frontend = elaborate(
        &artifact,
        &chunk_ids,
        spec.materialize_logical_modules.file.as_deref(),
        FrontendSpecInputs {
            logical_modules: &spec.logical_modules,
            placement_chunks: BTreeSet::new(),
            chunk_renames: &spec.chunk_renames,
            unassigned_mode: &spec.unassigned_mode,
            chunk_analysis_options: &spec.chunk_analysis_options,
            graph_provenance,
            chunk_export_purity: chunk_export_purity.as_ref(),
            host_behavior: &spec.host_behavior,
            intrinsics_never_written: spec.program_premises.intrinsics_never_written.as_ref(),
            fail_fast: true,
            elimination: selector_resolve::Elimination::Allowed,
            diagnostics,
        },
    )?;
    complete_analysis_spec(base, &frontend.projection)
}

/// `chunk_id`'s runtime entry in a prepared bundle; `file` overrides the entry.
fn frontend_input<'a>(
    artifact: &'a ChunkBundle,
    chunk_id: &'a str,
    file: Option<&str>,
) -> Result<FrontendChunkInput<'a>> {
    let (chunk_id_interned, runtime_file, runtime_ast) =
        chunk_runtime_entry(artifact, chunk_id, file)?;
    Ok(FrontendChunkInput {
        chunk_id,
        chunk_id_interned,
        runtime_file,
        runtime_ast,
    })
}

/// `file` overrides each chunk's runtime entry in `prepared_artifact`.
pub fn elaborate<'a>(
    prepared_artifact: &'a ChunkBundle,
    chunk_ids: &'a [String],
    file: Option<&str>,
    spec: FrontendSpecInputs<'a>,
) -> Result<FrontendElaboration<'a>> {
    ensure!(
        !chunk_ids.is_empty(),
        "frontend elaboration requires at least one chunk"
    );
    let inputs = chunk_ids
        .iter()
        .map(|chunk_id| frontend_input(prepared_artifact, chunk_id, file))
        .collect::<Result<Vec<_>>>()?;
    let solved = solve_selectors(
        inputs,
        spec.logical_modules,
        spec.unassigned_mode,
        &spec.placement_chunks,
        spec.fail_fast,
        spec.elimination,
    )?;
    let chunks = solved
        .into_iter()
        .map(|(chunk, resolved)| {
            finish_frontend_chunk(
                chunk,
                resolved,
                spec.chunk_renames,
                spec.fail_fast,
                spec.diagnostics,
            )
        })
        .collect::<Result<Vec<_>>>()?;

    let declared_assumptions = chunks
        .iter()
        .map(|chunk| (chunk.chunk_id.clone(), chunk.declared_assumptions.clone()))
        .collect();
    let mut resolved_member_sites = BTreeMap::new();
    for chunk in &chunks {
        for site in chunk.resolved_member_sites() {
            resolved_member_sites
                .entry((site.module.clone(), site.name.clone()))
                .or_insert_with(Vec::new)
                .push(site);
        }
    }
    let projected_options = analysis_projection::project_chunk_options(spec.chunk_analysis_options);
    let graph_inputs = projected_options
        .iter()
        .map(|(chunk, options)| (chunk.clone(), options.graph.clone()))
        .collect();
    let (source_sites, native_operation_inputs) = resolve_analysis_source_sites(
        prepared_artifact,
        &chunks,
        &projected_options,
        &resolved_member_sites,
        spec.graph_provenance,
    )?;
    let projection = AnalysisProjection::new(
        &projected_options,
        spec.chunk_export_purity,
        spec.host_behavior,
        spec.intrinsics_never_written,
        declared_assumptions,
        source_sites,
        native_operation_inputs,
    )?;
    Ok(FrontendElaboration {
        chunks,
        projection,
        graph_inputs,
        resolved_member_sites,
    })
}

pub fn complete_analysis_spec(
    base: &AnalysisSpec,
    projection: &AnalysisProjection<'_>,
) -> Result<AnalysisSpec> {
    base.clone().with_premises(
        projection.declared_assumptions.clone(),
        projection.source_sites.clone().into_owned(),
        projection.native_operation_inputs.clone(),
    )
}

fn finish_frontend_chunk<'a>(
    prepared: PreparedChunk<'a>,
    resolved: ResolvedChunk,
    chunk_renames: &BTreeMap<String, ChunkRenames>,
    fail_fast: bool,
    diagnostics: &analysis::diagnostics::Diagnostics,
) -> Result<FrontendChunk<'a>> {
    let ResolvedChunk {
        resolution,
        resolved_members,
        census: _,
        placement_anchors,
    } = resolved;
    let line_index = prepared.runtime_ast.line_index();
    let structural_analysis = analysis::facts::analyze::collect_chunk_source_facts(
        &prepared.runtime_ast.module,
        Some(SourceLocator {
            source_path: &prepared.runtime_file.metadata.source_path,
            lines: &line_index,
        }),
    );
    let mut warnings = Vec::new();
    let member_claims = prepared.claims(&resolution, &resolved_members, fail_fast, &mut warnings);
    diagnostics.record_selector_warnings(warnings);
    let member_claims = member_claims?;
    diagnostics.metrics().frontend_chunk();
    let (declared_assumptions, source_only_initializer_bindings, external_initializer_contracts) =
        collect_binding_contracts(
            &prepared.explicit_requests,
            &member_claims,
            chunk_renames.get(&prepared.chunk_id),
            &prepared.runtime_ast.module,
            fail_fast,
            diagnostics.metrics(),
        )?;
    Ok(FrontendChunk {
        chunk_id: prepared.chunk_id,
        chunk_id_interned: prepared.chunk_id_interned,
        runtime_file: prepared.runtime_file,
        runtime_ast: prepared.runtime_ast,
        ast_analysis: prepared.ast_analysis,
        requests: prepared.requests,
        explicit_requests: prepared.explicit_requests,
        structural_analysis,
        resolution,
        placement_anchors,
        resolved_members,
        member_claims,
        declared_assumptions,
        source_only_initializer_bindings,
        external_initializer_contracts,
    })
}

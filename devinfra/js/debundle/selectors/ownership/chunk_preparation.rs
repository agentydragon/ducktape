//! Per-chunk preparation: selector solving and eligible members.

use super::member_claims::{MemberClaimInput, project_member_claims};
use super::{FrontendChunkInput, MemberClaimProjection};
use crate::chunk_ast::{ChunkAstAnalysis, analyze_chunk_ast, binding_declaration};
use crate::source_ast::RuntimeImportKind;
use anyhow::{Context, Result, bail};
use js_chunk::JsFile;
use rayon::prelude::*;
use selector_outcome::{Entity, EntityRef, Outcome, SelectorOutcome};
use selector_resolve::Chunk as SelectorChunk;
use selector_resolve::MemberSelector;
use source_identity::ChunkId;
use spec::member_selectors::MemberSelectorSpec;
use spec::{LogicalModule, UnassignedMode};
use spec_resolution::{
    LogicalRequest, ProjectedChunk, ResolvedChunk, logical_requests_for_chunk, project_chunk,
};
use std::collections::{BTreeMap, BTreeSet};
use swc_common::GLOBALS;
use swc_ecma_ast::ModuleItem;

pub struct PreparedChunk<'a> {
    pub chunk_id: String,
    pub chunk_id_interned: ChunkId,
    pub runtime_file: &'a JsFile,
    pub runtime_ast: &'a js_ast::ParsedJsModule,
    pub ast_analysis: ChunkAstAnalysis,
    pub requests: Vec<LogicalRequest>,
    pub explicit_requests: Vec<LogicalRequest>,
    pub projected: Option<ProjectedChunk<'a>>,
}

pub fn solve_selectors<'a>(
    inputs: Vec<FrontendChunkInput<'a>>,
    logical_modules: &BTreeMap<String, BTreeMap<String, LogicalModule>>,
    unassigned_mode: &BTreeMap<String, UnassignedMode>,
    placement_chunks: &BTreeSet<String>,
    fail_fast: bool,
    elimination: selector_resolve::Elimination,
) -> Result<Vec<(PreparedChunk<'a>, ResolvedChunk)>> {
    let mut prepared = GLOBALS
        .with(|globals| {
            inputs
                .into_par_iter()
                .map(|input| {
                    GLOBALS.set(globals, || {
                        prepare_chunk(
                            input,
                            logical_modules,
                            unassigned_mode,
                            placement_chunks,
                            fail_fast,
                        )
                    })
                })
                .collect::<Vec<_>>()
        })
        .into_iter()
        .collect::<Result<Vec<_>>>()?;
    let projected = prepared
        .iter_mut()
        .map(|chunk| {
            chunk
                .projected
                .take()
                .expect("prepared projection is present")
        })
        .collect();
    let resolutions = spec_resolution::solve_projected_chunks(projected, elimination)?;
    Ok(prepared.into_iter().zip(resolutions).collect())
}

fn prepare_chunk<'a>(
    input: FrontendChunkInput<'a>,
    logical_modules: &BTreeMap<String, BTreeMap<String, LogicalModule>>,
    unassigned_mode: &BTreeMap<String, UnassignedMode>,
    placement_chunks: &BTreeSet<String>,
    fail_fast: bool,
) -> Result<PreparedChunk<'a>> {
    let FrontendChunkInput {
        chunk_id,
        chunk_id_interned,
        runtime_file,
        runtime_ast,
    } = input;
    let chunk_unassigned_mode = chunk_unassigned_mode(unassigned_mode, chunk_id)?;
    let ast_analysis = analyze_chunk_ast(&runtime_ast.module);
    let requests = logical_requests_for_chunk(
        logical_modules.get(chunk_id),
        &chunk_unassigned_mode,
        chunk_id,
    )?;
    let explicit_requests = requests
        .iter()
        .filter(|request| !request.residual)
        .cloned()
        .collect::<Vec<_>>();
    for request in &explicit_requests {
        spec_resolution::reject_duplicate_member_bindings(
            selector_outcome::ClaimOperation::LogicalModule,
            &request.id,
            &request.members,
        )?;
        for member in &request.members {
            if member.selector.is_import_specifier() {
                validate_named_import_member(member, &ast_analysis)?;
            }
        }
    }
    let selectors = SelectorChunk::new(chunk_id, &runtime_ast.module);
    let resolved_members = eligible_member_indices(
        chunk_id,
        &explicit_requests,
        &ast_analysis,
        runtime_ast.top_level_mark,
        &runtime_ast.module.body,
        fail_fast,
    )?;
    let projected = project_chunk(
        selectors,
        &explicit_requests,
        resolved_members,
        placement_chunks.contains(chunk_id),
    )?;
    Ok(PreparedChunk {
        chunk_id: chunk_id.to_string(),
        chunk_id_interned,
        runtime_file,
        runtime_ast,
        ast_analysis,
        requests,
        explicit_requests,
        projected: Some(projected),
    })
}

pub fn eligible_member_indices(
    chunk_id: &str,
    requests: &[LogicalRequest],
    ast: &ChunkAstAnalysis,
    top_level_mark: swc_common::Mark,
    body: &[ModuleItem],
    fail_fast: bool,
) -> Result<Vec<Vec<usize>>> {
    let mut existing_binding_claims = BTreeMap::<String, (usize, usize)>::new();
    let mut eligible_by_request = Vec::with_capacity(requests.len());
    for (request_index, request) in requests.iter().enumerate() {
        let mut eligible = Vec::new();
        for (member_index, member) in request.members.iter().enumerate() {
            if !member.binding.is_empty()
                && let Some(&(owner_request_index, owner_member_index)) =
                    existing_binding_claims.get(&member.binding)
            {
                if fail_fast {
                    let declaration = binding_declaration(
                        body,
                        &ast.declaration_by_name,
                        &js_ast::top_level_id(&member.binding, top_level_mark),
                    )?;
                    let owner_request = &requests[owner_request_index];
                    let owner_member = &owner_request.members[owner_member_index];
                    let duplicate = selector_resolve::member_outcome(
                        chunk_id,
                        &request.target_path,
                        &member.export_name,
                        &member.selector,
                        Outcome::DuplicateClaim {
                            binding: member.binding.clone(),
                            declaration,
                            claimed_by: EntityRef {
                                logical_module: owner_request.target_path.clone(),
                                entity: Some(Entity::Export(owner_member.export_name.clone())),
                            },
                        },
                    );
                    bail!(selector_outcome::SelectorFailure::Single(Box::new(
                        duplicate
                    )));
                }
                continue;
            }
            if member.resolves_after_chunk_analysis() {
                let binding_id = js_ast::top_level_id(&member.binding, top_level_mark);
                if matches!(
                    member.selector,
                    MemberSelector::Authored(MemberSelectorSpec::Binding(_))
                ) && !ast.declaration_by_name.contains_key(&binding_id)
                {
                    continue;
                }
                if !member.binding.is_empty() {
                    existing_binding_claims
                        .insert(member.binding.clone(), (request_index, member_index));
                }
                eligible.push(member_index);
            } else if !member.binding.is_empty() {
                existing_binding_claims
                    .insert(member.binding.clone(), (request_index, member_index));
            }
        }
        eligible_by_request.push(eligible);
    }
    Ok(eligible_by_request)
}

fn validate_named_import_member(
    member: &spec_resolution::MemberRequest,
    ast: &ChunkAstAnalysis,
) -> Result<()> {
    let Some(info) = ast.runtime_import_facts.lookup_by_sym(&member.binding) else {
        bail!(
            "no import specifier found for `{}` in source chunk",
            member.binding
        );
    };
    if !matches!(info.kind, RuntimeImportKind::Named { .. }) {
        bail!(
            "no named import specifier found for `{}` in source chunk",
            member.binding
        );
    }
    Ok(())
}

impl PreparedChunk<'_> {
    pub fn claims(
        &self,
        resolution: &selector_resolve::Resolution,
        resolved_members: &[Vec<usize>],
        fail_fast: bool,
        warnings: &mut Vec<SelectorOutcome>,
    ) -> Result<MemberClaimProjection> {
        project_member_claims(MemberClaimInput {
            chunk_id: &self.chunk_id,
            requests: &self.explicit_requests,
            resolution,
            resolved_members,
            ast: &self.ast_analysis,
            top_level_mark: self.runtime_ast.top_level_mark,
            body: &self.runtime_ast.module.body,
            fail_fast,
            warnings,
        })
    }
}

/// The spec validator requires an `unassigned_mode` entry for every chunk this
/// run materializes, so a miss here is a validator bug rather than a
/// recoverable spec error. Both front ends look the entry up the same way.
pub fn chunk_unassigned_mode(
    unassigned_mode: &BTreeMap<String, UnassignedMode>,
    chunk_id: &str,
) -> Result<UnassignedMode> {
    unassigned_mode.get(chunk_id).cloned().with_context(|| {
        format!("materialize_logical_modules missing unassigned_mode for chunk: {chunk_id}")
    })
}

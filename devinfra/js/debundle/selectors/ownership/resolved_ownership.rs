//! Read exact source units from the canonical solve without planning a split.

use super::FrontendChunkInput;
use super::chunk_preparation::solve_selectors;
use anyhow::{Context, Result, ensure};
use selector_outcome::SelectorOutcome;
use source_identity::SourceUnitOrdinal;
use source_unit_census::collect_source_unit_references;
use spec::{ModulePath, PlacementSpec};
use std::collections::{BTreeMap, BTreeSet};
use swc_ecma_ast::{ModuleDecl, ModuleItem};

pub enum ClaimSelector {
    Member { binding: String, readable: String },
    Anonymous(usize),
    Residual,
}

pub struct OwnershipClaim {
    pub ordinal: SourceUnitOrdinal,
    pub module: ModulePath,
    pub selector: ClaimSelector,
}

/// What one source unit declares and which of the chunk's top-level bindings
/// it names (`source_unit_census`), by binding spelling.
pub struct UnitReferences {
    pub declared: BTreeSet<String>,
    pub referenced: BTreeSet<String>,
}

pub struct CanonicalOwnership {
    pub unit_count: usize,
    pub executable: Vec<bool>,
    pub claims: Vec<OwnershipClaim>,
    /// For requested chunks, one entry per source unit in ordinal order.
    pub references: Option<Vec<UnitReferences>>,
}

/// Solve before selecting any owners: other modules and chunks are anchors.
/// Every chunk's selector outcomes go to `outcomes` before any claim is
/// projected, so a failing claim still leaves them there.
pub fn resolve_ownership(
    inputs: Vec<FrontendChunkInput<'_>>,
    spec: &PlacementSpec,
    reference_chunks: &BTreeSet<&str>,
    outcomes: &mut Vec<SelectorOutcome>,
) -> Result<BTreeMap<String, CanonicalOwnership>> {
    let solved = solve_selectors(
        inputs,
        &spec.logical_modules,
        &spec.unassigned_mode,
        &BTreeSet::new(),
        true,
    )?;
    outcomes.extend(solved.iter().flat_map(|(_, resolved)| {
        resolved
            .resolution
            .outcomes
            .iter()
            .map(|entity| entity.outcome.clone())
    }));
    let mut result = BTreeMap::new();
    for (chunk, resolved) in solved {
        let claims = chunk.claims(&resolved.resolution, &resolved.resolved_members, true)?;
        let facts = &resolved.census;
        let locations = &chunk.ast_analysis.source_unit_syntax_locations;
        ensure!(
            locations.len() == facts.len(),
            "inconsistent source-unit census in {}",
            chunk.chunk_id
        );
        let mut bindings = BTreeMap::<String, BTreeSet<SourceUnitOrdinal>>::new();
        let mut statements = BTreeMap::<_, Vec<_>>::new();
        let mut executable = Vec::with_capacity(facts.len());
        for (i, (unit, location)) in facts.iter().zip(locations).enumerate() {
            ensure!(
                unit.ordinal.0 == i && unit.ordinal == location.ordinal,
                "inconsistent source-unit ordinal"
            );
            statements
                .entry(location.statement)
                .or_default()
                .push(unit.ordinal);
            for binding in &unit.declared {
                bindings
                    .entry(binding.0.to_string())
                    .or_default()
                    .insert(unit.ordinal);
            }
            let item = &chunk.runtime_ast.module.body[location.statement.0];
            executable.push(matches!(
                item,
                ModuleItem::Stmt(_)
                    | ModuleItem::ModuleDecl(
                        ModuleDecl::ExportDecl(_)
                            | ModuleDecl::ExportDefaultDecl(_)
                            | ModuleDecl::ExportDefaultExpr(_)
                    )
            ));
            if let ModuleItem::ModuleDecl(ModuleDecl::Import(import)) = item {
                for specifier in &import.specifiers {
                    bindings
                        .entry(specifier.local().sym.to_string())
                        .or_default()
                        .insert(unit.ordinal);
                }
            }
        }
        let mut owners = BTreeMap::new();
        let mut canonical = CanonicalOwnership {
            unit_count: facts.len(),
            executable,
            claims: Vec::new(),
            references: None,
        };
        let mut module_paths = BTreeSet::new();
        for (r, request) in chunk.explicit_requests.iter().enumerate() {
            let module = ModulePath::parse(&request.target_path, "")?;
            ensure!(
                module_paths.insert(module.clone()),
                "{}: duplicate canonical module path {module}",
                chunk.chunk_id
            );
            let mut record = |ordinal: SourceUnitOrdinal, selector: ClaimSelector| -> Result<()> {
                // Distinct bindings can name the very same destructuring declarator.
                // A unit still has just one owner, even before filtering.
                let named = matches!(selector, ClaimSelector::Member { .. });
                if let Some((previous, previous_named)) =
                    owners.insert(ordinal, (module.clone(), named))
                {
                    ensure!(
                        previous == module && named && previous_named,
                        "{}: inconsistent claims on unit {} by {} and {}",
                        chunk.chunk_id,
                        ordinal.0,
                        previous,
                        module
                    );
                }
                canonical.claims.push(OwnershipClaim {
                    ordinal,
                    module: module.clone(),
                    selector,
                });
                Ok(())
            };
            for (m, member) in request.members.iter().enumerate() {
                let binding = claims.claimed_members.get(&(r, m)).with_context(|| {
                    format!("{}: unresolved member {}", request.id, member.export_name)
                })?;
                let units = bindings
                    .get(binding)
                    .with_context(|| format!("{}: no source unit for {binding}", request.id))?;
                ensure!(
                    units.len() == 1,
                    "{}: binding {binding} has {} source units",
                    request.id,
                    units.len()
                );
                record(
                    *units.first().unwrap(),
                    ClaimSelector::Member {
                        binding: binding.clone(),
                        readable: member.export_name.clone(),
                    },
                )?;
            }
            for i in 0..request.anonymous_statements.len() {
                let statement = claims
                    .claimed_anonymous_statements
                    .get(&(r, i))
                    .with_context(|| {
                        format!("{}: unresolved anonymous statement {i}", request.id)
                    })?;
                let units = statements
                    .get(statement)
                    .context("anonymous claim has no source unit")?;
                ensure!(
                    units.len() == 1,
                    "{}: anonymous selector {i} spans multiple source units",
                    request.id
                );
                record(units[0], ClaimSelector::Anonymous(i))?;
            }
        }
        if reference_chunks.contains(chunk.chunk_id.as_str()) {
            let references = collect_source_unit_references(&chunk.runtime_ast.module.body, facts);
            canonical.references = Some(
                facts
                    .iter()
                    .zip(references)
                    .map(|(unit, referenced)| UnitReferences {
                        declared: unit.declared.iter().map(|id| id.0.to_string()).collect(),
                        referenced: referenced.into_iter().map(|id| id.0.to_string()).collect(),
                    })
                    .collect(),
            );
        }
        result.insert(chunk.chunk_id, canonical);
    }
    Ok(result)
}

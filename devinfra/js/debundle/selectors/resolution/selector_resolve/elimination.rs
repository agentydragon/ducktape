//! [`Elimination::Forbidden`]: every entity must be unique on its own
//! candidates. Semantics: <docs/selector_resolution.md> § Strict resolution.

use std::collections::{BTreeMap, BTreeSet};

use anyhow::{Context, Result};
use js_ast::statement_for_source_unit_ordinal;
use selector_ir::{ClaimOutcome, ResolvedClaim, SelectorTargetId, SolverClaim, SolverResult};
use selector_outcome::{ConflictSourceUnit, Outcome, OwnershipConflict};
use source_identity::{SourceUnitId, SourceUnitOrdinal};
use swc_ecma_ast::Module;

use crate::projection::{Place, Projection};
use crate::record::target_entity_ref;

/// Whether an entity may resolve because other entities took its other
/// candidates.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Elimination {
    /// The solve keeps the targets of a chunk on distinct source units, so
    /// another entity's claim can decide between an entity's candidates
    /// (`resolved_by: elimination` or `referenced_by`, a warning).
    Allowed,
    /// The solve never uses one entity's claim to narrow another's
    /// candidates. An entity resolves only when its own rows, narrowed by
    /// the entities its own template names, leave one place; otherwise it is
    /// `ambiguous` with those places. Two entities that resolve to one source
    /// unit are `unsatisfiable`, with that unit as the witness.
    Forbidden,
}

impl Projection {
    /// `result` of a solve without `all_different`, with every resolved
    /// target that is not unique on its own candidates made ambiguous and
    /// every `exclusive` target sharing a resolved source unit with another
    /// made unsatisfiable, plus the outcomes of those collisions.
    pub(crate) fn forbid_elimination(
        &self,
        module: &Module,
        result: &SolverResult,
        exclusive: &[Vec<SelectorTargetId>],
    ) -> Result<(SolverResult, BTreeMap<SelectorTargetId, Outcome>)> {
        let mut claims = result
            .claims
            .iter()
            .map(|claim| (claim.target, claim.outcome.clone()))
            .collect::<BTreeMap<_, _>>();
        self.demote_unless_own(&mut claims);
        let collisions = self.collisions(module, &claims, exclusive)?;
        for target in collisions.keys() {
            claims.insert(*target, ClaimOutcome::Unsatisfiable);
        }
        let result = SolverResult {
            claims: claims
                .into_iter()
                .map(|(target, outcome)| SolverClaim { target, outcome })
                .collect(),
        };
        Ok((result, collisions))
    }

    /// Makes ambiguous each resolved `source_match` or anonymous-statement
    /// target whose rows agreeing with its references' resolved bindings
    /// still hold several places for it: something other than its own
    /// template picked one (a referrer's template, a relational selector
    /// anchored on it). Repeats to a fixpoint, since a reference to a target
    /// made ambiguous no longer narrows its referrer's rows.
    fn demote_unless_own(&self, claims: &mut BTreeMap<SelectorTargetId, ClaimOutcome>) {
        loop {
            let mut demoted = Vec::new();
            for entity in &self.projected {
                let agreeing = entity
                    .rows
                    .iter()
                    .enumerate()
                    .filter(|(at, _)| {
                        entity.references.iter().all(|reference| {
                            match reference.target.and_then(|target| claims.get(&target)) {
                                Some(ClaimOutcome::Unique { claim }) => claim
                                    .binding
                                    .as_ref()
                                    .is_none_or(|binding| reference.values[*at] == *binding),
                                _ => true,
                            }
                        })
                    })
                    .map(|(_, row)| row)
                    .collect::<Vec<_>>();
                for (position, target) in entity.targets.iter().enumerate() {
                    if !matches!(claims.get(target), Some(ClaimOutcome::Unique { .. })) {
                        continue;
                    }
                    let places = agreeing
                        .iter()
                        .map(|row| &row[position])
                        .collect::<BTreeSet<_>>();
                    if places.len() > 1 {
                        demoted.push((*target, places.into_iter().map(claim).collect()));
                    }
                }
            }
            if demoted.is_empty() {
                return;
            }
            for (target, candidates) in demoted {
                claims.insert(
                    target,
                    ClaimOutcome::Ambiguous {
                        candidates,
                        candidates_truncated: false,
                    },
                );
            }
        }
    }

    /// The outcome of every resolved target of an `exclusive` class that
    /// shares its source unit with another, and of the rest of its
    /// `source_matches[]` group.
    fn collisions(
        &self,
        module: &Module,
        claims: &BTreeMap<SelectorTargetId, ClaimOutcome>,
        exclusive: &[Vec<SelectorTargetId>],
    ) -> Result<BTreeMap<SelectorTargetId, Outcome>> {
        let mut outcomes = BTreeMap::new();
        for class in exclusive {
            let mut by_source_unit = BTreeMap::<SourceUnitId, Vec<(SelectorTargetId, _)>>::new();
            for target in class {
                if let Some(ClaimOutcome::Unique { claim }) = claims.get(target) {
                    by_source_unit
                        .entry(claim.source_unit)
                        .or_default()
                        .push((*target, claim.binding.clone()));
                }
            }
            for (source_unit, claimants) in by_source_unit {
                if claimants.len() < 2 {
                    continue;
                }
                let targets = claimants
                    .iter()
                    .map(|(target, _)| *target)
                    .collect::<BTreeSet<_>>();
                let witness = OwnershipConflict {
                    selectors: targets
                        .iter()
                        .map(|target| target_entity_ref(&self.program.targets[target.0]))
                        .collect(),
                    source_units: vec![ConflictSourceUnit {
                        source_unit: source_unit.0,
                        body_index: statement_for_source_unit_ordinal(
                            &module.body,
                            SourceUnitOrdinal(source_unit.0),
                        )
                        .context("colliding source unit has no source statement")?
                        .0,
                        bindings: claimants
                            .into_iter()
                            .filter_map(|(_, binding)| binding)
                            .collect::<BTreeSet<_>>()
                            .into_iter()
                            .collect(),
                    }],
                };
                let outcome = Outcome::Unsatisfiable {
                    group: witness.selectors[0].clone(),
                    witness: Some(witness),
                };
                // `all_different` names one representative per group; the
                // group's other bindings collide with it.
                let blocked = self
                    .projected
                    .iter()
                    .filter(|entity| entity.targets.iter().any(|t| targets.contains(t)))
                    .flat_map(|entity| entity.targets.iter().copied())
                    .chain(targets.iter().copied());
                for target in blocked {
                    outcomes.insert(target, outcome.clone());
                }
            }
        }
        Ok(outcomes)
    }
}

fn claim(place: &Place) -> ResolvedClaim {
    ResolvedClaim {
        source_unit: place.source_unit,
        statement_ordinal: SourceUnitOrdinal(place.source_unit.0),
        binding: place.binding.clone(),
    }
}

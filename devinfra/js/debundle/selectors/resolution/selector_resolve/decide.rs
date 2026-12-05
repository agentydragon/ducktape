//! Deciding every target from its own candidates, then checking that the
//! targets that resolve claim distinct source units. Semantics:
//! <docs/selector_resolution.md> § Strict resolution.

use std::collections::{BTreeMap, BTreeSet};

use anyhow::{Context, Result};
use js_ast::statement_for_source_unit_ordinal;
use selector_ir::SelectorTargetId;
use selector_outcome::{ConflictSourceUnit, Outcome, OwnershipConflict};
use source_identity::{SourceUnitId, SourceUnitOrdinal};
use swc_ecma_ast::Module;

use crate::projection::{Place, Projection};
use crate::record::target_entity_ref;

/// The places one target's own candidates leave it.
pub(crate) enum Decision {
    Unique(Place),
    Ambiguous(BTreeSet<Place>),
}

impl Projection {
    /// Each target's distinct places: a projected entity's rows at the
    /// target's position, a name pin's declaration. The rows were already
    /// narrowed by every entity the template references that settled on one
    /// binding (`settle_references`, a fixed point), so no claim of another
    /// target is consulted here. A name pin with no place has no decision:
    /// the projection recorded it `no_match`.
    pub(crate) fn decide(&self) -> BTreeMap<SelectorTargetId, Decision> {
        let decision = |mut places: BTreeSet<Place>| match places.len() {
            1 => Decision::Unique(places.pop_first().expect("one place")),
            _ => Decision::Ambiguous(places),
        };
        let mut decisions = BTreeMap::new();
        for entity in &self.projected {
            for (position, target) in entity.targets.iter().enumerate() {
                // Rows of a multi-binding entity can agree on one binding's
                // place and differ on another's; each target is decided by
                // its own distinct places.
                let places = entity
                    .rows
                    .iter()
                    .map(|row| row[position].clone())
                    .collect();
                decisions.insert(*target, decision(places));
            }
        }
        for (target, places) in &self.pin_places {
            if !places.is_empty() {
                decisions.insert(*target, decision(places.clone()));
            }
        }
        decisions
    }

    /// The outcome of every resolved target of an `all_different` class that
    /// shares its source unit with another, and of the rest of its
    /// `source_matches[]` group.
    pub(crate) fn collisions(
        &self,
        module: &Module,
        decisions: &BTreeMap<SelectorTargetId, Decision>,
    ) -> Result<BTreeMap<SelectorTargetId, Outcome>> {
        let mut outcomes = BTreeMap::new();
        for class in &self.program.all_different {
            let mut by_source_unit = BTreeMap::<SourceUnitId, Vec<(SelectorTargetId, _)>>::new();
            for target in class {
                if let Some(Decision::Unique(place)) = decisions.get(target) {
                    by_source_unit
                        .entry(place.source_unit)
                        .or_default()
                        .push((*target, place.binding.clone()));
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

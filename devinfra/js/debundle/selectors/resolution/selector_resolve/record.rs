//! Recording each entity's outcome from its target's decision, with how it was made unique.

use std::collections::{BTreeMap, BTreeSet};

use anyhow::{Context, Result};
use js_ast::statement_for_source_unit_ordinal;
use selector_ir::SelectorTargetId;
use selector_outcome::{Candidate, Entity, EntityRef, Outcome, ResolvedBy};
use source_identity::SourceUnitOrdinal;
use swc_ecma_ast::Module;

use crate::decide::Decision;
use crate::projection::{Place, Projection, anonymous_entity_outcome, member_entity_outcome};
use crate::{Chunk, Resolution, SpecModule};

impl Projection {
    /// Every entity's outcome: its own decision, unless it collides with
    /// another resolved target.
    pub(crate) fn record(self, chunk: &Chunk<'_>, modules: &[SpecModule]) -> Result<Resolution> {
        let module = chunk.module;
        let decisions = self.decide();
        let mut collisions = self.collisions(module, &decisions)?;
        let resolved_by = self.resolved_by(&decisions);
        let mut outcome = |target: SelectorTargetId, anonymous: bool| -> Result<Outcome> {
            if let Some(collision) = collisions.remove(&target) {
                return Ok(collision);
            }
            Ok(match &decisions[&target] {
                Decision::Unique(place) => {
                    let Candidate {
                        body_index,
                        binding,
                    } = candidate(module, place)?;
                    Outcome::Resolved {
                        body_index,
                        binding: binding.filter(|_| !anonymous),
                        resolved_by: resolved_by
                            .get(&target)
                            .cloned()
                            .unwrap_or(ResolvedBy::OwnSelector),
                    }
                }
                Decision::Ambiguous(places) => Outcome::ambiguous(
                    places
                        .iter()
                        .map(|place| candidate(module, place))
                        .collect::<Result<_>>()?,
                    false,
                ),
            })
        };
        let Self {
            outcomes: mut recorded,
            members,
            anonymous,
            member_references,
            pin_places,
            templates,
            ..
        } = self;
        for (target, module_index, position) in anonymous {
            recorded.push(anonymous_entity_outcome(
                &chunk.name,
                modules,
                module_index,
                position,
                outcome(target, true)?,
            ));
        }
        for (target, (module_index, member_index)) in members {
            // Recorded `no_match` by the projection.
            if pin_places.get(&target).is_some_and(BTreeSet::is_empty) {
                continue;
            }
            recorded.push(member_entity_outcome(
                &chunk.name,
                modules,
                module_index,
                member_index,
                outcome(target, false)?,
            ));
        }
        Ok(Resolution {
            outcomes: recorded,
            templates,
            member_references,
        })
    }

    /// The targets made unique by their references: their selector matched
    /// several places, and the entities their template names left one.
    fn resolved_by(
        &self,
        decisions: &BTreeMap<SelectorTargetId, Decision>,
    ) -> BTreeMap<SelectorTargetId, ResolvedBy> {
        let mut resolved = BTreeMap::new();
        for entity in &self.projected {
            if entity.unreferenced_rows < 2
                || entity.references.is_empty()
                || !entity
                    .targets
                    .iter()
                    .all(|target| matches!(decisions.get(target), Some(Decision::Unique(_))))
            {
                continue;
            }
            let how = ResolvedBy::OwnReferences {
                references: entity.references.clone(),
            };
            for target in &entity.targets {
                resolved.insert(*target, how.clone());
            }
        }
        resolved
    }
}

/// A place as a candidate: its source body index and binding.
fn candidate(module: &Module, place: &Place) -> Result<Candidate> {
    Ok(Candidate {
        body_index: statement_for_source_unit_ordinal(
            &module.body,
            SourceUnitOrdinal(place.source_unit.0),
        )
        .with_context(|| {
            format!(
                "selector place has source unit {} with no source body item",
                place.source_unit.0
            )
        })?
        .0,
        binding: place.binding.clone(),
    })
}

/// Names a target the way its own outcome names it.
pub(crate) fn target_entity_ref(target: &selector_ir::SelectorTarget) -> EntityRef {
    EntityRef {
        logical_module: target.logical_module.clone(),
        entity: match &target.claim {
            selector_ir::ClaimKind::Binding {
                export_name: Some(export_name),
            }
            | selector_ir::ClaimKind::BindingGroupMember { export_name } => {
                Some(Entity::Export(export_name.clone()))
            }
            selector_ir::ClaimKind::AnonymousStatement { index } => {
                Some(Entity::AnonymousStatement(*index))
            }
            selector_ir::ClaimKind::Binding { export_name: None } => None,
        },
    }
}

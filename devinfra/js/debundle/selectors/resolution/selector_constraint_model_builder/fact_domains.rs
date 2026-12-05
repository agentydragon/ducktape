//! Fact indexing: the program's value domains and per-relation support indexes.

use std::collections::{BTreeMap, BTreeSet};

use selector_ir::{
    SelectorAtom, SelectorFact, SelectorFactStore, SelectorOperand, SelectorProgram,
    SelectorProjectedValue, VariableDomain,
};
use source_identity::SourceUnitId;

#[derive(Debug, Default)]
pub(super) struct SourceUnitStringIndex {
    pub(super) source_units_by_value: BTreeMap<String, Vec<SourceUnitId>>,
    pub(super) values_by_unit: BTreeMap<SourceUnitId, Vec<String>>,
}

impl SourceUnitStringIndex {
    fn from_facts(facts: BTreeSet<(SourceUnitId, String)>) -> Self {
        let mut index = Self::default();
        // Tuple order makes both per-key lists sorted and unique.
        for (unit, value) in facts {
            index
                .source_units_by_value
                .entry(value.clone())
                .or_default()
                .push(unit);
            index.values_by_unit.entry(unit).or_default().push(value);
        }
        index
    }

    pub(super) fn rows(&self) -> impl Iterator<Item = (SourceUnitId, &str)> {
        self.values_by_unit
            .iter()
            .flat_map(|(&unit, values)| values.iter().map(move |value| (unit, value.as_str())))
    }

    pub(super) fn contains(&self, source_unit: SourceUnitId, value: &str) -> bool {
        self.values_by_unit.get(&source_unit).is_some_and(|values| {
            values
                .binary_search_by(|candidate| candidate.as_str().cmp(value))
                .is_ok()
        })
    }
}

#[derive(Debug, Default)]
pub(super) struct FactDomains {
    source_units: BTreeSet<SourceUnitId>,
    strings: BTreeSet<String>,
    pub(super) source_unit_kinds_index: SourceUnitStringIndex,
    pub(super) declared_bindings_index: SourceUnitStringIndex,
}

impl FactDomains {
    pub(super) fn from_program_and_facts(
        program: &SelectorProgram,
        facts: &SelectorFactStore,
    ) -> Self {
        let mut domains = Self::default();
        domains.add_facts(facts);
        domains.add_program_constants(program);
        domains
    }

    pub(super) fn values_for(&self, domain: VariableDomain) -> Vec<SelectorProjectedValue> {
        match domain {
            VariableDomain::SourceUnit => self
                .source_units
                .iter()
                .copied()
                .map(SelectorProjectedValue::SourceUnit)
                .collect(),
            VariableDomain::String => self
                .strings
                .iter()
                .cloned()
                .map(SelectorProjectedValue::String)
                .collect(),
        }
    }

    fn add_facts(&mut self, facts: &SelectorFactStore) {
        let mut source_unit_kinds = BTreeSet::new();
        let mut declared_bindings = BTreeSet::new();
        for fact in &facts.facts {
            match fact {
                SelectorFact::SourceUnit {
                    source_unit,
                    statement_kind,
                    ..
                } => {
                    self.add_source_unit(*source_unit);
                    self.add_string(statement_kind);
                    source_unit_kinds.insert((*source_unit, statement_kind.clone()));
                }
                SelectorFact::DeclaredBinding {
                    source_unit,
                    binding,
                    ..
                } => {
                    self.add_source_unit(*source_unit);
                    self.add_string(binding);
                    declared_bindings.insert((*source_unit, binding.clone()));
                }
            }
        }
        self.source_unit_kinds_index = SourceUnitStringIndex::from_facts(source_unit_kinds);
        self.declared_bindings_index = SourceUnitStringIndex::from_facts(declared_bindings);
    }

    pub(super) fn discard_full_domain_source_sets(&mut self) {
        self.source_units.clear();
        self.strings.clear();
    }

    fn add_program_constants(&mut self, program: &SelectorProgram) {
        for operand in program.atoms.iter().flat_map(SelectorAtom::operands) {
            match operand {
                SelectorOperand::Variable { .. } => {}
                SelectorOperand::SourceUnitConstant(source_unit) => {
                    self.add_source_unit(source_unit)
                }
                SelectorOperand::StringConstant(value) => self.add_string(value),
                SelectorOperand::ProjectedAllowedTuples { rows, .. } => {
                    for value in rows.iter().flatten() {
                        self.add_projected_value(value);
                    }
                }
                SelectorOperand::ExcludedSourceUnits(excluded) => {
                    self.source_units.extend(excluded.iter().copied());
                }
            }
        }
    }

    fn add_projected_value(&mut self, value: &SelectorProjectedValue) {
        match value {
            SelectorProjectedValue::SourceUnit(value) => self.add_source_unit(*value),
            SelectorProjectedValue::String(value) => self.add_string(value),
        }
    }

    fn add_source_unit(&mut self, source_unit: SourceUnitId) {
        self.source_units.insert(source_unit);
    }

    fn add_string(&mut self, value: &str) {
        self.strings.insert(value.to_string());
    }
}

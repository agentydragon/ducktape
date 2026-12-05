//! Lower existing debundle selector specs into the global selector IR.
//!
//! Binding selectors and the relational selector primitives lower into one
//! joint program. `source_match` selectors are matched by the shape matcher;
//! only their candidate rows enter the program.

use std::collections::{BTreeMap, BTreeSet};

use js_ast::StatementKind;
use selector_ir::{
    ClaimKind, SelectorAtom, SelectorProgram, SelectorProjectedValue, SelectorTargetId,
    SelectorVariableId, SourceUnitTerm, StringTerm, VariableDomain,
};
use spec::BindingSourceKind;
use spec::member_selectors::{BindingSelector, MemberSelectorSpec};

/// A projected `source_match` candidate: its place and, per reference column,
/// the chunk identifier its template bound there.
pub type ProjectedRow = ((source_identity::SourceUnitId, String), Vec<String>);

/// A projected `source_matches[]` candidate: one place per target binding and,
/// per reference column, the chunk identifier its template bound there.
pub type ProjectedGroupRow = (Vec<(source_identity::SourceUnitId, String)>, Vec<String>);

/// Incremental builder for one joint selector program. Targets are scoped by
/// logical module plus export name, while relation anchors resolve against the
/// target set using the selector family's scoping rules.
#[derive(Debug, Clone, Default)]
pub struct MemberSelectorProgramBuilder {
    program: SelectorProgram,
    source_units_by_export: BTreeMap<(String, String), SelectorVariableId>,
    /// The binding each projected `source_match` export declares, by
    /// (logical module, export name).
    projected_bindings: BTreeMap<(String, String), SelectorVariableId>,
    /// Each projected anonymous statement's source unit variable, by logical module
    /// and statement index.
    projected_anonymous_source_units: BTreeMap<(String, usize), SelectorVariableId>,
    targeted_source_units: BTreeSet<SelectorVariableId>,
    injective_targeted_source_units: BTreeSet<SelectorVariableId>,
    source_unit_injectivity_classes: BTreeMap<SelectorVariableId, String>,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
enum SourceUnitInjectivityClass {
    SourceUnit(SelectorVariableId),
    Shared(String),
}

impl MemberSelectorProgramBuilder {
    pub fn declare_member_target(
        &mut self,
        logical_module: impl Into<String>,
        export_name: &str,
    ) -> Result<SelectorTargetId, SelectorIrLoweringError> {
        self.declare_target(
            logical_module,
            export_name,
            false,
            ClaimKind::Binding {
                export_name: Some(export_name.to_string()),
            },
        )
    }

    /// A `source_match` member outside a binding group: its candidates come
    /// from the shape matcher, so the target has no selector atoms to lower.
    pub fn declare_source_match_member_target(
        &mut self,
        logical_module: impl Into<String>,
        export_name: &str,
    ) -> Result<SelectorTargetId, SelectorIrLoweringError> {
        self.declare_target(
            logical_module,
            export_name,
            true,
            ClaimKind::Binding {
                export_name: Some(export_name.to_string()),
            },
        )
    }

    pub fn declare_binding_group_member_target(
        &mut self,
        logical_module: impl Into<String>,
        export_name: &str,
    ) -> Result<SelectorTargetId, SelectorIrLoweringError> {
        self.declare_target(
            logical_module,
            export_name,
            true,
            ClaimKind::BindingGroupMember {
                export_name: export_name.to_string(),
            },
        )
    }

    /// `source_unit_injective`: distinct targets must resolve to distinct
    /// source units. Only a plain binding pin may share its source unit.
    fn declare_target(
        &mut self,
        logical_module: impl Into<String>,
        export_name: &str,
        source_unit_injective: bool,
        claim: ClaimKind,
    ) -> Result<SelectorTargetId, SelectorIrLoweringError> {
        let logical_module = logical_module.into();
        let source_unit = self.source_unit_for_local_export(&logical_module, export_name);
        self.targeted_source_units.insert(source_unit);
        if source_unit_injective {
            self.injective_targeted_source_units.insert(source_unit);
        }
        Ok(self.program.add_target(source_unit, logical_module, claim))
    }

    /// Prevents every placement target from reusing a source unit already
    /// owned by the retained base assignment.
    pub fn exclude_occupied_source_units(
        &mut self,
        occupied: &BTreeSet<source_identity::SourceUnitId>,
    ) {
        if occupied.is_empty() {
            return;
        }
        let targets = self
            .program
            .targets
            .iter()
            .map(|target| target.source_unit)
            .collect::<BTreeSet<_>>();
        let excluded = occupied.iter().copied().collect::<Vec<_>>();
        for source_unit in targets {
            self.program.add_atom(SelectorAtom::SourceUnitNotIn {
                source_unit: source_unit_term(source_unit),
                excluded: excluded.clone(),
            });
        }
    }

    pub fn declare_projected_anonymous_statement_target_in_module(
        &mut self,
        logical_module: impl Into<String>,
        statement_index: usize,
    ) -> SelectorTargetId {
        let logical_module = logical_module.into();
        let source_unit = self.program.add_variable(
            VariableDomain::SourceUnit,
            Some(format!(
                "{logical_module}::anonymous_statement.projected.{statement_index}"
            )),
        );
        self.projected_anonymous_source_units
            .insert((logical_module.clone(), statement_index), source_unit);
        self.injective_targeted_source_units.insert(source_unit);
        self.program.add_target(
            source_unit,
            logical_module,
            ClaimKind::AnonymousStatement {
                index: statement_index,
            },
        )
    }

    /// The candidate source units of an anonymous statement declared with
    /// [`Self::declare_projected_anonymous_statement_target_in_module`], each
    /// with the value of every `references` variable in that row.
    pub fn lower_projected_anonymous_statement_candidates(
        &mut self,
        logical_module: &str,
        statement_index: usize,
        references: &[SelectorVariableId],
        candidate_rows: Vec<(source_identity::SourceUnitId, Vec<String>)>,
    ) {
        let source_unit =
            self.projected_anonymous_source_units[&(logical_module.to_string(), statement_index)];
        self.program.add_atom(SelectorAtom::ProjectedAllowedTuples {
            variables: [source_unit]
                .into_iter()
                .chain(references.iter().copied())
                .collect(),
            rows: candidate_rows
                .into_iter()
                .map(|(source_unit, referenced)| {
                    [SelectorProjectedValue::SourceUnit(source_unit)]
                        .into_iter()
                        .chain(referenced.into_iter().map(SelectorProjectedValue::String))
                        .collect()
                })
                .collect(),
        });
    }

    pub fn lower_member_constraints(
        &mut self,
        logical_module: &str,
        export_name: &str,
        selector: &MemberSelectorSpec,
    ) -> Result<(), SelectorIrLoweringError> {
        let source_unit = self.source_unit_for_local_export(logical_module, export_name);
        self.lower_selector_atoms(source_unit, selector)
    }

    /// The binding variable of projected `source_match` export `export_name`,
    /// shared by its own candidate table and every template that references
    /// it.
    pub fn projected_binding_variable(
        &mut self,
        logical_module: &str,
        export_name: &str,
    ) -> SelectorVariableId {
        let key = (logical_module.to_string(), export_name.to_string());
        if let Some(binding) = self.projected_bindings.get(&key) {
            return *binding;
        }
        let binding = self.program.add_variable(
            VariableDomain::String,
            Some(format!(
                "{logical_module}::source_match.projected_binding.{export_name}"
            )),
        );
        self.projected_bindings.insert(key, binding);
        binding
    }

    /// One `source unit declares this binding name` atom, in the term shapes
    /// the solver expects.
    fn declare_binding(&mut self, source_unit: SelectorVariableId, binding: SelectorVariableId) {
        self.program
            .add_atom(SelectorAtom::SourceUnitDeclaresBinding {
                source_unit: source_unit_term(source_unit),
                binding: string_term(binding),
            });
    }

    /// Each row is a candidate place and, per `references` variable, the chunk
    /// identifier the template bound at that reference.
    pub fn lower_projected_source_match_candidates(
        &mut self,
        logical_module: &str,
        export_name: &str,
        references: &[SelectorVariableId],
        candidate_rows: Vec<ProjectedRow>,
    ) {
        let source_unit = self.source_unit_for_local_export(logical_module, export_name);
        let binding = self.projected_binding_variable(logical_module, export_name);
        self.declare_binding(source_unit, binding);
        self.program.add_atom(SelectorAtom::ProjectedAllowedTuples {
            variables: [source_unit, binding]
                .into_iter()
                .chain(references.iter().copied())
                .collect(),
            rows: candidate_rows
                .into_iter()
                .map(|((source_unit, binding), referenced)| {
                    [
                        SelectorProjectedValue::SourceUnit(source_unit),
                        SelectorProjectedValue::String(binding),
                    ]
                    .into_iter()
                    .chain(referenced.into_iter().map(SelectorProjectedValue::String))
                    .collect()
                })
                .collect(),
        });
    }

    /// As [`Self::lower_projected_source_match_candidates`], for every
    /// binding of one `source_matches[]` template: each row holds one place
    /// per target binding, in `exports_by_target` order.
    pub fn lower_projected_source_match_group_candidates(
        &mut self,
        logical_module: &str,
        exports_by_target: &BTreeMap<String, String>,
        references: &[SelectorVariableId],
        candidate_rows: Vec<ProjectedGroupRow>,
    ) {
        let mut variables = Vec::new();
        // Selector-local names can recur in separate claims of one module;
        // export names distinguish those claims while grouping one claim's
        // targets into a single ownership class.
        let injectivity_class = format!(
            "{logical_module}|source_matches.projected|{}",
            exports_by_target
                .values()
                .cloned()
                .collect::<Vec<_>>()
                .join(",")
        );
        for export_name in exports_by_target.values() {
            let source_unit = self.source_unit_for_local_export(logical_module, export_name);
            self.source_unit_injectivity_classes
                .insert(source_unit, injectivity_class.clone());
            let binding = self.projected_binding_variable(logical_module, export_name);
            self.declare_binding(source_unit, binding);
            variables.push(source_unit);
            variables.push(binding);
        }
        variables.extend(references.iter().copied());
        self.program.add_atom(SelectorAtom::ProjectedAllowedTuples {
            variables,
            rows: candidate_rows
                .into_iter()
                .map(|(places, referenced)| {
                    places
                        .into_iter()
                        .flat_map(|(source_unit, binding)| {
                            [
                                SelectorProjectedValue::SourceUnit(source_unit),
                                SelectorProjectedValue::String(binding),
                            ]
                        })
                        .chain(referenced.into_iter().map(SelectorProjectedValue::String))
                        .collect::<Vec<_>>()
                })
                .collect(),
        });
    }

    pub fn into_program(mut self) -> Result<SelectorProgram, SelectorIrLoweringError> {
        for ((logical_module, export_name), source_unit) in &self.source_units_by_export {
            if !self.targeted_source_units.contains(source_unit) {
                return Err(SelectorIrLoweringError::UntargetedExport {
                    logical_module: logical_module.clone(),
                    export_name: export_name.clone(),
                });
            }
        }
        let mut unique_target_by_source_unit_class =
            BTreeMap::<SourceUnitInjectivityClass, SelectorTargetId>::new();
        for target in &self.program.targets {
            if self
                .injective_targeted_source_units
                .contains(&target.source_unit)
            {
                let class = self
                    .source_unit_injectivity_classes
                    .get(&target.source_unit)
                    .cloned()
                    .map(SourceUnitInjectivityClass::Shared)
                    .unwrap_or(SourceUnitInjectivityClass::SourceUnit(target.source_unit));
                unique_target_by_source_unit_class
                    .entry(class)
                    .or_insert(target.id);
            }
        }
        let all_different_targets = unique_target_by_source_unit_class
            .into_values()
            .collect::<Vec<_>>();
        if all_different_targets.len() > 1 {
            self.program.require_all_different(all_different_targets);
        }
        self.program.validate()?;
        Ok(self.program)
    }

    fn source_unit_for_local_export(
        &mut self,
        logical_module: &str,
        export_name: &str,
    ) -> SelectorVariableId {
        let key = (logical_module.to_string(), export_name.to_string());
        if let Some(source_unit) = self.source_units_by_export.get(&key) {
            return *source_unit;
        }
        let source_unit = self.program.add_variable(
            VariableDomain::SourceUnit,
            Some(format!("{logical_module}::@{export_name}")),
        );
        self.source_units_by_export.insert(key, source_unit);
        source_unit
    }

    fn lower_selector_atoms(
        &mut self,
        source_unit: SelectorVariableId,
        selector: &MemberSelectorSpec,
    ) -> Result<(), SelectorIrLoweringError> {
        match selector {
            MemberSelectorSpec::Binding(binding) => {
                self.lower_binding_selector(source_unit, binding)
            }
        }
    }

    fn lower_binding_selector(
        &mut self,
        source_unit: SelectorVariableId,
        selector: &BindingSelector,
    ) -> Result<(), SelectorIrLoweringError> {
        if selector.kind == Some(BindingSourceKind::ImportSpecifier) {
            return Err(SelectorIrLoweringError::unsupported(
                "binding",
                "import_specifier binding selectors need import-source unit fact modeling",
            ));
        }

        self.program
            .add_atom(SelectorAtom::SourceUnitDeclaresBinding {
                source_unit: SourceUnitTerm::Var { id: source_unit },
                binding: const_str(&selector.name),
            });
        self.add_kind_atom(source_unit, selector.kind);
        Ok(())
    }

    fn add_kind_atom(&mut self, source_unit: SelectorVariableId, kind: Option<BindingSourceKind>) {
        if let Some(kind) = kind {
            self.program.add_atom(SelectorAtom::SourceUnitKind {
                source_unit: source_unit_term(source_unit),
                statement_kind: const_str(statement_kind_str_for_spec(kind)),
            });
        }
    }
}

fn source_unit_term(source_unit: SelectorVariableId) -> SourceUnitTerm {
    SourceUnitTerm::Var { id: source_unit }
}

fn string_term(string: SelectorVariableId) -> StringTerm {
    StringTerm::Var { id: string }
}

fn const_str(value: &str) -> StringTerm {
    StringTerm::Const {
        value: value.to_string(),
    }
}

fn statement_kind_str_for_spec(kind: BindingSourceKind) -> &'static str {
    let statement_kind = match kind {
        BindingSourceKind::VariableDeclarator => StatementKind::VarDecl,
        BindingSourceKind::FunctionDeclaration => StatementKind::FnDecl,
        BindingSourceKind::ClassDeclaration => StatementKind::ClassDecl,
        BindingSourceKind::ImportSpecifier => StatementKind::Import,
    };
    statement_kind.into()
}

#[derive(thiserror::Error, Debug, Clone, PartialEq, Eq)]
pub enum SelectorIrLoweringError {
    #[error("unsupported selector IR lowering for {selector_kind}: {reason}")]
    Unsupported {
        selector_kind: &'static str,
        reason: &'static str,
    },
    #[error("selector constraints name `{logical_module}::{export_name}`, which has no target")]
    UntargetedExport {
        logical_module: String,
        export_name: String,
    },
    #[error("invalid selector IR program: {0}")]
    InvalidProgram(selector_ir::SelectorProgramError),
}

impl SelectorIrLoweringError {
    fn unsupported(selector_kind: &'static str, reason: &'static str) -> Self {
        Self::Unsupported {
            selector_kind,
            reason,
        }
    }
}

impl From<selector_ir::SelectorProgramError> for SelectorIrLoweringError {
    fn from(error: selector_ir::SelectorProgramError) -> Self {
        Self::InvalidProgram(error)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const MODULE: &str = "runtime/widgets";

    fn lower(
        builder: &mut MemberSelectorProgramBuilder,
        export_name: &str,
        selector: &MemberSelectorSpec,
    ) -> Result<SelectorTargetId, SelectorIrLoweringError> {
        let target = builder.declare_member_target(MODULE, export_name)?;
        builder.lower_member_constraints(MODULE, export_name, selector)?;
        Ok(target)
    }

    #[test]
    fn import_specifier_binding_fails_closed_for_now() {
        let selector = BindingSelector {
            name: "a".to_string(),
            kind: Some(BindingSourceKind::ImportSpecifier),
        };
        let error = lower(
            &mut MemberSelectorProgramBuilder::default(),
            "ImportedWidget",
            &MemberSelectorSpec::Binding(selector),
        )
        .unwrap_err();

        assert_eq!(
            error,
            SelectorIrLoweringError::Unsupported {
                selector_kind: "binding",
                reason: "import_specifier binding selectors need import-source unit fact modeling",
            }
        );
    }
}

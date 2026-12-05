//! Lowering of each selector atom to cached domain restrictions and allowed-tuple rows.

use std::collections::{BTreeMap, btree_map::Entry};

use selector_constraint_backend::{
    AllowedTupleRowsId, BackendValueId, CompiledSelectorProblemBuilder,
    CompiledSelectorProblemError, ConstraintVariableId, SharedVariableDomainId,
};
use selector_ir::{
    SelectorAtom, SelectorProjectedValue, SelectorVariableId, SourceUnitTerm, StringTerm,
    VariableDomain,
};
use source_identity::SourceUnitId;

use super::fact_domains::{FactDomains, SourceUnitStringIndex};
use super::{CompiledSelectorProblemBuildError, model_variable};

pub(super) fn lower_atom_constraint(
    atom: &SelectorAtom,
    domains: &FactDomains,
    variables: &[ConstraintVariableId],
    model: &mut CompiledSelectorProblemBuilder,
    support_cache: &mut EncodedSupportCache,
) -> Result<(), CompiledSelectorProblemBuildError> {
    match atom {
        SelectorAtom::SourceUnitKind {
            source_unit,
            statement_kind,
        } => add_cached_source_unit_string_indexed_allowed_tuples(
            model,
            variables,
            source_unit,
            statement_kind,
            &domains.source_unit_kinds_index,
            "source_unit_kind",
            support_cache,
        ),
        SelectorAtom::SourceUnitDeclaresBinding {
            source_unit,
            binding,
        } => add_cached_source_unit_string_indexed_allowed_tuples(
            model,
            variables,
            source_unit,
            binding,
            &domains.declared_bindings_index,
            "declared_binding",
            support_cache,
        ),
        SelectorAtom::ProjectedAllowedTuples {
            variables: projected_variables,
            rows,
        } => add_projected_allowed_tuples(model, variables, projected_variables, rows),
        SelectorAtom::SourceUnitNotIn {
            source_unit,
            excluded,
        } => lower_source_unit_not_in(source_unit, excluded, variables, model),
    }
}

fn lower_source_unit_not_in(
    source_unit: &SourceUnitTerm,
    excluded: &[SourceUnitId],
    variables: &[ConstraintVariableId],
    model: &mut CompiledSelectorProblemBuilder,
) -> Result<(), CompiledSelectorProblemBuildError> {
    match source_unit {
        SourceUnitTerm::Var { id } => {
            let variable = model_variable(variables, *id)?;
            let encoded = excluded
                .iter()
                .map(|source_unit| model.intern_source_unit(*source_unit))
                .collect::<Result<Vec<_>, _>>()?;
            model.exclude_variable_encoded_values(variable, encoded)?;
            Ok(())
        }
        SourceUnitTerm::Const { source_unit } => {
            if excluded.contains(source_unit) {
                Err(
                    CompiledSelectorProblemBuildError::ConstantOnlyAtomUnsatisfied {
                        atom: format!("source_unit_not_in({source_unit:?})"),
                    },
                )
            } else {
                Ok(())
            }
        }
    }
}

#[derive(Debug, Default)]
pub(super) struct EncodedSupportCache {
    source_unit_string_unary: BTreeMap<(&'static str, String), SharedVariableDomainId>,
    source_unit_string_binary: BTreeMap<&'static str, AllowedTupleRowsId>,
}

fn restrict_string_variable_to_candidates<'a>(
    model: &mut CompiledSelectorProblemBuilder,
    variable: ConstraintVariableId,
    candidates: impl IntoIterator<Item = &'a str>,
) -> Result<(), CompiledSelectorProblemBuildError> {
    let values = candidates
        .into_iter()
        .map(|value| model.intern_string(value))
        .collect::<Result<Vec<_>, _>>()?;
    model
        .restrict_variable_to_encoded_values(variable, values)
        .map_err(Into::into)
}

/// Restrict one variable to an interned support domain. The model reports its
/// own error type and every caller here works in build errors.
fn restrict_variable_to_domain(
    model: &mut CompiledSelectorProblemBuilder,
    variable: ConstraintVariableId,
    domain_id: SharedVariableDomainId,
) -> Result<(), CompiledSelectorProblemBuildError> {
    model
        .restrict_variable_to_shared_sparse_domain(variable, domain_id)
        .map_err(Into::into)
}

fn add_cached_source_unit_string_indexed_allowed_tuples(
    model: &mut CompiledSelectorProblemBuilder,
    variables: &[ConstraintVariableId],
    source_unit: &SourceUnitTerm,
    string: &StringTerm,
    index: &SourceUnitStringIndex,
    relation: &'static str,
    support_cache: &mut EncodedSupportCache,
) -> Result<(), CompiledSelectorProblemBuildError> {
    match (source_unit, string) {
        (SourceUnitTerm::Const { source_unit }, StringTerm::Const { value }) => index
            .contains(*source_unit, value)
            .then_some(())
            .ok_or_else(
                || CompiledSelectorProblemBuildError::ConstantOnlyAtomUnsatisfied {
                    atom: format!("source_unit/string fact {source_unit:?} {value:?}"),
                },
            ),
        (SourceUnitTerm::Var { id }, StringTerm::Const { value }) => {
            let variable = model_variable(variables, *id)?;
            let key = (relation, value.clone());
            let domain_id =
                if let Some(domain_id) = support_cache.source_unit_string_unary.get(&key) {
                    *domain_id
                } else {
                    let values = index
                        .source_units_by_value
                        .get(value)
                        .into_iter()
                        .flatten()
                        .map(|source_unit| model.intern_source_unit(*source_unit))
                        .collect::<Result<Vec<_>, _>>()?;
                    let domain_id = model
                        .intern_shared_sparse_variable_domain(VariableDomain::SourceUnit, values)?;
                    support_cache
                        .source_unit_string_unary
                        .insert(key, domain_id);
                    domain_id
                };
            restrict_variable_to_domain(model, variable, domain_id)
        }
        (SourceUnitTerm::Const { source_unit }, StringTerm::Var { id }) => {
            let variable = model_variable(variables, *id)?;
            restrict_string_variable_to_candidates(
                model,
                variable,
                index
                    .values_by_unit
                    .get(source_unit)
                    .into_iter()
                    .flatten()
                    .map(String::as_str),
            )
        }
        (SourceUnitTerm::Var { id: source_unit_id }, StringTerm::Var { id: string_id }) => {
            // `SelectorProgram::validate` types source unit terms as source unit variables
            // and string terms as string variables: the two are distinct.
            add_source_unit_string_rows(
                model,
                [
                    model_variable(variables, *source_unit_id)?,
                    model_variable(variables, *string_id)?,
                ],
                support_cache.source_unit_string_binary.entry(relation),
                index.rows(),
            )
        }
    }
}

fn add_source_unit_string_rows<'a, K: Ord>(
    model: &mut CompiledSelectorProblemBuilder,
    variables: [ConstraintVariableId; 2],
    cached: Entry<'_, K, AllowedTupleRowsId>,
    rows: impl Iterator<Item = (SourceUnitId, &'a str)>,
) -> Result<(), CompiledSelectorProblemBuildError> {
    let row_set = match cached {
        Entry::Occupied(entry) => *entry.get(),
        Entry::Vacant(entry) => {
            let tuples = rows
                .map(|(unit, value)| {
                    Ok((model.intern_source_unit(unit)?, model.intern_string(value)?))
                })
                .collect::<Result<Vec<_>, CompiledSelectorProblemError>>()?;
            let id = model.intern_encoded_allowed_binary_row_set(
                variables,
                [VariableDomain::SourceUnit, VariableDomain::String],
                tuples,
            )?;
            *entry.insert(id)
        }
    };
    model.add_encoded_allowed_row_set(variables.to_vec(), row_set)?;
    Ok(())
}

fn add_projected_allowed_tuples(
    model: &mut CompiledSelectorProblemBuilder,
    variables: &[ConstraintVariableId],
    projected_variables: &[SelectorVariableId],
    rows: &[Vec<SelectorProjectedValue>],
) -> Result<(), CompiledSelectorProblemBuildError> {
    let constraint_variables = projected_variables
        .iter()
        .map(|variable| model_variable(variables, *variable))
        .collect::<Result<Vec<_>, _>>()?;
    let tuples = rows.to_vec();
    if let [row] = tuples.as_slice() {
        for (variable, value) in constraint_variables.iter().zip(row) {
            let value = intern_constraint_value(model, value.clone())?;
            model.restrict_variable_to_encoded_values(*variable, [value])?;
        }
        return Ok(());
    }
    let mut column_values = vec![Vec::new(); constraint_variables.len()];
    for row in &tuples {
        for (column, value) in row.iter().enumerate() {
            column_values[column].push(intern_constraint_value(model, value.clone())?);
        }
    }
    for (variable, values) in constraint_variables.iter().zip(column_values) {
        model.restrict_variable_to_encoded_values(*variable, values)?;
    }
    model
        .add_allowed_tuples(constraint_variables, tuples)
        .map(|_| ())
        .map_err(Into::into)
}

fn intern_constraint_value(
    model: &mut CompiledSelectorProblemBuilder,
    value: SelectorProjectedValue,
) -> Result<BackendValueId, CompiledSelectorProblemError> {
    match value {
        SelectorProjectedValue::SourceUnit(value) => model.intern_source_unit(value),
        SelectorProjectedValue::String(value) => model.intern_string(&value),
    }
}

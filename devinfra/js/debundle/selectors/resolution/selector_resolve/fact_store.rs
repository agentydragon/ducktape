//! The chunk fact store the selector program's tables are built from.

use selector_ir::{SelectorFact, SelectorFactStore};
use source_identity::SourceUnitId;
use source_unit_census::SourceUnit;

use crate::Chunk;

/// The chunk facts a selector program's tables are built from: every statement's
/// source unit, kind and declared bindings.
pub(crate) fn selector_fact_store(chunk: &Chunk<'_>) -> SelectorFactStore {
    let mut store = SelectorFactStore::default();
    push_statement_facts(&mut store, &chunk.census);
    store
}

/// Every statement's source unit and kind, and the bindings it declares.
fn push_statement_facts(store: &mut SelectorFactStore, census: &[SourceUnit]) {
    for statement in census {
        let source_unit = SourceUnitId(statement.ordinal.0);
        store.push(SelectorFact::SourceUnit {
            source_unit,
            statement_ordinal: statement.ordinal,
            statement_kind: statement.kind.to_string(),
        });
        for binding in &statement.declared {
            store.push(SelectorFact::DeclaredBinding {
                source_unit,
                binding: binding.0.as_str().to_string(),
            });
        }
    }
}

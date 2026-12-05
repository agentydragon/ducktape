//! The chunk fact store the selector program's tables are built from.

use chunk_facts::{RelationalFactNeeds, extract_relational_facts};
use selector_ir::{SelectorAtom, SelectorFact, SelectorFactStore, SelectorProgram};
use source_identity::SourceUnitId;
use source_unit_census::SourceUnit;

use crate::Chunk;

/// The chunk facts `program`'s tables are built from: every statement's source unit,
/// kind and declared bindings, and the relation facts only the relational
/// selectors in `program` read.
pub(crate) fn selector_fact_store(
    program: &SelectorProgram,
    chunk: &Chunk<'_>,
) -> SelectorFactStore {
    let mut store = SelectorFactStore::default();
    push_statement_facts(&mut store, &chunk.census);
    push_relational_facts(&mut store, program, chunk);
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

/// The relation facts the relational selectors in `program` read, and only those.
fn push_relational_facts(
    store: &mut SelectorFactStore,
    program: &SelectorProgram,
    chunk: &Chunk<'_>,
) {
    let mut needs = RelationalFactNeeds::default();
    for atom in &program.atoms {
        match atom {
            SelectorAtom::ReadsMember { .. } | SelectorAtom::ReadsMemberOfSourceUnit { .. } => {
                needs.member_reads = true;
            }
            SelectorAtom::MakesDecorateCallForSourceUnit { .. } => needs.decorate_calls = true,
            _ => {}
        }
    }
    let facts = extract_relational_facts(chunk.module, needs);
    for (statement_ordinal, read) in facts.member_reads {
        store.push(SelectorFact::MemberRead {
            statement_ordinal,
            object: read.object,
            member: read.member,
        });
    }
    for call in facts.decorate_calls {
        store.push(SelectorFact::DecorateCallUse {
            callee: call.callee,
            class_anchor: call.class_anchor,
            member: call.member,
        });
    }
}

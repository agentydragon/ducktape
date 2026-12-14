//! A provider chunk whose exported helper writes through an unknown receiver's
//! prototype, so the program census keeps an unknown-receiver mutation witness.

use analysis_vocabulary::inputs::NativeIntrinsic;
use analysis_vocabulary::report_schema::{NativeMutationOperation, NativeMutationWitness};
use graph::report::ProgramGraphReport;

pub const REFLECT_SOURCE: &str = "export function reflect(receiver, key) { Object.defineProperty(Object.getPrototypeOf(receiver), key, { value: 'changed', configurable: true }); }\n";
pub const REFLECT_CHUNKS: &[(&str, &str)] = &[("static/reflect", REFLECT_SOURCE)];
pub const REFLECT_FILES: &[(&str, &str)] = &[("static/reflect.js", REFLECT_SOURCE)];

/// The helper's unknown-receiver write in the program census.
pub fn unknown_receiver_witness(program_graph: &ProgramGraphReport) -> &NativeMutationWitness {
    program_graph
        .native_integrity_witnesses
        .iter()
        .find(|witness| {
            witness.operation == NativeMutationOperation::MutationCall
                && witness
                    .receiver_roots
                    .contains(&NativeIntrinsic::UnknownGlobalValue)
                && witness
                    .source_location
                    .as_ref()
                    .is_some_and(|loc| loc.source_path == "static/reflect.js")
        })
        .unwrap_or_else(|| {
            panic!("reflective helper's unknown receiver is absent: {program_graph:#?}")
        })
}

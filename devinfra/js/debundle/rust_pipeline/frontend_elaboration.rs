//! Source-only premise collection over the canonical selector solve.

#[path = "frontend_elaboration/elaboration.rs"]
mod elaboration;

pub use elaboration::source_sites::select_one_declared_binding;
pub use elaboration::{
    FrontendChunk, FrontendElaboration, FrontendSpecInputs, ResolvedMemberSite,
    complete_analysis_spec, elaborate, project_analysis,
};

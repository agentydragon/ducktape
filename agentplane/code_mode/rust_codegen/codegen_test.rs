use code_mode_codegen_proto::agentplane::code_mode::codegen_test::{
    FixtureCommand, fixture_service_client::FixtureServiceClient,
};

#[test]
fn generates_tonic_and_shared_code_mode_types() {
    // Check the generated client and the imported Go-side wire type are
    // both available to the same Rust target.
    assert!(std::mem::size_of::<FixtureServiceClient<()>>() > 0);
    let command = FixtureCommand::default();
    assert!(command.start.is_none());
}

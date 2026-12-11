//! What each of one chunk's entities claims, and which claims must land on
//! distinct source units.

use std::collections::BTreeMap;

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub(crate) struct TargetId(pub(crate) usize);

/// The shape of what a target claims once it resolves.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum ClaimKind {
    /// A member: its place declares the binding it claims.
    Member { export_name: String },
    /// One binding of a `source_matches[]` template.
    BindingGroupMember { export_name: String },
    /// The `index`th of its module's `anonymous_statements[]`. Its place may
    /// declare no binding.
    AnonymousStatement { index: usize },
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Target {
    pub(crate) logical_module: String,
    pub(crate) claim: ClaimKind,
}

/// Every target of a chunk, indexed by [`TargetId`].
#[derive(Debug, Clone, Default)]
pub(crate) struct Targets {
    pub(crate) targets: Vec<Target>,
    /// One target per claim that may not share its source unit with another:
    /// every `source_match` member, anonymous statement and `source_matches[]`
    /// group (by its first binding). A name pin may share its unit.
    pub(crate) distinct: Vec<TargetId>,
}

/// Which claim a target belongs to, for [`Targets::distinct`].
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
enum Claim {
    Export(String, String),
    Group(String, Vec<String>),
    AnonymousStatement(String, usize),
}

#[derive(Debug, Default)]
pub(crate) struct TargetsBuilder {
    targets: Targets,
    claims: BTreeMap<Claim, TargetId>,
}

impl TargetsBuilder {
    pub(crate) fn declare_pin(&mut self, logical_module: &str, export_name: &str) -> TargetId {
        self.declare(
            logical_module,
            ClaimKind::Member {
                export_name: export_name.to_string(),
            },
            None,
        )
    }

    pub(crate) fn declare_source_match_member(
        &mut self,
        logical_module: &str,
        export_name: &str,
    ) -> TargetId {
        self.declare(
            logical_module,
            ClaimKind::Member {
                export_name: export_name.to_string(),
            },
            Some(Claim::Export(
                logical_module.to_string(),
                export_name.to_string(),
            )),
        )
    }

    /// The targets of one `source_matches[]` template, in `export_names`
    /// order. They claim one statement together.
    pub(crate) fn declare_group(
        &mut self,
        logical_module: &str,
        export_names: &[&str],
    ) -> Vec<TargetId> {
        let claim = Claim::Group(
            logical_module.to_string(),
            export_names.iter().map(|name| name.to_string()).collect(),
        );
        export_names
            .iter()
            .map(|export_name| {
                self.declare(
                    logical_module,
                    ClaimKind::BindingGroupMember {
                        export_name: export_name.to_string(),
                    },
                    Some(claim.clone()),
                )
            })
            .collect()
    }

    pub(crate) fn declare_anonymous_statement(
        &mut self,
        logical_module: &str,
        index: usize,
    ) -> TargetId {
        self.declare(
            logical_module,
            ClaimKind::AnonymousStatement { index },
            Some(Claim::AnonymousStatement(logical_module.to_string(), index)),
        )
    }

    fn declare(
        &mut self,
        logical_module: &str,
        claim: ClaimKind,
        distinct: Option<Claim>,
    ) -> TargetId {
        let id = TargetId(self.targets.targets.len());
        self.targets.targets.push(Target {
            logical_module: logical_module.to_string(),
            claim,
        });
        if let Some(distinct) = distinct {
            self.claims.entry(distinct).or_insert(id);
        }
        id
    }

    pub(crate) fn finish(self) -> Targets {
        let mut targets = self.targets;
        targets.distinct = self.claims.into_values().collect();
        targets.distinct.sort();
        targets
    }
}

//! The per-entity selector outcome record. The resolver's `--outcomes-out`
//! writes one [`SelectorOutcome`] row per entity.

mod selector_invalid;
pub use selector_invalid::{
    BindingClaimant, ClaimOperation, ClaimValidationError, DuplicateBinding, InvalidSelectorError,
    InvalidSelectorReport, ProjectionError,
};

use std::cmp::Ordering;
use std::fmt::Write;

use serde::ser::SerializeStruct;
use serde::{Deserialize, Serialize, Serializer};
use spec::member_selectors::MemberSelectorSpec;

/// A selector the shape matcher places at more than this many places is
/// [`Outcome::TooBroad`], rejected without a solve: a selector that loose names
/// no declaration.
pub const MAX_CANDIDATES_PER_SELECTOR: usize = 100;

/// [`Outcome::Ambiguous`] lists at most this many candidates. The solver stops
/// enumerating alternatives at the same bound.
const MAX_LISTED_CANDIDATES: usize = 5;

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct SelectorOutcome<E = InvalidSelectorError> {
    /// Chunk id.
    pub chunk: String,
    /// Where the selector sits in the spec.
    pub placement: Placement,
    /// The selector-local name the entity claims, for `source_match`
    /// selectors that name one.
    #[serde(default)]
    pub target_binding: Option<String>,
    /// A `source_match`'s `match` text, whitespace-collapsed and truncated; a
    /// name pin's or relational selector's parameters. `None` where the
    /// entity has no parsed selector.
    #[serde(default)]
    pub selector_preview: Option<String>,
    pub outcome: Outcome<E>,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct Placement {
    /// Module path, e.g. `ui/widgets` (without the chunk).
    pub logical_module: String,
    /// `None` for a module-level entry such as a stale `annotations:` key.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub entity: Option<Entity>,
    pub selector_kind: SelectorKind,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Entity {
    /// A member or `source_matches[].bindings[]` entry, by its readable name.
    Export(String),
    /// An `anonymous_statements[]` entry, by its index in the module file.
    AnonymousStatement(usize),
}

/// Another spec entity an outcome names: the selectors a conflict involves,
/// the claimers that eliminated alternatives, the earlier source unit of a
/// duplicate claim.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct EntityRef {
    pub logical_module: String,
    /// `None` for a solver target that has neither a readable name nor an
    /// anonymous-statement index.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub entity: Option<Entity>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SelectorKind {
    SourceMatches,
    AnonymousStatement,
    Binding,
    /// A member whose selector did not parse, so its kind is unknown.
    UnparsedMember,
    Annotations,
}

/// One top-level place a selector matched: its index in `Module.body` and,
/// for a declaration, the minified binding it declares there.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct Candidate {
    pub body_index: usize,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub binding: Option<String>,
}

/// The top-level statement that declares a binding.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct Declaration {
    /// Index of the statement in the original `Module.body`.
    pub body_index: usize,
    pub kind: DeclarationKind,
}

/// The keyword a top-level binding is declared with.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DeclarationKind {
    Function,
    Class,
    Var,
    Let,
    Const,
    Using,
    AwaitUsing,
    Import,
}

impl DeclarationKind {
    pub fn keyword(self) -> &'static str {
        match self {
            Self::Function => "function",
            Self::Class => "class",
            Self::Var => "var",
            Self::Let => "let",
            Self::Const => "const",
            Self::Using => "using",
            Self::AwaitUsing => "await using",
            Self::Import => "import",
        }
    }
}

/// A top-level statement a selector does not match, with where it first
/// diverges; higher `score` is closer.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct NearMiss {
    /// Index of the statement in the original `Module.body`.
    pub body_index: usize,
    /// The bindings it declares.
    pub bindings: Vec<String>,
    pub score: usize,
    pub reason: source_mismatch::MismatchReason,
}

impl NearMiss {
    fn render(&self) -> String {
        let declares = match self.bindings.as_slice() {
            [] => String::new(),
            bindings => format!(
                " declaring {}",
                bindings
                    .iter()
                    .map(|binding| format!("`{binding}`"))
                    .collect::<Vec<_>>()
                    .join(", ")
            ),
        };
        format!(
            "body[{}]{declares} (score {}): {}",
            self.body_index,
            self.score,
            self.reason.display()
        )
    }
}

/// What sets one [`Outcome::Ambiguous`] candidate apart from the others it is
/// listed with.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct Differentiator {
    /// The candidate's statement.
    pub candidate_body_index: usize,
    /// The statement the anchor is in: the candidate itself, or the one just
    /// before or after it when the candidate has none.
    pub anchor_body_index: usize,
    pub anchor: selector_candidate_index::SelectorFeature,
}

impl Differentiator {
    fn render(&self) -> String {
        let site = match self.anchor_body_index.cmp(&self.candidate_body_index) {
            Ordering::Equal => String::new(),
            Ordering::Less => format!(" in the preceding body[{}]", self.anchor_body_index),
            Ordering::Greater => format!(" in the following body[{}]", self.anchor_body_index),
        };
        format!(
            "body[{}] by its {}{site}",
            self.candidate_body_index, self.anchor
        )
    }
}

/// A sufficient (not necessarily minimal) all-different contradiction.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct OwnershipConflict {
    pub selectors: Vec<EntityRef>,
    /// One entry per distinct source unit, including every candidate of the witness.
    pub source_units: Vec<ConflictSourceUnit>,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct ConflictSourceUnit {
    /// Post-split source unit ordinal used by the constraint program.
    pub source_unit: usize,
    /// Original `Module.body` index; several declarators can share it.
    pub body_index: usize,
    pub bindings: Vec<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum Outcome<E = InvalidSelectorError> {
    Resolved {
        body_index: usize,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        binding: Option<String>,
        resolved_by: ResolvedBy,
    },
    NoMatch {
        /// The unclaimed top-level statements closest to the selector, closest
        /// first.
        #[serde(default, skip_serializing_if = "Vec::is_empty")]
        nearest_unclaimed: Vec<NearMiss>,
    },
    /// Resolved to a source unit another entity also resolved to. The
    /// witness names the colliding entities; the other bindings of their
    /// `source_matches[]` groups are blocked, not resolved.
    Unsatisfiable {
        /// Canonical first entity identifies this chunk-local group.
        group: EntityRef,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        witness: Option<OwnershipConflict>,
    },
    Ambiguous {
        candidates: Vec<Candidate>,
        /// More candidates exist than are listed.
        truncated: bool,
        /// Each listed candidate some anchor sets apart from the other listed
        /// ones, with that anchor. Empty when `truncated`: an unlisted
        /// candidate may share it.
        #[serde(default, skip_serializing_if = "Vec::is_empty")]
        differentiators: Vec<Differentiator>,
    },
    /// None of its selector's matches agrees with where `with`, the entities
    /// its template references, resolve.
    Conflict {
        with: Vec<EntityRef>,
    },
    TooBroad {
        count: usize,
        limit: usize,
    },
    /// Resolved to `binding`, which `claimed_by` already claims.
    DuplicateClaim {
        binding: String,
        declaration: Declaration,
        claimed_by: EntityRef,
    },
    /// The selector could not be evaluated: it does not parse, uses an
    /// unsupported construct, or its matches do not map to source units.
    Invalid {
        error: E,
    },
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(tag = "by", rename_all = "snake_case")]
pub enum ResolvedBy {
    OwnSelector,
    /// Several places match its selector, and exactly one of them agrees
    /// with where the entities its template names (`references`) resolved.
    OwnReferences {
        references: Vec<EntityRef>,
    },
}

/// The `kind` tag [`Outcome`] serializes with.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, strum::Display)]
#[serde(rename_all = "snake_case")]
#[strum(serialize_all = "snake_case")]
pub enum OutcomeKind {
    Resolved,
    NoMatch,
    Unsatisfiable,
    Ambiguous,
    Conflict,
    TooBroad,
    DuplicateClaim,
    Invalid,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Severity {
    Ok,
    /// Did not resolve; the run fails.
    Error,
}

impl<E: std::fmt::Display> Outcome<E> {
    pub fn no_match() -> Self {
        Self::NoMatch {
            nearest_unclaimed: Vec::new(),
        }
    }

    pub fn too_broad(count: usize) -> Self {
        Self::TooBroad {
            count,
            limit: MAX_CANDIDATES_PER_SELECTOR,
        }
    }

    /// Sorted, capped at [`MAX_LISTED_CANDIDATES`]; `truncated` is set when the
    /// caller already knows more exist or the cap drops some.
    pub fn ambiguous(mut candidates: Vec<Candidate>, truncated: bool) -> Self {
        candidates.sort();
        candidates.dedup();
        let truncated = truncated || candidates.len() > MAX_LISTED_CANDIDATES;
        candidates.truncate(MAX_LISTED_CANDIDATES);
        Self::Ambiguous {
            candidates,
            truncated,
            differentiators: Vec::new(),
        }
    }

    pub fn kind(&self) -> OutcomeKind {
        match self {
            Self::Resolved { .. } => OutcomeKind::Resolved,
            Self::NoMatch { .. } => OutcomeKind::NoMatch,
            Self::Unsatisfiable { .. } => OutcomeKind::Unsatisfiable,
            Self::Ambiguous { .. } => OutcomeKind::Ambiguous,
            Self::Conflict { .. } => OutcomeKind::Conflict,
            Self::TooBroad { .. } => OutcomeKind::TooBroad,
            Self::DuplicateClaim { .. } => OutcomeKind::DuplicateClaim,
            Self::Invalid { .. } => OutcomeKind::Invalid,
        }
    }

    pub fn severity(&self) -> Severity {
        match self {
            Self::Resolved { .. } => Severity::Ok,
            _ => Severity::Error,
        }
    }

    /// `statements` says the entity claims statements rather than
    /// declarations (an anonymous statement).
    fn describe(&self, statements: bool, placement: &Placement) -> String {
        let places = if statements {
            "top-level statement"
        } else {
            "top-level declaration"
        };
        match self {
            Self::Resolved {
                body_index,
                binding,
                resolved_by,
            } => {
                let target = render_candidate(&Candidate {
                    body_index: *body_index,
                    binding: binding.clone(),
                });
                match resolved_by {
                    ResolvedBy::OwnSelector => format!("resolved to {target}"),
                    ResolvedBy::OwnReferences { references } => format!(
                        "resolved through its references to {target}: only that match agrees \
                         with {}",
                        render_refs(references)
                    ),
                }
            }
            Self::Unsatisfiable { group, witness } => match witness {
                Some(witness) => {
                    let participates = witness.selectors.iter().any(|selector| {
                        selector.logical_module == placement.logical_module
                            && selector.entity == placement.entity
                    });
                    let role = if participates {
                        "participates in ownership conflict"
                    } else {
                        "blocked by ownership conflict"
                    };
                    let source_units = witness
                        .source_units
                        .iter()
                        .map(|source_unit| {
                            format!(
                                "source unit {} at body[{}] ({})",
                                source_unit.source_unit,
                                source_unit.body_index,
                                source_unit.bindings.join(", ")
                            )
                        })
                        .collect::<Vec<_>>()
                        .join("; ");
                    format!(
                        "{role}: {} distinct claims ({}) have only {} candidate source units: {source_units}",
                        witness.selectors.len(),
                        render_refs(&witness.selectors),
                        witness.source_units.len()
                    )
                }
                None => format!(
                    "joint assignment infeasible in group anchored by {}; no smaller ownership witness \
                    found within diagnostic limits (relational contradictions may remain)",
                    render_refs(std::slice::from_ref(group))
                ),
            },
            Self::NoMatch {
                nearest_unclaimed, ..
            } if nearest_unclaimed.is_empty() => {
                format!("did not match any {places}")
            }
            Self::NoMatch {
                nearest_unclaimed, ..
            } => format!(
                "did not match any {places}; nearest unclaimed: {}",
                nearest_unclaimed
                    .iter()
                    .map(NearMiss::render)
                    .collect::<Vec<_>>()
                    .join("; ")
            ),
            Self::Ambiguous {
                candidates,
                truncated,
                differentiators,
            } => {
                let differentiated = match (truncated, differentiators.as_slice()) {
                    (true, _) => String::new(),
                    (false, []) => "; no candidate has an anchor the others lack".to_string(),
                    (false, differentiators) => format!(
                        "; set apart {}",
                        differentiators
                            .iter()
                            .map(Differentiator::render)
                            .collect::<Vec<_>>()
                            .join(", ")
                    ),
                };
                format!(
                    "is ambiguous -- matched {}{} {places}s: {}{differentiated}",
                    if *truncated { "at least " } else { "" },
                    candidates.len(),
                    candidates
                        .iter()
                        .map(render_candidate)
                        .collect::<Vec<_>>()
                        .join(", ")
                )
            }
            Self::Conflict { with } => format!(
                "conflicts with {}: none of its matches agrees with where they resolve",
                render_refs(with)
            ),
            Self::TooBroad { count, limit } => {
                format!("matches {count} places (limit {limit}); anchor it more specifically")
            }
            Self::DuplicateClaim {
                binding,
                declaration,
                claimed_by,
            } => format!(
                "binding {binding:?} (`{}` at body[{}]) is already claimed by {} as `{}`; each \
                 binding may belong to exactly one logical module",
                declaration.kind.keyword(),
                declaration.body_index,
                claimed_by.logical_module,
                match &claimed_by.entity {
                    Some(Entity::Export(name)) => name.as_str(),
                    _ => "<unnamed>",
                },
            ),
            Self::Invalid { error } => error.to_string(),
        }
    }
}

fn render_candidate(candidate: &Candidate) -> String {
    match &candidate.binding {
        Some(binding) => format!("`{binding}` (body[{}])", candidate.body_index),
        None => format!("body[{}]", candidate.body_index),
    }
}

fn render_refs(refs: &[EntityRef]) -> String {
    refs.iter()
        .map(|entity_ref| match &entity_ref.entity {
            Some(Entity::Export(name)) => format!("`{name}` in {}", entity_ref.logical_module),
            Some(Entity::AnonymousStatement(index)) => {
                format!(
                    "anonymous_statements[{index}] in {}",
                    entity_ref.logical_module
                )
            }
            None => format!("an unnamed selector in {}", entity_ref.logical_module),
        })
        .collect::<Vec<_>>()
        .join(", ")
}

/// The one place an authored `members[].selector` is mapped to its kind.
impl From<&MemberSelectorSpec> for SelectorKind {
    fn from(selector: &MemberSelectorSpec) -> Self {
        match selector {
            MemberSelectorSpec::Binding(_) => Self::Binding,
        }
    }
}

impl SelectorKind {
    /// The spec field the selector is authored in.
    pub fn origin(self, target_binding: Option<&str>) -> String {
        match (self, target_binding) {
            (Self::SourceMatches, Some(target)) => format!("source_matches[].bindings[`{target}`]"),
            (Self::SourceMatches, None) => "source_matches[]".to_string(),
            (Self::AnonymousStatement, _) => "anonymous_statements[]".to_string(),
            (Self::Binding, _) => "members[].selector.binding".to_string(),
            (Self::UnparsedMember, _) => "members[].selector".to_string(),
            (Self::Annotations, _) => "annotations".to_string(),
        }
    }
}

impl<E: std::fmt::Display> SelectorOutcome<E> {
    pub fn severity(&self) -> Severity {
        self.outcome.severity()
    }

    /// One line naming the entity, what happened to it and its selector.
    pub fn render_line(&self) -> String {
        let kind = self.outcome.kind();
        let mut line = format!("[{kind}] {}", self.chunk);
        let mut statements = false;
        let placement = &self.placement;
        let origin = placement
            .selector_kind
            .origin(self.target_binding.as_deref());
        let _ = write!(line, "::{}", placement.logical_module);
        match &placement.entity {
            Some(Entity::Export(name)) => {
                let _ = write!(line, " as `{name}` ({origin})");
            }
            Some(Entity::AnonymousStatement(index)) => {
                statements = true;
                let _ = write!(line, " anonymous_statements[{index}]");
            }
            None => {
                let _ = write!(line, " ({origin})");
            }
        }
        let _ = write!(
            line,
            ": {}",
            self.outcome.describe(statements, &self.placement)
        );
        if let Some(preview) = &self.selector_preview {
            let _ = write!(line, " -- selector: {preview}");
        }
        line
    }
}

/// Serialized with its derived `severity` alongside the stored fields.
impl<E: Serialize + std::fmt::Display> Serialize for SelectorOutcome<E> {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let mut record = serializer.serialize_struct("SelectorOutcome", 6)?;
        record.serialize_field("chunk", &self.chunk)?;
        record.serialize_field("placement", &self.placement)?;
        match &self.target_binding {
            Some(target_binding) => record.serialize_field("target_binding", target_binding)?,
            None => record.skip_field("target_binding")?,
        }
        match &self.selector_preview {
            Some(preview) => record.serialize_field("selector_preview", preview)?,
            None => record.skip_field("selector_preview")?,
        }
        record.serialize_field("outcome", &self.outcome)?;
        record.serialize_field("severity", &self.severity())?;
        record.end()
    }
}

/// What one free identifier of a template means (SPEC.md § Matching).
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum IdentifierMeaning {
    /// Matches only where it is `entity`'s own binding.
    Reference { entity: EntityRef },
    /// Several other modules export the name: the template is `invalid`.
    Ambiguous { modules: Vec<String> },
    /// An unshadowed runtime global: matches only itself.
    Global,
    /// Alpha-renamed: matches any identifier.
    Wildcard,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct FreeIdentifier {
    pub name: String,
    #[serde(flatten)]
    pub meaning: IdentifierMeaning,
}

/// The free identifiers of one `source_match` template that matched in
/// `chunk`, with what each means there.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
pub struct TemplateIdentifiers {
    pub chunk: String,
    pub logical_module: String,
    /// The entities the template places: its member or anonymous statement,
    /// or every binding of its `source_matches[]` entry.
    pub entities: Vec<Entity>,
    pub identifiers: Vec<FreeIdentifier>,
}

/// A selector rejection retains its outcome until an error boundary renders it.
#[derive(Debug)]
pub struct SelectorFailure(pub Box<SelectorOutcome>);

impl std::fmt::Display for SelectorFailure {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.0.render_line())
    }
}

impl std::error::Error for SelectorFailure {}

type SelectorIdentity<'a> = (
    &'a str,
    &'a Placement,
    &'a Option<String>,
    &'a Option<String>,
);

impl<E> SelectorOutcome<E> {
    pub fn identity(&self) -> SelectorIdentity<'_> {
        (
            &self.chunk,
            &self.placement,
            &self.target_binding,
            &self.selector_preview,
        )
    }
}

impl SelectorOutcome {
    pub fn to_report(&self) -> SelectorOutcome<InvalidSelectorReport> {
        SelectorOutcome {
            chunk: self.chunk.clone(),
            placement: self.placement.clone(),
            target_binding: self.target_binding.clone(),
            selector_preview: self.selector_preview.clone(),
            outcome: self.outcome.to_report(),
        }
    }
}

impl Outcome {
    pub fn to_report(&self) -> Outcome<InvalidSelectorReport> {
        match self {
            Self::Resolved {
                body_index,
                binding,
                resolved_by,
            } => Outcome::Resolved {
                body_index: *body_index,
                binding: binding.clone(),
                resolved_by: resolved_by.clone(),
            },
            Self::NoMatch { nearest_unclaimed } => Outcome::NoMatch {
                nearest_unclaimed: nearest_unclaimed.clone(),
            },
            Self::Unsatisfiable { group, witness } => Outcome::Unsatisfiable {
                group: group.clone(),
                witness: witness.clone(),
            },
            Self::Ambiguous {
                candidates,
                truncated,
                differentiators,
            } => Outcome::Ambiguous {
                candidates: candidates.clone(),
                truncated: *truncated,
                differentiators: differentiators.clone(),
            },
            Self::Conflict { with } => Outcome::Conflict { with: with.clone() },
            Self::TooBroad { count, limit } => Outcome::TooBroad {
                count: *count,
                limit: *limit,
            },
            Self::DuplicateClaim {
                binding,
                declaration,
                claimed_by,
            } => Outcome::DuplicateClaim {
                binding: binding.clone(),
                declaration: *declaration,
                claimed_by: claimed_by.clone(),
            },
            Self::Invalid { error } => Outcome::Invalid {
                error: error.to_report(),
            },
        }
    }
}

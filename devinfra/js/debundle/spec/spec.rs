//! Typed deserialisation surface for flat-spec YAML files ([`TransformSpec`]).
//!
//! Two declarative top-level maps describe what the spec wants applied:
//!
//! - `vendor` keyed by chunk path (`"static/lib.js"` → [`VendorMark`]).
//! - `logical_modules` keyed by chunk id, then target path
//!   (`"static/app"` → `"foo/bar/baz.js"` → [`LogicalModule`]).
//!
//! A third per-chunk map, `unassigned_mode`, decides what happens to
//! top-level statements that no `logical_modules` entry explicitly
//! claims (entry, catchall file, one module per unclaimed atomic group, or
//! coarser residual groups). See [`UnassignedMode`].
//!
//! All consumers see typed structs; nothing here returns
//! `serde_json::Value` for a known field.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt;
use std::path::PathBuf;

use serde::{Deserialize, Serialize};

pub mod annotations;
pub mod member_selectors;
mod module_yaml;
pub mod vendor_marks;

use annotations::AnonymousStatement;
use annotations::BindingAnnotation;
use annotations::SourceMatchClaim;
use member_selectors::BindingSelector;
use member_selectors::Member;
use vendor_marks::VendorMark;

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct TransformSpec {
    pub inputs: LoadJsChunksArgs,
    #[serde(default)]
    pub vendor: BTreeMap<String, VendorMark>,
    #[serde(default)]
    pub logical_modules: BTreeMap<String, BTreeMap<String, LogicalModule>>,
    /// Per-chunk priority over emitted non-entry owners. The shared gate checks
    /// that each materialized chunk supplies every emitted owner exactly once.
    /// An empty list is valid when the chunk emits no non-entry owners.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub import_order: BTreeMap<String, Vec<ModulePath>>,
    /// Explicit static imports of each chunk entry, in source evaluation
    /// order. An absent chunk derives its imports. An empty list is explicit.
    #[serde(
        default,
        deserialize_with = "deserialize_chunk_imports",
        skip_serializing_if = "BTreeMap::is_empty"
    )]
    pub chunk_imports: BTreeMap<String, Vec<ModuleImport>>,
    /// Per-chunk in-place renames for bindings staying in entry's
    /// body (i.e. *not* assigned to a logical module and not pulled
    /// into the explicit residual). The materializer collects these
    /// into a `binding_name -> export_name` map; the lowerer rewrites
    /// identifiers in entry's source AST during chunk lowering. No
    /// module is created for these bindings, no separate residual
    /// file is emitted, and the residual module (the entry file) keeps
    /// owning the bindings — which
    /// avoids the 2-module SCC the residual-member-rename path would
    /// otherwise create when orphan stmts and residual decls
    /// interleave with side-effecting initializers.
    ///
    /// Bindings claimed by a logical module take their rename from
    /// the module plan; the `chunk_renames` entry (if any) is dropped
    /// for those.
    #[serde(default)]
    pub chunk_renames: BTreeMap<String, ChunkRenames>,
    /// Per-chunk control over what happens to top-level statements
    /// the spec doesn't explicitly claim for any logical module.
    /// See [`UnassignedMode`]. Every chunk that appears in
    /// `logical_modules` must also appear here — there is no implicit
    /// default; spec authors must state the policy explicitly. The
    /// outer map itself may be omitted (`#[serde(default)]`) only when
    /// the spec processes no chunks at all (e.g. vendor-only specs).
    #[serde(default)]
    pub unassigned_mode: BTreeMap<String, UnassignedMode>,
    /// Output configuration for vendor swap emission outputs (wrappers,
    /// facade bundles, the combined manifest); this field only adds
    /// output paths and a `write` toggle. All inner fields have
    /// defaults, so omitting `swap_vendor_chunks` is identical to
    /// supplying an empty object.
    #[serde(default)]
    pub swap_vendor_chunks: SwapVendorChunksConfig,
    /// Configuration for `materialize_logical_modules`. The stage runs
    /// whenever `logical_modules ∪ unassigned_mode ∪ chunk_renames`
    /// is non-empty; the chunk ids it processes are the union of
    /// those maps' keys. This field only carries auxiliary options.
    #[serde(default)]
    pub materialize_logical_modules: MaterializeLogicalModulesConfig,
}

/// Source and authored ownership inputs needed by placement resolution.
pub struct PlacementSpec {
    pub inputs: LoadJsChunksArgs,
    pub logical_modules: BTreeMap<String, BTreeMap<String, LogicalModule>>,
    pub import_order: BTreeMap<String, Vec<ModulePath>>,
    pub chunk_imports: BTreeMap<String, Vec<ModuleImport>>,
    pub unassigned_mode: BTreeMap<String, UnassignedMode>,
    pub chunks: BTreeSet<String>,
    pub file: Option<String>,
}

pub fn materialized_chunks(
    logical_modules: &BTreeMap<String, BTreeMap<String, LogicalModule>>,
    unassigned_mode: &BTreeMap<String, UnassignedMode>,
    chunk_renames: &BTreeMap<String, ChunkRenames>,
) -> BTreeSet<String> {
    logical_modules
        .keys()
        .chain(unassigned_mode.keys())
        .chain(chunk_renames.keys())
        .cloned()
        .collect()
}

impl From<TransformSpec> for PlacementSpec {
    fn from(spec: TransformSpec) -> Self {
        let chunks = spec.materialize_chunk_ids();
        Self {
            inputs: spec.inputs,
            logical_modules: spec.logical_modules,
            import_order: spec.import_order,
            chunk_imports: spec.chunk_imports,
            unassigned_mode: spec.unassigned_mode,
            chunks,
            file: spec.materialize_logical_modules.file,
        }
    }
}

impl TransformSpec {
    /// Chunk ids selected by the `materialize_logical_modules` stage.
    ///
    /// Keep this selection shared by the pipeline and commands that need to
    /// validate stage completion; input chunks without stage metadata are not
    /// selected for materialization.
    pub fn materialize_chunk_ids(&self) -> BTreeSet<String> {
        materialized_chunks(
            &self.logical_modules,
            &self.unassigned_mode,
            &self.chunk_renames,
        )
    }
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct LoadJsChunksArgs {
    pub input_root: PathBuf,
    pub js_list_path: PathBuf,
    /// JSON object mapping each embedded file's input path to the loader the
    /// host applies when it is required (the extractor's `--embedded-loaders`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub embedded_loaders_path: Option<PathBuf>,
}

/// Omitted fields take their value from the `Default` impl, so `{}` and an
/// omitted `swap_vendor_chunks` agree by construction.
#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields, default)]
pub struct SwapVendorChunksConfig {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub output_manifest_path: Option<PathBuf>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub output_wrapper_dir: Option<PathBuf>,
    /// Defaults to `true` — actually write the manifest / wrapper files
    /// to disk. Set `false` for dry-run.
    #[serde(skip_serializing_if = "is_true")]
    pub write: bool,
}

impl Default for SwapVendorChunksConfig {
    fn default() -> Self {
        Self {
            output_manifest_path: None,
            output_wrapper_dir: None,
            write: true,
        }
    }
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct MaterializeLogicalModulesConfig {
    /// Optional override for the entry-file path to read per chunk.
    /// Absent means "use the chunk's recorded entry file".
    #[serde(skip_serializing_if = "Option::is_none")]
    #[serde(default)]
    pub file: Option<String>,
    /// Defaults to `true` — drop chunks outside the materialised set
    /// (the union of `logical_modules`, `unassigned_mode`, and
    /// `chunk_renames` keys) before materialising. Set `false` to
    /// keep them.
    #[serde(default = "default_true")]
    pub prune_other_chunks: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    #[serde(default)]
    pub report_out_dir: Option<PathBuf>,
    #[serde(skip_serializing_if = "String::is_empty")]
    #[serde(default)]
    pub target_dir: String,
}

impl Default for MaterializeLogicalModulesConfig {
    fn default() -> Self {
        Self {
            file: None,
            prune_other_chunks: true,
            report_out_dir: None,
            target_dir: String::new(),
        }
    }
}

/// Container for per-chunk in-place renames; see
/// [`TransformSpec::chunk_renames`].
#[derive(Debug, Clone, Default, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct ChunkRenames {
    #[serde(default)]
    pub members: Vec<ChunkRenameMember>,
    /// Semantic hints keyed by the final readable name in `members`.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub annotations: BTreeMap<String, BindingAnnotation>,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct ChunkRenameMember {
    #[serde(default)]
    pub name: Option<String>,
    pub selector: ChunkRenameSelector,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct ChunkRenameSelector {
    pub binding: BindingSelector,
}

fn default_true() -> bool {
    true
}

fn is_true(value: &bool) -> bool {
    *value
}

/// What [`TransformSpec::unassigned_mode`] means for a chunk's top-level
/// statements that the YAML doesn't explicitly claim for any logical module.
/// The atomic-group primitive in `graph::atomic_groups` partitions the
/// chunk's source units into minimal co-location groups; this enum decides how
/// unclaimed source units are routed, with an explicit named-owner completion
/// opt-in available under [`CoarseAtomicGroups`](Self::CoarseAtomicGroups).
///
/// The variants are mutually exclusive — every chunk picks
/// exactly one destination policy.
#[derive(Debug, Clone, Deserialize, Serialize, Eq, PartialEq)]
#[serde(rename_all = "snake_case", tag = "kind", deny_unknown_fields)]
pub enum UnassignedMode {
    /// Unclaimed bindings stay inline in the chunk's entry file (the
    /// residual module); no separate residual file is emitted. Renames
    /// against unclaimed bindings come from
    /// [`TransformSpec::chunk_renames`] and are applied in-place by the
    /// lowerer.
    InlineInEntry,
    /// Unclaimed bindings emit to a separate logical module at
    /// `target` (defaults to [`DEFAULT_RESIDUAL_MODULE_PATH`]). The
    /// module behaves like any other logical module — it can be a
    /// peel destination for propose proposals — but structurally
    /// is the catch-all for unclaimed code. Renames for bindings
    /// that land in this catch-all should be expressed by listing
    /// them as members of a regular `logical_modules` entry at the
    /// same `target` path; the materializer joins explicit member
    /// claims with unclaimed overflow on a per-binding basis.
    CatchallFile {
        #[serde(default, skip_serializing_if = "Option::is_none")]
        target: Option<String>,
    },
    /// One synthetic atomic-group module per unclaimed atomic factor group.
    /// The residual catch-all collapses to whatever truly cannot
    /// be peeled (typically empty for clean chunks). Operations refuses it
    /// while units stay unclaimed (`SPEC.md` § Unassigned source).
    PerAtomicGroup,
    /// Merge wholly-unclaimed atomic groups with equal reachable fixed-owner
    /// sets in the strict constraining module projection. Output paths use
    /// `__auto/residual_groups/NNNN`. The final assignment still goes through
    /// the ordinary realizability gate. Each listed authored module may also
    /// adopt unclaimed source units from an atomic group when it is that group's
    /// sole authored owner.
    CoarseAtomicGroups {
        /// Explicitly opted-in authored module paths allowed to adopt the
        /// unclaimed remainder of atomic groups they already own. Every path
        /// must name a module in this chunk's authored `logical_modules` map.
        #[serde(default, skip_serializing_if = "Vec::is_empty")]
        complete_partial_atomic_groups_for: Vec<String>,
    },
}

impl UnassignedMode {
    /// Convenience accessor for [`CatchallFile::target`]: returns
    /// the configured target path (or [`DEFAULT_RESIDUAL_MODULE_PATH`]
    /// when none) iff `self` is [`CatchallFile`], else `None`.
    pub fn catchall_file_target(&self) -> Option<&str> {
        match self {
            UnassignedMode::CatchallFile { target } => {
                Some(target.as_deref().unwrap_or(DEFAULT_RESIDUAL_MODULE_PATH))
            }
            _ => None,
        }
    }
}

pub use spec_wire_proto::debundle::spec::PartialSwapKind;

pub use spec_wire_proto::debundle::spec::WrapperShape;

/// Authored as [`module_yaml::LogicalModuleYaml`].
#[derive(Debug, Clone, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(
    try_from = "module_yaml::LogicalModuleYaml",
    into = "module_yaml::LogicalModuleYaml"
)]
pub struct LogicalModule {
    pub members: Vec<Member>,
    /// Compact source-backed ownership claims. Each entry describes one source
    /// shape and names the selector-local bindings this module owns from that
    /// shape. Semantic metadata for the claimed readable names lives in
    /// [`LogicalModule::annotations`].
    pub source_matches: Vec<SourceMatchClaim>,
    /// Module-level semantic annotations keyed by the final readable binding
    /// name. This keeps shared metadata out of repeated selector entries and
    /// lets source-match binding claims stay focused on ownership.
    pub annotations: BTreeMap<String, BindingAnnotation>,
    /// Anonymous (empty-`declared_bindings`) top-level statements
    /// the materializer must co-move into this module's body: decorator
    /// applications, IIFE preludes, runtime init calls. Authored as
    /// `source_matches[]` entries with `claim_statement: true`, in that
    /// order; the resolver requires exactly one match per entry.
    pub anonymous_statements: Vec<AnonymousStatement>,
    /// Optional human-readable comment emitted at the top of the
    /// generated module file, before any imports. Per-line literal
    /// `// ` prefix; empty input lines emit as `//`. See
    /// `docs/spec_editing.md` § Comments and notes.
    pub comment: Option<String>,
    /// Optional YAML-only note: module-level provenance / honest-debt
    /// rationale (e.g. `merged from: …` provenance written by
    /// `modules merge`) that survives spec edits without appearing in
    /// generated JS. Ignored by the lowering pass — unlike `comment:`,
    /// which emits a `//` block. Same non-emitting contract and STYLE.md local
    /// exemption (see AGENTS.md § Spec).
    pub note: Option<String>,
    /// The module's static imports, in order, declared for the operations CLI
    /// (`lean/operations/README.md` § Import order). `None`: the
    /// consumer derives them. Each entry is imported in this order; one the
    /// module reads nothing from is a bare import. Structurally validated by
    /// [`validate_module_imports`]; whether it covers the module's dependencies
    /// is the consumer's check.
    pub imports: Option<Vec<ModuleImport>>,
}

/// One entry of a logical module or chunk entry's static import list.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Deserialize, Serialize)]
#[serde(untagged, deny_unknown_fields)]
pub enum ModuleImport {
    /// A logical module of the same chunk.
    Module { module: ModulePath },
    /// A chunk's own module, by chunk ID: an original provider, or the
    /// module's own chunk.
    Chunk { chunk: String },
    /// A logical module in the explicitly named chunk.
    Qualified { chunk: String, module: ModulePath },
}

pub fn deserialize_chunk_imports<'de, D>(
    deserializer: D,
) -> std::result::Result<BTreeMap<String, Vec<ModuleImport>>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let lists = BTreeMap::<String, Vec<ModuleImport>>::deserialize(deserializer)?;
    for (chunk, entries) in &lists {
        let mut seen = BTreeSet::new();
        for entry in entries {
            if !seen.insert(entry) {
                return Err(serde::de::Error::custom(format_args!(
                    "chunk_imports.{chunk}: {entry:?} is listed more than once"
                )));
            }
        }
    }
    Ok(lists)
}

/// Every logical owner named in a module's imports exists and differs from
/// the importing module.
pub fn validate_module_imports(
    logical_modules: &BTreeMap<String, BTreeMap<String, LogicalModule>>,
) -> std::result::Result<(), String> {
    let modules = logical_modules
        .iter()
        .map(|(chunk, modules)| {
            let modules = modules
                .iter()
                .map(|(raw, module)| {
                    Ok((
                        ModulePath::parse(raw, "").map_err(|e| e.to_string())?,
                        module,
                    ))
                })
                .collect::<std::result::Result<Vec<_>, String>>()?;
            Ok((chunk, modules))
        })
        .collect::<std::result::Result<BTreeMap<_, _>, String>>()?;
    let paths: BTreeMap<_, BTreeSet<_>> = modules
        .iter()
        .map(|(&chunk, modules)| (chunk, modules.iter().map(|(path, _)| path).collect()))
        .collect();
    for (chunk, modules) in &modules {
        for (path, module) in modules {
            for entry in module.imports.iter().flatten() {
                let (target_chunk, target) = match entry {
                    ModuleImport::Module { module } => (*chunk, module),
                    ModuleImport::Qualified { chunk, module } => (chunk, module),
                    ModuleImport::Chunk { .. } => continue,
                };
                if target_chunk == *chunk && target == path {
                    return Err(format!("{chunk}::{path}: imports: lists the module itself"));
                }
                if !paths
                    .get(target_chunk)
                    .is_some_and(|paths| paths.contains(target))
                {
                    let why = if target_chunk == *chunk {
                        format!(
                            "unknown module `{target}` (not a logical module of chunk `{chunk}`)"
                        )
                    } else {
                        format!("unknown qualified module `{target_chunk}::{target}`")
                    };
                    return Err(format!("{chunk}::{path}: imports: {why}"));
                }
            }
        }
    }
    Ok(())
}

impl LogicalModule {}

pub(crate) fn deserialize_unique_annotations<'de, D>(
    deserializer: D,
) -> Result<BTreeMap<String, BindingAnnotation>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    struct UniqueAnnotations;

    impl<'de> serde::de::Visitor<'de> for UniqueAnnotations {
        type Value = BTreeMap<String, BindingAnnotation>;

        fn expecting(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
            formatter.write_str("a map with unique binding annotation names")
        }

        fn visit_map<M>(self, mut map: M) -> Result<Self::Value, M::Error>
        where
            M: serde::de::MapAccess<'de>,
        {
            let mut annotations = BTreeMap::new();
            while let Some(name) = map.next_key::<String>()? {
                if annotations.contains_key(&name) {
                    return Err(serde::de::Error::custom(format!(
                        "duplicate annotation key {name:?}"
                    )));
                }
                annotations.insert(name, map.next_value()?);
            }
            Ok(annotations)
        }
    }

    deserializer.deserialize_map(UniqueAnnotations)
}

pub use spec_wire_proto::debundle::spec::SourceMatchBindingDetail;

pub use spec_wire_proto::debundle::spec::SourceMatchIdentifierMode;

/// Default value the [`UnassignedMode::CatchallFile`] target path
/// falls back to when the spec author omits it. SSOT consumed by
/// the materializer (`logical_modules` residual synthesis) and by
/// analysis tools that want to match the canonical residual
/// catch-all path.
pub const DEFAULT_RESIDUAL_MODULE_PATH: &str = "residual/unhandled";

/// Authored module-path namespace for the residual catch-all
/// (default emit target [`DEFAULT_RESIDUAL_MODULE_PATH`]
/// per `UnassignedMode::CatchallFile`). Files under any
/// directory whose top-level segment is `residual/` are treated as
/// "the still-to-be-factorized pile". Detection is by module-path
/// prefix only (matches both the default and any spec author's
/// custom `residual/<other>.yaml`).
pub fn is_residual_namespace_path(module_path: &str) -> bool {
    module_path == "residual" || module_path.starts_with("residual/")
}

/// The single, canonical identity of a logical module: **relative,
/// slash-separated, lowercase** (e.g. `domains/system/ids`), equal to
/// the module's destination path.
///
/// [`parse`] is the only constructor, so the several historical
/// spellings of one module (clean spec path, chunk-prefixed
/// `PlannedModule.id`, report label) collapse to one value and `==` is
/// an honest identity test.
///
/// [`parse`]: ModulePath::parse
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize)]
#[serde(transparent)]
pub struct ModulePath(String);

/// Deserialization routes through [`ModulePath::parse`] (with no
/// chunk-id prefix to strip) so wire data can't construct a
/// non-canonical value — `parse` stays the only constructor.
impl<'de> serde::Deserialize<'de> for ModulePath {
    fn deserialize<D>(deserializer: D) -> Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        let raw = String::deserialize(deserializer)?;
        ModulePath::parse(&raw, "").map_err(serde::de::Error::custom)
    }
}

impl ModulePath {
    /// Normalize an untrusted module identifier into canonical form.
    ///
    /// A leading `"<chunk_id>::"` (the production `PlannedModule.id`
    /// spelling) is stripped so it collapses onto the clean path; pass
    /// `""` for `chunk_id` when the value is already a clean path.
    /// Rejects what can't be a relative module path: backslashes,
    /// absolute paths, empty segments, and `.`/`..` traversal.
    pub fn parse(raw: &str, chunk_id: &str) -> Result<Self, ModulePathError> {
        let stripped = if chunk_id.is_empty() {
            raw
        } else {
            raw.strip_prefix(chunk_id)
                .and_then(|rest| rest.strip_prefix("::"))
                .unwrap_or(raw)
        };
        let err = || ModulePathError(raw.to_string());
        if stripped.contains('\\') {
            return Err(err());
        }
        let trimmed = stripped.to_ascii_lowercase().trim_matches('/').to_string();
        if trimmed.is_empty() {
            return Err(err());
        }
        // Not `relative-path`: its components skip the empty segments rejected here.
        if trimmed.split('/').any(|s| matches!(s, "" | "." | "..")) {
            return Err(err());
        }
        Ok(Self(trimmed))
    }

    pub fn as_str(&self) -> &str {
        &self.0
    }
}

impl std::fmt::Display for ModulePath {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.0)
    }
}

/// Carries the offending raw input; module paths only fail validation
/// in one way from the caller's view (the value isn't a valid relative
/// path), so no caller branches on a reason.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
#[error("not a valid relative module path: {0:?}")]
pub struct ModulePathError(String);

#[cfg(test)]
mod module_path_tests {
    use super::{ModulePath, is_residual_namespace_path};

    #[test]
    fn chunk_prefixed_and_clean_spellings_parse_equal() {
        // The two-spelling bug: production reports spell a module
        // `<chunk>::<path>` while active claims spell it `<path>`.
        // Both must normalize to the same identity so `==` is honest.
        let chunk = "static/index-DI2GynTv";
        let prefixed =
            ModulePath::parse("static/index-DI2GynTv::domains/system/ids", chunk).unwrap();
        let clean = ModulePath::parse("domains/system/ids", chunk).unwrap();
        assert_eq!(prefixed, clean);
        assert_eq!(clean.as_str(), "domains/system/ids");
    }

    #[test]
    fn normalizes_case_and_surrounding_slashes() {
        let p = ModulePath::parse("/Domains/System/IDs/", "").unwrap();
        assert_eq!(p.as_str(), "domains/system/ids");
    }

    #[test]
    fn is_residual_namespace_path_matches_residual_subtree_only() {
        assert!(is_residual_namespace_path("residual"));
        assert!(is_residual_namespace_path("residual/unhandled"));
        assert!(is_residual_namespace_path("residual/custom/sub"));
        assert!(!is_residual_namespace_path("ui/sidebar"));
        // The substring "residual" inside a path segment shouldn't
        // match — only the top-level segment counts.
        assert!(!is_residual_namespace_path("ui/residual"));
        assert!(!is_residual_namespace_path("residualish/foo"));
    }

    #[test]
    fn rejects_traversal_and_backslashes() {
        assert!(ModulePath::parse("a/../b", "").is_err());
        assert!(ModulePath::parse("a\\b", "").is_err());
        assert!(ModulePath::parse("", "").is_err());
        assert!(ModulePath::parse("///", "").is_err());
    }
}

pub use spec_wire_proto::debundle::spec::BindingSourceKind;

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn generated_binding_detail_keeps_yaml_requiredness_and_json_shape() {
        let detail: SourceMatchBindingDetail = serde_yaml::from_str("local: ''\n").unwrap();
        assert_eq!(detail.local, "");
        assert_eq!(detail.name, None);
        assert_eq!(
            serde_json::to_value(&detail).unwrap(),
            serde_json::json!({"local": ""})
        );
        let named_empty: SourceMatchBindingDetail =
            serde_yaml::from_str("local: alias\nname: ''\n").unwrap();
        assert_eq!(named_empty.name.as_deref(), Some(""));
        assert_eq!(
            serde_json::to_value(&named_empty).unwrap(),
            serde_json::json!({"local": "alias", "name": ""})
        );
        assert!(serde_yaml::from_str::<SourceMatchBindingDetail>("name: alias\n").is_err());
        assert!(
            serde_yaml::from_str::<SourceMatchBindingDetail>(
                "local: alias\nname: alias\nextra: rejected\n"
            )
            .is_err()
        );
    }

    #[test]
    fn generated_enums_keep_authored_spellings_and_defaults() {
        fn check<T>(value: T, spelling: &str)
        where
            T: std::fmt::Debug + PartialEq + Serialize + serde::de::DeserializeOwned,
        {
            assert_eq!(serde_yaml::from_str::<T>(spelling).unwrap(), value);
            assert_eq!(
                serde_json::to_string(&value).unwrap(),
                format!("\"{spelling}\"")
            );
        }

        check(
            WrapperShape::NamedFromJsonDefault,
            "named_from_json_default",
        );
        check(BindingSourceKind::ImportSpecifier, "import_specifier");
        check(PartialSwapKind::Namespace, "namespace");
        check(SourceMatchIdentifierMode::AlphaAll, "alpha_all");

        assert_eq!(PartialSwapKind::default(), PartialSwapKind::Member);
        assert_eq!(
            SourceMatchIdentifierMode::default(),
            SourceMatchIdentifierMode::AlphaAll
        );
    }
}

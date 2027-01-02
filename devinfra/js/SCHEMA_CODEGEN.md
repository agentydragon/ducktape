# TypeScript schema conversion

The `openapi_js_library` macro converts a declared OpenAPI JSON artifact into a TypeScript
declaration file and packages it in a `js_library` under the requested target name. The schema owner
produces the artifact; the converter does not invoke a backend exporter.

```starlark
load("//devinfra/js:openapi_js_library.bzl", "openapi_js_library")
load("//devinfra/js:ts_library.bzl", "ts_library")

genrule(
    name = "openapi_schema",
    outs = ["openapi.json"],
    cmd = "$(location :export_schema_bin) > $@",
    tools = [":export_schema_bin"],
)

openapi_js_library(
    name = "schema",
    schema = ":openapi_schema",
)

ts_library(
    name = "client",
    srcs = ["client.ts"],
    tsconfig = ":tsconfig",
    deps = [":schema"],
)
```

`schema` and every entry in `schema_files` must be a single-file Bazel target. List each file
reached through a relative local `$ref` in `schema_files`; source, generated, and cross-package
targets are supported. The generated declarations preserve `rootTypes: true` and
`rootTypesNoSchemaPrefix: true` so component models keep their named imports.

The requested `schema` target publishes the generated declaration through `JsInfo.transitive_types`
without running a compiler action. The raw file defaults to `:<name>.d.ts` (`:schema.d.ts` here); set
`out` to choose another path. Both targets inherit the macro call's `visibility`, so packages
allowed to consume the library can also address the output file directly. `ts_library` consumes the
declaration for type checking and does not emit it as JavaScript source.

## OpenAPI Zod source

`openapi_zod_ts_library` generates and compiles Zod validators from a declared OpenAPI document.
Supply the consuming package's tsconfig and declare local schema references in `schema_files`.
The generator selects the Hey API Zod plugin, and the macro supplies the generated library’s Zod dependency.

```starlark
load("//devinfra/js:openapi_zod_ts_library.bzl", "openapi_zod_ts_library")

openapi_zod_ts_library(
    name = "schema_zod",
    schema = ":openapi_schema",
    tsconfig = ":tsconfig",
    schema_files = [":referenced_schema"],
)
```

The raw generated source is also available by file label, `:schema_zod.ts` by default. JavaScript
consumers import the compiled `schema_zod.js`; TypeScript consumers resolve `schema_zod.d.ts`.
Set `out` to choose another source path. An `.mts` output selects `.mjs` and `.d.mts` when an
integration specifically requires those extensions.

Both OpenAPI launchers use the shared remote-reference guard and fail closed if a generator attempts
HTTP resolution. Schema exporters own their source contract and serialization; this conversion does
not normalize dialects or merge OpenAPI with JSON Schema. The pinned OpenAPI parser may interpret a
literal `$ref` inside example or default data as a schema reference, so those payloads are unsupported.
The repository-wide map of schema mechanisms and when to pick each is <../docs/schema_codegen.md>.

## Standalone JSON Schema declarations

The `json_schema_js_library` macro converts a declared JSON Schema file without invoking its
producer. Its named `js_library` publishes the original schema, declared references, and generated
declarations through `JsInfo`. It shares the file-input shape of `openapi_js_library`.

List each file reached through a relative local `$ref` in `schema_files`; the action receives it as a
declared input and resolves the reference from the root schema's path. The generated file defaults
to `:<name>.d.ts`; set `out` when consumers need another path. HTTP resolution is disabled. Runtime
consumers can import the source JSON alongside the generated declarations at producer-owned paths.

Declare the macro beside the schema producer; downstream consumers depend on that target and import
the original JSON and generated types at their natural paths:

```starlark
load("//devinfra/js:json_schema_js_library.bzl", "json_schema_js_library")

json_schema_js_library(
    name = "tool_arguments",
    schema = ":types_schema",
    schema_files = [":shared_definitions"],
)
```

JSON Schema carries no HTTP operation types; owners remain responsible for exporting their actual
runtime or API contract.

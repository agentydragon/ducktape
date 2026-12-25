# Scan: Stringly-Typed Code

## Context

@../shared_context.md

## Overview

**"Strings are evil"** - Prefer `StrEnum` (or library-provided enums) over raw strings for categorical values.

Many libraries (OpenAI SDK, etc.) follow this pattern - USE THEIR ENUMS instead of strings.

## Pattern: String Literals Instead of Enums

### Generic Example

```python
# BAD: Stringly-typed
class Request(BaseModel):
    status: str  # What are valid values? Runtime errors on typos!

def process(request: Request):
    if request.status == "complet":  # Typo! Runtime error
        ...

# GOOD: Use StrEnum
class RequestStatus(StrEnum):
    QUEUED = "queued"
    COMPLETE = "complete"
    ERROR = "error"

class Request(BaseModel):
    status: RequestStatus  # Type-safe, autocomplete works

def process(request: Request):
    if request.status == RequestStatus.COMPLETE:  # ✓ Type-checked
        ...
```

### Using Library Enums

```python
# BAD: Re-implementing what library provides
class ModelType(StrEnum):
    GPT_4 = "gpt-4"
    GPT_4_TURBO = "gpt-4-turbo"

# GOOD: Use library's enum (if it exists)
from openai.types import ChatModel  # Example - check if this exists

# BAD: Using strings for well-known values
status_code: str = "success"  # What are valid values?
error_type: str = "validation_error"  # Easy to typo

# GOOD: Use enums from library
from http import HTTPStatus
status_code: HTTPStatus = HTTPStatus.OK

from openai import OpenAIError
# SDK often has error type enums - use them!
```

## Detection

### Quick Manual Patterns

```bash
# Find string fields that should be enums (common patterns)
rg --type py ": str.*#.*(status|type|kind|mode|state)"

# Find Literal types with multiple options (convert to StrEnum)
rg --type py 'Literal\[.*,.*\]'

# Look for repeated string patterns in code - when you see the same string values
# appearing multiple times, that's a strong signal for enum extraction:
# 1. Find existing enums, then search for string comparisons with those values
# 2. Look for status-like field names with string assignments
# 3. Check if codebase uses certain status values repeatedly

# Example: If you found a Status enum with COMPLETED/SKIPPED values,
# search for places still using strings:
#   rg --type py 'status.*=.*"(completed|skipped)"'
#   rg --type py '== "(completed|skipped)"'
#
# The key is to let the codebase guide you - find what enums exist,
# then search for string literals that should use those enums.
```

### Detection Strategy

**MANDATORY** — Run [`scan_string_literals_bin`](scan_string_literals.py). Review the full `literal_histogram`, `symbol_histogram` and `overlaps`, prioritizing literals with 5+ occurrences.

- The scanner collects strings of 1–49 characters. Follow comparisons and assignments to `str` fields such as `status`, `kind`, `mode`, `state` or `level` for values it misses.
- A literal matching a symbol may be a field name. Group values by meaning (e.g. `queued`, `completed`, `failed`). Exclude messages, URLs and IDs unless they actually encode a category.
- Check existing enums and SDK types. Search for uses of each value outside the enum definition.

## Fix Strategy

1. **Check external API/SDK types FIRST** (Highest Priority):

   **If parsing external API responses** (OpenAI, Anthropic, GitHub, etc.):
   - **CRITICAL**: Check if official SDK exists and provides typed models
   - Use SDK types instead of defining your own string-typed versions
   - Common SDKs with good types:
     - `anthropic` - Anthropic Claude API (`Message`, `ContentBlock`, `TextBlock`, `ToolUseBlock`)
     - `openai` - OpenAI API (`ChatCompletion`, `ChatCompletionMessage`)
     - `github` (PyGithub) - GitHub API
     - `stripe` - Stripe API
     - `google-cloud-*` - Google Cloud APIs

   **Example - BAD (reinventing the wheel)**:

   ```python
   # Parsing Anthropic API responses with custom types
   class TextContent(BaseModel):
       type: str  # ❌ Should use SDK types
       text: str | None = None

   class MessageContent(BaseModel):
       role: str  # ❌ Should be Literal["user"] | Literal["assistant"] from SDK
       content: str | list[dict[str, Any]]  # ❌ Should use ContentBlock from SDK
   ```

   **Example - GOOD (using SDK types)**:

   ```python
   from anthropic.types import Message, ContentBlock, TextBlock, ToolUseBlock

   # Use SDK's properly-typed models directly
   def process_message(message: Message) -> str:
       # message.role is properly typed as Literal["assistant"]
       # message.content is List[ContentBlock] with proper union types
       for block in message.content:
           if isinstance(block, TextBlock):  # Type-safe!
               return block.text
   ```

   **How to check**:

   ```bash
   # 1. Check if SDK is in requirements
   rg "anthropic|openai|github|stripe" requirements.txt pyproject.toml

   # 2. Check what types the SDK provides
   python -c "import anthropic.types; print(dir(anthropic.types))"

   # 3. Read SDK source code (GitHub)
   # Example: https://github.com/anthropics/anthropic-sdk-python/blob/main/src/anthropic/types/

   # 4. If SDK exists but you're using custom types, migrate to SDK types
   ```

   **Special case - Internal/Extended formats**:
   - If parsing data that's _based on_ external API but with extensions (e.g., Claude Code history logs)
   - Check if structure matches SDK types closely
   - If mostly matches: Consider using SDK types as base, extend if needed
   - If significantly different: Custom types OK, but use Literal discriminators

   **Example - Claude Code history format**:

   ```python
   # Claude Code logs wrap Anthropic Messages API format:
   # {
   #   "type": "user" | "assistant" | "summary",  # Claude Code-specific
   #   "sessionId": "...", "uuid": "...", "cwd": "...",  # Claude Code metadata
   #   "message": {  # ← This is Anthropic Messages API format!
   #     "role": "user" | "assistant",
   #     "content": [...],  # List[ContentBlock] for assistant
   #     "id": "msg_...",
   #     "model": "claude-...",
   #     "usage": {...}
   #   }
   # }

   # GOOD: Reuse SDK types for the nested message field
   from anthropic.types import Message
   from typing_extensions import Literal

   class ClaudeCodeEntry(BaseModel):
       type: Literal["user", "assistant", "summary"]
       session_id: str = Field(alias="sessionId")
       uuid: str
       timestamp: str
       cwd: str | None = None
       message: Message | None = None  # ← Use SDK type!

   # BAD: Reinventing Message structure
   class ClaudeCodeEntry(BaseModel):
       type: str  # ❌ Should use Literal
       message: dict[str, Any]  # ❌ Loses type safety, SDK types already exist!
   ```

2. **Check standard library enums**:

   ```python
   # Use stdlib enums when available
   from http import HTTPStatus  # For HTTP status codes
   from enum import IntEnum, StrEnum  # For custom enums
   ```

3. **Create StrEnum for internal values**:

   ```python
   from enum import StrEnum

   class MyStatus(StrEnum):
       QUEUED = "queued"
       COMPLETE = "complete"
   ```

4. **Replace string fields**:

   ```python
   # Before
   status: str

   # After
   status: MyStatus
   ```

5. **Update comparisons**:

   ```python
   # Before
   if status == "complete":

   # After
   if status == MyStatus.COMPLETE:
   ```

6. **Serialization handled automatically**:
   - Pydantic serializes `StrEnum` to string in JSON
   - Deserializes string back to `StrEnum`
   - Use `@field_serializer` if you need `.value`

## Benefits

✅ **Type safety** - Typos caught at type-check time, not runtime
✅ **Autocomplete** - IDE shows all valid values
✅ **Documentation** - Enum definition documents all possible values
✅ **Refactoring** - Rename enum value, all usages update
✅ **Exhaustiveness** - Type checker ensures you handle all cases

## Examples

```python
# ✓ GOOD: Using StrEnum for internal status
class ResponseStatus(StrEnum):
    COMPLETE = "complete"
    ERROR = "error"

# ✓ GOOD: Using library types
from openai.types.responses import (
    Response as OpenAIResponse,
    ResponseUsage,
    ResponseError,
)

# TODO: Check if OpenAI SDK has status enums we should use
```

## Pattern: Unstructured Error Messages

Error reason/message fields storing free-form strings should use structured types:

```python
# BAD: Free-form error strings
class Response(BaseModel):
    status_reason: str | None = None  # Could be anything!

# Usage scattered across codebase:
status_reason = "Streaming proxy failure"
status_reason = str(exc)  # Exception message
status_reason = f"Upstream status {resp.status_code}"
status_reason = "Upstream returned non-JSON response"

# GOOD: Structured error with StrEnum
class ProxyErrorType(StrEnum):
    UPSTREAM_HTTP = "upstream_http"
    STREAMING_FAILURE = "streaming_failure"
    REQUEST_EXCEPTION = "request_exception"
    INVALID_RESPONSE = "invalid_response"

class ProxyError(BaseModel):
    type: ProxyErrorType
    message: str
    detail: dict[str, Any] | None = None

class Response(BaseModel):
    error: ProxyError | None = None

# BETTER: Tagged union for type-specific fields
class UpstreamHttpError(BaseModel):
    type: Literal["upstream_http"]
    status_code: int
    response_body: str | None = None

class StreamingFailure(BaseModel):
    type: Literal["streaming_failure"]
    exception_message: str

ProxyError = UpstreamHttpError | StreamingFailure | ...
```

**Why structured errors?**

- Categorize errors for metrics/alerting
- Type-safe error handling
- Extract structured info (status codes, etc.)
- Query/filter errors in DB by type

## Common Enum-Worthy Patterns

These string patterns often indicate enum candidates:

- **Status/State**: `"pending"`, `"active"`, `"completed"`, `"failed"`
- **Type/Kind**: `"user"`, `"admin"`, `"system"`
- **Mode**: `"readonly"`, `"readwrite"`, `"admin"`
- **Level**: `"debug"`, `"info"`, `"warning"`, `"error"`
- **Direction**: `"inbound"`, `"outbound"`
- **Format**: `"json"`, `"xml"`, `"csv"`
- **Error reasons**: Multiple different error messages → categorize with enum

## References

- [Python StrEnum docs](https://docs.python.org/3/library/enum.html#enum.StrEnum)
- [Stringly-typed (Martin Fowler)](https://martinfowler.com/bliki/StringlyTyped.html)
- [Pydantic Enums](https://docs.pydantic.dev/latest/concepts/types/#enums)

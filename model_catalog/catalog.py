"""Account-specific model facts and canonical routes shared by configuration consumers.

Select Route objects and serialize their attributes at the consumer boundary. Deployment
endpoints and credentials belong to each deployment, not this catalogue.

Naming (#4823): `model_name` is `{provider}/{shape}/{model}`.
Provider identifies whose credentials serve the model (not its manufacturer); shape is
the outbound wire. Keep both distinct:

- `chatgpt-sub/{ant-messages,oai-responses}/*` selects CLIProxyAPI's Anthropic Messages
  or OpenAI Responses wire. `anthropic-max20/ant-messages/*` is a separate Claude OAuth
  session from `chatgpt-sub/*` on the same pod; `anthropic-api/ant-messages/*` is the
  direct API account.
- `google/{goog-generate,goog-embed}/*` uses the Gemini API key;
  `antigravity/ant-messages/*` uses the separate Antigravity OAuth account through
  CLIProxyAPI's Anthropic translator.
- `tana/oai-chat/*` uses Chat Completions; its in-process adapter calls Tana's private
  core-message HTTP endpoint.
- `ollama/oai-chat/*` and `ollama/olm-chat/*` expose OpenAI-compatible and native chat;
  chat IDs encode the `num_ctx` variant (for example, `gpt-oss-20b-512k`).

Outbound shape does not constrain the inbound client endpoint. LiteLLM routes on
`model_name`, accepts the shape from the called endpoint, and translates mismatches:
chat entries can be reached through `/v1/messages`, `/v1/chat/completions`, and
`/v1/responses`. For example, `gemini-claude` sends Claude Code Messages traffic to
`google/goog-generate/*`. The ChatGPT pair lets CLIProxyAPI translate Claude Code tool
calls instead of LiteLLM's Messages bridge (<nix/home/claude_code/codex-claude.nix>).

Shape slugs are `<definer>-<protocol>`: the definer names the wire protocol, independently
of the provider/account (`chatgpt-sub/ant-messages/*` is the ChatGPT account on Anthropic's
wire). The prefix disambiguates generic protocol names such as Cohere chat and Google
embedContent, and avoids redundant names such as `openai/openai-chat`. `/` separates fields
at boundaries because upstream model slugs contain dashes. It matches LiteLLM's model-group
form (`openai/gpt-4o`, wildcard `openai/*`). Model names
travel in request bodies, not URL paths or Kubernetes resource names. Provider-first names
make Crossplane key lanes share a prefix that LiteLLM can match as a wildcard.

Preserve raw upstream model slugs and the two historical bare Groq Whisper IDs, despite
their known outbound shape. The bare `gemini-embedding-2` compatibility alias stays until
public-coder-agent's durable memory index is deliberately rebuilt under the prefixed name.
"""

from dataclasses import dataclass
from enum import StrEnum

from model_catalog import ollama


class Provider(StrEnum):
    """First scheme segment: the upstream account/provider an entry spends from."""

    # Avoid LiteLLM's built-in `chatgpt` provider: alias preprocessing can start
    # interactive login and block the event loop before configured route resolution.
    CHATGPT = "chatgpt-sub"
    OPENAI = "openai"
    ANTHROPIC_API = "anthropic-api"
    ANTHROPIC_MAX20 = "anthropic-max20"
    ANTIGRAVITY = "antigravity"
    BASALT = "basalt"
    TANA = "tana"
    GOOGLE = "google"
    MISTRAL = "mistral"
    OLLAMA = "ollama"
    TABBYAPI = "tabbyapi"
    RUGGED_LOCAL = "rugged-local"
    GROQ = "groq"


class ApiShape(StrEnum):
    """Second scheme segment: the wire LiteLLM speaks upstream for the entry, as `<definer>-<protocol>`."""

    ANT_MESSAGES = "ant-messages"
    OAI_RESPONSES = "oai-responses"
    OAI_CHAT = "oai-chat"
    GOOG_GENERATE = "goog-generate"
    GOOG_EMBED = "goog-embed"
    OLM_CHAT = "olm-chat"
    OLM_EMBED = "olm-embed"
    OAI_TRANSCRIBE = "oai-transcribe"


_SHAPE_MODE: dict[ApiShape, str] = {
    ApiShape.ANT_MESSAGES: "chat",
    ApiShape.OAI_CHAT: "chat",
    ApiShape.OAI_RESPONSES: "responses",
    ApiShape.GOOG_GENERATE: "chat",
    ApiShape.GOOG_EMBED: "embedding",
    ApiShape.OLM_CHAT: "chat",
    ApiShape.OLM_EMBED: "embedding",
    ApiShape.OAI_TRANSCRIBE: "audio_transcription",
}


def shape_mode(shape: ApiShape) -> str:
    """The LiteLLM `model_info.mode` this wire shape always implies."""
    return _SHAPE_MODE[shape]


# The upstream account/API family that speaks each definer -- several upstream prefixes
# can share one definer (openai/mistral/groq all speak "oai"), so a shape's definer
# can't be derived from the shape alone; it has to come from here.
_UPSTREAM_DEFINER: dict[str, str] = {
    "anthropic": "ant",
    "openai": "oai",
    "mistral": "oai",  # OpenAI-compatible chat at api.mistral.ai
    "groq": "oai",  # OpenAI-compatible chat at api.groq.com/openai/v1
    "gemini": "goog",
    "ollama": "olm",
    # LiteLLM's native Ollama chat adapter has its own provider prefix. It speaks
    # the same Ollama wire shape, so public `olm-chat` route names remain unchanged.
    "ollama_chat": "olm",
    # The custom provider consumes Chat Completions messages and maps them to Tana core messages.
    "tana": "oai",
}


@dataclass(frozen=True)
class TokenLimits:
    """Declared input allowance and output ceiling for an account's serving path.

    Not a combined context window, nor a guarantee that both maxima are attainable
    together. Sources and uncertainty belong beside the declarations; this type does
    not turn a provisional allowance into a measured capacity. Client budgets and
    Ollama's num_ctx are separate settings, not derived from this pair.
    """

    max_input_tokens: int
    max_output_tokens: int


@dataclass(frozen=True)
class EmbeddingLimits:
    """Embedding input ceiling; vector dimensions are not generated output tokens."""

    max_input_tokens: int


@dataclass(frozen=True)
class Model:
    """Metadata for a model as served by its account, not a universal vendor claim.

    Unknown facts stay unset. The comments at each declaration record whether limits
    are published, measured, or a conservative bound. Sharing this value between wires
    is deliberate; equal upstream slugs on different accounts do not imply equal limits.
    """

    id: str
    display_name: str | None = None
    limits: TokenLimits | EmbeddingLimits | None = None
    reasoning: bool | None = None


@dataclass(frozen=True)
class Upstream:
    """One account and outbound adapter; its shape is derived, not separately authored."""

    provider: Provider
    prefix: str
    protocol: str
    supports_function_calling: bool = False

    @property
    def shape(self) -> ApiShape:
        return ApiShape(f"{_UPSTREAM_DEFINER[self.prefix]}-{self.protocol}")


@dataclass(frozen=True)
class Route:
    """A served identity. Consumers select this object and serialize its attributes."""

    model: Model
    upstream: Upstream
    upstream_model: str | None = None
    reasoning_efforts: tuple[str, ...] = ()
    # Transitional: preserve existing LiteLLM publication while declarations are
    # completed. Remove this gate once every served route owns its token metadata.
    publish_limits: bool = False
    # Native Ollama request configuration, not evidence of attended context capacity.
    num_ctx: int | None = None
    # The two historical audio route IDs predate the naming scheme.
    bare_name: bool = False
    # A route may narrow/override its adapter's generic function-calling capability
    # when model-level evidence differs; None inherits the upstream declaration.
    supports_function_calling: bool | None = None
    # Chooser default, separate from the supported-effort list. LiteLLM may also need
    # to supply this through extra_body when an adapter filters the request parameter.
    default_reasoning_effort: str | None = None
    # Optional per-deployment LiteLLM request budgets, in seconds. Streaming uses
    # its own timeout because LiteLLM resolves that independently from timeout.
    timeout: int | None = None
    stream_timeout: int | None = None

    def __post_init__(self) -> None:
        if self.default_reasoning_effort is not None and self.default_reasoning_effort not in self.reasoning_efforts:
            raise ValueError(f"default reasoning effort {self.default_reasoning_effort!r} is not allowed for {self.id}")

    @property
    def id(self) -> str:
        if self.bare_name:
            return self.model.id
        return f"{self.upstream.provider}/{self.upstream.shape}/{self.model.id}"

    @property
    def display_name(self) -> str:
        if self.model.display_name is None:
            raise ValueError(f"no display name declared for offered route {self.id}")
        return self.model.display_name

    @property
    def upstream_id(self) -> str:
        return f"{self.upstream.prefix}/{self.upstream_model or self.model.id}"


@dataclass(frozen=True)
class RouteAlias:
    """An explicit compatibility identity referencing a canonical route."""

    id: str
    target: Route


_ANTHROPIC_EFFORTS = ("low", "medium", "high", "max")
_ANTHROPIC_5_EFFORTS = ("low", "medium", "high", "xhigh", "max")
# CLIProxyAPI's Codex model-registry snapshot declares these five API reasoning
# levels for GPT-6 Astra, Luna, Sol, and 6.1 Sol:
# https://raw.githubusercontent.com/router-for-me/models/63c1ae7e1d6dfb0224b0f8fb9e3e072f458589ce/models.json
# Live-checked 2026-10-25 via deployed CLIProxyAPI /v1/responses: all 4 models x
# 5 efforts returned HTTP 200, completed, the requested model, and "OK" to a tiny
# prompt. A bogus effort sent first returned HTTP 400 with invalid_value.
_CODEX_EFFORTS = ("low", "medium", "high", "xhigh", "max")
_OPENAI_API_EFFORTS = ("none", *_CODEX_EFFORTS)
_ANTIGRAVITY_GEMINI_EFFORTS = ("minimal", "low", "medium", "high")

# ChatGPT/Codex-subscription models behind CLIProxyAPI, exposed on both wire surfaces
# for clients that need them. OpenClaw uses the Responses surface below because it is
# the working native passthrough to CLIProxyAPI.
#
# OpenAI API price reference, fetched 2026-09-24 from
# developers.openai.com/api/docs/pricing (USD per 1M tokens; standard, short-context
# rates; cached input / cache write / output):
# GPT-6 Sol and Luna were added to the Codex model catalog on 2026-09-22 (source:
# learn.chatgpt.com/docs/changelog), so they belong in this CLIProxyAPI-backed route
# roster even though their serving-path limits are not yet measured here.
#
# Standard short-context rates, listed as input / cached input / cache write / output:
#   gpt-6-astra:   $10 / $1 / $12.50 / $50
#   gpt-6-sol:      $2 / $0.20 / $2.50 / $10
#   gpt-6-luna:  $0.10 / $0.01 / $0.125 / $0.50
# GPT-6 long-context input/output rates are $20/$75, $4/$15, and $0.20/$0.75 for
# Astra/Sol/Luna; prompts over 272K are billed at those long-context rates for the
# full request. These are direct API prices, not measured subscription/CLIProxyAPI
# costs; they are kept here as dated accounting reference only.


# Existing ChatGPT-subscription metadata allowances, NOT a verified capacity pair.
# GPT-5.6 input probing on 2026-07-29 accepted 370,629 tokens and rejected 372,194;
# it established neither an exact input maximum nor the 128K output ceiling. GPT-6
# Sol/Luna inherited this declaration, not independent serving-path measurements.
# Luna subsequently accepted 900,419 input tokens in one approved probe; its legacy
# 372K publication is not a serving ceiling. See model_catalog/client_budgets.md.
_CHATGPT_LIMITS = TokenLimits(max_input_tokens=372_000, max_output_tokens=128_000)
GPT_6_LUNA = Model(id="gpt-6-luna", display_name="GPT-6 Luna", limits=_CHATGPT_LIMITS, reasoning=True)

# CLIProxyAPI Codex registry, checked 2026-11-21:
# https://github.com/router-for-me/models/blob/40d4d41e5ac3d6adb789be16bd0b380294e8805e/models.json
# Gateway declarations, not measured serving capacity or Codex client budgets.
# CLIProxyAPI entry proposed in https://github.com/router-for-me/models/pull/113.
GPT_6_3_ASTRA = Model(
    id="gpt-6.3-astra",
    display_name="GPT-6.3 Astra",
    limits=TokenLimits(max_input_tokens=272_000, max_output_tokens=128_000),
    reasoning=True,
)
GPT_6_2_ASTRA = Model(
    id="gpt-6.2-astra",
    display_name="GPT-6.2 Astra",
    limits=TokenLimits(max_input_tokens=272_000, max_output_tokens=128_000),
    reasoning=True,
)
GPT_6_2_SOL = Model(
    id="gpt-6.2-sol",
    display_name="GPT-6.2 Sol",
    limits=TokenLimits(max_input_tokens=500_000, max_output_tokens=128_000),
    reasoning=True,
)
GPT_6_1_TERRA = Model(
    id="gpt-6.1-terra",
    display_name="GPT-6.1 Terra",
    limits=TokenLimits(max_input_tokens=500_000, max_output_tokens=128_000),
    reasoning=True,
)

# Tana-UI models served by the main LiteLLM proxy's in-process Tana provider. Tana
# encodes reasoning effort in the
# model name (`/medium`, `/high`), not a `reasoning_effort` param, so there is no clean
# "one model + effort knob" to map onto; we expose one model per family at its default
# effort. Each entry: (exposed-name base, Tana provider model suffix). The provider
# adds its dispatch prefix and preserves the suffix's slash for Tana.
TANA_CHAT = Upstream(Provider.TANA, "tana", "chat", supports_function_calling=True)
TANA_SONNET = Route(
    Model("claude-sonnet-4-6", "Claude Sonnet 4.6"), TANA_CHAT, upstream_model="tana/claude-sonnet-4-6/medium"
)
TANA_OPUS = Route(Model("claude-opus-4-6", "Claude Opus 4.6"), TANA_CHAT, upstream_model="tana/claude-opus-4-6/high")
TANA_HAIKU = Route(Model("claude-haiku-4-5", "Haiku 4.5"), TANA_CHAT, upstream_model="tana/claude-haiku-4-5-20251001")

# Latest Claude-subscription entries in the gateway catalogue (2026-11-21):
# https://github.com/router-for-me/models/blob/40d4d41e5ac3d6adb789be16bd0b380294e8805e/models.json
# CLIProxyAPI publishes context_length as max_input_tokens and max_completion_tokens
# as max_tokens. These are gateway declarations, not Max20 account measurements.
# All four slugs completed small requests through the deployed proxy on 2026-11-21.
# TODO(#9574): beta-dependent input boundaries and joint input/output capacity remain
# untested. No request caps or client budgets are inferred.
_SUBSCRIPTION_OPUS = Model(
    "claude-opus-5-5", "Opus 5.5", TokenLimits(max_input_tokens=1_000_000, max_output_tokens=128_000)
)
_SUBSCRIPTION_SONNET = Model(
    "claude-sonnet-5-5", "Sonnet 5.5", TokenLimits(max_input_tokens=1_000_000, max_output_tokens=128_000)
)
_SUBSCRIPTION_FABLE = Model(
    "claude-fable-5-2", "Fable 5.2", TokenLimits(max_input_tokens=1_000_000, max_output_tokens=128_000)
)
_SUBSCRIPTION_HAIKU = Model(
    "claude-haiku-5-5", "Haiku 5.5", TokenLimits(max_input_tokens=1_000_000, max_output_tokens=128_000)
)


# Google's Antigravity OAuth session in CLIProxyAPI (agentydragon@gmail.com, added
# 2026-09-25) -- a personal-account "Google AI Plus" subscription, structurally
# unrelated to the AI-Studio GEMINI_API_KEY below: CLIProxyAPI's own AI Providers page
# carries zero configured API-key providers, so this OAuth session is its only
# Google-model credential. Verified against the vendored source
# (third_party/cli_proxy_api, github.com/router-for-me/CLIProxyAPI):
# `internal/runtime/executor/antigravity_executor.go` calls Google's internal Cloud Code
# API (cloudcode-pa.googleapis.com), not the public Gemini Developer API, and
# `internal/translator/antigravity/claude/` is a dedicated Anthropic-Messages
# translator for it -- the same wire mechanism already used for the chatgpt-sub/
# anthropic-max20 routes below. The account bundles three unrelated model families
# under one weekly-refreshing quota (two buckets: "Gemini models" and "Claude and GPT
# models"; confirmed live via the management UI's quota refresh, 2026-09-25):
# non-current-generation Claude, Google's own Gemini lineup under Antigravity-specific
# slugs that don't match the public API names (reasoning-tier suffixes baked into the
# slug: -high/-low/-lite/-agent), and the open-weight (Apache-2.0) gpt-oss-120b, which
# Google can self-host like anyone else. The 2026-10-15 CLIProxyAPI account list included
# gemini-3-flash and gemini-3.5-flash-lite, both registered by the pinned source. On
# 2026-10-19 the live account list also exposed the exact gemini-3.8-flash-high ID, which
# is registered below; gemini-3.8-flash-tiered is not registered under that exact name.
# The two Pro IDs are also absent from the pinned source and remain unserved until it
# registers them again.
# Dated source/account intersections are recorded in antigravity_limits.md. Image, Claude
# and GPT-OSS remain distinct routes.
#
# `reasoning` mirrors the slug's own baked-in effort tier (-high/-agent/-medium as
# True, -low/-lite/plain/-image as False). OpenClaw consumes this capability flag;
# the Agentplane projection separately uses the route's declared effort choices.
#
# Gemini pairs use our account's 2026-10-05 fetchAvailableModels response, not
# direct-Gemini API limits. Frozen evidence (three Google endpoints agreed):
# https://github.com/agentydragon/ducktape/blob/90a149e5b0a02da6cda65bfb802baebc8464f9cd/model_catalog/antigravity_limits.md#fresh-google-metadata-2026-10-05-1201-utc
# maxTokens -> max_input_tokens; maxOutputTokens -> max_output_tokens. The bounded
# Flash Lite 3.1 check supports an INPUT allowance, not input+output: do not subtract
# output from it. The other Gemini pairs are sourced metadata, not capacity probes.
# Preserve Google's 65535/65536 output distinction and consumer-owned budgets.
#
# Claude/GPT-OSS use the same dated response and CLIProxyAPI's declared mapping
# of ContextLength to max_input_tokens. LiteLLM does not inherit backend model-list
# limits, so we publish them explicitly. See antigravity_limits.md for provenance.
# TODO: Input boundaries and joint input/output capacity are untested; these are
# gateway declarations, not capacity measurements. The image model has no pair.


_ANTIGRAVITY_OPUS = Model(
    id="claude-opus-4-6-thinking",
    display_name="Claude Opus 4.6 (Thinking)",
    reasoning=True,
    limits=TokenLimits(max_input_tokens=250_000, max_output_tokens=64_000),
)
_ANTIGRAVITY_SONNET = Model(
    id="claude-sonnet-4-6",
    display_name="Claude Sonnet 4.6 (Thinking)",
    reasoning=True,
    limits=TokenLimits(max_input_tokens=250_000, max_output_tokens=64_000),
)
# Google AI (Gemini). Key from the GEMINI_API_KEY env var (litellm-gemini-key
# secret). Current-generation lineup only (Gemini 3.x) -- the 2.5 generation,
# the shut-down gemini-3-pro-preview, and every non-latest 3.x minor version
# (gemini-3-flash-preview, 3.5-flash, 3.6-flash, 3.1-flash-lite) are dropped,
# the same "only the newest group" policy as the Codex picker. The
# gemini-pro-latest/gemini-flash-latest floating aliases are dropped too --
# redundant with pinning the current models explicitly. Verified against
# ai.google.dev/gemini-api/docs/models (2026-08-23): Pro is frozen at 3.1
# (preview) since February 2026 -- no 3.5/3.6/3.7 Pro exists -- while Flash
# advanced through 3.5 -> 3.6 -> 3.7 (shipped 2026-08-13) on an independent,
# faster cadence; 3.5-flash-lite is the current lite tier. Remaining specialty
# SKUs (image, tts, live/bidi, customtools, imagen, veo, "Cyber") are
# intentionally excluded — add on demand. `gemini-3.1-pro-preview` was tested
# on 2026-08-30 and did not work with the current credential: Google returned
# RESOURCE_EXHAUSTED with a quota of 0. It may simply have no quota, but keep it
# out of the roster until that is verified. Feeds the gemini-clients Terraform
# key (litellm/keys.py) and public-coder-agent's OpenClaw catalog.
# Google explicitly labels these as input/output token limits (checked 2026-10-05):
# https://ai.google.dev/gemini-api/docs/models/gemini-3.7-flash
# https://ai.google.dev/gemini-api/docs/models/gemini-3.5-flash-lite
# These are direct Gemini API declarations, not Antigravity or client budgets.
_GEMINI_LIMITS = TokenLimits(max_input_tokens=1_048_576, max_output_tokens=65_536)

_GEMINI_FLASH = Model(id="gemini-3.7-flash", display_name="Gemini 3.7 Flash", reasoning=True, limits=_GEMINI_LIMITS)
_GEMINI_FLASH_LITE = Model(
    id="gemini-3.5-flash-lite", display_name="Gemini 3.5 Flash-Lite", reasoning=False, limits=_GEMINI_LIMITS
)

# Mistral chat models that accepted a minimal completion with the cluster's API
# key on 2026-08-31. Catalog entries that returned 403 are intentionally
# excluded; account-specific fine-tuned models are excluded as well.
# Copy max_input_tokens/max_output_tokens from each exact `mistral/<id>` entry in:
# https://github.com/BerriAI/litellm/blob/02f61c9c420b9aa9de10ff673098ad7132b78f5b/model_prices_and_context_window.json
# Equal bounds are NOT additive: Mistral requires prompt tokens + requested output
# to fit the context length (https://docs.mistral.ai/api/endpoint/chat).
# These are reviewed catalogue declarations, not measured capacities. Floating aliases
# require an explicit metadata refresh; no runtime catalogue import supplies this pair.
_MISTRAL_MODELS = (
    Model("codestral-2508", limits=TokenLimits(max_input_tokens=128_000, max_output_tokens=128_000)),
    Model("codestral-latest", limits=TokenLimits(max_input_tokens=128_000, max_output_tokens=128_000)),
    Model("magistral-medium-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("magistral-small-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("ministral-14b-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("ministral-14b-2512", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("ministral-8b-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("ministral-8b-2512", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("ministral-3b-latest", limits=TokenLimits(max_input_tokens=131_072, max_output_tokens=131_072)),
    Model("ministral-3b-2512", limits=TokenLimits(max_input_tokens=131_072, max_output_tokens=131_072)),
    Model("mistral-code-fim-latest", limits=TokenLimits(max_input_tokens=128_000, max_output_tokens=128_000)),
    Model("mistral-code-latest", limits=TokenLimits(max_input_tokens=128_000, max_output_tokens=128_000)),
    Model("mistral-medium", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-medium-2604", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-medium-3", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-medium-3-5", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-medium-3.5", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-medium-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-small-2603", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-small-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-vibe-cli-fast", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-vibe-cli-latest", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("mistral-vibe-cli-with-tools", limits=TokenLimits(max_input_tokens=262_144, max_output_tokens=262_144)),
    Model("voxtral-small-2507", limits=TokenLimits(max_input_tokens=32_768, max_output_tokens=32_768)),
    Model("voxtral-small-latest", limits=TokenLimits(max_input_tokens=32_768, max_output_tokens=32_768)),
)

# Gemini embeddings, same key as the chat lineup. Added for OpenClaw memory search,
# whose index needs an embedding backend and had none — see
# docs/personal_agents/findings/harness_behaviour.md F9.
#
# Both are stable and their embedding spaces are **mutually incompatible**: vectors
# from one cannot be compared against the other, so switching a consumer between
# them means re-embedding its whole corpus. Verified against
# ai.google.dev/gemini-api/docs/embeddings (2026-07-30).
#
# gemini-embedding-2 is the current one (8,192 input tokens, multimodal);
# gemini-embedding-001 is text-only with a 2,048-token limit and is kept because it
# is the longer-established route through LiteLLM. Both expose flexible output
# dimensionality (128-3072, recommended 768/1536/3072), selected per request rather
# than per deployment, so neither entry pins a size.
# Input ceilings also match the exact gemini/* entries pinned in
# litellm_metadata.md#gemini-embedding-input-metadata-2026-10-09.
_GEMINI_EMBEDDING_2 = Model("gemini-embedding-2", limits=EmbeddingLimits(max_input_tokens=8192))
_GEMINI_EMBEDDING_001 = Model("gemini-embedding-001", limits=EmbeddingLimits(max_input_tokens=2048))

# Bare, pre-scheme alias of GEMINI_EMBEDDING_2, served until the durable
# OpenClaw index public-coder-agent built under this identity is deliberately rebuilt
# under the prefixed name.
GEMINI_EMBEDDING_COMPAT_ALIAS = _GEMINI_EMBEDDING_2.id


# Canonical route identities. These are the only account/wire/model associations;
# downstream code receives Route objects, not naming ingredients.
OLLAMA_OPENAI = Upstream(Provider.OLLAMA, "openai", "chat", supports_function_calling=True)
OLLAMA_NATIVE = Upstream(Provider.OLLAMA, "ollama_chat", "chat", supports_function_calling=True)
RUGGED_LOCAL_OPENAI = Upstream(Provider.RUGGED_LOCAL, "openai", "chat")

# Candidate models served by rugged's local OpenAI-compatible router with a declared
# 32,768-token budget: 28,672 input plus 4,096 output. These are the request limits
# advertised to LiteLLM, not evidence of a hard request rejection or model capacity.
_RUGGED_LOCAL_LIMITS = TokenLimits(max_input_tokens=28_672, max_output_tokens=4_096)
RUGGED_LOCAL_QWEN3_4B = Route(
    Model("qwen3-4b-instruct-2507-q4-k-m", display_name="Qwen3 4B Instruct 2507 Q4_K_M", limits=_RUGGED_LOCAL_LIMITS),
    RUGGED_LOCAL_OPENAI,
    upstream_model="rugged-qwen3-4b-instruct-2507-q4_K_M",
    reasoning_efforts=("none",),
    default_reasoning_effort="none",
    supports_function_calling=True,
    publish_limits=True,
)
RUGGED_LOCAL_GEMMA4_E4B = Route(
    Model("gemma4-e4b", display_name="Gemma 4 E4B", limits=_RUGGED_LOCAL_LIMITS),
    RUGGED_LOCAL_OPENAI,
    upstream_model="rugged-gemma4-e4b",
    reasoning_efforts=("none",),
    default_reasoning_effort="none",
    supports_function_calling=True,
    publish_limits=True,
)
RUGGED_LOCAL_CANDIDATE_ROUTES = (RUGGED_LOCAL_QWEN3_4B, RUGGED_LOCAL_GEMMA4_E4B)
# A 131,072 context allocation processed 124,005 native tokens without truncation,
# but only one of three exact retrieval codes matched. Keep it separately named and
# experimental until long-context retrieval is reliable.
RUGGED_LOCAL_GEMMA4_E2B_LONG_CONTEXT_EXPERIMENT = Route(
    Model(
        "gemma4-e2b-it-qat-long-128k-experimental",
        display_name="Gemma 4 E2B IT QAT (128K experimental)",
        limits=TokenLimits(max_input_tokens=126_976, max_output_tokens=4_096),
    ),
    RUGGED_LOCAL_OPENAI,
    upstream_model="rugged-gemma4-e2b-it-qat-long-128k-b128",
    reasoning_efforts=("none",),
    default_reasoning_effort="none",
    supports_function_calling=True,
    publish_limits=True,
    timeout=2_400,
    stream_timeout=2_400,
)
RUGGED_LOCAL_EXPERIMENTAL_ROUTES = (RUGGED_LOCAL_GEMMA4_E2B_LONG_CONTEXT_EXPERIMENT,)


@dataclass(frozen=True)
class OllamaRoutes:
    openai: Route
    native: Route


def _ollama_routes(variant: ollama.ChatVariant, *, openai_reasoning_efforts: tuple[str, ...] = ()) -> OllamaRoutes:
    context = variant.num_ctx
    suffix = "1M" if context == 1024 * 1024 else f"{context // 1024}K"
    model = Model(
        id=f"{variant.model.tag.removesuffix(':latest').replace(':', '-')}-{suffix.lower()}",
        display_name=f"{variant.model.display_name} ({suffix})",
    )
    return OllamaRoutes(
        openai=Route(model, OLLAMA_OPENAI, upstream_model=variant.tag, reasoning_efforts=openai_reasoning_efforts),
        native=Route(model, OLLAMA_NATIVE, upstream_model=variant.tag, num_ctx=context),
    )


# TabbyAPI accepts these efforts; its template maps high to Qwen's xhigh.
_QWEN_EFFORTS = ("low", "medium", "high")

TABBYAPI_CHAT = Upstream(Provider.TABBYAPI, "openai", "chat", supports_function_calling=True)
BASALT_CHAT = Upstream(Provider.BASALT, "openai", "chat", supports_function_calling=True)
TABBYAPI_QWEN_STOCK = Route(
    Model("qwen3.8-flash-next-exl3-256k", display_name="Qwen3.8 Flash-Next EXL3 2.68 bpw (256K)", reasoning=True),
    TABBYAPI_CHAT,
    upstream_model="qwen38-exl3-268",
    reasoning_efforts=_QWEN_EFFORTS,
)
TABBYAPI_QWEN_318 = Route(
    Model("qwen3.8-flash-next-exl3-3.18bpw", display_name="Qwen3.8 Flash-Next EXL3 3.18 bpw (256K)", reasoning=True),
    TABBYAPI_CHAT,
    upstream_model="qwen38-exl3-318",
    reasoning_efforts=_QWEN_EFFORTS,
)
TABBYAPI_QWEN_ABLITERATED = Route(
    Model(
        "qwen3.8-flash-next-abliterated", display_name="Qwen3.8 Flash-Next Abliterated (EXL3 2.50 bpw)", reasoning=True
    ),
    TABBYAPI_CHAT,
    upstream_model="qwen38-exl3-250-abliterated",
    reasoning_efforts=_QWEN_EFFORTS,
)

# Qwen's official model card declares a native 1,048,576-token context:
# https://huggingface.co/Qwen/Qwen4-35B-A3B#model-overview
QWEN4_CONTEXT_TOKENS = 1_048_576
# Reserve 32,768 tokens for generation so input and output budgets sum to the model's
# context size while still admitting the measured 1,004,870-token input.
QWEN4_OUTPUT_TOKENS = 32_768
QWEN4_INPUT_TOKENS = QWEN4_CONTEXT_TOKENS - QWEN4_OUTPUT_TOKENS
QWEN4_AUTO_COMPACT_TOKENS = 983_040
QWEN4_35B_A3B = Route(
    Model(
        "qwen4-35b-a3b-exl3-5.13bpw-1m",
        display_name="Qwen4 35B-A3B EXL3 5.13 bpw (1M)",
        limits=TokenLimits(max_input_tokens=QWEN4_INPUT_TOKENS, max_output_tokens=QWEN4_OUTPUT_TOKENS),
        reasoning=True,
    ),
    TABBYAPI_CHAT,
    upstream_model="qwen4-exl3-513",
    reasoning_efforts=("low", "high", "xhigh"),
    default_reasoning_effort="high",
    publish_limits=True,
    timeout=900,
    stream_timeout=900,
)
# Wyrm2 client budgets, with output reserved inside the served context.
# See cluster/docs/inference/runs/2026-12-25_wyrm2_models for the retrieval checks.
BASALT_SHORT_CONTEXT = 131_072
BASALT_ABLITERATED_CONTEXT = 32_768


def _basalt_route(slug: str, name: str, *, context: int, output: int, efforts: tuple[str, ...] = ("high",)) -> Route:
    return Route(
        Model(
            slug,
            display_name=name,
            limits=TokenLimits(max_input_tokens=context - output, max_output_tokens=output),
            reasoning=True,
        ),
        BASALT_CHAT,
        upstream_model=slug,
        reasoning_efforts=efforts,
        default_reasoning_effort=efforts[0],
        publish_limits=True,
        timeout=900,
        stream_timeout=900,
    )


BASALT_QWEN4 = _basalt_route(
    "qwen4-35b-a3b-nvfp4-1m", "Qwen4 35B-A3B NVFP4 (1M)", context=QWEN4_CONTEXT_TOKENS, output=QWEN4_OUTPUT_TOKENS
)
BASALT_MUSE = _basalt_route(
    "muse-glimmer-1.5-30b-nvfp4-128k",
    "Muse Glimmer 1.5 30B NVFP4 (128K)",
    context=BASALT_SHORT_CONTEXT,
    output=16_384,
    efforts=("high", "low"),
)
BASALT_NANO = _basalt_route(
    "mistral-5-nano-mxfp4-128k", "Mistral 5 Nano Preview MXFP4 (128K)", context=BASALT_SHORT_CONTEXT, output=16_384
)
BASALT_NANO_ABLITERATED = _basalt_route(
    "mistral-5-nano-abliterated-mxfp4-32k",
    "Mistral 5 Nano Abliterated MXFP4 (32K)",
    context=BASALT_ABLITERATED_CONTEXT,
    output=8192,
)
BASALT_QWEN4_ABLITERATED = _basalt_route(
    "qwen4-35b-a3b-abliterated-nvfp4-1m",
    "Qwen4 35B-A3B Abliterated NVFP4 (1M)",
    context=QWEN4_CONTEXT_TOKENS,
    output=QWEN4_OUTPUT_TOKENS,
)
BASALT_ROUTES = (BASALT_QWEN4, BASALT_MUSE, BASALT_NANO, BASALT_NANO_ABLITERATED, BASALT_QWEN4_ABLITERATED)

_GPT_OSS_20B_128K = _ollama_routes(ollama.ChatVariant(ollama.GPT_OSS_20B, 128 * 1024))
OLLAMA_GPT_OSS_20B_128K = _GPT_OSS_20B_128K.openai
_GPT_OSS_120B_128K = _ollama_routes(ollama.ChatVariant(ollama.GPT_OSS_120B, 128 * 1024))
_GEMMA4_128K = _ollama_routes(ollama.ChatVariant(ollama.GEMMA4, 128 * 1024))
_OLLAMA_ROUTE_GROUPS = (
    (
        _GPT_OSS_20B_128K.openai,
        _GPT_OSS_20B_128K.native,
        # Park the larger OpenAI exposures: no baked aliases select their num_ctx.
        # Keep native requests and provisioning unchanged; restoration: #9574.
        *(
            _ollama_routes(ollama.ChatVariant(ollama.GPT_OSS_20B, context * 1024)).native
            for context in (256, 512, 1024)
        ),
    ),
    (_GPT_OSS_120B_128K.openai, _GPT_OSS_120B_128K.native),
    (_GEMMA4_128K.openai, _GEMMA4_128K.native),
)
OLLAMA_CHAT_ROUTES = tuple(route for group in _OLLAMA_ROUTE_GROUPS for route in group)
# The proxy historically groups wires within each source; keys interleave wires per
# context. Preserve both output orders while referencing exactly the same objects.
_OLLAMA_PROXY_ROUTES = tuple(
    route
    for group in _OLLAMA_ROUTE_GROUPS
    for upstream in (OLLAMA_OPENAI, OLLAMA_NATIVE)
    for route in group
    if route.upstream == upstream
)

OLLAMA_EMBED = Upstream(Provider.OLLAMA, "ollama", "embed")
OLLAMA_EMBEDDING_ROUTE = Route(
    # Installed GGUF qwen3.context_length, read via /api/show on 2026-10-09;
    # provenance and truncation semantics: litellm_metadata.md#ollama-embedding-input-metadata-2026-10-09.
    # TODO: Verify full-input embedding and the boundary with truncation disabled;
    # this is GGUF-declared context, not tested capacity (batch/EOS limits may be lower).
    Model(
        ollama.QWEN_EMBEDDING.tag.replace(":", "-"),
        limits=EmbeddingLimits(max_input_tokens=ollama.QWEN_EMBEDDING.gguf_context_length),
    ),
    OLLAMA_EMBED,
    upstream_model=ollama.QWEN_EMBEDDING.tag,
    publish_limits=True,
)
TANA_ROUTES = (TANA_SONNET, TANA_OPUS, TANA_HAIKU)
CHATGPT_MESSAGES = Upstream(Provider.CHATGPT, "anthropic", "messages", supports_function_calling=True)
CHATGPT_RESPONSES = Upstream(Provider.CHATGPT, "openai", "responses", supports_function_calling=True)
GPT6_2_ASTRA_MESSAGES = Route(GPT_6_2_ASTRA, CHATGPT_MESSAGES, publish_limits=True)
GPT6_LUNA_MESSAGES = Route(GPT_6_LUNA, CHATGPT_MESSAGES, publish_limits=True)
GPT6_2_SOL_MESSAGES = Route(GPT_6_2_SOL, CHATGPT_MESSAGES, publish_limits=True)
GPT6_1_TERRA_MESSAGES = Route(GPT_6_1_TERRA, CHATGPT_MESSAGES, publish_limits=True)
GPT6_MESSAGES_ROUTES = (GPT6_2_ASTRA_MESSAGES, GPT6_LUNA_MESSAGES, GPT6_2_SOL_MESSAGES, GPT6_1_TERRA_MESSAGES)
CHATGPT_MESSAGES_ROUTES = (GPT6_2_ASTRA_MESSAGES, GPT6_2_SOL_MESSAGES, GPT6_LUNA_MESSAGES, GPT6_1_TERRA_MESSAGES)
GPT6_3_ASTRA_RESPONSES = Route(GPT_6_3_ASTRA, CHATGPT_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS)
GPT6_2_ASTRA_RESPONSES = Route(GPT_6_2_ASTRA, CHATGPT_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS)
GPT6_LUNA_RESPONSES = Route(GPT_6_LUNA, CHATGPT_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS)
GPT6_2_SOL_RESPONSES = Route(GPT_6_2_SOL, CHATGPT_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS)
GPT6_1_TERRA_RESPONSES = Route(GPT_6_1_TERRA, CHATGPT_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS)
GPT6_RESPONSES_ROUTES = (
    GPT6_2_ASTRA_RESPONSES,
    GPT6_LUNA_RESPONSES,
    GPT6_2_SOL_RESPONSES,
    GPT6_1_TERRA_RESPONSES,
    GPT6_3_ASTRA_RESPONSES,
)
CHATGPT_RESPONSES_ROUTES = (
    GPT6_2_ASTRA_RESPONSES,
    GPT6_2_SOL_RESPONSES,
    GPT6_LUNA_RESPONSES,
    GPT6_1_TERRA_RESPONSES,
    GPT6_3_ASTRA_RESPONSES,
)
OPENAI_RESPONSES = Upstream(Provider.OPENAI, "openai", "responses", supports_function_calling=True)

# Direct OpenAI API routes are separate served identities from the matching
# ChatGPT-subscription routes above. The API model pages publish 922K max input and
# 128K max output for GPT-6.2 Astra and Sol. They list only the 1.05M overall context
# window and 128K output ceiling for Terra and Luna, so their input limits remain
# unset rather than inheriting the subscription gateway's different declarations.
# Sources checked 2026-12-08:
# https://developers.openai.com/api/docs/models/gpt-6.2-astra
# https://developers.openai.com/api/docs/models/gpt-6.2-sol
# https://developers.openai.com/api/docs/models/gpt-6.1-terra
# https://developers.openai.com/api/docs/models/gpt-6-luna
_OPENAI_GPT62_LIMITS = TokenLimits(max_input_tokens=922_000, max_output_tokens=128_000)
_OPENAI_GPT62_ASTRA = Model("gpt-6.2-astra", "GPT-6.2 Astra", limits=_OPENAI_GPT62_LIMITS, reasoning=True)
_OPENAI_GPT62_SOL = Model("gpt-6.2-sol", "GPT-6.2 Sol", limits=_OPENAI_GPT62_LIMITS, reasoning=True)
_OPENAI_GPT61_TERRA = Model("gpt-6.1-terra", "GPT-6.1 Terra", reasoning=True)
_OPENAI_GPT6_LUNA = Model("gpt-6-luna", "GPT-6 Luna", reasoning=True)
GPT6_2_ASTRA_OPENAI_RESPONSES = Route(
    _OPENAI_GPT62_ASTRA, OPENAI_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS
)
GPT6_2_SOL_OPENAI_RESPONSES = Route(
    _OPENAI_GPT62_SOL, OPENAI_RESPONSES, publish_limits=True, reasoning_efforts=_CODEX_EFFORTS
)
GPT6_1_TERRA_OPENAI_RESPONSES = Route(_OPENAI_GPT61_TERRA, OPENAI_RESPONSES, reasoning_efforts=_OPENAI_API_EFFORTS)
GPT6_LUNA_OPENAI_RESPONSES = Route(_OPENAI_GPT6_LUNA, OPENAI_RESPONSES, reasoning_efforts=_OPENAI_API_EFFORTS)
OPENAI_API_ROUTES = (
    GPT6_2_ASTRA_OPENAI_RESPONSES,
    GPT6_2_SOL_OPENAI_RESPONSES,
    GPT6_1_TERRA_OPENAI_RESPONSES,
    GPT6_LUNA_OPENAI_RESPONSES,
)
ANTHROPIC_SUBSCRIPTION = Upstream(Provider.ANTHROPIC_MAX20, "anthropic", "messages", supports_function_calling=True)
OPUS_SUBSCRIPTION = Route(
    _SUBSCRIPTION_OPUS, ANTHROPIC_SUBSCRIPTION, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
SONNET_SUBSCRIPTION = Route(
    _SUBSCRIPTION_SONNET, ANTHROPIC_SUBSCRIPTION, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
FABLE_SUBSCRIPTION = Route(
    _SUBSCRIPTION_FABLE, ANTHROPIC_SUBSCRIPTION, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
HAIKU_SUBSCRIPTION = Route(
    _SUBSCRIPTION_HAIKU, ANTHROPIC_SUBSCRIPTION, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
ANTHROPIC_SUBSCRIPTION_ROUTES = (OPUS_SUBSCRIPTION, SONNET_SUBSCRIPTION, FABLE_SUBSCRIPTION, HAIKU_SUBSCRIPTION)
ANTHROPIC_API = Upstream(Provider.ANTHROPIC_API, "anthropic", "messages", supports_function_calling=True)
# Current public Anthropic API models, checked against Anthropic's model overview and
# per-model API documentation on 2026-10-30. These use fixed unversioned API IDs, adaptive
# thinking, all five effort levels, and explicit model-level function calling. Context and
# output limits are Anthropic's published limits, not measured account capacity.
# Sources: https://platform.claude.com/docs/en/models/overview and the model-specific pages.
_ANTHROPIC_API_LIMITS = TokenLimits(max_input_tokens=1_000_000, max_output_tokens=128_000)
OPUS_5_5_API = Route(
    Model("claude-opus-5-5", "Opus 5.5", _ANTHROPIC_API_LIMITS),
    ANTHROPIC_API,
    reasoning_efforts=_ANTHROPIC_5_EFFORTS,
    supports_function_calling=True,
)
SONNET_5_5_API = Route(
    Model("claude-sonnet-5-5", "Sonnet 5.5", _ANTHROPIC_API_LIMITS),
    ANTHROPIC_API,
    reasoning_efforts=_ANTHROPIC_5_EFFORTS,
    supports_function_calling=True,
)
HAIKU_5_5_API = Route(
    Model("claude-haiku-5-5", "Haiku 5.5", _ANTHROPIC_API_LIMITS),
    ANTHROPIC_API,
    reasoning_efforts=_ANTHROPIC_5_EFFORTS,
    supports_function_calling=True,
)
# Fable 5.2 direct-API metadata, checked 2026-11-21:
# https://github.com/BerriAI/litellm/blob/1aec17a7a05b6cd36538801b03eae5d8edb33f9c/model_prices_and_context_window.json
FABLE_5_2_API = Route(
    Model("claude-fable-5-2", "Fable 5.2", _ANTHROPIC_API_LIMITS),
    ANTHROPIC_API,
    reasoning_efforts=_ANTHROPIC_5_EFFORTS,
    supports_function_calling=True,
)
ANTHROPIC_API_ROUTES = (OPUS_5_5_API, SONNET_5_5_API, HAIKU_5_5_API, FABLE_5_2_API)
ANTIGRAVITY_MESSAGES = Upstream(Provider.ANTIGRAVITY, "anthropic", "messages", supports_function_calling=True)
ANTIGRAVITY_OPUS = Route(
    _ANTIGRAVITY_OPUS, ANTIGRAVITY_MESSAGES, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
ANTIGRAVITY_SONNET = Route(
    _ANTIGRAVITY_SONNET, ANTIGRAVITY_MESSAGES, publish_limits=True, reasoning_efforts=_ANTHROPIC_EFFORTS
)
ANTIGRAVITY_GEMINI_FLASH = Route(
    Model(
        id="gemini-3-flash",
        display_name="Gemini 3 Flash",
        reasoning=False,
        limits=TokenLimits(max_input_tokens=1_048_576, max_output_tokens=65_536),
    ),
    ANTIGRAVITY_MESSAGES,
    publish_limits=True,
    reasoning_efforts=_ANTIGRAVITY_GEMINI_EFFORTS,
)
ANTIGRAVITY_GEMINI_FLASH_LITE = Route(
    Model(
        id="gemini-3.5-flash-lite",
        display_name="Gemini 3.5 Flash-Lite",
        reasoning=False,
        limits=TokenLimits(max_input_tokens=1_048_576, max_output_tokens=65_535),
    ),
    ANTIGRAVITY_MESSAGES,
    publish_limits=True,
    reasoning_efforts=_ANTIGRAVITY_GEMINI_EFFORTS,
)
ANTIGRAVITY_GEMINI_38_FLASH_HIGH = Route(
    Model(
        id="gemini-3.8-flash-high",
        display_name="Gemini 3.8 Flash (High)",
        reasoning=True,
        limits=TokenLimits(max_input_tokens=1_048_576, max_output_tokens=65_536),
    ),
    ANTIGRAVITY_MESSAGES,
    publish_limits=True,
    reasoning_efforts=("low", "medium", "high"),
)
# Re-enable `gemini-pro-agent` and `gemini-3.1-pro-low` only after the pinned
# CLIProxyAPI model registry registers those exact Antigravity IDs again and the
# deployed image includes that revision. The staging failure showed that a route
# accepted by LiteLLM can still fail CLIProxyAPI's provider lookup.
# `gemini-3.8-flash-tiered` is a different, unregistered ID; use the exact `-high` ID above.
ANTIGRAVITY_FLASH_IMAGE = Route(
    Model(id="gemini-3.1-flash-image", display_name="Gemini 3.1 Flash Image", reasoning=False), ANTIGRAVITY_MESSAGES
)
ANTIGRAVITY_GPT_OSS_120B_MEDIUM = Route(
    Model(
        id="gpt-oss-120b-medium",
        display_name="GPT-OSS 120B (Medium)",
        reasoning=True,
        limits=TokenLimits(max_input_tokens=131_072, max_output_tokens=32_768),
    ),
    ANTIGRAVITY_MESSAGES,
    publish_limits=True,
)
ANTIGRAVITY_ROUTES = (
    ANTIGRAVITY_OPUS,
    ANTIGRAVITY_SONNET,
    ANTIGRAVITY_GEMINI_FLASH,
    ANTIGRAVITY_GEMINI_FLASH_LITE,
    ANTIGRAVITY_GEMINI_38_FLASH_HIGH,
    ANTIGRAVITY_FLASH_IMAGE,
    ANTIGRAVITY_GPT_OSS_120B_MEDIUM,
)
GROQ_CHAT = Upstream(Provider.GROQ, "groq", "chat", supports_function_calling=True)
# Exact `groq/<id>` input/output entries from the LiteLLM 1.100.1 backup snapshot:
# https://github.com/BerriAI/litellm/blob/1dba17b10ded12ad0021edb453ba2c54e4637928/litellm/model_prices_and_context_window_backup.json
# The 2026-10-05 remote catalogue omits these IDs. Preserve that snapshot's
# last-known metadata explicitly, not a sibling-model guess or availability claim.
GROQ_CHAT_ROUTES = tuple(
    Route(model, GROQ_CHAT, publish_limits=True)
    for model in (
        Model("llama-3.3-70b-versatile", limits=TokenLimits(max_input_tokens=131_072, max_output_tokens=32_768)),
        Model("llama-3.1-8b-instant", limits=TokenLimits(max_input_tokens=131_072, max_output_tokens=131_072)),
    )
)
GROQ_TRANSCRIBE = Upstream(Provider.GROQ, "groq", "transcribe")
GROQ_AUDIO_ROUTES = tuple(
    Route(Model(id), GROQ_TRANSCRIBE, bare_name=True) for id in ("whisper-large-v3", "whisper-large-v3-turbo")
)
GOOGLE_GENERATE = Upstream(Provider.GOOGLE, "gemini", "generate", supports_function_calling=True)
GEMINI_FLASH = Route(_GEMINI_FLASH, GOOGLE_GENERATE, publish_limits=True)
GEMINI_FLASH_LITE = Route(_GEMINI_FLASH_LITE, GOOGLE_GENERATE, publish_limits=True)
GEMINI_ROUTES = (GEMINI_FLASH, GEMINI_FLASH_LITE)
GOOGLE_EMBED = Upstream(Provider.GOOGLE, "gemini", "embed")
GEMINI_EMBEDDING_2 = Route(_GEMINI_EMBEDDING_2, GOOGLE_EMBED, publish_limits=True)
GEMINI_EMBEDDING_001 = Route(_GEMINI_EMBEDDING_001, GOOGLE_EMBED, publish_limits=True)
GEMINI_EMBEDDING_ROUTES = (GEMINI_EMBEDDING_2, GEMINI_EMBEDDING_001)
GEMINI_EMBEDDING_ALIAS = RouteAlias(GEMINI_EMBEDDING_COMPAT_ALIAS, GEMINI_EMBEDDING_2)
MISTRAL_CHAT = Upstream(Provider.MISTRAL, "mistral", "chat", supports_function_calling=True)
MISTRAL_ROUTES = tuple(Route(model, MISTRAL_CHAT, publish_limits=True) for model in _MISTRAL_MODELS)

# Ordered public catalog. Aliases reference routes rather than repeat their upstream
# or metadata. Hidden harness-compatibility aliases are not advertised as model entries.
# Rugged's local routes are served through LiteLLM alongside the other providers.
SERVED_ROUTES: tuple[Route | RouteAlias, ...] = (
    *_OLLAMA_PROXY_ROUTES,
    TABBYAPI_QWEN_STOCK,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    QWEN4_35B_A3B,
    *BASALT_ROUTES,
    *RUGGED_LOCAL_CANDIDATE_ROUTES,
    *RUGGED_LOCAL_EXPERIMENTAL_ROUTES,
    OLLAMA_EMBEDDING_ROUTE,
    # TODO(#9574): Tana limits are unknown for this reverse-engineered gateway.
    # Restore exposure with its key lane/fallback and wrapper only after review.
    # *TANA_ROUTES,
    *CHATGPT_MESSAGES_ROUTES,
    *CHATGPT_RESPONSES_ROUTES,
    *OPENAI_API_ROUTES,
    *ANTHROPIC_SUBSCRIPTION_ROUTES,
    *ANTHROPIC_API_ROUTES,
    *ANTIGRAVITY_ROUTES,
    *GROQ_CHAT_ROUTES,
    *GROQ_AUDIO_ROUTES,
    *GEMINI_ROUTES,
    GEMINI_EMBEDDING_2,
    GEMINI_EMBEDDING_ALIAS,
    GEMINI_EMBEDDING_001,
    *MISTRAL_ROUTES,
)
HIDDEN_ALIASES = (RouteAlias(GPT6_2_ASTRA_RESPONSES.model.id, GPT6_2_ASTRA_RESPONSES),)

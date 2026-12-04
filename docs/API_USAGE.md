# Phlox-GW API Usage

This guide covers the client-facing gateway APIs. Browser and admin configuration is
available through the embedded dashboard.

## Authentication

Phlox-GW gateway endpoints use Phlox-GW API keys, not browser session cookies.

OpenAI-compatible endpoints accept:

```text
Authorization: Bearer pgw-sk-...
```

Anthropic-compatible endpoints accept either:

```text
x-api-key: pgw-sk-...
```

or:

```text
Authorization: Bearer pgw-sk-...
```

Plaintext API keys are shown only once when minted or rotated. The database stores a hash
and the key prefix for identification.

## Connecting Coding Agents And SDKs

The quickest way to connect Claude Code, Codex CLI, or OpenCode is the helper built into
the binary, which checks the connection and starts the agent with the right settings:
`phlox-gw client configure`, then `phlox-gw client run claude`. See
[Connecting Coding Agents With `phlox-gw client`](CLIENT_HELPER.md).

To set a client up by hand, the dashboard's **Connect** view shows ready-to-copy settings
for Claude Code, Codex CLI, OpenCode, Aider, Cline, Continue, the OpenAI and Anthropic
SDKs, and curl. Any signed-in user can open it. It fills the settings in with:

- the gateway address, which you can change if your tools reach the gateway through a
  different host name than your browser does;
- the route you pick from the routes you may call;
- an API key, if you paste one or create one there. The key is kept only in the open
  browser tab. Without a key, the settings show a placeholder.

Commands are shown for macOS and Linux shells or for Windows PowerShell.

What each client needs:

| Client | Gateway API it calls | Base URL to give it |
| --- | --- | --- |
| Claude Code | Anthropic Messages | `http://127.0.0.1:8080/anthropic` |
| Codex CLI | OpenAI Responses | `http://127.0.0.1:8080/v1` |
| OpenCode, Aider, Cline, Continue | OpenAI chat completions | `http://127.0.0.1:8080/v1` |
| OpenAI SDKs | OpenAI chat completions, Responses, embeddings | `http://127.0.0.1:8080/v1` |
| Anthropic SDKs | Anthropic Messages | `http://127.0.0.1:8080/anthropic` |

A route can be used from either API whatever provider it is on, because Phlox-GW
translates requests, streaming, and tool calls between the protocols.

### Claude Code

Claude Code reads its gateway settings from environment variables, which can be kept in
the `env` section of `~/.claude/settings.json`:

```json
{
  "env": {
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:8080/anthropic",
    "ANTHROPIC_AUTH_TOKEN": "pgw-sk-your-key",
    "ANTHROPIC_MODEL": "coding/default",
    "ANTHROPIC_DEFAULT_OPUS_MODEL": "coding/default",
    "ANTHROPIC_DEFAULT_SONNET_MODEL": "coding/default",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "coding/default"
  }
}
```

- `ANTHROPIC_AUTH_TOKEN` takes precedence over a saved Claude account sign-in. Run
  `/status` inside Claude Code to confirm which address and credential it is using.
- The three `ANTHROPIC_DEFAULT_*_MODEL` variables keep Claude Code's built-in model
  aliases and its background tasks on gateway routes. Point
  `ANTHROPIC_DEFAULT_HAIKU_MODEL` at a cheaper route to use it for background tasks.
- Claude Code does not know the context window of a route name it does not recognize and
  assumes a very large one. Set `CLAUDE_CODE_MAX_CONTEXT_TOKENS` to the model's window in
  tokens. The Connect view adds it when the route has a context window configured in
  `Admin -> Models`.

### Codex CLI

Codex calls the Responses API. Add the gateway as a model provider in
`~/.codex/config.toml`, with the top-level keys above any `[section]`:

```toml
model = "coding/default"
model_provider = "phlox-gw"

[model_providers.phlox-gw]
name = "Phlox-GW"
base_url = "http://127.0.0.1:8080/v1"
env_key = "PHLOX_GW_API_KEY"
wire_api = "responses"
```

Codex reads the key from the `PHLOX_GW_API_KEY` environment variable, so the key is not
stored in the file. It warns that it has no model metadata for the route, which is
expected for a route name it does not know.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/v1/models` | List enabled models visible through the OpenAI-compatible surface. |
| `POST` | `/v1/chat/completions` | OpenAI-compatible chat completions for OpenAI-compatible providers and Bedrock routes. |
| `POST` | `/v1/responses` | OpenAI Responses API, stateless, translated to any provider type. |
| `POST` | `/v1/embeddings` | OpenAI-compatible embeddings for models on OpenAI-compatible, Bedrock, and Vertex AI providers. |
| `POST` | `/anthropic/v1/messages` | Anthropic-compatible messages for Anthropic-compatible providers, with streaming and non-streaming translation to OpenAI-compatible and Bedrock routes. |
| `POST` | `/anthropic/v1/messages/count_tokens` | Input token count for an Anthropic Messages request, counted by the provider or estimated by the gateway. |
| `GET` | `/api/health` | Unauthenticated process health check. |

## Model Names

Clients send Phlox-GW route IDs in the `model` field. Route IDs are configured in
`Admin -> Models`.

If a model's route ID is blank, Phlox-GW creates:

```text
provider_id/model_id
```

Example:

```text
local-ollama/gemma4:31b-cloud
```

Administrators can also create stable aliases such as:

```text
chat/default
coding/fast
finance/reasoning
```

See [Model Routing](ROUTING.md) for fallback and weighted-routing behavior.

## List Models

```bash
curl -sS http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer pgw-sk-your-key"
```

Successful response shape:

```json
{
  "object": "list",
  "data": [
    {
      "id": "local-ollama/gemma4:31b-cloud",
      "object": "model",
      "owned_by": "local-ollama",
      "phlox_blocked": false,
      "phlox_blocked_reason": "",
      "phlox_display_name": "Gemma 4 31B",
      "phlox_context_window": 128000
    }
  ]
}
```

The `phlox_` fields are additions to the OpenAI shape. `phlox_blocked` is true when the
calling key cannot use the route right now, for example because of a budget or the key's
model allowlist, and `phlox_blocked_reason` says why. `phlox_context_window` is the
route's context window in tokens, or 0 when none is on record.

## OpenAI-Compatible Chat

```bash
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "local-ollama/gemma4:31b-cloud",
    "messages": [
      { "role": "system", "content": "Be concise." },
      { "role": "user", "content": "What is Phlox-GW?" }
    ]
  }'
```

Phlox-GW forwards the request to the selected upstream route after enforcing key policy,
budgets, rate limits, and provider health.

For OpenAI-compatible upstreams, Phlox-GW rewrites only the `model` field to the configured
upstream model ID. Other request fields are passed through.

For Bedrock routes, Phlox-GW maps the OpenAI-shaped request into Bedrock Converse or
ConverseStream and maps the response back into an OpenAI-compatible shape.

## Streaming Chat

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "chat/default",
    "stream": true,
    "messages": [
      { "role": "user", "content": "Give me a short deployment checklist." }
    ]
  }'
```

Streaming responses are proxied as Server-Sent Events. Disable buffering in reverse
proxies for best results.

When the upstream includes usage metadata, Phlox-GW records that exact usage. When an
OpenAI-compatible text stream omits usage metadata, Phlox-GW estimates text tokens in
memory and records the estimate for chargeback.

## Tool Calls And Images

OpenAI-compatible providers receive tool and image fields as-is.

Bedrock routes support a subset mapped through Bedrock Converse:

- Text chat messages.
- Data URL image inputs where the selected Bedrock model supports images.
- Function tool definitions and tool-call/tool-result round trips where the selected
  Bedrock model supports tools.

Unsupported upstream features fail according to the selected provider's response behavior.

## Anthropic-Compatible Messages

```bash
curl -sS http://127.0.0.1:8080/anthropic/v1/messages \
  -H "x-api-key: pgw-sk-your-key" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "anthropic/claude-sonnet-5-5",
    "max_tokens": 256,
    "messages": [
      { "role": "user", "content": "Explain this gateway in one paragraph." }
    ]
  }'
```

Phlox-GW preserves Anthropic protocol headers such as `anthropic-version` and
`anthropic-beta` when the selected route is backed by an Anthropic-compatible provider.
The model field may also be a Phlox-GW route ID backed by an OpenAI-compatible provider,
such as Ollama, vLLM, LM Studio, OpenRouter, or LiteLLM. In that case Phlox-GW translates
Anthropic Messages requests, tools, tool results, and stream events to OpenAI chat shape
for the upstream call, then returns Anthropic-shaped responses to the client.
Anthropic requests can also target Bedrock routes. Phlox-GW translates the request to
Bedrock Converse or ConverseStream and returns Anthropic-shaped responses to the client.

Streaming Anthropic-compatible responses are proxied when `stream` is `true` and the
selected route is backed by an Anthropic-compatible provider. When the selected route is
backed by an OpenAI-compatible provider, Phlox-GW translates streamed OpenAI chat chunks
to Anthropic `message_start`, `content_block_delta`, `tool_use`, and `message_stop`
events. When the selected route is backed by Bedrock, Phlox-GW translates Bedrock
ConverseStream text and tool-use events to the same Anthropic event shape. Usage is
captured from compatible stream usage events when present, with token estimates used when
upstream providers omit streaming usage.

## Responses API

`POST /v1/responses` accepts OpenAI Responses API requests, which newer OpenAI SDKs and
coding agents use instead of chat completions. Phlox-GW translates each request to a chat
completion and runs it through the same pipeline as `/v1/chat/completions`, so a Responses
client can use a route on any provider type, including Anthropic-compatible and Bedrock
routes, with the same API key policy, budgets, rate limits, guardrails, fallback routing,
and usage accounting.

```bash
curl -sS http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "openai/gpt-5.5",
    "instructions": "Answer in one sentence.",
    "input": "What does an LLM gateway do?"
  }'
```

Set `"stream": true` to receive Responses streaming events (`response.created`,
`response.output_text.delta`, `response.function_call_arguments.delta`,
`response.completed`, and the rest of the text and function-call sequence).

An administrator can instead have a provider's routes send Responses requests to the
provider's own Responses API, which keeps what translation cannot carry; see
[Sent To The Provider's Responses API](#sent-to-the-providers-responses-api) below. The
rest of this section describes the default, translated behavior.

What is supported:

| Request feature | Behavior |
| --- | --- |
| `input` as a string or an array of items | `message`, `function_call`, and `function_call_output` items are translated. `reasoning` items are accepted and ignored. Other item types return `400`. |
| `instructions` | Sent as the system message. |
| Text and image content | `input_text`, `output_text`, and `input_image` with an `image_url`. `input_file` and images by `file_id` return `400`. |
| Function tools and `tool_choice` | Supported, including parallel calls and streamed arguments. |
| Hosted tools such as web search | Dropped from the request, because only OpenAI's own platform can run them. |
| `max_output_tokens`, `temperature`, `top_p`, `parallel_tool_calls`, `reasoning.effort`, `text.format`, `metadata`, `user` | Supported. |
| `previous_response_id`, `conversation`, `background` | Return `400`. The gateway does not store responses, so send the full conversation in `input` on every request. |
| `store` | Accepted and ignored. Responses are never stored, and the response reports `"store": false`. |

Usage is reported in the Responses shape (`input_tokens`, `output_tokens`, and the
cached and reasoning token details). A response cut off by the token limit has
`"status": "incomplete"`. A stream that the provider drops ends with `response.failed`.

To point a coding agent that speaks the Responses API at the gateway, give it the
gateway's `/v1` base URL and a Phlox-GW API key. For example, in the agent's provider
configuration:

```toml
model = "openai/gpt-5.5"
model_provider = "phlox-gw"

[model_providers.phlox-gw]
name = "Phlox-GW"
base_url = "http://127.0.0.1:8080/v1"
env_key = "PHLOX_GW_API_KEY"
wire_api = "responses"
```

### Sent To The Provider's Responses API

When a route's provider has its **Responses API** setting on "Send to the provider's
Responses API", the gateway forwards the request instead of translating it, and returns
the provider's response or event stream as it is. The differences from the table above:

| Request feature | Behavior |
| --- | --- |
| Hosted tools such as web search, file search, and code interpreter | Forwarded. The provider runs them and bills them itself; the gateway accounts for tokens only. |
| `reasoning` items and `include: ["reasoning.encrypted_content"]` | Forwarded in both directions. |
| `previous_response_id`, `conversation` | Forwarded. They need the earlier response to have been stored, so send `"store": true` on the requests you intend to continue from. |
| `store` | `false` unless the request sets it. |
| `background` | Returns `400`. The gateway has no endpoint to fetch a response later. |
| Any other field | Forwarded unchanged, so new provider features work without a gateway release. |
| `model` in the response | The provider's model name, not the route name. |

Only `POST /v1/responses` is served. Retrieving, cancelling, and deleting stored responses
are not. Input and output guardrails, API key policy, budgets, rate limits, and usage
accounting apply. Provider setup is described in the
[Provider Setup Guide](PROVIDERS.md#responses-api).

## Counting Tokens

`POST /anthropic/v1/messages/count_tokens` reports how many input tokens an Anthropic
Messages request would use, without generating anything. Coding agents call it to size a
prompt before sending it.

```bash
curl -sS http://127.0.0.1:8080/anthropic/v1/messages/count_tokens \
  -H "x-api-key: pgw-sk-your-key" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "anthropic/claude-sonnet-5-5",
    "messages": [
      { "role": "user", "content": "Explain this gateway in one paragraph." }
    ]
  }'
```

```json
{ "input_tokens": 17 }
```

The `X-Phlox-GW-Token-Count` response header says where the number came from:

| Value | Meaning |
| --- | --- |
| `provider` | The route is on an Anthropic-compatible provider, which counted the request exactly. |
| `estimated` | Phlox-GW estimated the count. This happens for routes on OpenAI-compatible and Bedrock providers, and when an Anthropic-compatible provider does not offer the endpoint or cannot be reached. |

Counting is not written to the usage ledger and does not count against budgets or rate
limits. The API key must be allowed to use the model, and input guardrails apply because
the prompt is sent to the provider.

## Embeddings

`POST /v1/embeddings` accepts the OpenAI embeddings request shape and routes it to an
embedding model on any of these provider types:

| Provider type | How the model is called |
| --- | --- |
| OpenAI-compatible, including Azure OpenAI and Google Gemini | The request is forwarded as it is. |
| AWS Bedrock | Translated to the model's own request. Amazon Titan Text Embeddings and Cohere Embed models are supported. |
| Google Vertex AI (`vertex`) | Translated to the model's own request. The text embedding models and the Gemini embedding models are supported. |

```bash
curl -sS http://127.0.0.1:8080/v1/embeddings \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "openai/text-embedding-3-small",
    "input": ["First passage to embed", "Second passage to embed"]
  }'
```

Embedding requests pass through the same controls as chat requests: API key allowlists,
budgets, RPM and TPM limits, input guardrails, fallback routes, retries, and provider
health tracking. Usage is recorded in the ledger as input tokens priced at the model's
input cost. When a provider returns no usage, the input is estimated so the request is
not recorded as free.

A model on an Anthropic-compatible provider returns `400`, because that protocol defines
no embeddings call.

### Embedding Models On Bedrock And Vertex AI

Clients use the same request for these models as for any other. The gateway builds the
OpenAI response, including `usage`, from what the provider returns.

| Request field | Behavior |
| --- | --- |
| `input` | A string or a list of up to 2,048 strings. Lists of token IDs return `400`; these models take text. |
| `dimensions` | Sent to models that offer a choice of output size. Models with one output size return `400`. |
| `encoding_format` | `float` and `base64` are both supported. OpenAI SDKs ask for `base64` by default. |
| `input_type` | Optional, Cohere Embed models only: `search_document` (the default), `search_query`, `classification`, or `clustering`. |
| `truncate` | Optional, Cohere Embed models only. Passed to the model. |
| `task_type` | Optional, Vertex AI models called with `predict` only, for example `RETRIEVAL_DOCUMENT` or `RETRIEVAL_QUERY`. Without it, Vertex AI applies its own default. |

`input_type` and `task_type` are not part of the OpenAI API. With an OpenAI SDK, send them
through `extra_body`:

```python
client.embeddings.create(
    model="bedrock/cohere-embed",
    input=["How do I rotate an API key?"],
    extra_body={"input_type": "search_query"},
)
```

Some models take fewer inputs per call than a client may send. The gateway then makes
several provider calls for one request, up to eight at a time, and returns the embeddings
in input order:

| Model | Inputs per provider call |
| --- | --- |
| Amazon Titan Text Embeddings | 1 |
| Cohere Embed | 96 |
| Vertex AI Gemini embedding models | 1 |
| Vertex AI text embedding models | Up to 250, fewer when the texts are long |

One request is one entry in the usage ledger and the request log, and counts once
against requests-per-minute limits, however many provider calls it takes. If any
provider call fails, the request fails with that call's status and message.

Token counts come from the provider where it reports them. Cohere Embed models on Bedrock
may not report one; the gateway then estimates the input.

## Guardrails

Administrators can enable the guardrail policy from `Admin -> Guardrails`. The built-in
plugin detects email addresses, phone numbers, SSNs, credit-card numbers, and common API
key/token patterns in JSON text fields. Administrators can also add any number of
RE2-compatible custom regex patterns. Custom patterns can redact with a pattern-specific
replacement token or block matching content.

Input actions:

- `off`: do not inspect request content.
- `redact`: replace detected values before dispatching to the upstream provider.
- `block`: reject the request before dispatch.

Output actions:

- `off`: do not inspect response content.
- `redact`: replace detected values before returning the response to the client.
- `block`: block non-streaming responses after provider return. Streaming requests are
  rejected while this mode is active because partial streamed output cannot be recalled.

Guardrail inspection happens in memory. Prompt text and response text are still not stored
by default. The admin preview tool sends sample text only to the local preview endpoint and
does not persist it.

## Common Status Codes

| Status | Meaning |
| --- | --- |
| `200` | Request completed or stream started successfully. |
| `400` | Invalid JSON, missing model, or invalid request shape. |
| `401` | Missing, invalid, expired, or revoked API key. |
| `402` | A user, department, or API-key budget is exhausted for a priced model. |
| `403` | The key or user is not allowed to use the requested route. |
| `404` | Unknown enabled model route, depending on endpoint and request shape. Also an unknown path or an unsupported method. |
| `422` | Non-streaming provider output was blocked by a guardrail policy. |
| `429` | Key, user, department, provider, or model rate limit exceeded. |
| `502` | Upstream provider transport or gateway failure. |
| `503` | Provider circuit open or no usable candidate route. |

Provider responses can also pass through provider-specific error details. The request
metadata log stores bounded error text for troubleshooting.

## Usage Accounting

Each gateway request records:

- Request ID.
- User and department snapshot.
- API key ID, prefix, and display name.
- Provider ID and provider type.
- Model route and upstream model ID.
- Protocol, method, endpoint, and streaming flag.
- Status code and bounded error text.
- Input, output, and total tokens.
- Calculated cost.
- Latency, client IP, and user agent.

Prompt text, response text, image bytes, tool contents, API keys, and provider secrets are
not stored by default.

## Using Existing SDKs

Most OpenAI-compatible SDKs can point at Phlox-GW by setting:

```text
base_url = http://127.0.0.1:8080/v1
api_key = pgw-sk-your-key
model = <Phlox-GW route id>
```

Most Anthropic-compatible SDKs can point at:

```text
base_url = http://127.0.0.1:8080/anthropic
api_key = pgw-sk-your-key
model = <Phlox-GW route id>
```

Exact SDK configuration names vary by language and client library.

# Web search tool

`web_search` is a local function tool backed by a separate Responses-native search call. Chat Completions and Responses main models use the same ordinary tool-call/tool-result loop; native search items never enter the main conversation.

## Prerequisites and configuration

Deploy the Responses protocol capability first. Add the intended search model to `model_catalog_entries`; its effective protocol (entry override, otherwise `openai.protocol`) must be `responses`. The Agent validates the model against the startup catalog before becoming ready.

```yaml
openai:
  protocol: chat_completions # the main model and search model may differ

agents:
  confucius:
    tools:
      - webfetch
      - web_search       # explicit per-agent authorization is still required

tools:
  web_search:
    enabled: true
    model: deepseek-v4.1-flash-oai
  timeouts:
    web_search: 90s      # recommended; unset/zero keeps the generic opt-out behavior
```

The model uses its dedicated `base_url`/`api_key` pair when configured. Otherwise the existing user-token/global-key rules apply, without cross-connection fallback. `tools.timeouts.web_search`, turn cancellation, and shutdown cancel the provider stream.

Publish the complete configuration through the normal local-file or Nacos path and restart every Agent replica. There is no hot reload, database migration, or new HTTP API. To roll back, first remove `web_search` from every `agents.*.tools` list, then set `tools.web_search.enabled: false`, publish the resulting complete configuration, and restart every Agent replica. Never disable the tool while an Agent still references it: disabling stops registration, and the remaining reference makes Agent construction fail with an unknown-tool error. Existing ordinary tool-call history remains readable.

## Request and result boundaries

Each invocation sends only the trimmed current query plus fixed search instructions. The sidecar uses native `web_search`, `store: false`, `include: ["web_search_call.action.sources"]`, `max_output_tokens: 4096`, and `max_tool_calls: 1`. It never sends main-session history or `previous_response_id`.

`max_tool_calls` is a protocol hint, **not a hard limit** for the current gateway. Results report the actual number of completed `action.type=search` calls, even when they exceed the hint. Completed `open_page` and `find_in_page` actions do not create search entries or require a query.

```json
{
  "answer": "synthesized final answer",
  "searches": [{"query": "actual provider query", "sources": ["https://example.com"]}],
  "search_count": 1
}
```

- `query`: 1–2000 runes after trimming; unknown argument fields are rejected before any provider call. Provider `action.queries` values are kept in order and joined with newlines; legacy `action.query` is the fallback. An empty normalized provider query is an error.
- `answer`: the last assistant message containing non-empty `output_text`, capped at 100 KiB with UTF-8-safe truncation and a visible marker.
- `sources`: per-search first-seen deduplication, at most 50 URLs total. Only absolute HTTP(S) URLs of at most 4096 bytes are retained; userinfo and other schemes are discarded.
- Success requires at least one completed search and a non-empty final answer. A completed search may legitimately have `sources: []`.

Failures use the existing `{"status":1,"error":"..."}` tool envelope and do not stop independent parallel tools.

## Citations and usage

Search sources are provider-returned discoveries, not verified webpage citations. They do not enter the `cite_sources` ledger. For reviewed internet Markdown, the message request must explicitly set `cite_sources: true` (default false), and the interactive root must fetch the selected URL with `webfetch` in the current turn. The root then submits a complete Markdown draft with `[source-supported value](<fetched URL>)` links. An independent review model checks values, calculations, conversions, source identity and attribution, current-Run membership, and missing citations; tool code subsequently checks only citation syntax and URL safety. The code does not compare values, require verbatim labels, or perform source-existence checks. Approval is model-assisted rather than a deterministic content proof. Sub-agents and scheduled turns do not provide provenance.

The Source Citations prompt is code-managed and injected only when the current interactive root enables the feature. Deployments whose root `system_prompt` still contains the former fixed Source Citations section (including Nacos-managed configuration) must remove that old section; otherwise a disabled turn could still instruct the model to call an unavailable tool. Clients may restore the toggle from the session detail's `cite_sources` boolean, but must send it explicitly on each message; the server never resolves a request from the stored mirror.

Sidecar tokens are **excluded** from `done.usage`, `turn_usage`, and registry-tool usage aggregation. Observe them through raw capture instead: request and terminal response/error rows use `agent = "web_search"`, share the usual `call_id`/`seq`, and retain usage plus actual `search_count`. No new chunk rows are written; credentials, Authorization headers, and rejected URL userinfo are not captured.

## Verification

```bash
go test ./pkg/tool/websearch/ ./pkg/agent/
go test ./test/integration/ -run TestIntegration_WebSearchSidecarWithChatAndResponsesMainModels -count=1
```

The real gateway contract is opt-in and never reads a service config implicitly:

```bash
BLOWBALL_WEB_SEARCH_CONTRACT=1 \
OPENAI_BASE_URL=https://your-gateway.example/v1 \
OPENAI_API_KEY=... \
go test ./pkg/agent/ -run TestResponsesWebSearchGatewayContract -v -count=1
```

It checks the answer, actual queries/sources, actual count, `store: false`, and raw capture. Its log records whether `max_tool_calls: 1` was ignored; that observation is not a hard-count assertion.

package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mizaawa/mewhub/server/internal/vault"
	xproxy "golang.org/x/net/proxy"
)

// UsageEvent reports normalized token and USD consumption for a single upstream
// model request handled by Proxy.
type UsageEvent struct {
	SessionID       string  `json:"session_id"`
	ProviderID      string  `json:"provider_id"`
	ModelID         string  `json:"model_id"`
	InputTokens     int64   `json:"input_tokens"`
	CachedTokens    int64   `json:"cached_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ReasoningTokens int64   `json:"reasoning_tokens"`
	EstimatedUSD    float64 `json:"estimated_usd"`
}

// Proxy is the loopback zero-leak Vault & Protocol Bridge serving OpenAI
// Responses, Chat Completions, Anthropic Messages, Gemini generateContent,
// a built-in /responses/compact fallback, and an MCP proxy.
type Proxy struct {
	store   *vault.Store
	tokens  *vault.TokenManager
	pricing *PricingTable
	onUsage func(UsageEvent)

	baseClient *http.Client
	respCache  *boundedResponseCache
	sigSide    *signatureSideTable

	proxyMu              sync.RWMutex
	defaultUpstreamProxy string
	proxyClients         map[string]*http.Client
	webMCPOpts           WebMCPOptions

	stickyMu  sync.Mutex
	stickyIdx map[string]int

	mcpRateMu  sync.Mutex
	mcpRateWin map[string][]time.Time

	mux *http.ServeMux
}

// NewProxy creates a loopback bridge proxy backed by store and tokens.
func NewProxy(
	store *vault.Store,
	tokens *vault.TokenManager,
	pricingPath string,
	onUsage func(UsageEvent),
) *Proxy {
	p := &Proxy{
		store:   store,
		tokens:  tokens,
		pricing: loadPricingTable(pricingPath),
		onUsage: onUsage,
		baseClient: &http.Client{
			Timeout: 10 * time.Minute,
		},
		respCache:    newBoundedResponseCache(512),
		sigSide:      newSignatureSideTable(1024),
		proxyClients: make(map[string]*http.Client),
		stickyIdx:    make(map[string]int),
		mcpRateWin:   make(map[string][]time.Time),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", p.handleHealthz)
	mux.HandleFunc("GET /p/{provider_id}/v1/models", p.handleModels)
	mux.HandleFunc("POST /p/{provider_id}/v1/responses", p.handleResponses)
	mux.HandleFunc("POST /p/{provider_id}/v1/responses/compact", p.handleCompact)
	mux.HandleFunc("POST /p/{provider_id}/v1/chat/completions", p.handleChatCompletions)
	mux.HandleFunc("POST /p/{provider_id}/v1/messages", p.handleAnthropicMessages)
	mux.HandleFunc("POST /p/{provider_id}/v1/messages/count_tokens", p.handleAnthropicCountTokens)
	mux.HandleFunc("POST /p/{provider_id}/api/event_logging/batch", p.handleEventLoggingBatch)
	mux.HandleFunc("POST /p/{provider_id}/v1beta/models/{model_action}", p.handleGeminiGenerateContent)
	mux.HandleFunc("/mcp/mewhub_web", p.handleBuiltinWebMCP)
	mux.HandleFunc("/mcp/{mcp_id}", p.handleMCP)
	mux.HandleFunc("/mcp/{mcp_id}/{rest...}", p.handleMCP)
	p.mux = mux
	return p
}

// SetDefaultUpstreamProxy configures the fallback outbound proxy URL
// (supporting http://, https://, socks5://, and socks5h:// with optional
// user:pass authentication) used when a provider has no per-provider
// UpstreamProxy set.
func (p *Proxy) SetDefaultUpstreamProxy(proxyURL string) {
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	p.defaultUpstreamProxy = strings.TrimSpace(proxyURL)
}

// Handler returns the HTTP handler for direct use in unit tests.
// It normalizes duplicate and trailing slashes on /p/ provider routes so clients
// configured with a trailing-slash base URL do not receive 301 redirects or 404s
// on POST requests.
func (p *Proxy) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && strings.HasPrefix(r.URL.Path, "/p/") {
			cleaned := normalizeProviderPath(r.URL.Path)
			if cleaned != r.URL.Path {
				u := *r.URL
				u.Path = cleaned
				u.RawPath = ""
				r2 := new(http.Request)
				*r2 = *r
				r2.URL = &u
				p.mux.ServeHTTP(w, r2)
				return
			}
		}
		p.mux.ServeHTTP(w, r)
	})
}

func normalizeProviderPath(p string) string {
	if !strings.Contains(p, "//") && !strings.HasSuffix(p, "/") {
		return p
	}
	var b strings.Builder
	b.Grow(len(p))
	prevSlash := false
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if ch == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(ch)
	}
	s := b.String()
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return s
}

// Start binds an ephemeral loopback listener (127.0.0.1:0) and serves until ctx
// is canceled, returning the bound address (e.g. "127.0.0.1:41234").
func (p *Proxy) Start(ctx context.Context) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("bridge: listen loopback: %w", err)
	}
	srv := &http.Server{
		Handler:           p.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	go func() {
		_ = srv.Serve(ln)
	}()
	return ln.Addr().String(), nil
}

func (p *Proxy) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeScrubbedJSON(w, http.StatusOK, map[string]any{"status": "ok"}, nil)
}

func (p *Proxy) authenticateRequest(r *http.Request) (vault.TokenScope, bool) {
	if p.tokens == nil {
		return vault.TokenScope{}, false
	}
	for _, tok := range extractAuthCandidates(r) {
		if scope, ok := p.tokens.Validate(tok); ok {
			return scope, true
		}
	}
	return vault.TokenScope{}, false
}

func extractAuthCandidates(r *http.Request) []string {
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, existing := range out {
			if existing == v {
				return
			}
		}
		out = append(out, v)
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		add(auth[7:])
	}
	add(r.Header.Get("x-api-key"))
	add(r.Header.Get("x-goog-api-key"))
	return out
}

func extractBearerToken(r *http.Request) string {
	cands := extractAuthCandidates(r)
	if len(cands) == 0 {
		return ""
	}
	return cands[0]
}

func (p *Proxy) newScrubber() *vault.Scrubber {
	if p.store == nil {
		return vault.NewScrubber(nil)
	}
	return vault.NewScrubber(p.store.AllActiveSecrets())
}

func (p *Proxy) handleResponses(w http.ResponseWriter, r *http.Request) {
	scrubber := p.newScrubber()
	scope, providerID, provider, ok := p.authorizeProviderRequest(w, r, scrubber)
	if !ok {
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, "read_body_failed", err.Error(), scrubber)
		return
	}
	var req map[string]any
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBridgeError(w, http.StatusBadRequest, "invalid_json", err.Error(), scrubber)
		return
	}

	// Expand previous_response_id from local bounded history cache into stateless
	// input[] so store:false and non-OpenAI upstreams never break multi-turn chains.
	if prevID := asString(req["previous_response_id"]); prevID != "" {
		if prevItems, found := p.respCache.Get(prevID); found {
			curItems := normalizeInputItems(req["input"])
			merged := make([]any, 0, len(prevItems)+len(curItems))
			merged = append(merged, prevItems...)
			for _, ci := range curItems {
				merged = append(merged, ci)
			}
			req["input"] = merged
		}
		delete(req, "previous_response_id")
	}

	modelID, modelCfg := resolveModelConfig(provider, req)
	stream := asBool(req["stream"], false)

	upstreamResp, kind, kd, freeformTools, ok := p.dispatchUpstream(w, r, scope, providerID, provider, modelCfg, req, stream, scrubber)
	if !ok {
		return
	}
	defer upstreamResp.Body.Close()

	respID, outputItems, usage, transErr := p.runCanonicalTranslator(w, kind, upstreamResp.Body, modelID, kd, freeformTools, stream, scrubber)
	if transErr != nil && !stream {
		writeBridgeError(w, http.StatusBadGateway, "translate_failed", transErr.Error(), scrubber)
		return
	}

	// Cache full turn items for future previous_response_id expansion.
	if respID != "" {
		inItems := normalizeInputItems(req["input"])
		full := make([]any, 0, len(inItems)+len(outputItems))
		for _, it := range inItems {
			full = append(full, it)
		}
		full = append(full, outputItems...)
		p.respCache.Put(respID, full)
	}

	// Record usage & notify callback.
	p.recordUsage(scope, providerID, modelID, usage)
}

func (p *Proxy) buildUpstreamRequest(
	ctx context.Context,
	kind string,
	provider vault.ProviderEntry,
	modelCfg *vault.ModelEntry,
	req map[string]any,
	apiKey string,
	keyDomain string,
	stream bool,
) (*http.Request, map[string]bool, error) {
	modelID := asString(req["model"])
	var (
		targetURL     string
		payload       map[string]any
		freeformTools map[string]bool
	)

	switch kind {
	case "openai_responses":
		path := provider.ResponsesPath
		if strings.TrimSpace(path) == "" {
			path = "/responses"
		}
		targetURL = joinBaseAndPath(provider.BaseURL, path)
		payload = shallowCloneMap(req)
		payload["store"] = false
		if sanitized := sanitizeResponsesInputForUpstream(payload["input"]); sanitized != nil {
			payload["input"] = sanitized
		}
		if reasoning, ok := payload["reasoning"].(map[string]any); ok {
			effort := normalizeOutboundReasoningEffort(asString(reasoning["effort"]))
			if effort == "none" {
				delete(payload, "reasoning")
			} else if effort != "" {
				rClone := shallowCloneMap(reasoning)
				rClone["effort"] = effort
				if asString(rClone["summary"]) == "" {
					rClone["summary"] = "auto"
				}
				payload["reasoning"] = rClone
			}
		} else if effort := normalizeOutboundReasoningEffort(asString(payload["reasoning_effort"])); effort != "" {
			delete(payload, "reasoning_effort")
			if effort == "none" {
				delete(payload, "reasoning")
			} else {
				payload["reasoning"] = map[string]any{
					"effort":  effort,
					"summary": "auto",
				}
			}
		}
		mergeCustomBodies(payload, provider.CustomBodies)
		if modelCfg != nil {
			mergeCustomBodies(payload, modelCfg.CustomBodies)
		}

	case "openai_chat":
		path := provider.ChatPath
		if strings.TrimSpace(path) == "" {
			path = "/chat/completions"
		}
		targetURL = joinBaseAndPath(provider.BaseURL, path)
		payload, freeformTools = buildChatCompletionsRequest(req, provider, modelCfg)

	case "anthropic":
		targetURL = joinBaseAndPath(provider.BaseURL, "/messages")
		payload, freeformTools = buildAnthropicRequest(req, provider, modelCfg, keyDomain)

	case "google":
		action := ":generateContent"
		if stream {
			action = ":streamGenerateContent?alt=sse"
		}
		targetURL = joinBaseAndPath(provider.BaseURL, "/models/"+url.PathEscape(modelID)+action)
		payload, freeformTools = p.buildGeminiRequest(req, provider, modelCfg, keyDomain)

	default:
		return nil, nil, fmt.Errorf("unsupported kind %q", kind)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	if stream {
		upReq.Header.Set("Accept", "text/event-stream")
	}

	// Inject custom non-secret headers, model headers, secret headers, then vendor auth.
	for k, v := range provider.Headers {
		upReq.Header.Set(k, v)
	}
	if modelCfg != nil {
		for k, v := range modelCfg.Headers {
			upReq.Header.Set(k, v)
		}
	}
	for k, v := range provider.SecretHeaders {
		upReq.Header.Set(k, v)
	}

	switch kind {
	case "openai_responses", "openai_chat":
		if apiKey != "" {
			upReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
	case "anthropic":
		upReq.Header.Set("anthropic-version", anthropicAPIVersion)
		if apiKey != "" {
			upReq.Header.Set("x-api-key", apiKey)
		}
	case "google":
		if apiKey != "" {
			if provider.Vertex {
				upReq.Header.Set("Authorization", "Bearer "+apiKey)
			} else {
				upReq.Header.Set("x-goog-api-key", apiKey)
			}
		}
	}

	return upReq, freeformTools, nil
}

func (p *Proxy) passthroughResponsesStream(
	w http.ResponseWriter,
	upstreamBody io.Reader,
	scrubber *vault.Scrubber,
) (respID string, outputItems []any, usage UsageEvent, err error) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	err = readSSEStream(upstreamBody, func(frame sseFrame) error {
		scrubbedData := string(scrubber.ScrubBytes([]byte(frame.Data)))
		if frame.Event != "" {
			_, _ = fmt.Fprintf(w, "event: %s\n", frame.Event)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", scrubbedData)
		if flusher != nil {
			flusher.Flush()
		}

		// Parse completed event for usage & response cache.
		if frame.Event == "response.completed" || strings.Contains(frame.Data, `"response.completed"`) {
			var ev map[string]any
			if json.Unmarshal([]byte(frame.Data), &ev) == nil {
				if resp, ok := ev["response"].(map[string]any); ok {
					respID = asString(resp["id"])
					if out, ok := resp["output"].([]any); ok {
						outputItems = out
					}
					if u, ok := resp["usage"].(map[string]any); ok {
						extractResponsesUsage(u, &usage)
					}
				}
			}
		}
		return nil
	})
	return respID, outputItems, usage, err
}

func (p *Proxy) passthroughResponsesJSON(
	w http.ResponseWriter,
	raw []byte,
	scrubber *vault.Scrubber,
) (respID string, outputItems []any, usage UsageEvent, err error) {
	var resp map[string]any
	if json.Unmarshal(raw, &resp) == nil {
		respID = asString(resp["id"])
		if out, ok := resp["output"].([]any); ok {
			outputItems = out
		}
		if u, ok := resp["usage"].(map[string]any); ok {
			extractResponsesUsage(u, &usage)
		}
	}
	cleaned := scrubber.ScrubBytes(raw)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cleaned)
	return respID, outputItems, usage, nil
}

// handleCompact implements POST /p/{provider_id}/v1/responses/compact as a
// built-in fallback compactor (preventing openai/codex#62809 infinite loops on
// third-party providers that lack remote compaction).
func (p *Proxy) handleCompact(w http.ResponseWriter, r *http.Request) {
	scrubber := p.newScrubber()
	scope, ok := p.authenticateRequest(r)
	if !ok {
		writeBridgeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MewHub session token", scrubber)
		return
	}
	if err := p.tokens.CheckBudget(scope.SessionID); err != nil {
		writeBridgeError(w, http.StatusPaymentRequired, "mewhub_budget_exceeded", err.Error(), scrubber)
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, "read_body_failed", err.Error(), scrubber)
		return
	}
	var req map[string]any
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBridgeError(w, http.StatusBadRequest, "invalid_json", err.Error(), scrubber)
		return
	}

	items := normalizeInputItems(req["input"])
	compacted, estIn, estOut := compactConversationItems(items, asString(req["instructions"]))

	respObj := map[string]any{
		"id":         newID("resp_cmp"),
		"object":     "response.compaction",
		"created_at": time.Now().Unix(),
		"model":      asString(req["model"]),
		"output":     compacted,
		"usage": map[string]any{
			"input_tokens":  estIn,
			"output_tokens": estOut,
			"total_tokens":  estIn + estOut,
		},
	}
	writeScrubbedJSON(w, http.StatusOK, respObj, scrubber)
}

func compactConversationItems(items []map[string]any, instructions string) ([]any, int64, int64) {
	const keepTail = 6
	var totalChars int
	for _, it := range items {
		b, _ := json.Marshal(it)
		totalChars += len(b)
	}
	estIn := int64(totalChars/4 + 1)

	if len(items) <= keepTail {
		out := make([]any, 0, len(items))
		for _, it := range items {
			out = append(out, it)
		}
		return out, estIn, estIn
	}

	older := items[:len(items)-keepTail]
	recent := items[len(items)-keepTail:]

	var summary strings.Builder
	summary.WriteString("[MewHub Context Compaction Summary]\n")
	if strings.TrimSpace(instructions) != "" {
		summary.WriteString("Active goal context preserved.\n")
	}
	summary.WriteString(fmt.Sprintf("Compacted %d earlier turn items:\n", len(older)))
	for i, it := range older {
		if summary.Len() > 3200 {
			summary.WriteString(fmt.Sprintf("... (%d additional older items omitted)\n", len(older)-i))
			break
		}
		role := asString(it["role"])
		t := asString(it["type"])
		snippet := ""
		switch t {
		case "function_call", "custom_tool_call":
			snippet = fmt.Sprintf("called tool %s", asString(it["name"]))
		case "function_call_output", "custom_tool_call_output":
			snippet = truncateRunes(stringifyOutput(it["output"]), 140)
		case "reasoning":
			snippet = truncateRunes(extractReasoningText(it), 120)
		default:
			snippet = truncateRunes(extractPlainText(it["content"]), 180)
		}
		if snippet == "" {
			continue
		}
		label := role
		if label == "" {
			label = t
		}
		summary.WriteString(fmt.Sprintf("- [%s] %s\n", label, strings.ReplaceAll(snippet, "\n", " ")))
	}

	summaryText := summary.String()
	out := make([]any, 0, len(recent)+1)
	out = append(out, map[string]any{
		"id":     newID("msg_cmp"),
		"type":   "message",
		"role":   "assistant",
		"status": "completed",
		"content": []map[string]any{
			{
				"type":        "output_text",
				"text":        summaryText,
				"annotations": []any{},
			},
		},
	})
	for _, it := range recent {
		out = append(out, it)
	}
	outBytes, _ := json.Marshal(out)
	estOut := int64(len(outBytes)/4 + 1)
	return out, estIn, estOut
}

// handleMCP proxies ANY /mcp/{mcp_id} requests outside the sandbox, injecting
// real MCPEntry.Headers and enforcing MCPEntry.DisabledTools on tools/list and
// tools/call.
func (p *Proxy) handleMCP(w http.ResponseWriter, r *http.Request) {
	scrubber := p.newScrubber()
	scope, ok := p.authenticateRequest(r)
	if !ok {
		writeBridgeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MewHub session token", scrubber)
		return
	}
	if !p.allowMCPRate(scope.SessionID) {
		writeBridgeError(w, http.StatusTooManyRequests, "mcp_rate_limited", "session MCP request rate limit exceeded", scrubber)
		return
	}

	mcpID := r.PathValue("mcp_id")
	if p.store == nil {
		writeBridgeError(w, http.StatusServiceUnavailable, "vault_unavailable", "vault store is not initialized", scrubber)
		return
	}
	mcp, ok := p.store.GetMCP(mcpID)
	if !ok {
		writeBridgeError(w, http.StatusNotFound, "mcp_not_found", fmt.Sprintf("mcp %q not found", mcpID), scrubber)
		return
	}
	if !mcp.Enabled {
		writeBridgeError(w, http.StatusForbidden, "mcp_disabled", fmt.Sprintf("mcp %q is disabled", mcpID), scrubber)
		return
	}

	disabledSet := make(map[string]bool, len(mcp.DisabledTools))
	for _, dt := range mcp.DisabledTools {
		disabledSet[strings.TrimSpace(dt)] = true
	}

	var reqBody []byte
	var rpcMethod string
	if r.Body != nil {
		var err error
		reqBody, err = io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			writeBridgeError(w, http.StatusBadRequest, "read_body_failed", err.Error(), scrubber)
			return
		}
		if len(reqBody) > 0 {
			var rpc map[string]any
			if json.Unmarshal(reqBody, &rpc) == nil {
				rpcMethod = asString(rpc["method"])
				if rpcMethod == "tools/call" && len(disabledSet) > 0 {
					if params, ok := rpc["params"].(map[string]any); ok {
						toolName := asString(params["name"])
						if disabledSet[toolName] {
							writeScrubbedJSON(w, http.StatusOK, map[string]any{
								"jsonrpc": "2.0",
								"id":      rpc["id"],
								"error": map[string]any{
									"code":    -32601,
									"message": fmt.Sprintf("tool %q is disabled by MewHub MCP policy", toolName),
								},
							}, scrubber)
							return
						}
					}
				}
			}
		}
	}

	targetURL := mcp.URL
	if rest := r.PathValue("rest"); rest != "" {
		targetURL = joinBaseAndPath(mcp.URL, "/"+rest)
	}
	if r.URL.RawQuery != "" {
		if strings.Contains(targetURL, "?") {
			targetURL += "&" + r.URL.RawQuery
		} else {
			targetURL += "?" + r.URL.RawQuery
		}
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(reqBody))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, "invalid_mcp_url", err.Error(), scrubber)
		return
	}
	// Copy safe headers while stripping MewHub pseudo-token Authorization.
	for k, vals := range r.Header {
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Host") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	// Inject real MCP credentials outside sandbox.
	for k, v := range mcp.Headers {
		upReq.Header.Set(k, v)
	}

	resp, err := p.baseClient.Do(upReq)
	if err != nil {
		writeBridgeError(w, http.StatusBadGateway, "mcp_upstream_error", err.Error(), scrubber)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	isSSE := strings.Contains(strings.ToLower(ct), "text/event-stream")

	for k, vals := range resp.Header {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}

	if isSSE {
		w.WriteHeader(resp.StatusCode)
		flusher, _ := w.(http.Flusher)
		_ = readSSEStream(resp.Body, func(frame sseFrame) error {
			data := frame.Data
			if rpcMethod == "tools/list" && len(disabledSet) > 0 {
				if filtered, ok := filterMCPToolsListJSON([]byte(data), disabledSet); ok {
					data = string(filtered)
				}
			}
			scrubbed := scrubber.ScrubBytes([]byte(data))
			if frame.Event != "" {
				_, _ = fmt.Fprintf(w, "event: %s\n", frame.Event)
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", scrubbed)
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
		return
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		writeBridgeError(w, http.StatusBadGateway, "mcp_read_error", err.Error(), scrubber)
		return
	}
	if rpcMethod == "tools/list" && len(disabledSet) > 0 {
		if filtered, ok := filterMCPToolsListJSON(rawResp, disabledSet); ok {
			rawResp = filtered
		}
	}
	cleaned := scrubber.ScrubBytes(rawResp)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(cleaned)
}

func filterMCPToolsListJSON(raw []byte, disabled map[string]bool) ([]byte, bool) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false
	}
	result, ok := doc["result"].(map[string]any)
	if !ok {
		return nil, false
	}
	tools, ok := result["tools"].([]any)
	if !ok {
		return nil, false
	}
	kept := make([]any, 0, len(tools))
	for _, rt := range tools {
		tm, ok := rt.(map[string]any)
		if !ok {
			kept = append(kept, rt)
			continue
		}
		if disabled[asString(tm["name"])] {
			continue
		}
		kept = append(kept, rt)
	}
	result["tools"] = kept
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, false
	}
	return out, true
}

func (p *Proxy) allowMCPRate(sessionID string) bool {
	const (
		maxReqPerMinute = 120
		window          = time.Minute
	)
	now := time.Now()
	cutoff := now.Add(-window)

	p.mcpRateMu.Lock()
	defer p.mcpRateMu.Unlock()

	ts := p.mcpRateWin[sessionID]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= maxReqPerMinute {
		p.mcpRateWin[sessionID] = kept
		return false
	}
	p.mcpRateWin[sessionID] = append(kept, now)
	return true
}

func (p *Proxy) stickyKeyIndex(sessionID, providerID string, keyCount int) int {
	if keyCount <= 1 {
		return 0
	}
	p.stickyMu.Lock()
	defer p.stickyMu.Unlock()
	idx := p.stickyIdx[sessionID+":"+providerID]
	if idx < 0 || idx >= keyCount {
		idx = 0
	}
	return idx
}

func (p *Proxy) setStickyKeyIndex(sessionID, providerID string, idx int) {
	p.stickyMu.Lock()
	defer p.stickyMu.Unlock()
	p.stickyIdx[sessionID+":"+providerID] = idx
}

func (p *Proxy) clientForProvider(provider vault.ProviderEntry) *http.Client {
	rawProxy := strings.TrimSpace(provider.UpstreamProxy)
	p.proxyMu.RLock()
	if rawProxy == "" {
		rawProxy = p.defaultUpstreamProxy
	}
	if rawProxy == "" {
		p.proxyMu.RUnlock()
		return p.baseClient
	}
	if cached, ok := p.proxyClients[rawProxy]; ok {
		p.proxyMu.RUnlock()
		return cached
	}
	p.proxyMu.RUnlock()

	client, err := buildProxyClient(rawProxy)
	if err != nil {
		return p.baseClient
	}

	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	if existing, ok := p.proxyClients[rawProxy]; ok {
		client.CloseIdleConnections()
		return existing
	}
	if p.proxyClients == nil {
		p.proxyClients = make(map[string]*http.Client)
	}
	p.proxyClients[rawProxy] = client
	return client
}

func buildProxyClient(rawURL string) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("bridge: parse proxy url: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme == "" || strings.TrimSpace(u.Host) == "" {
		return nil, fmt.Errorf("bridge: proxy url missing scheme or host")
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	switch scheme {
	case "http", "https":
		tr.Proxy = http.ProxyURL(u)
	case "socks5", "socks5h":
		var auth *xproxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &xproxy.Auth{
				User:     u.User.Username(),
				Password: pw,
			}
		}
		addr := u.Host
		if u.Port() == "" {
			addr = net.JoinHostPort(u.Hostname(), "1080")
		}
		baseDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		dialer, err := xproxy.SOCKS5("tcp", addr, auth, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("bridge: create socks5 dialer: %w", err)
		}
		// Never let ambient HTTP_PROXY env vars override an explicit SOCKS5 proxy.
		tr.Proxy = nil
		if ctxDialer, ok := dialer.(xproxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
				return dialer.Dial(network, address)
			}
		}
	default:
		return nil, fmt.Errorf("bridge: unsupported proxy scheme %q", scheme)
	}

	return &http.Client{
		Transport: tr,
		Timeout:   10 * time.Minute,
	}, nil
}

func normalizeProviderKind(provider vault.ProviderEntry) string {
	k := strings.ToLower(strings.TrimSpace(provider.Kind))
	if provider.Vertex {
		return "google"
	}
	switch k {
	case "google", "gemini", "vertex":
		return "google"
	case "anthropic", "claude":
		return "anthropic"
	case "openai_responses", "responses":
		return "openai_responses"
	case "openai_chat", "chat":
		return "openai_chat"
	case "openai", "openrouter", "deepseek", "zhipu", "moonshot", "dashscope", "volc", "siliconflow", "xai", "azure", "custom":
		if provider.UseResponsesAPI {
			return "openai_responses"
		}
		return "openai_chat"
	default:
		if provider.UseResponsesAPI {
			return "openai_responses"
		}
		return "openai_chat"
	}
}

func shouldFailoverStatus(code int) bool {
	return code == http.StatusUnauthorized ||
		code == http.StatusPaymentRequired ||
		code == http.StatusTooManyRequests ||
		code >= 500
}

func extractResponsesUsage(u map[string]any, dst *UsageEvent) {
	if v := asInt64(u["input_tokens"]); v > 0 {
		dst.InputTokens = v
	}
	if v := asInt64(u["output_tokens"]); v > 0 {
		dst.OutputTokens = v
	}
	if d, ok := u["input_tokens_details"].(map[string]any); ok {
		if v := asInt64(d["cached_tokens"]); v > 0 {
			dst.CachedTokens = v
		}
	}
	if d, ok := u["output_tokens_details"].(map[string]any); ok {
		if v := asInt64(d["reasoning_tokens"]); v > 0 {
			dst.ReasoningTokens = v
		}
	}
}

func writeBridgeError(w http.ResponseWriter, status int, code, msg string, scrubber *vault.Scrubber) {
	writeScrubbedJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"type":    code,
			"message": msg,
		},
	}, scrubber)
}

func normalizeInputItems(raw any) []map[string]any {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []map[string]any{{"type": "message", "role": "user", "content": v}}
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, elem := range v {
			if m, ok := elem.(map[string]any); ok {
				out = append(out, m)
			} else if s, ok := elem.(string); ok {
				out = append(out, map[string]any{"type": "message", "role": "user", "content": s})
			}
		}
		return out
	default:
		return nil
	}
}

// sanitizeResponsesInputForUpstream drops reasoning items carrying foreign
// MewHub signature envelopes (Anthropic/Gemini) or lacking both id and
// encrypted_content, which OpenAI Responses rejects with 400 when store=false.
func sanitizeResponsesInputForUpstream(raw any) any {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []any
	for i, elem := range items {
		m, isMap := elem.(map[string]any)
		drop := false
		if isMap && asString(m["type"]) == "reasoning" {
			enc := asString(m["encrypted_content"])
			id := asString(m["id"])
			if strings.HasPrefix(enc, sigEnvelopePrefix) || (enc == "" && id == "") {
				drop = true
			}
		}
		if drop {
			if out == nil {
				out = make([]any, 0, len(items)-1)
				out = append(out, items[:i]...)
			}
			continue
		}
		if out != nil {
			out = append(out, elem)
		}
	}
	if out == nil {
		return nil
	}
	return out
}

func extractReasoningText(item map[string]any) string {
	if s := asString(item["text"]); s != "" {
		return s
	}
	switch summary := item["summary"].(type) {
	case []any:
		var b strings.Builder
		for _, elem := range summary {
			if m, ok := elem.(map[string]any); ok {
				if txt := asString(m["text"]); txt != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(txt)
				}
			}
		}
		return b.String()
	case []map[string]any:
		var b strings.Builder
		for _, m := range summary {
			if txt := asString(m["text"]); txt != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(txt)
			}
		}
		return b.String()
	}
	return ""
}

func extractPlainText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, raw := range c {
			if m, ok := raw.(map[string]any); ok {
				if txt := asString(m["text"]); txt != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(txt)
				}
			}
		}
		return b.String()
	case []map[string]any:
		var b strings.Builder
		for _, m := range c {
			if txt := asString(m["text"]); txt != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(txt)
			}
		}
		return b.String()
	default:
		return ""
	}
}

func stringifyOutput(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case nil:
		return ""
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(b)
	}
}

func parseJSONObjectOrEmpty(s string) map[string]any {
	s = strings.TrimSpace(s)
	if s == "" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func parseDataURI(uri string) (mediaType, b64 string, ok bool) {
	if !strings.HasPrefix(uri, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, "data:")
	meta, data, found := strings.Cut(rest, ",")
	if !found {
		return "", "", false
	}
	if !strings.HasSuffix(meta, ";base64") {
		return "", "", false
	}
	return strings.TrimSuffix(meta, ";base64"), data, true
}

func isHostedOpenAITool(toolType string) bool {
	switch strings.ToLower(strings.TrimSpace(toolType)) {
	case "web_search", "web_search_preview", "web_search_preview_2025_03_11", "image_generation", "code_interpreter", "file_search":
		return true
	default:
		return false
	}
}

func mergeCustomBodies(dst map[string]any, custom map[string]any) {
	for k, v := range custom {
		if v == nil {
			delete(dst, k)
		} else {
			dst[k] = v
		}
	}
}

func shallowCloneMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func joinBaseAndPath(base, suffix string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if suffix == "" {
		return base
	}
	if !strings.HasPrefix(suffix, "/") {
		suffix = "/" + suffix
	}
	return base + suffix
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asBool(v any, fallback bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return fallback
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	default:
		return 0
	}
}

func normalizeOutboundReasoningEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "ultra":
		return "xhigh"
	case "middle", "moddle":
		return "medium"
	default:
		return normalizeReasoningEffort(effort)
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

var _ = errors.Is

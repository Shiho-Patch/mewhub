package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mizaawa/mewhub/server/internal/vault"
)

const (
	defaultWebMCPProtocolVersion = "2025-03-26"
	builtinWebMCPVersion         = "2.5.0"
	defaultWebSearchResults      = 5
	maxWebSearchResults          = 10
	defaultWebFetchMaxChars      = 12000
	maxWebFetchMaxChars          = 40000
	minWebFetchMaxChars          = 200
	maxWebFetchBodyBytes         = 4 << 20
	webMCPUserAgent              = "Mozilla/5.0 (compatible; MewHubWebMCP/2.5.0)"

	defaultDuckDuckGoEndpoint = "https://html.duckduckgo.com/html/"
	defaultTavilyEndpoint     = "https://api.tavily.com/search"
	defaultExaEndpoint        = "https://api.exa.ai/search"
	defaultBraveEndpoint      = "https://api.search.brave.com/res/v1/web/search"
	defaultSerperEndpoint     = "https://google.serper.dev/search"
	defaultBingEndpoint       = "https://api.bing.microsoft.com/v7.0/search"
	defaultOpenAlexEndpoint   = "https://api.openalex.org/works"
	defaultArxivEndpoint      = "https://export.arxiv.org/api/query"
	defaultCrossrefEndpoint   = "https://api.crossref.org/works"
	defaultSemanticEndpoint   = "https://api.semanticscholar.org/graph/v1/paper/search"
)

// WebMCPOptions overrides upstream endpoints and HTTP client behavior for the
// built-in /mcp/mewhub_web server (used by offline unit tests).
type WebMCPOptions struct {
	HTTPClient         *http.Client
	AllowPrivateFetch  bool
	DuckDuckGoEndpoint string
	TavilyEndpoint     string
	ExaEndpoint        string
	BraveEndpoint      string
	SerperEndpoint     string
	BingEndpoint       string
	OpenAlexEndpoint   string
	ArxivEndpoint      string
	CrossrefEndpoint   string
	SemanticEndpoint   string
}

// SetWebMCPOptions configures optional endpoint/client overrides for /mcp/mewhub_web.
func (p *Proxy) SetWebMCPOptions(opts WebMCPOptions) {
	p.proxyMu.Lock()
	defer p.proxyMu.Unlock()
	p.webMCPOpts = opts
}

func (p *Proxy) getWebMCPOptions() WebMCPOptions {
	p.proxyMu.RLock()
	defer p.proxyMu.RUnlock()
	return p.webMCPOpts
}

type webSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
	Source  string `json:"source,omitempty"`
}

type academicPaperResult struct {
	Source    string   `json:"source"`
	Title     string   `json:"title"`
	Authors   []string `json:"authors,omitempty"`
	Year      int      `json:"year,omitempty"`
	Venue     string   `json:"venue,omitempty"`
	DOI       string   `json:"doi,omitempty"`
	Citations int      `json:"citations,omitempty"`
	URL       string   `json:"url,omitempty"`
	PDFURL    string   `json:"pdf_url,omitempty"`
	Abstract  string   `json:"abstract,omitempty"`
}

func (p *Proxy) handleBuiltinWebMCP(w http.ResponseWriter, r *http.Request) {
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

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Allow", "POST, DELETE")
		writeBridgeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET is not supported on /mcp/mewhub_web; use POST", scrubber)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
		// Handled below.
	default:
		w.Header().Set("Allow", "POST, DELETE")
		writeBridgeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "unsupported HTTP method", scrubber)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, "read_body_failed", err.Error(), scrubber)
		return
	}
	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &rpc); err != nil {
		writeScrubbedJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      nil,
			"error": map[string]any{
				"code":    -32700,
				"message": "parse error: " + err.Error(),
			},
		}, scrubber)
		return
	}

	isNotification := len(bytes.TrimSpace(rpc.ID)) == 0 || bytes.Equal(bytes.TrimSpace(rpc.ID), []byte("null"))
	if rpc.Method == "notifications/initialized" || (strings.HasPrefix(rpc.Method, "notifications/") && isNotification) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	replyResult := func(result any) {
		writeScrubbedJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result":  result,
		}, scrubber)
	}
	replyError := func(code int, msg string) {
		writeScrubbedJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"error": map[string]any{
				"code":    code,
				"message": msg,
			},
		}, scrubber)
	}

	switch rpc.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(rpc.Params, &params)
		protoVer := strings.TrimSpace(params.ProtocolVersion)
		if protoVer == "" {
			protoVer = defaultWebMCPProtocolVersion
		}
		replyResult(map[string]any{
			"protocolVersion": protoVer,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "mewhub_web",
				"version": builtinWebMCPVersion,
			},
		})

	case "ping":
		replyResult(map[string]any{})

	case "tools/list":
		replyResult(map[string]any{
			"tools": builtinWebMCPToolsList(),
		})

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(rpc.Params, &params); err != nil {
			replyError(-32602, "invalid params: "+err.Error())
			return
		}
		if params.Arguments == nil {
			params.Arguments = map[string]any{}
		}
		text, toolErr := p.callBuiltinWebTool(r.Context(), params.Name, params.Arguments)
		if toolErr != nil {
			replyResult(map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": toolErr.Error()},
				},
				"isError": true,
			})
			return
		}
		replyResult(map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
			"isError": false,
		})

	default:
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		replyError(-32601, fmt.Sprintf("method %q not found", rpc.Method))
	}
}

func builtinWebMCPToolsList() []map[string]any {
	return []map[string]any{
		{
			"name":        "web_search",
			"description": "Search the web using the configured search provider (Tavily, Exa, Brave, Serper, SearXNG, Bing, custom URL) with zero-config DuckDuckGo fallback.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "Search query string.",
					},
					"max_results": map[string]any{
						"type":        "integer",
						"description": "Maximum number of results to return (1-10, default 5).",
						"minimum":     1,
						"maximum":     10,
					},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "web_fetch",
			"description": "Fetch an HTTP/HTTPS web page and extract its readable text and title.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"description": "HTTP or HTTPS URL to fetch.",
					},
					"max_chars": map[string]any{
						"type":        "integer",
						"description": "Maximum number of extracted text characters (default 12000, max 40000).",
						"minimum":     200,
						"maximum":     40000,
					},
				},
				"required": []string{"url"},
			},
		},
		{
			"name":        "academic_search",
			"description": "Search academic literature across OpenAlex, arXiv, Crossref, and Semantic Scholar returning titles, authors, year, venue, DOI, citations, URL/PDF, and abstracts.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "Academic search query string.",
					},
					"source": map[string]any{
						"type":        "string",
						"description": "Data source to query (default auto).",
						"enum":        []string{"auto", "openalex", "arxiv", "crossref", "semantic_scholar"},
					},
					"max_results": map[string]any{
						"type":        "integer",
						"description": "Maximum number of papers to return (1-10, default 5).",
						"minimum":     1,
						"maximum":     10,
					},
				},
				"required": []string{"query"},
			},
		},
	}
}

func (p *Proxy) callBuiltinWebTool(ctx context.Context, name string, args map[string]any) (string, error) {
	switch name {
	case "web_search":
		query := strings.TrimSpace(asString(args["query"]))
		if query == "" {
			return "", errors.New("query is required")
		}
		maxRes := clampInt(int(asInt64(args["max_results"])), defaultWebSearchResults, 1, maxWebSearchResults)
		results, engineUsed, err := p.runWebSearch(ctx, query, maxRes)
		if err != nil {
			return "", err
		}
		raw, _ := json.MarshalIndent(map[string]any{
			"query":   query,
			"engine":  engineUsed,
			"count":   len(results),
			"results": results,
		}, "", "  ")
		return string(raw), nil

	case "web_fetch":
		targetURL := strings.TrimSpace(asString(args["url"]))
		if targetURL == "" {
			return "", errors.New("url is required")
		}
		maxChars := clampInt(int(asInt64(args["max_chars"])), defaultWebFetchMaxChars, minWebFetchMaxChars, maxWebFetchMaxChars)
		res, err := p.runWebFetch(ctx, targetURL, maxChars)
		if err != nil {
			return "", err
		}
		raw, _ := json.MarshalIndent(res, "", "  ")
		return string(raw), nil

	case "academic_search":
		query := strings.TrimSpace(asString(args["query"]))
		if query == "" {
			return "", errors.New("query is required")
		}
		source := strings.ToLower(strings.TrimSpace(asString(args["source"])))
		if source == "" {
			source = "auto"
		}
		maxRes := clampInt(int(asInt64(args["max_results"])), defaultWebSearchResults, 1, maxWebSearchResults)
		papers, sourceUsed, err := p.runAcademicSearch(ctx, query, source, maxRes)
		if err != nil {
			return "", err
		}
		raw, _ := json.MarshalIndent(map[string]any{
			"query":  query,
			"source": sourceUsed,
			"count":  len(papers),
			"papers": papers,
		}, "", "  ")
		return string(raw), nil

	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

func (p *Proxy) webHTTPClient(opts WebMCPOptions, timeout time.Duration) *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	base := p.clientForProvider(vault.ProviderEntry{})
	if base != nil && base.Transport != nil {
		cp := *base
		cp.Timeout = timeout
		return &cp
	}
	return &http.Client{Timeout: timeout}
}

func (p *Proxy) runWebSearch(ctx context.Context, query string, maxRes int) ([]webSearchResult, string, error) {
	opts := p.getWebMCPOptions()
	client := p.webHTTPClient(opts, 20*time.Second)

	if p.store != nil {
		if cfg, ok := p.store.GetSearch(); ok {
			engineType := strings.ToLower(strings.TrimSpace(cfg.Type))
			switch engineType {
			case "tavily":
				if cfg.APIKey != "" || cfg.URL != "" {
					res, err := searchTavily(ctx, client, firstStringOr(cfg.URL, opts.TavilyEndpoint, defaultTavilyEndpoint), cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "tavily", nil
					}
					return nil, "tavily", err
				}
			case "exa":
				if cfg.APIKey != "" || cfg.URL != "" {
					res, err := searchExa(ctx, client, firstStringOr(cfg.URL, opts.ExaEndpoint, defaultExaEndpoint), cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "exa", nil
					}
					return nil, "exa", err
				}
			case "brave":
				if cfg.APIKey != "" || cfg.URL != "" {
					res, err := searchBrave(ctx, client, firstStringOr(cfg.URL, opts.BraveEndpoint, defaultBraveEndpoint), cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "brave", nil
					}
					return nil, "brave", err
				}
			case "serper":
				if cfg.APIKey != "" || cfg.URL != "" {
					res, err := searchSerper(ctx, client, firstStringOr(cfg.URL, opts.SerperEndpoint, defaultSerperEndpoint), cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "serper", nil
					}
					return nil, "serper", err
				}
			case "searxng":
				if strings.TrimSpace(cfg.URL) != "" {
					res, err := searchSearXNG(ctx, client, cfg.URL, cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "searxng", nil
					}
					return nil, "searxng", err
				}
			case "bing":
				if cfg.APIKey != "" || cfg.URL != "" {
					res, err := searchBing(ctx, client, firstStringOr(cfg.URL, opts.BingEndpoint, defaultBingEndpoint), cfg.APIKey, query, maxRes)
					if err == nil {
						return res, "bing", nil
					}
					return nil, "bing", err
				}
			default:
				if strings.TrimSpace(cfg.URL) != "" {
					res, err := searchCustomJSON(ctx, client, cfg.URL, cfg.APIKey, query, maxRes)
					if err == nil {
						return res, firstStringOr(engineType, "custom"), nil
					}
					return nil, firstStringOr(engineType, "custom"), err
				}
			}
		}
	}

	res, err := searchDuckDuckGoHTML(ctx, client, firstStringOr(opts.DuckDuckGoEndpoint, defaultDuckDuckGoEndpoint), query, maxRes)
	return res, "duckduckgo", err
}

func searchTavily(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	body, _ := json.Marshal(map[string]any{
		"api_key":     apiKey,
		"query":       query,
		"max_results": maxRes,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(doc.Results))
	for _, r := range doc.Results {
		if len(out) >= maxRes {
			break
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     strings.TrimSpace(r.URL),
			Snippet: strings.TrimSpace(r.Content),
			Source:  "tavily",
		})
	}
	return out, nil
}

func searchExa(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	body, _ := json.Marshal(map[string]any{
		"query":      query,
		"numResults": maxRes,
		"contents": map[string]any{
			"text": map[string]any{"maxCharacters": 500},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	var doc struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Text  string `json:"text"`
		} `json:"results"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(doc.Results))
	for _, r := range doc.Results {
		if len(out) >= maxRes {
			break
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     strings.TrimSpace(r.URL),
			Snippet: strings.TrimSpace(r.Text),
			Source:  "exa",
		})
	}
	return out, nil
}

func searchBrave(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"q":     query,
		"count": strconv.Itoa(maxRes),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("X-Subscription-Token", apiKey)
	}
	var doc struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(doc.Web.Results))
	for _, r := range doc.Web.Results {
		if len(out) >= maxRes {
			break
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     strings.TrimSpace(r.URL),
			Snippet: strings.TrimSpace(r.Description),
			Source:  "brave",
		})
	}
	return out, nil
}

func searchSerper(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	body, _ := json.Marshal(map[string]any{
		"q":   query,
		"num": maxRes,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("X-API-KEY", apiKey)
	}
	var doc struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(doc.Organic))
	for _, r := range doc.Organic {
		if len(out) >= maxRes {
			break
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(r.Title),
			URL:     strings.TrimSpace(r.Link),
			Snippet: strings.TrimSpace(r.Snippet),
			Source:  "serper",
		})
	}
	return out, nil
}

func searchSearXNG(ctx context.Context, client *http.Client, rawURL, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if !strings.HasSuffix(endpoint, "/search") {
		endpoint += "/search"
	}
	return searchCustomJSON(ctx, client, endpoint, apiKey, query, maxRes)
}

func searchBing(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"q":     query,
		"count": strconv.Itoa(maxRes),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Ocp-Apim-Subscription-Key", apiKey)
	}
	var doc struct {
		WebPages struct {
			Value []struct {
				Name    string `json:"name"`
				URL     string `json:"url"`
				Snippet string `json:"snippet"`
			} `json:"value"`
		} `json:"webPages"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]webSearchResult, 0, len(doc.WebPages.Value))
	for _, r := range doc.WebPages.Value {
		if len(out) >= maxRes {
			break
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(r.Name),
			URL:     strings.TrimSpace(r.URL),
			Snippet: strings.TrimSpace(r.Snippet),
			Source:  "bing",
		})
	}
	return out, nil
}

func searchCustomJSON(ctx context.Context, client *http.Client, endpoint, apiKey, query string, maxRes int) ([]webSearchResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"q":      query,
		"format": "json",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	var doc map[string]any
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	var rawList []any
	for _, k := range []string{"results", "data", "items", "organic"} {
		if arr, ok := doc[k].([]any); ok {
			rawList = arr
			break
		}
	}
	if rawList == nil {
		if wp, ok := doc["webPages"].(map[string]any); ok {
			if arr, ok := wp["value"].([]any); ok {
				rawList = arr
			}
		}
	}
	out := make([]webSearchResult, 0, len(rawList))
	for _, el := range rawList {
		if len(out) >= maxRes {
			break
		}
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		title := firstStringOr(asString(m["title"]), asString(m["name"]))
		link := firstStringOr(asString(m["url"]), asString(m["link"]))
		snip := firstStringOr(asString(m["content"]), asString(m["snippet"]), asString(m["description"]))
		if title == "" && link == "" {
			continue
		}
		out = append(out, webSearchResult{
			Title:   strings.TrimSpace(title),
			URL:     strings.TrimSpace(link),
			Snippet: strings.TrimSpace(snip),
			Source:  "custom",
		})
	}
	return out, nil
}

var (
	ddgLinkRe    = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>|<div[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</div>`)
)

func searchDuckDuckGoHTML(ctx context.Context, client *http.Client, endpoint, query string, maxRes int) ([]webSearchResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"q": query,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)
	req.Header.Set("Accept", "text/html")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("duckduckgo search failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("duckduckgo returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	page := string(raw)
	linkMatches := ddgLinkRe.FindAllStringSubmatch(page, -1)
	snipMatches := ddgSnippetRe.FindAllStringSubmatch(page, -1)

	out := make([]webSearchResult, 0, len(linkMatches))
	for i, m := range linkMatches {
		if len(out) >= maxRes {
			break
		}
		href := unwrapDDGRedirect(html.UnescapeString(strings.TrimSpace(m[1])))
		title := strings.TrimSpace(stripHTMLToText(m[2]))
		snippet := ""
		if i < len(snipMatches) {
			rawSnip := snipMatches[i][1]
			if rawSnip == "" {
				rawSnip = snipMatches[i][2]
			}
			snippet = strings.TrimSpace(stripHTMLToText(rawSnip))
		}
		if href == "" && title == "" {
			continue
		}
		out = append(out, webSearchResult{
			Title:   title,
			URL:     href,
			Snippet: snippet,
			Source:  "duckduckgo",
		})
	}
	return out, nil
}

func unwrapDDGRedirect(rawURL string) string {
	if strings.HasPrefix(rawURL, "//") {
		rawURL = "https:" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if uddg := u.Query().Get("uddg"); uddg != "" {
		return uddg
	}
	return rawURL
}

func (p *Proxy) runWebFetch(ctx context.Context, rawURL string, maxChars int) (map[string]any, error) {
	opts := p.getWebMCPOptions()
	parsed, err := validateFetchURL(rawURL, opts.AllowPrivateFetch)
	if err != nil {
		return nil, err
	}

	client := p.buildFetchHTTPClient(opts)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/json;q=0.9,*/*;q=0.5")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebFetchBodyBytes))
	if err != nil {
		return nil, err
	}
	ct := resp.Header.Get("Content-Type")
	lowerCT := strings.ToLower(ct)
	isHTML := strings.Contains(lowerCT, "html") || looksLikeHTML(body)

	var title, text string
	if isHTML {
		title = extractHTMLTitle(string(body))
		text = stripHTMLToText(string(body))
	} else {
		text = strings.TrimSpace(string(body))
	}

	truncated := false
	runes := []rune(text)
	if len(runes) > maxChars {
		text = string(runes[:maxChars])
		truncated = true
	}

	return map[string]any{
		"url":          resp.Request.URL.String(),
		"status":       resp.StatusCode,
		"content_type": ct,
		"title":        title,
		"truncated":    truncated,
		"chars":        len([]rune(text)),
		"text":         text,
	}, nil
}

func (p *Proxy) buildFetchHTTPClient(opts WebMCPOptions) *http.Client {
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if _, err := validateFetchURL(req.URL.String(), opts.AllowPrivateFetch); err != nil {
			return fmt.Errorf("redirect blocked: %w", err)
		}
		return nil
	}

	if opts.HTTPClient != nil {
		cp := *opts.HTTPClient
		cp.CheckRedirect = checkRedirect
		if cp.Timeout == 0 {
			cp.Timeout = 25 * time.Second
		}
		return &cp
	}

	base := p.clientForProvider(vault.ProviderEntry{})
	var tr *http.Transport
	if base != nil {
		if bt, ok := base.Transport.(*http.Transport); ok && bt != nil {
			tr = bt.Clone()
		}
	}
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}

	if !opts.AllowPrivateFetch && tr.Proxy == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("no IP addresses resolved for %q", host)
			}
			for _, ip := range ips {
				if isBlockedFetchIP(ip) {
					return nil, fmt.Errorf("blocked private or loopback address %s", ip)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		}
	}

	return &http.Client{
		Transport:     tr,
		Timeout:       25 * time.Second,
		CheckRedirect: checkRedirect,
	}
}

func validateFetchURL(rawURL string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q (only http and https are allowed)", u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, errors.New("url hostname is required")
	}
	if allowPrivate {
		return u, nil
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || lowerHost == "ip6-localhost" {
		return nil, fmt.Errorf("blocked loopback host %q", host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if isBlockedFetchIP(ip) {
			return nil, fmt.Errorf("blocked private or loopback address %s", ip)
		}
	}
	return u, nil
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isBlockedFetchIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.Is4() && cgnatPrefix.Contains(ip) {
		return true
	}
	return false
}

var (
	htmlTitleRe   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	htmlScriptRe  = regexp.MustCompile(`(?is)<(script|style|noscript|svg|template)\b[^>]*>.*?</(script|style|noscript|svg|template)>`)
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlBlockRe   = regexp.MustCompile(`(?i)</?(p|div|br|li|ul|ol|h[1-6]|tr|section|article|header|footer|main|blockquote|pre)\b[^>]*>`)
	htmlTagRe     = regexp.MustCompile(`(?s)<[^>]+>`)
	multiSpaceRe  = regexp.MustCompile(`[ \t\f\r]+`)
	multiNewlnRe  = regexp.MustCompile(`\n{3,}`)
)

func looksLikeHTML(body []byte) bool {
	head := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 512)])))
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") || strings.Contains(head, "<body")
}

func extractHTMLTitle(s string) string {
	m := htmlTitleRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(html.UnescapeString(htmlTagRe.ReplaceAllString(m[1], "")), " "))
}

func stripHTMLToText(s string) string {
	s = htmlCommentRe.ReplaceAllString(s, "")
	s = htmlScriptRe.ReplaceAllString(s, "")
	s = htmlBlockRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(multiSpaceRe.ReplaceAllString(line, " "))
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	return strings.TrimSpace(multiNewlnRe.ReplaceAllString(strings.Join(cleaned, "\n"), "\n\n"))
}

func (p *Proxy) runAcademicSearch(ctx context.Context, query, source string, maxRes int) ([]academicPaperResult, string, error) {
	opts := p.getWebMCPOptions()
	client := p.webHTTPClient(opts, 25*time.Second)

	runOne := func(src string) ([]academicPaperResult, error) {
		switch src {
		case "openalex":
			return searchOpenAlex(ctx, client, firstStringOr(opts.OpenAlexEndpoint, defaultOpenAlexEndpoint), query, maxRes)
		case "arxiv":
			return searchArxiv(ctx, client, firstStringOr(opts.ArxivEndpoint, defaultArxivEndpoint), query, maxRes)
		case "crossref":
			return searchCrossref(ctx, client, firstStringOr(opts.CrossrefEndpoint, defaultCrossrefEndpoint), query, maxRes)
		case "semantic_scholar":
			return searchSemanticScholar(ctx, client, firstStringOr(opts.SemanticEndpoint, defaultSemanticEndpoint), query, maxRes)
		default:
			return nil, fmt.Errorf("unsupported academic source %q", src)
		}
	}

	if source != "auto" {
		papers, err := runOne(source)
		return papers, source, err
	}

	var errs []string
	for _, src := range []string{"openalex", "arxiv", "crossref", "semantic_scholar"} {
		papers, err := runOne(src)
		if err != nil {
			errs = append(errs, src+": "+err.Error())
			continue
		}
		if len(papers) > 0 {
			return papers, src, nil
		}
	}
	if len(errs) > 0 {
		return nil, "auto", errors.New("all academic sources failed: " + strings.Join(errs, "; "))
	}
	return []academicPaperResult{}, "auto", nil
}

func searchOpenAlex(ctx context.Context, client *http.Client, endpoint, query string, maxRes int) ([]academicPaperResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"search":   query,
		"per-page": strconv.Itoa(maxRes),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)
	req.Header.Set("Accept", "application/json")

	var doc struct {
		Results []struct {
			Title           string `json:"title"`
			PublicationYear int    `json:"publication_year"`
			DOI             string `json:"doi"`
			CitedByCount    int    `json:"cited_by_count"`
			ID              string `json:"id"`
			Authorships     []struct {
				Author struct {
					DisplayName string `json:"display_name"`
				} `json:"author"`
			} `json:"authorships"`
			PrimaryLocation *struct {
				LandingPageURL string `json:"landing_page_url"`
				PDFURL         string `json:"pdf_url"`
				Source         *struct {
					DisplayName string `json:"display_name"`
				} `json:"source"`
			} `json:"primary_location"`
			AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
		} `json:"results"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]academicPaperResult, 0, len(doc.Results))
	for _, r := range doc.Results {
		if len(out) >= maxRes {
			break
		}
		var authors []string
		for _, a := range r.Authorships {
			if n := strings.TrimSpace(a.Author.DisplayName); n != "" {
				authors = append(authors, n)
			}
		}
		var venue, landingURL, pdfURL string
		if r.PrimaryLocation != nil {
			landingURL = strings.TrimSpace(r.PrimaryLocation.LandingPageURL)
			pdfURL = strings.TrimSpace(r.PrimaryLocation.PDFURL)
			if r.PrimaryLocation.Source != nil {
				venue = strings.TrimSpace(r.PrimaryLocation.Source.DisplayName)
			}
		}
		if landingURL == "" {
			landingURL = strings.TrimSpace(r.ID)
		}
		doi := strings.TrimPrefix(strings.TrimSpace(r.DOI), "https://doi.org/")
		out = append(out, academicPaperResult{
			Source:    "openalex",
			Title:     strings.TrimSpace(r.Title),
			Authors:   authors,
			Year:      r.PublicationYear,
			Venue:     venue,
			DOI:       doi,
			Citations: r.CitedByCount,
			URL:       landingURL,
			PDFURL:    pdfURL,
			Abstract:  reconstructOpenAlexAbstract(r.AbstractInvertedIndex),
		})
	}
	return out, nil
}

func reconstructOpenAlexAbstract(inv map[string][]int) string {
	if len(inv) == 0 {
		return ""
	}
	type token struct {
		pos  int
		word string
	}
	var toks []token
	for word, positions := range inv {
		for _, pos := range positions {
			toks = append(toks, token{pos: pos, word: word})
		}
	}
	sort.Slice(toks, func(i, j int) bool { return toks[i].pos < toks[j].pos })
	words := make([]string, len(toks))
	for i, tk := range toks {
		words[i] = tk.word
	}
	return strings.TrimSpace(strings.Join(words, " "))
}

type arxivFeed struct {
	Entries []struct {
		ID      string `xml:"id"`
		Title   string `xml:"title"`
		Summary string `xml:"summary"`
		PubDate string `xml:"published"`
		Authors []struct {
			Name string `xml:"name"`
		} `xml:"author"`
		Links []struct {
			Href  string `xml:"href,attr"`
			Rel   string `xml:"rel,attr"`
			Title string `xml:"title,attr"`
			Type  string `xml:"type,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

func searchArxiv(ctx context.Context, client *http.Client, endpoint, query string, maxRes int) ([]academicPaperResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"search_query": "all:" + query,
		"start":        "0",
		"max_results":  strconv.Itoa(maxRes),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("arxiv returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var feed arxivFeed
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, fmt.Errorf("parse arxiv xml: %w", err)
	}
	out := make([]academicPaperResult, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		if len(out) >= maxRes {
			break
		}
		var authors []string
		for _, a := range e.Authors {
			if n := strings.TrimSpace(a.Name); n != "" {
				authors = append(authors, n)
			}
		}
		year := 0
		if len(e.PubDate) >= 4 {
			year, _ = strconv.Atoi(e.PubDate[:4])
		}
		pdfURL := ""
		pageURL := strings.TrimSpace(e.ID)
		for _, ln := range e.Links {
			if ln.Title == "pdf" || ln.Type == "application/pdf" {
				pdfURL = strings.TrimSpace(ln.Href)
			} else if ln.Rel == "alternate" && ln.Href != "" {
				pageURL = strings.TrimSpace(ln.Href)
			}
		}
		collapseWS := func(s string) string {
			return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
		}
		out = append(out, academicPaperResult{
			Source:   "arxiv",
			Title:    collapseWS(e.Title),
			Authors:  authors,
			Year:     year,
			Venue:    "arXiv",
			URL:      pageURL,
			PDFURL:   pdfURL,
			Abstract: collapseWS(e.Summary),
		})
	}
	return out, nil
}

func searchCrossref(ctx context.Context, client *http.Client, endpoint, query string, maxRes int) ([]academicPaperResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"query": query,
		"rows":  strconv.Itoa(maxRes),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)
	req.Header.Set("Accept", "application/json")

	var doc struct {
		Message struct {
			Items []struct {
				Title           []string `json:"title"`
				ContainerTitle  []string `json:"container-title"`
				DOI             string   `json:"DOI"`
				URL             string   `json:"URL"`
				Abstract        string   `json:"abstract"`
				IsReferencedBy  int      `json:"is-referenced-by-count"`
				Author          []struct {
					Given  string `json:"given"`
					Family string `json:"family"`
				} `json:"author"`
				PublishedPrint *struct {
					DateParts [][]int `json:"date-parts"`
				} `json:"published-print"`
				PublishedOnline *struct {
					DateParts [][]int `json:"date-parts"`
				} `json:"published-online"`
				Issued *struct {
					DateParts [][]int `json:"date-parts"`
				} `json:"issued"`
			} `json:"items"`
		} `json:"message"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]academicPaperResult, 0, len(doc.Message.Items))
	for _, it := range doc.Message.Items {
		if len(out) >= maxRes {
			break
		}
		var authors []string
		for _, a := range it.Author {
			name := strings.TrimSpace(strings.TrimSpace(a.Given) + " " + strings.TrimSpace(a.Family))
			if name != "" {
				authors = append(authors, name)
			}
		}
		title := ""
		if len(it.Title) > 0 {
			title = strings.TrimSpace(it.Title[0])
		}
		venue := ""
		if len(it.ContainerTitle) > 0 {
			venue = strings.TrimSpace(it.ContainerTitle[0])
		}
		year := 0
		for _, dp := range []*struct {
			DateParts [][]int `json:"date-parts"`
		}{it.PublishedPrint, it.PublishedOnline, it.Issued} {
			if dp != nil && len(dp.DateParts) > 0 && len(dp.DateParts[0]) > 0 {
				year = dp.DateParts[0][0]
				break
			}
		}
		out = append(out, academicPaperResult{
			Source:    "crossref",
			Title:     title,
			Authors:   authors,
			Year:      year,
			Venue:     venue,
			DOI:       strings.TrimSpace(it.DOI),
			Citations: it.IsReferencedBy,
			URL:       strings.TrimSpace(it.URL),
			Abstract:  strings.TrimSpace(stripHTMLToText(it.Abstract)),
		})
	}
	return out, nil
}

func searchSemanticScholar(ctx context.Context, client *http.Client, endpoint, query string, maxRes int) ([]academicPaperResult, error) {
	u, err := appendQueryParams(endpoint, map[string]string{
		"query":  query,
		"limit":  strconv.Itoa(maxRes),
		"fields": "title,authors,year,venue,externalIds,citationCount,url,openAccessPdf,abstract",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", webMCPUserAgent)
	req.Header.Set("Accept", "application/json")

	var doc struct {
		Data []struct {
			Title         string `json:"title"`
			Year          int    `json:"year"`
			Venue         string `json:"venue"`
			CitationCount int    `json:"citationCount"`
			URL           string `json:"url"`
			Abstract      string `json:"abstract"`
			Authors       []struct {
				Name string `json:"name"`
			} `json:"authors"`
			ExternalIDs struct {
				DOI string `json:"DOI"`
			} `json:"externalIds"`
			OpenAccessPDF *struct {
				URL string `json:"url"`
			} `json:"openAccessPdf"`
		} `json:"data"`
	}
	if err := doJSONRequest(client, req, &doc); err != nil {
		return nil, err
	}
	out := make([]academicPaperResult, 0, len(doc.Data))
	for _, r := range doc.Data {
		if len(out) >= maxRes {
			break
		}
		var authors []string
		for _, a := range r.Authors {
			if n := strings.TrimSpace(a.Name); n != "" {
				authors = append(authors, n)
			}
		}
		pdfURL := ""
		if r.OpenAccessPDF != nil {
			pdfURL = strings.TrimSpace(r.OpenAccessPDF.URL)
		}
		out = append(out, academicPaperResult{
			Source:    "semantic_scholar",
			Title:     strings.TrimSpace(r.Title),
			Authors:   authors,
			Year:      r.Year,
			Venue:     strings.TrimSpace(r.Venue),
			DOI:       strings.TrimSpace(r.ExternalIDs.DOI),
			Citations: r.CitationCount,
			URL:       strings.TrimSpace(r.URL),
			PDFURL:    pdfURL,
			Abstract:  strings.TrimSpace(r.Abstract),
		})
	}
	return out, nil
}

func doJSONRequest(client *http.Client, req *http.Request, dst any) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream returned HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(raw)), 240))
	}
	return json.Unmarshal(raw, dst)
}

func appendQueryParams(endpoint string, params map[string]string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func clampInt(val, fallback, minVal, maxVal int) int {
	if val <= 0 {
		val = fallback
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func firstStringOr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

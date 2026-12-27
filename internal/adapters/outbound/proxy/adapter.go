package proxy

import (
	"bytes"
	"context"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"time"

	domainconfig "github.com/heihei0299/pi-switch/internal/domain/config"
	"github.com/heihei0299/pi-switch/internal/domain/provider"
	"github.com/heihei0299/pi-switch/internal/usecase/inference"
)

type OutboundRequestPlan struct {
	Upstream         provider.Upstream
	Path             string
	ProfileHeaders   map[string]string
	IncomingHeaders  http.Header
	Body             []byte
	ContentType      string
	Accept           string
	ProfileUserAgent *string
	GlobalUserAgent  *string
	Timeout          time.Duration
}

type OutboundRequestMetadata struct {
	URL              string
	Method           string
	HasAuthorization bool
	HeaderNames      []string
}

type BuiltOutboundRequest struct {
	Request  *http.Request
	Client   *http.Client
	Metadata OutboundRequestMetadata
}

func BuildOutboundRequest(plan OutboundRequestPlan) (BuiltOutboundRequest, error) {
	return buildOutboundRequest(plan, true)
}

func buildOutboundRequest(plan OutboundRequestPlan, collectMetadata bool) (BuiltOutboundRequest, error) {
	method := http.MethodPost
	url := buildUpstreamURL(plan.Upstream.BaseURL, plan.Path)
	req, err := http.NewRequest(method, url, bytes.NewReader(plan.Body))
	if err != nil {
		return BuiltOutboundRequest{}, err
	}
	headerCount := 1 // User-Agent is always set.
	if plan.ContentType != "" {
		headerCount++
	}
	if plan.Accept != "" {
		headerCount++
	}
	if plan.Upstream.APIKey != "" {
		headerCount++
	}
	headerCount += len(plan.ProfileHeaders) + len(plan.Upstream.Headers) + 2
	headers := outboundHeaders{
		header: make(http.Header, headerCount),
		values: make([]string, headerCount),
	}
	if plan.ContentType != "" {
		headers.set("Content-Type", plan.ContentType)
	}
	if plan.Accept != "" {
		headers.set("Accept", plan.Accept)
	}
	if plan.Upstream.APIKey != "" {
		headers.set("Authorization", "Bearer "+plan.Upstream.APIKey)
	}
	headers.apply(plan.ProfileHeaders)
	headers.apply(plan.Upstream.Headers)
	headers.set("User-Agent", domainconfig.ResolveUserAgentValues(plan.ProfileUserAgent, plan.GlobalUserAgent))
	sessionID, client := openCodeSessionAffinity(plan.Upstream.BaseURL, plan.IncomingHeaders)
	if sessionID != "" {
		headers.set("X-Opencode-Session", sessionID)
	}
	if client != "" {
		headers.set("X-Opencode-Client", client)
	}
	req.Header = headers.header

	metadata := OutboundRequestMetadata{
		URL: url, Method: method, HasAuthorization: plan.Upstream.APIKey != "",
	}
	if collectMetadata {
		metadata.HeaderNames = make([]string, 0, len(req.Header))
		for name := range req.Header {
			metadata.HeaderNames = append(metadata.HeaderNames, name)
		}
		sort.Strings(metadata.HeaderNames)
	}
	return BuiltOutboundRequest{
		Request:  req,
		Client:   outboundHTTPClient(plan.Timeout),
		Metadata: metadata,
	}, nil
}

func OutboundRequestBuilder(plan OutboundRequestPlan) inference.OutboundRequestBuilder {
	return func(body []byte) (inference.OutboundRequest, error) {
		requestPlan := plan
		requestPlan.Body = body
		outbound, err := buildOutboundRequest(requestPlan, false)
		if err != nil {
			return nil, err
		}
		return httpOutboundRequest{request: outbound.Request, client: outbound.Client, url: outbound.Metadata.URL}, nil
	}
}

type httpOutboundRequest struct {
	request *http.Request
	client  *http.Client
	url     string
}

func (r httpOutboundRequest) Do(ctx context.Context) (inference.OutboundResponse, error) {
	request := r.request.WithContext(ctx)
	response, err := r.client.Do(request)
	if err != nil {
		return inference.OutboundResponse{URL: r.url}, err
	}
	return inference.OutboundResponse{
		Status:  response.StatusCode,
		Headers: fromHTTPHeaders(response.Header),
		Body:    response.Body,
		URL:     r.url,
	}, nil
}

func fromHTTPHeaders(headers http.Header) inference.Header {
	out := make(inference.Header, len(headers))
	for key, values := range headers {
		out[key] = append([]string(nil), values...)
	}
	return out
}

var defaultOutboundHTTPClient = &http.Client{}

func outboundHTTPClient(timeout time.Duration) *http.Client {
	if timeout == 0 {
		return defaultOutboundHTTPClient
	}
	return &http.Client{Timeout: timeout}
}

type outboundHeaders struct {
	header http.Header
	values []string
	used   int
}

func (h *outboundHeaders) set(key, value string) {
	key = textproto.CanonicalMIMEHeaderKey(key)
	if values, ok := h.header[key]; ok && len(values) > 0 {
		values[0] = value
		h.header[key] = values[:1]
		return
	}
	if h.used >= len(h.values) {
		h.header[key] = []string{value}
		return
	}
	index := h.used
	h.used++
	h.values[index] = value
	h.header[key] = h.values[index : index+1 : index+1]
}

func (h *outboundHeaders) apply(src map[string]string) {
	for key, value := range src {
		if key != "" {
			h.set(key, value)
		}
	}
}

func ApplyOpenCodeSessionAffinityHeader(baseURL string, incoming, outgoing http.Header) {
	sessionID, client := openCodeSessionAffinity(baseURL, incoming)
	if sessionID != "" {
		outgoing.Set("X-Opencode-Session", sessionID)
	}
	if client != "" {
		outgoing.Set("X-Opencode-Client", client)
	}
}

func openCodeSessionAffinity(baseURL string, incoming http.Header) (string, string) {
	if !containsFoldASCII(baseURL, "opencode.ai") {
		return "", ""
	}
	sessionID := incoming.Get("X-Opencode-Session")
	if sessionID == "" {
		sessionID = incoming.Get("X-Session-Affinity")
	}
	if sessionID == "" {
		sessionID = incoming.Get("X-Client-Request-Id")
	}
	return sessionID, incoming.Get("X-Opencode-Client")
}

func containsFoldASCII(value, lowerNeedle string) bool {
	if len(lowerNeedle) == 0 {
		return true
	}
	if len(value) < len(lowerNeedle) {
		return false
	}
	for i := 0; i+len(lowerNeedle) <= len(value); i++ {
		matched := true
		for j := 0; j < len(lowerNeedle); j++ {
			ch := value[i+j]
			if ch >= 'A' && ch <= 'Z' {
				ch += 'a' - 'A'
			}
			if ch != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func buildUpstreamURL(base, path string) string {
	u := strings.TrimRight(base, "/")
	if strings.HasSuffix(u, "/v1") {
		return u + strings.TrimPrefix(path, "/v1")
	}
	return u + path
}

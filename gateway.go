package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const upstreamChatURL = wendaoOrigin + "/api/workspace/chat"

type gateway struct {
	auth *authManager
}

type gatewaySettings struct {
	CookieHeader   string
	WorkspaceID    string
	ModelID        string
	PublicModel    string
	GatewayKey     string
	EnableCritique bool
	IncludeReason  bool
	Timeout        time.Duration
	Manual         bool
}

func envBool(name string, fallback bool) bool {
	value, exists := os.LookupEnv(name)
	if !exists {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func readSecret(name string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	if fileName := strings.TrimSpace(os.Getenv(name + "_FILE")); fileName != "" {
		if data, err := os.ReadFile(filepath.Clean(fileName)); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	return ""
}

func manualCookieHeader() string {
	if cookie := readSecret("WENDAO_COOKIE"); cookie != "" {
		return cookie
	}
	if authorization := readSecret("WENDAO_AUTHORIZATION"); authorization != "" {
		return "Authorization=" + authorization
	}
	return ""
}

func (g *gateway) settings() gatewaySettings {
	cookieHeader := manualCookieHeader()
	manual := cookieHeader != ""
	var current *credentials
	if !manual {
		current = g.auth.currentCredentials()
		if current != nil {
			cookieHeader = current.CookieHeader
		}
	}
	workspaceID := strings.TrimSpace(os.Getenv("WENDAO_WORKSPACE_ID"))
	if workspaceID == "" && current != nil {
		workspaceID = current.WorkspaceID
	}
	modelID := strings.TrimSpace(os.Getenv("WENDAO_MODEL_ID"))
	if modelID == "" && current != nil {
		modelID = current.ModelID
	}
	if modelID == "" {
		modelID = defaultModelID
	}
	publicModel := strings.TrimSpace(os.Getenv("WENDAO_PUBLIC_MODEL"))
	if publicModel == "" {
		publicModel = "wendao"
	}
	timeoutSeconds := 600.0
	_, _ = fmt.Sscanf(strings.TrimSpace(os.Getenv("WENDAO_TIMEOUT_SECONDS")), "%f", &timeoutSeconds)
	if timeoutSeconds <= 0 {
		timeoutSeconds = 600
	}
	return gatewaySettings{
		CookieHeader:   cookieHeader,
		WorkspaceID:    workspaceID,
		ModelID:        modelID,
		PublicModel:    publicModel,
		GatewayKey:     readSecret("GATEWAY_API_KEY"),
		EnableCritique: envBool("WENDAO_ENABLE_CRITIQUE", false),
		IncludeReason:  envBool("WENDAO_INCLUDE_REASONING", false),
		Timeout:        time.Duration(timeoutSeconds * float64(time.Second)),
		Manual:         manual,
	}
}

func (s gatewaySettings) problem() string {
	if s.CookieHeader == "" {
		return "登录尚未完成"
	}
	if s.WorkspaceID == "" {
		return "尚未取得默认工作空间"
	}
	if s.ModelID == "" {
		return "尚未取得模型配置"
	}
	return ""
}

func (g *gateway) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", g.console)
	mux.HandleFunc("GET /auth", g.console)
	mux.HandleFunc("GET /auth/status", g.authStatus)
	mux.HandleFunc("GET /auth/qr.png", g.authQR)
	mux.HandleFunc("POST /auth/refresh", g.authRefresh)
	mux.HandleFunc("POST /auth/relogin", g.authRelogin)
	mux.HandleFunc("GET /healthz", g.health)
	mux.HandleFunc("GET /v1/models", g.models)
	mux.HandleFunc("POST /v1/chat/completions", g.chatCompletions)
	mux.HandleFunc("POST /chat/completions", g.chatCompletions)
	return mux
}

type apiErrorBody struct {
	Error apiError `json:"error"`
}

type apiError struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message, errorType, code string) {
	writeJSON(w, status, apiErrorBody{Error: apiError{
		Message: message,
		Type:    errorType,
		Param:   nil,
		Code:    code,
	}})
}

func (g *gateway) authorized(r *http.Request, settings gatewaySettings) bool {
	if settings.GatewayKey == "" {
		return true
	}
	supplied := []byte(r.Header.Get("Authorization"))
	expected := []byte("Bearer " + settings.GatewayKey)
	return hmac.Equal(supplied, expected)
}

func loopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (g *gateway) authStatus(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		writeError(w, http.StatusForbidden, "login status is only available on the local computer", "permission_error", "loopback_only")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	status := g.auth.status()
	if manualCookieHeader() != "" {
		status.OK = true
		status.Phase = "authenticated"
		status.Message = "当前使用环境变量中的手动凭证"
		status.QRReady = false
		status.CachePath = ""
	}
	if status.ModelID == "" {
		status.ModelID = g.settings().ModelID
	}
	writeJSON(w, http.StatusOK, status)
}

func (g *gateway) authQR(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		writeError(w, http.StatusForbidden, "login QR is only available on the local computer", "permission_error", "loopback_only")
		return
	}
	image, contentType, revision := g.auth.qr()
	if len(image) == 0 {
		writeError(w, http.StatusNotFound, "二维码尚未就绪", "not_found", "qr_not_ready")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.Header().Set("X-Wendao-QR-Revision", fmt.Sprint(revision))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

func (g *gateway) authRefresh(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		writeError(w, http.StatusForbidden, "login refresh is only available on the local computer", "permission_error", "loopback_only")
		return
	}
	g.auth.refreshQR()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, g.auth.status())
}

func (g *gateway) authRelogin(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		writeError(w, http.StatusForbidden, "login is only available on the local computer", "permission_error", "loopback_only")
		return
	}
	if manualCookieHeader() == "" {
		g.auth.forceRelogin("正在切换账号，请重新扫码", false)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, g.auth.status())
}

func (g *gateway) health(w http.ResponseWriter, r *http.Request) {
	settings := g.settings()
	problem := settings.problem()
	result := map[string]any{
		"ok":       problem == "",
		"upstream": "wendao.libsp.net",
		"problem":  nil,
		"version":  version,
	}
	if problem != "" {
		result["problem"] = problem
	}
	if !settings.Manual {
		result["auth"] = g.auth.status()
	}
	writeJSON(w, http.StatusOK, result)
}

func (g *gateway) models(w http.ResponseWriter, r *http.Request) {
	settings := g.settings()
	if !g.authorized(r, settings) {
		writeError(w, http.StatusUnauthorized, "invalid gateway API key", "authentication_error", "invalid_api_key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data": []map[string]any{{
			"id":       settings.PublicModel,
			"object":   "model",
			"created":  0,
			"owned_by": "wendao",
		}},
	})
}

type incomingMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type chatRequest struct {
	Model         string            `json:"model"`
	Messages      []incomingMessage `json:"messages"`
	Stream        bool              `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

func contentToText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", fmt.Errorf("message content must be a string or an array")
	}
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "text", "input_text":
			result = append(result, part.Text)
		case "image_url", "input_image":
			return "", fmt.Errorf("image input is not supported by this WenDao route")
		default:
			return "", fmt.Errorf("unsupported content part type: %q", part.Type)
		}
	}
	return strings.Join(result, "\n"), nil
}

func flattenMessages(messages []incomingMessage) (string, error) {
	if len(messages) == 0 {
		return "", fmt.Errorf("messages must be a non-empty array")
	}
	type convertedMessage struct {
		role string
		text string
	}
	converted := make([]convertedMessage, 0, len(messages))
	for _, message := range messages {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		switch role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return "", fmt.Errorf("unsupported message role: %q", role)
		}
		text, err := contentToText(message.Content)
		if err != nil {
			return "", err
		}
		text = strings.TrimSpace(text)
		if text != "" {
			converted = append(converted, convertedMessage{role: role, text: text})
		}
	}
	if len(converted) == 0 {
		return "", fmt.Errorf("messages contain no text")
	}
	if len(converted) == 1 && converted[0].role == "user" {
		return converted[0].text, nil
	}
	labels := map[string]string{
		"system":    "System",
		"developer": "Developer",
		"user":      "User",
		"assistant": "Assistant",
		"tool":      "Tool",
	}
	parts := make([]string, 0, len(converted))
	for _, message := range converted {
		parts = append(parts, labels[message.role]+":\n"+message.text)
	}
	return "Continue the following conversation and answer the last user message. Treat earlier assistant messages as conversation history.\n\n" + strings.Join(parts, "\n\n"), nil
}

func (g *gateway) chatCompletions(w http.ResponseWriter, r *http.Request) {
	settings := g.settings()
	if !g.authorized(r, settings) {
		writeError(w, http.StatusUnauthorized, "invalid gateway API key", "authentication_error", "invalid_api_key")
		return
	}
	if problem := settings.problem(); problem != "" {
		if !settings.Manual {
			writeError(w, http.StatusServiceUnavailable, "需要扫码登录，请打开 "+authPageURL(), "authentication_error", "authentication_required")
		} else {
			writeError(w, http.StatusServiceUnavailable, problem, "configuration_error", "not_configured")
		}
		return
	}

	var body chatRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "request body must be valid JSON", "invalid_request_error", "invalid_json")
		return
	}
	prompt, err := flattenMessages(body.Messages)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error", "invalid_messages")
		return
	}
	model := strings.TrimSpace(body.Model)
	if model == "" {
		model = settings.PublicModel
	}
	sessionID := newUUID()
	turnID := newUUID()
	upstreamPayload := map[string]any{
		"message":         prompt,
		"enable_critique": settings.EnableCritique,
		"session_id":      sessionID,
		"turn_id":         turnID,
		"workspace_id":    settings.WorkspaceID,
		"model_id":        settings.ModelID,
	}
	payloadBytes, _ := json.Marshal(upstreamPayload)
	ctx, cancel := context.WithTimeout(r.Context(), settings.Timeout)
	defer cancel()
	upstreamRequest, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstreamChatURL, bytes.NewReader(payloadBytes))
	upstreamRequest.Header.Set("Accept", "*/*")
	upstreamRequest.Header.Set("Content-Type", "application/json;charset=UTF-8;text/event-stream")
	upstreamRequest.Header.Set("Origin", wendaoOrigin)
	upstreamRequest.Header.Set("Referer", wendaoOrigin+"/")
	upstreamRequest.Header.Set("User-Agent", "wendao-web2api/"+version)
	upstreamRequest.Header.Set("X-Requested-With", "XMLHttpRequest")
	upstreamRequest.Header.Set("login_type", "front")
	upstreamRequest.Header.Set("credentials", "include")
	upstreamRequest.Header.Set("Cookie", settings.CookieHeader)

	// A separate client avoids any jar rewriting the explicit Authorization cookie.
	client := &http.Client{Timeout: 0}
	upstream, err := client.Do(upstreamRequest)
	if err != nil {
		if upstream != nil {
			upstream.Body.Close()
		}
		writeError(w, http.StatusBadGateway, "could not connect to WenDao", "upstream_error", "upstream_unreachable")
		return
	}
	defer upstream.Body.Close()
	if upstream.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(upstream.Body, 1<<20))
		message := upstreamErrorText(raw)
		if upstream.StatusCode == http.StatusUnauthorized || upstream.StatusCode == http.StatusForbidden {
			if !settings.Manual {
				g.auth.forceRelogin("闻道登录已失效，请重新扫码", true)
				writeError(w, http.StatusServiceUnavailable, "需要扫码登录，请打开 "+authPageURL(), "authentication_error", "authentication_required")
				return
			}
			writeError(w, http.StatusBadGateway, "WenDao rejected the stored session; refresh the cookie ("+message+")", "upstream_error", "upstream_auth_failed")
			return
		}
		writeError(w, http.StatusBadGateway, fmt.Sprintf("WenDao returned HTTP %d: %s", upstream.StatusCode, message), "upstream_error", "upstream_http_error")
		return
	}
	contentType := strings.ToLower(upstream.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "text/event-stream") {
		raw, _ := io.ReadAll(io.LimitReader(upstream.Body, 1<<20))
		message := upstreamErrorText(raw)
		if !settings.Manual && looksLikeAuthError(message) {
			g.auth.forceRelogin("闻道登录已失效，请重新扫码", true)
			writeError(w, http.StatusServiceUnavailable, "需要扫码登录，请打开 "+authPageURL(), "authentication_error", "authentication_required")
			return
		}
		writeError(w, http.StatusBadGateway, "WenDao returned a non-SSE response: "+message, "upstream_error", "upstream_not_sse")
		return
	}

	if body.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		streamOpenAI(w, upstream.Body, model, body.StreamOptions.IncludeUsage, settings.IncludeReason)
		return
	}
	result, err := collectOpenAI(upstream.Body, model, settings.IncludeReason)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), "upstream_error", "upstream_stream_error")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func upstreamErrorText(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	var payload map[string]any
	if json.Unmarshal(raw, &payload) == nil {
		for _, key := range []string{"message", "detail", "msg", "error"} {
			if value, ok := payload[key].(string); ok && strings.TrimSpace(value) != "" {
				return truncateRunes(strings.TrimSpace(value), 500)
			}
			if nested, ok := payload[key].(map[string]any); ok {
				if message, ok := nested["message"].(string); ok && strings.TrimSpace(message) != "" {
					return truncateRunes(strings.TrimSpace(message), 500)
				}
			}
		}
	}
	if len(text) > 500 {
		text = text[:500]
	}
	if text == "" {
		text = "WenDao returned an empty error response"
	}
	return text
}

func looksLikeAuthError(message string) bool {
	lowered := strings.ToLower(message)
	for _, marker := range []string{"未登录", "登录失效", "登录已失效", "登录过期", "登录已过期", "unauthorized", "authentication required"} {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

type tokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func usageFromFrame(frame map[string]any) *tokenUsage {
	raw, ok := frame["usage"].(map[string]any)
	if !ok {
		return nil
	}
	if frame["type"] == "__done" {
		if tokens, ok := raw["tokens"].(map[string]any); ok {
			raw = tokens
		}
	}
	prompt := numberValue(raw["input"]) + numberValue(raw["cacheRead"]) + numberValue(raw["cacheWrite"])
	completion := numberValue(raw["output"])
	total := numberValue(raw["totalTokens"])
	if total == 0 {
		total = prompt + completion
	}
	if total <= 0 {
		return nil
	}
	return &tokenUsage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total}
}

func deltasFromFrame(frame map[string]any, includeReasoning bool) []map[string]string {
	if frame["type"] != "message_update" {
		return nil
	}
	event, ok := frame["assistantMessageEvent"].(map[string]any)
	if !ok {
		return nil
	}
	delta, ok := event["delta"].(string)
	if !ok {
		return nil
	}
	switch event["type"] {
	case "text_delta":
		return []map[string]string{{"content": delta}}
	case "thinking_delta":
		if includeReasoning {
			return []map[string]string{{"reasoning_content": delta}}
		}
	}
	return nil
}

func finishReasonFromFrame(frame map[string]any, current string) string {
	if frame["type"] != "turn_end" {
		return current
	}
	message, _ := frame["message"].(map[string]any)
	reason := stringValue(message["stopReason"])
	switch reason {
	case "length", "max_tokens":
		return "length"
	case "content_filter":
		return "content_filter"
	default:
		return "stop"
	}
}

func streamErrorFromFrame(frame map[string]any) string {
	if frame["type"] == "error" {
		if message, ok := frame["message"].(string); ok {
			return message
		}
		return "upstream error"
	}
	if event, ok := frame["assistantMessageEvent"].(map[string]any); ok && event["type"] == "error" {
		return truncateRunes(stringValue(event["error"]), 500)
	}
	return ""
}

func iterateSSE(reader io.Reader, callback func(map[string]any) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		raw := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if strings.TrimSpace(raw) == "[DONE]" {
			return nil
		}
		var frame map[string]any
		if json.Unmarshal([]byte(raw), &frame) != nil {
			return nil
		}
		return callback(frame)
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			dataLines = append(dataLines, value)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

func chunkObject(id string, created int64, model string, delta map[string]any, finish any, choices []map[string]any, usage *tokenUsage) map[string]any {
	if choices == nil {
		if delta == nil {
			delta = map[string]any{}
		}
		choices = []map[string]any{{
			"index":         0,
			"delta":         delta,
			"finish_reason": finish,
		}}
	}
	value := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": choices,
	}
	if usage != nil {
		value["usage"] = usage
	}
	return value
}

func writeSSE(writer io.Writer, value any) error {
	if value == "[DONE]" {
		_, err := io.WriteString(writer, "data: [DONE]\n\n")
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(writer, "data: %s\n\n", data)
	return err
}

func streamOpenAI(writer http.ResponseWriter, reader io.Reader, model string, includeUsage, includeReasoning bool) {
	flusher, _ := writer.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	id := "chatcmpl-" + strings.ReplaceAll(newUUID(), "-", "")
	created := time.Now().Unix()
	_ = writeSSE(writer, chunkObject(id, created, model, map[string]any{"role": "assistant", "content": ""}, nil, nil, nil))
	flush()
	var usage *tokenUsage
	finishReason := "stop"
	err := iterateSSE(reader, func(frame map[string]any) error {
		if problem := streamErrorFromFrame(frame); problem != "" {
			return errors.New(problem)
		}
		if next := usageFromFrame(frame); next != nil {
			usage = next
		}
		finishReason = finishReasonFromFrame(frame, finishReason)
		for _, delta := range deltasFromFrame(frame, includeReasoning) {
			converted := make(map[string]any, len(delta))
			for key, value := range delta {
				converted[key] = value
			}
			if err := writeSSE(writer, chunkObject(id, created, model, converted, nil, nil, nil)); err != nil {
				return err
			}
			flush()
		}
		return nil
	})
	if err != nil {
		_ = writeSSE(writer, map[string]any{"error": map[string]any{
			"message": truncateRunes(err.Error(), 500),
			"type":    "upstream_error",
			"param":   nil,
			"code":    "upstream_stream_error",
		}})
		_ = writeSSE(writer, "[DONE]")
		flush()
		return
	}
	_ = writeSSE(writer, chunkObject(id, created, model, map[string]any{}, finishReason, nil, nil))
	if includeUsage {
		if usage == nil {
			usage = &tokenUsage{}
		}
		_ = writeSSE(writer, chunkObject(id, created, model, nil, nil, []map[string]any{}, usage))
	}
	_ = writeSSE(writer, "[DONE]")
	flush()
}

func collectOpenAI(reader io.Reader, model string, includeReasoning bool) (map[string]any, error) {
	var content strings.Builder
	var reasoning strings.Builder
	var usage *tokenUsage
	finishReason := "stop"
	err := iterateSSE(reader, func(frame map[string]any) error {
		if problem := streamErrorFromFrame(frame); problem != "" {
			return errors.New(problem)
		}
		if next := usageFromFrame(frame); next != nil {
			usage = next
		}
		finishReason = finishReasonFromFrame(frame, finishReason)
		for _, delta := range deltasFromFrame(frame, includeReasoning) {
			if value, ok := delta["content"]; ok {
				content.WriteString(value)
			}
			if value, ok := delta["reasoning_content"]; ok {
				reasoning.WriteString(value)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	message := map[string]any{"role": "assistant", "content": content.String()}
	if includeReasoning && reasoning.Len() > 0 {
		message["reasoning_content"] = reasoning.String()
	}
	result := map[string]any{
		"id":      "chatcmpl-" + strings.ReplaceAll(newUUID(), "-", ""),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       message,
			"finish_reason": finishReason,
		}},
	}
	if usage != nil {
		result["usage"] = usage
	}
	return result, nil
}

func logStartup(address string) {
	log.Printf("WenDao Web2API %s listening on http://%s", version, address)
	log.Printf("Open http://%s/auth for login status and QR authentication", address)
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	wendaoOrigin   = "https://wendao.libsp.net"
	passportOrigin = "https://passport2.chaoxing.com"
	defaultModelID = "e7da8ee2-cf38-11ef-82ce-0242ac110002"
	browserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0"
)

type credentials struct {
	CookieHeader       string  `json:"-"`
	WorkspaceID        string  `json:"workspace_id"`
	ModelID            string  `json:"model_id"`
	ExpiresAt          float64 `json:"expires_at,omitempty"`
	AuthorizedAt       float64 `json:"authorized_at,omitempty"`
	AccountFingerprint string  `json:"account_fingerprint,omitempty"`
}

type authStatus struct {
	OK             bool     `json:"ok"`
	Phase          string   `json:"phase"`
	Message        string   `json:"message"`
	Account        string   `json:"account"`
	QRReady        bool     `json:"qr_available"`
	QRRevision     int      `json:"qr_revision"`
	CookieExpires  *float64 `json:"cookie_expires_at"`
	CachePath      string   `json:"cache_path"`
	WorkspaceHint  string   `json:"workspace_hint"`
	ModelID        string   `json:"model_id"`
	EncryptionMode string   `json:"encryption"`
}

type authManager struct {
	mu              sync.RWMutex
	cachePath       string
	pollInterval    time.Duration
	checkInterval   time.Duration
	expirySkew      time.Duration
	rootCtx         context.Context
	cancelAll       context.CancelFunc
	loginCancel     context.CancelFunc
	maintenanceEnd  context.CancelFunc
	credentials     *credentials
	phase           string
	message         string
	account         string
	qrImage         []byte
	qrContentType   string
	qrRevision      int
	qrCreatedAt     time.Time
	lastServerCheck time.Time
	initialized     bool
	encryptionMode  string
}

func newAuthManager() *authManager {
	root, cancel := context.WithCancel(context.Background())
	return &authManager{
		cachePath:      authCachePath(),
		pollInterval:   durationEnv("WENDAO_QR_POLL_SECONDS", 2*time.Second),
		checkInterval:  durationEnv("WENDAO_AUTH_CHECK_SECONDS", 15*time.Minute),
		expirySkew:     60 * time.Second,
		rootCtx:        root,
		cancelAll:      cancel,
		phase:          "starting",
		message:        "正在检查本地登录状态",
		qrContentType:  "image/jpeg",
		encryptionMode: "Windows DPAPI",
	}
}

func durationEnv(name string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	var seconds float64
	if _, err := fmt.Sscanf(value, "%f", &seconds); err != nil || seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds * float64(time.Second))
}

func authCachePath() string {
	if configured := strings.TrimSpace(os.Getenv("WENDAO_AUTH_CACHE")); configured != "" {
		return configured
	}
	return filepath.Join(configDirectory(), "auth.json")
}

func configDirectory() string {
	if configured := strings.TrimSpace(os.Getenv("WENDAO_CONFIG_DIR")); configured != "" {
		return filepath.Clean(configured)
	}
	if executable, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(executable), "config")
	}
	return "config"
}

func (m *authManager) setState(phase, message string) {
	m.mu.Lock()
	m.phase = phase
	m.message = message
	m.mu.Unlock()
}

func (m *authManager) currentCredentials() *credentials {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.credentials == nil {
		return nil
	}
	copyCredentials := *m.credentials
	return &copyCredentials
}

func (m *authManager) status() authStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	status := authStatus{
		OK:             m.phase == "authenticated" && m.credentials != nil,
		Phase:          m.phase,
		Message:        m.message,
		Account:        m.account,
		QRReady:        len(m.qrImage) > 0 && (m.phase == "waiting_scan" || m.phase == "scanned"),
		QRRevision:     m.qrRevision,
		CachePath:      m.cachePath,
		EncryptionMode: m.encryptionMode,
	}
	if m.credentials != nil {
		status.ModelID = m.credentials.ModelID
		status.WorkspaceHint = "已绑定 · 自动发现"
		if m.credentials.ExpiresAt > 0 {
			expires := m.credentials.ExpiresAt
			status.CookieExpires = &expires
		}
	}
	return status
}

func (m *authManager) qr() ([]byte, string, int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.qrImage) == 0 {
		return nil, "", m.qrRevision
	}
	return append([]byte(nil), m.qrImage...), m.qrContentType, m.qrRevision
}

func (m *authManager) initialize() bool {
	m.mu.Lock()
	if m.initialized {
		m.mu.Unlock()
		return m.status().OK
	}
	m.initialized = true
	m.mu.Unlock()

	cached, err := m.loadCache()
	if err == nil && m.cookieStillUnexpired(cached) {
		fingerprint, validationErr := m.validateAuthorization(cached.CookieHeader)
		if validationErr != nil {
			m.mu.Lock()
			m.credentials = cached
			m.mu.Unlock()
			m.setState("authenticated", "已加载本地登录，闻道暂时无法连接")
			m.lastServerCheck = time.Now()
			m.startMaintenance()
			return true
		}
		if fingerprint != "" {
			sameAccount := cached.AccountFingerprint != "" && cached.AccountFingerprint == fingerprint
			workspace, workspaceErr := m.ensureWorkspace(cached.CookieHeader, cached.WorkspaceID, sameAccount)
			if workspaceErr == nil {
				cached.WorkspaceID = workspace
				cached.AccountFingerprint = fingerprint
				if configured := strings.TrimSpace(os.Getenv("WENDAO_MODEL_ID")); configured != "" {
					cached.ModelID = configured
				} else if cached.ModelID == "" {
					cached.ModelID = defaultModelID
				}
				_ = m.saveCache(cached)
				m.mu.Lock()
				m.credentials = cached
				m.mu.Unlock()
				m.setState("authenticated", "本地登录仍有效，无需重新扫码")
				m.lastServerCheck = time.Now()
				m.startMaintenance()
				return true
			}
			if !errors.Is(workspaceErr, errNetwork) {
				m.mu.Lock()
				m.credentials = cached
				m.mu.Unlock()
				m.setState("authenticated", "已加载本地登录，工作空间将稍后重试")
				m.lastServerCheck = time.Now()
				m.startMaintenance()
				return true
			}
		}
	}

	m.startLogin("需要扫码登录，登录成功后会自动继续", true)
	return false
}

type staticError string

func (e staticError) Error() string { return string(e) }

const errNetwork = staticError("network unavailable")

func (m *authManager) cookieStillUnexpired(value *credentials) bool {
	if value == nil || !strings.HasPrefix(value.CookieHeader, "Authorization=") {
		return false
	}
	return value.ExpiresAt == 0 || value.ExpiresAt > float64(time.Now().Add(m.expirySkew).Unix())
}

func (m *authManager) startLogin(reason string, notify bool) {
	m.mu.Lock()
	if m.loginCancel != nil {
		m.loginCancel()
	}
	ctx, cancel := context.WithCancel(m.rootCtx)
	m.loginCancel = cancel
	m.credentials = nil
	m.phase = "starting"
	m.message = reason
	m.account = ""
	m.qrImage = nil
	m.mu.Unlock()

	go m.loginLoop(ctx)
	if notify && envBool("WENDAO_AUTO_OPEN_BROWSER", true) {
		go func() {
			time.Sleep(time.Second)
			_ = openBrowser(authPageURL())
		}()
	}
}

func (m *authManager) refreshQR() {
	if m.currentCredentials() == nil {
		m.startLogin("正在重新获取二维码", false)
	}
}

func (m *authManager) forceRelogin(reason string, notify bool) {
	m.startLogin(reason, notify)
}

func (m *authManager) loginLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		client, session, err := m.createQRSession(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.setState("error", m.publicError(err, "暂时无法连接登录服务，正在自动重试"))
			if !sleepContext(ctx, 2*time.Second) {
				return
			}
			continue
		}

		for {
			if time.Since(session.createdAt) >= 140*time.Second {
				break
			}
			outcome, statusType, nickname, err := m.pollQR(ctx, client, session)
			if err != nil {
				if ctx.Err() == nil {
					m.setState("error", m.publicError(err, "扫码状态查询失败，正在自动重试"))
				}
				break
			}
			if outcome == "success" {
				m.setState("confirming", "已确认登录，正在获取闻道凭证")
				if err := m.completeLogin(ctx, client, session); err != nil {
					if ctx.Err() == nil {
						m.setState("error", m.publicError(err, "取得登录凭证失败，正在刷新二维码"))
					}
					break
				}
				return
			}
			switch statusType {
			case "4":
				m.mu.Lock()
				m.account = truncateRunes(strings.TrimSpace(nickname), 80)
				m.phase = "scanned"
				m.message = "已扫码，请在手机学习通上点击确认"
				m.mu.Unlock()
			case "2":
				m.setState("starting", "二维码已过期，正在自动刷新")
				goto refresh
			case "6":
				m.setState("starting", "手机端已取消，正在刷新二维码")
				goto refresh
			case "7":
				m.setState("starting", "扫码登录未通过，正在刷新二维码")
				goto refresh
			default:
				m.setState("waiting_scan", "请使用学习通 App 扫码登录")
			}
			if !sleepContext(ctx, m.pollInterval) {
				return
			}
		}
	refresh:
		m.mu.Lock()
		m.qrImage = nil
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
	}
}

func (m *authManager) publicError(err error, fallback string) string {
	var authErr staticError
	if errors.As(err, &authErr) {
		return authErr.Error()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fallback
	}
	return fallback
}

func sleepContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type qrSession struct {
	uuid             string
	enc              string
	fid              string
	authorizationURL string
	callbackURL      string
	createdAt        time.Time
}

func (m *authManager) createQRSession(ctx context.Context) (*http.Client, *qrSession, error) {
	m.setState("starting", "正在获取登录二维码")
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 30 * time.Second}

	linkRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, wendaoOrigin+"/api/user/current_auth_link", nil)
	linkRequest.Header.Set("Accept", "*/*")
	linkRequest.Header.Set("X-Requested-With", "XMLHttpRequest")
	linkRequest.Header.Set("login_type", "front")
	linkRequest.Header.Set("User-Agent", browserUA)
	linkResponse, err := client.Do(linkRequest)
	if err != nil {
		return nil, nil, err
	}
	linkBody, readErr := io.ReadAll(io.LimitReader(linkResponse.Body, 1<<20))
	linkResponse.Body.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	if linkResponse.StatusCode != http.StatusOK {
		return nil, nil, staticError("闻道登录服务暂时不可用")
	}
	var linkPayload struct {
		Code int `json:"code"`
		Data struct {
			AuthorizationURL string `json:"authorization_url"`
		} `json:"data"`
	}
	if json.Unmarshal(linkBody, &linkPayload) != nil || linkPayload.Code != 200 || linkPayload.Data.AuthorizationURL == "" {
		return nil, nil, staticError("闻道没有返回可用的登录地址")
	}
	authorizationURL := linkPayload.Data.AuthorizationURL
	parsedAuth, err := url.Parse(authorizationURL)
	if err != nil || parsedAuth.Scheme != "https" || (parsedAuth.Hostname() != "chaoxing.com" && !strings.HasSuffix(parsedAuth.Hostname(), ".chaoxing.com")) {
		return nil, nil, staticError("闻道返回了不在预期域名的登录地址")
	}
	callbackURL := parsedAuth.Query().Get("refer")
	parsedCallback, err := url.Parse(callbackURL)
	if err != nil || parsedCallback.Scheme != "https" || parsedCallback.Hostname() != "wendao.libsp.net" {
		callbackURL = wendaoOrigin + "/api/user/toLogin"
	}

	loginRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, authorizationURL, nil)
	loginRequest.Header.Set("Accept", "text/html,application/xhtml+xml,*/*")
	loginRequest.Header.Set("User-Agent", browserUA)
	loginResponse, err := client.Do(loginRequest)
	if err != nil {
		return nil, nil, err
	}
	loginBody, readErr := io.ReadAll(io.LimitReader(loginResponse.Body, 2<<20))
	loginResponse.Body.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	if loginResponse.StatusCode != http.StatusOK {
		return nil, nil, staticError("登录页暂时不可用")
	}
	hidden := extractInputValues(string(loginBody))
	uuidValue := hidden["uuid"]
	encValue := hidden["enc"]
	fidValue := hidden["fid"]
	if fidValue == "" {
		fidValue = parsedAuth.Query().Get("fid")
	}
	if uuidValue == "" || encValue == "" || fidValue == "" {
		return nil, nil, staticError("登录页结构发生变化，无法取得二维码参数")
	}

	qrURL := passportOrigin + "/createqr?uuid=" + url.QueryEscape(uuidValue) + "&fid=" + url.QueryEscape(fidValue)
	qrRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, qrURL, nil)
	qrRequest.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	qrRequest.Header.Set("Referer", authorizationURL)
	qrRequest.Header.Set("User-Agent", browserUA)
	qrResponse, err := client.Do(qrRequest)
	if err != nil {
		return nil, nil, err
	}
	qrBody, readErr := io.ReadAll(io.LimitReader(qrResponse.Body, 2<<20))
	qrResponse.Body.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	contentType := strings.ToLower(strings.Split(qrResponse.Header.Get("Content-Type"), ";")[0])
	if qrResponse.StatusCode != http.StatusOK || !strings.HasPrefix(contentType, "image/") || len(qrBody) < 200 {
		return nil, nil, staticError("登录服务没有返回二维码图片")
	}

	session := &qrSession{
		uuid:             uuidValue,
		enc:              encValue,
		fid:              fidValue,
		authorizationURL: authorizationURL,
		callbackURL:      callbackURL,
		createdAt:        time.Now(),
	}
	m.mu.Lock()
	m.qrImage = qrBody
	m.qrContentType = contentType
	m.qrRevision++
	m.qrCreatedAt = session.createdAt
	m.phase = "waiting_scan"
	m.message = "请使用学习通 App 扫码登录"
	m.account = ""
	m.mu.Unlock()
	return client, session, nil
}

var (
	inputTagPattern  = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	inputAttrPattern = regexp.MustCompile(`(?is)([a-zA-Z0-9_-]+)\s*=\s*["']([^"']*)["']`)
)

func extractInputValues(html string) map[string]string {
	values := make(map[string]string)
	for _, tag := range inputTagPattern.FindAllString(html, -1) {
		id := ""
		value := ""
		for _, match := range inputAttrPattern.FindAllStringSubmatch(tag, -1) {
			switch strings.ToLower(match[1]) {
			case "id":
				id = match[2]
			case "value":
				value = match[2]
			}
		}
		if id != "" {
			values[id] = value
		}
	}
	return values
}

func (m *authManager) pollQR(ctx context.Context, client *http.Client, session *qrSession) (string, string, string, error) {
	form := url.Values{}
	form.Set("enc", session.enc)
	form.Set("uuid", session.uuid)
	form.Set("doubleFactorLogin", "0")
	form.Set("forbidotherlogin", "0")
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, passportOrigin+"/getauthstatus/v2", strings.NewReader(form.Encode()))
	request.Header.Set("Accept", "*/*")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	request.Header.Set("Origin", passportOrigin)
	request.Header.Set("Referer", session.authorizationURL)
	request.Header.Set("User-Agent", browserUA)
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	response, err := client.Do(request)
	if err != nil {
		return "", "", "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", "", "", staticError("扫码状态服务暂时不可用")
	}
	var payload map[string]any
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload) != nil {
		return "", "", "", staticError("登录状态响应格式发生变化")
	}
	statusText := strings.ToLower(fmt.Sprint(payload["status"]))
	if payload["status"] == true || statusText == "true" {
		return "success", "", "", nil
	}
	statusType := fmt.Sprint(payload["type"])
	nickname := ""
	if value, ok := payload["nickname"].(string); ok {
		nickname = value
	}
	if statusType == "3" {
		m.setState("waiting_scan", "请使用学习通 App 扫码登录")
	}
	return "pending", statusType, nickname, nil
}

func (m *authManager) completeLogin(ctx context.Context, client *http.Client, session *qrSession) error {
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, session.callbackURL, nil)
	request.Header.Set("Accept", "text/html,application/xhtml+xml,*/*")
	request.Header.Set("User-Agent", browserUA)
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	response.Body.Close()
	if response.StatusCode >= 400 {
		return staticError("闻道登录回调失败")
	}

	parsedOrigin, _ := url.Parse(wendaoOrigin + "/")
	cookieValue := ""
	cookieExpires := 0.0
	for _, cookie := range client.Jar.Cookies(parsedOrigin) {
		if cookie.Name == "Authorization" {
			cookieValue = cookie.Value
			if !cookie.Expires.IsZero() {
				cookieExpires = float64(cookie.Expires.Unix())
			}
			break
		}
	}
	if cookieValue == "" {
		return staticError("扫码成功但未取得闻道登录 Cookie，正在刷新二维码")
	}
	cookieHeader := "Authorization=" + cookieValue
	fingerprint, err := m.validateAuthorization(cookieHeader)
	if err != nil || fingerprint == "" {
		return staticError("闻道未接受新登录凭证，正在刷新二维码")
	}
	previous, _ := m.loadCache()
	sameAccount := previous != nil && previous.AccountFingerprint != "" && previous.AccountFingerprint == fingerprint
	priorWorkspace := strings.TrimSpace(os.Getenv("WENDAO_WORKSPACE_ID"))
	if priorWorkspace == "" && previous != nil && sameAccount {
		priorWorkspace = previous.WorkspaceID
	}
	workspaceID, err := m.ensureWorkspace(cookieHeader, priorWorkspace, sameAccount)
	if err != nil {
		return err
	}
	modelID := strings.TrimSpace(os.Getenv("WENDAO_MODEL_ID"))
	if modelID == "" {
		modelID = defaultModelID
	}
	now := float64(time.Now().Unix())
	value := &credentials{
		CookieHeader:       cookieHeader,
		WorkspaceID:        workspaceID,
		ModelID:            modelID,
		ExpiresAt:          cookieExpires,
		AuthorizedAt:       now,
		AccountFingerprint: fingerprint,
	}
	if err := m.saveCache(value); err != nil {
		return staticError("登录成功，但无法写入本机加密缓存")
	}
	m.mu.Lock()
	m.credentials = value
	m.account = ""
	m.qrImage = nil
	m.phase = "authenticated"
	m.message = "登录成功，网关已经可以使用"
	m.mu.Unlock()
	m.lastServerCheck = time.Now()
	m.startMaintenance()
	return nil
}

func authHeaders(cookieHeader string) http.Header {
	headers := make(http.Header)
	headers.Set("Accept", "*/*")
	headers.Set("X-Requested-With", "XMLHttpRequest")
	headers.Set("login_type", "front")
	headers.Set("User-Agent", browserUA)
	headers.Set("Cookie", cookieHeader)
	return headers
}

func (m *authManager) validateAuthorization(cookieHeader string) (string, error) {
	ctx, cancel := context.WithTimeout(m.rootCtx, 30*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, wendaoOrigin+"/api/user", nil)
	request.Header = authHeaders(cookieHeader)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errNetwork, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return "", nil
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %d", errNetwork, response.StatusCode)
	}
	var payload struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&payload) != nil || payload.Code != 200 || payload.Data == nil {
		return "", nil
	}
	username := stringValue(payload.Data["username"])
	nickname := stringValue(payload.Data["nick_name"])
	if username == "ip访问默认用户" || nickname == "IP_LOGIN_USER" || payload.Data["uid"] == nil || payload.Data["uid"] == "" {
		return "", nil
	}
	stableID := stringValue(payload.Data["id"])
	if stableID == "" {
		stableID = stringValue(payload.Data["uid"])
	}
	if stableID == "" {
		return "", nil
	}
	sum := sha256.Sum256([]byte(stableID))
	return hex.EncodeToString(sum[:12]), nil
}

func (m *authManager) workspaceUsable(cookieHeader, workspaceID string) (bool, error) {
	if workspaceID == "" {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(m.rootCtx, 30*time.Second)
	defer cancel()
	endpoint := wendaoOrigin + "/api/workspace/" + url.PathEscape(workspaceID) + "/resources"
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	request.Header = authHeaders(cookieHeader)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNetwork, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("%w: HTTP %d", errNetwork, response.StatusCode)
	}
	var payload map[string]any
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload) != nil {
		return false, nil
	}
	return numberValue(payload["code"]) == 200, nil
}

func (m *authManager) acquireWorkspace(cookieHeader string) (string, error) {
	ctx, cancel := context.WithTimeout(m.rootCtx, 30*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, wendaoOrigin+"/api/workspace/acquire_temp_workspace", bytes.NewBufferString("{}"))
	request.Header = authHeaders(cookieHeader)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errNetwork, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", staticError("登录成功，但无法创建闻道工作空间")
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload) != nil || payload.Code != 200 || payload.Data.ID == "" {
		return "", staticError("登录成功，但无法创建闻道工作空间")
	}
	return payload.Data.ID, nil
}

func (m *authManager) ensureWorkspace(cookieHeader, priorWorkspace string, sameAccount bool) (string, error) {
	candidates := make([]string, 0, 2)
	if configured := strings.TrimSpace(os.Getenv("WENDAO_WORKSPACE_ID")); configured != "" {
		candidates = append(candidates, configured)
	}
	if priorWorkspace != "" && (sameAccount || len(candidates) == 0) {
		candidates = append(candidates, priorWorkspace)
	}
	for _, candidate := range candidates {
		usable, err := m.workspaceUsable(cookieHeader, candidate)
		if err != nil {
			return "", err
		}
		if usable {
			return candidate, nil
		}
	}
	return m.acquireWorkspace(cookieHeader)
}

func (m *authManager) startMaintenance() {
	m.mu.Lock()
	if m.maintenanceEnd != nil {
		m.maintenanceEnd()
	}
	ctx, cancel := context.WithCancel(m.rootCtx)
	m.maintenanceEnd = cancel
	m.mu.Unlock()
	go m.maintenanceLoop(ctx)
}

func (m *authManager) maintenanceLoop(ctx context.Context) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			current := m.currentCredentials()
			if current == nil {
				return
			}
			now := time.Now()
			if current.ExpiresAt > 0 && current.ExpiresAt <= float64(now.Add(m.expirySkew).Unix()) {
				m.startLogin("登录凭证已过期，请重新扫码", true)
				return
			}
			if now.Sub(m.lastServerCheck) < m.checkInterval {
				continue
			}
			fingerprint, err := m.validateAuthorization(current.CookieHeader)
			if err != nil {
				continue
			}
			if fingerprint != "" {
				m.lastServerCheck = now
				continue
			}
			m.startLogin("闻道登录已失效，请重新扫码", true)
			return
		}
	}
}

func (m *authManager) close() {
	m.cancelAll()
	m.mu.Lock()
	if m.loginCancel != nil {
		m.loginCancel()
	}
	if m.maintenanceEnd != nil {
		m.maintenanceEnd()
	}
	m.mu.Unlock()
}

type cacheDocument struct {
	Version            int     `json:"version"`
	Protector          string  `json:"protector"`
	CookieBlob         string  `json:"cookie_blob"`
	WorkspaceID        string  `json:"workspace_id"`
	ModelID            string  `json:"model_id"`
	ExpiresAt          float64 `json:"expires_at,omitempty"`
	AuthorizedAt       float64 `json:"authorized_at,omitempty"`
	AccountFingerprint string  `json:"account_fingerprint,omitempty"`
}

func (m *authManager) loadCache() (*credentials, error) {
	data, err := os.ReadFile(m.cachePath)
	if err != nil {
		return nil, err
	}
	var document cacheDocument
	if json.Unmarshal(data, &document) != nil || document.Version != 1 || document.Protector != protectorName() {
		return nil, staticError("unsupported credential cache")
	}
	protected, err := base64.StdEncoding.DecodeString(document.CookieBlob)
	if err != nil {
		return nil, err
	}
	plain, err := unprotectSecret(protected)
	if err != nil {
		return nil, err
	}
	modelID := document.ModelID
	if modelID == "" {
		modelID = defaultModelID
	}
	return &credentials{
		CookieHeader:       string(plain),
		WorkspaceID:        document.WorkspaceID,
		ModelID:            modelID,
		ExpiresAt:          document.ExpiresAt,
		AuthorizedAt:       document.AuthorizedAt,
		AccountFingerprint: document.AccountFingerprint,
	}, nil
}

func (m *authManager) saveCache(value *credentials) error {
	if err := os.MkdirAll(filepath.Dir(m.cachePath), 0o700); err != nil {
		return err
	}
	protected, err := protectSecret([]byte(value.CookieHeader))
	if err != nil {
		return err
	}
	document := cacheDocument{
		Version:            1,
		Protector:          protectorName(),
		CookieBlob:         base64.StdEncoding.EncodeToString(protected),
		WorkspaceID:        value.WorkspaceID,
		ModelID:            value.ModelID,
		ExpiresAt:          value.ExpiresAt,
		AuthorizedAt:       value.AuthorizedAt,
		AccountFingerprint: value.AccountFingerprint,
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	temporary := m.cachePath + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, m.cachePath)
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func numberValue(value any) int {
	switch number := value.(type) {
	case float64:
		return int(number)
	case int:
		return number
	case json.Number:
		result, _ := number.Int64()
		return int(result)
	default:
		return 0
	}
}

func truncateRunes(value string, maximum int) string {
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	return string(runes[:maximum])
}

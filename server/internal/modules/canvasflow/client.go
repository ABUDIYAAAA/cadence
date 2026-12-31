package canvasflow

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError captures structured errors returned by CanvasFlow's OAuth and /api/v1 endpoints.
type APIError struct {
	Status     int
	Code       string
	RequestID  string
	RetryAfter int
	Reconnect  bool
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("canvasflow API error %d (%s)", e.Status, e.Code)
}

type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

type MeResponse struct {
	UserID    string   `json:"userId"`
	KaelID    *string  `json:"kaelId"`
	Scopes    []string `json:"scopes"`
	ExpiresAt string   `json:"expiresAt"`
}

type RemoteFormSummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status,omitempty"`
	BuilderURL string `json:"builderUrl,omitempty"`
}

type CreateRemoteFormResponse struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	BuilderURL string `json:"builderUrl"`
}

type RemoteFillLink struct {
	URL       string    `json:"url"`
	APIURL    string    `json:"apiUrl"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type RemoteAnswer struct {
	FieldID string `json:"fieldId"`
	Status  string `json:"status"`
	Value   any    `json:"value"`
	Scale   *int   `json:"scale,omitempty"`
}

type RemoteFileRef struct {
	ID      string `json:"id"`
	FieldID string `json:"fieldId"`
}

type RemoteResponse struct {
	ID              string          `json:"id"`
	CreatedAt       time.Time       `json:"createdAt"`
	ExternalID      *string         `json:"externalId"`
	Answers         []RemoteAnswer  `json:"answers"`
	Files           []RemoteFileRef `json:"files"`
	RespondentEmail *string         `json:"respondentEmail"`
}

type RemoteResponsesPage struct {
	Responses  []RemoteResponse `json:"responses"`
	Items      []RemoteResponse `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

// Client is a strict, timeout-bounded HTTP client for CanvasFlow's OAuth and v1 APIs.
type Client struct {
	origin       string
	clientID     string
	clientSecret string
	httpClient   *http.Client
}

func NewClient(origin, clientID, clientSecret string) *Client {
	return &Client{
		origin:       strings.TrimRight(strings.TrimSpace(origin), "/"),
		clientID:     strings.TrimSpace(clientID),
		clientSecret: strings.TrimSpace(clientSecret),
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("canvasflow client refuses HTTP redirects")
			},
		},
	}
}

// BuildAuthorizeURL creates the CanvasFlow /oauth/authorize URL with PKCE S256 and optional Kael hint.
func (c *Client) BuildAuthorizeURL(redirectURI, scope, state, verifier, identityProvider string) (string, error) {
	u, err := url.Parse(c.origin + "/oauth/authorize")
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scope)
	q.Set("state", state)
	q.Set("code_challenge", PKCEChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	if identityProvider != "" {
		q.Set("identity_provider", identityProvider)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *Client) basicAuthHeader() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.clientID+":"+c.clientSecret))
}

func (c *Client) requestToken(ctx context.Context, form url.Values) (*TokenPair, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", c.basicAuthHeader())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Lost response: refresh token may already be spent.
		return nil, &APIError{
			Status:    0,
			Code:      "network_error",
			Reconnect: true,
			Message:   fmt.Sprintf("no response from CanvasFlow token endpoint: %v", err),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		// Not processed: keep tokens intact and retry later.
		retryAfter, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		if retryAfter <= 0 {
			retryAfter = 60
		}
		return nil, &APIError{
			Status:     resp.StatusCode,
			Code:       "token_endpoint_busy",
			RetryAfter: retryAfter,
			Reconnect:  false,
			Message:    fmt.Sprintf("CanvasFlow token endpoint busy (%d)", resp.StatusCode),
		}
	}

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errBody)
		code := errBody.Error
		if code == "" {
			code = strconv.Itoa(resp.StatusCode)
		}
		return nil, &APIError{
			Status:    resp.StatusCode,
			Code:      code,
			Reconnect: code == "invalid_grant",
			Message:   fmt.Sprintf("CanvasFlow OAuth token request failed (%s)", code),
		}
	}

	var pair TokenPair
	if err := json.Unmarshal(raw, &pair); err != nil || pair.AccessToken == "" || pair.RefreshToken == "" {
		return nil, &APIError{
			Status:    resp.StatusCode,
			Code:      "incomplete_token_response",
			Reconnect: true,
			Message:   "incomplete token response from CanvasFlow",
		}
	}
	if pair.ExpiresIn <= 0 {
		pair.ExpiresIn = 3600
	}
	return &pair, nil
}

func (c *Client) ExchangeCode(ctx context.Context, code, verifier, redirectURI string) (*TokenPair, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	form.Set("redirect_uri", redirectURI)
	return c.requestToken(ctx, form)
}

func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (*TokenPair, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	return c.requestToken(ctx, form)
}

func (c *Client) RevokeToken(ctx context.Context, refreshToken string) error {
	form := url.Values{}
	form.Set("token", refreshToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/oauth/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.basicAuthHeader())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Code: "revoke_failed", Message: fmt.Sprintf("CanvasFlow revoke failed (%d)", resp.StatusCode)}
	}
	return nil
}

func (c *Client) callAPI(ctx context.Context, accessToken, method, apiPath string, body any, extraHeaders map[string]string, out any) error {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+"/api/v1"+apiPath, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &APIError{Status: 0, Code: "network_error", Message: fmt.Sprintf("CanvasFlow request failed: %v", err)}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Code      string `json:"code"`
			RequestID string `json:"requestId"`
			Title     string `json:"title"`
		}
		_ = json.Unmarshal(raw, &errBody)
		retryAfter, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &APIError{
			Status:     resp.StatusCode,
			Code:       errBody.Code,
			RequestID:  errBody.RequestID,
			RetryAfter: retryAfter,
			Message:    fmt.Sprintf("CanvasFlow answered %d %s", resp.StatusCode, errBody.Code),
		}
	}
	if out != nil && len(raw) > 0 {
		if rawPtr, ok := out.(*json.RawMessage); ok {
			*rawPtr = append(json.RawMessage(nil), raw...)
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode CanvasFlow response: %w", err)
		}
	}
	return nil
}

func (c *Client) WhoConnected(ctx context.Context, accessToken string) (*MeResponse, error) {
	var me MeResponse
	if err := c.callAPI(ctx, accessToken, http.MethodGet, "/me", nil, nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

func (c *Client) ListForms(ctx context.Context, accessToken string) ([]RemoteFormSummary, error) {
	var raw json.RawMessage
	if err := c.callAPI(ctx, accessToken, http.MethodGet, "/forms", nil, nil, &raw); err != nil {
		return nil, err
	}
	var list []RemoteFormSummary
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Forms []RemoteFormSummary `json:"forms"`
		Items []RemoteFormSummary `json:"items"`
		Data  []RemoteFormSummary `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	if len(wrapped.Forms) > 0 {
		return wrapped.Forms, nil
	}
	if len(wrapped.Items) > 0 {
		return wrapped.Items, nil
	}
	return wrapped.Data, nil
}

func (c *Client) GetFormSchema(ctx context.Context, accessToken, remoteFormID string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.callAPI(ctx, accessToken, http.MethodGet, "/forms/"+url.PathEscape(remoteFormID), nil, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *Client) CreateForm(ctx context.Context, accessToken, idempotencyKey, title, returnURL string) (*CreateRemoteFormResponse, error) {
	payload := map[string]any{"title": title}
	if strings.TrimSpace(returnURL) != "" {
		payload["returnUrl"] = strings.TrimSpace(returnURL)
	}
	var out CreateRemoteFormResponse
	if err := c.callAPI(ctx, accessToken, http.MethodPost, "/forms", payload, map[string]string{
		"Idempotency-Key": idempotencyKey,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateFillLink(ctx context.Context, accessToken, remoteFormID, externalID, websiteOrigin string) (*RemoteFillLink, error) {
	payload := map[string]any{
		"externalId": externalID,
		"origin":     websiteOrigin,
	}
	var out RemoteFillLink
	if err := c.callAPI(ctx, accessToken, http.MethodPost, "/forms/"+url.PathEscape(remoteFormID)+"/fill-links", payload, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetResponse(ctx context.Context, accessToken, remoteFormID, responseID string) (*RemoteResponse, error) {
	var out RemoteResponse
	err := c.callAPI(ctx, accessToken, http.MethodGet, "/forms/"+url.PathEscape(remoteFormID)+"/responses/"+url.PathEscape(responseID), nil, nil, &out)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListResponses(ctx context.Context, accessToken, remoteFormID, cursor string) (*RemoteResponsesPage, error) {
	p := "/forms/" + url.PathEscape(remoteFormID) + "/responses"
	if cursor != "" {
		p += "?cursor=" + url.QueryEscape(cursor)
	}
	var page RemoteResponsesPage
	if err := c.callAPI(ctx, accessToken, http.MethodGet, p, nil, nil, &page); err != nil {
		return nil, err
	}
	if len(page.Responses) == 0 && len(page.Items) > 0 {
		page.Responses = page.Items
	}
	return &page, nil
}

package handlers

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/httputil"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/secrets"
	"github.com/nickvd7/vaultrun/internal/steps"
)

const maxFetchBody = 1 << 20

// FetchHandler makes outbound HTTP calls from the API. The provider credential
// stays here: it is attached to the request and never returned to the caller.
type FetchHandler struct {
	h      *Hub
	client *http.Client
}

func NewFetchHandler(h *Hub) *FetchHandler {
	return &FetchHandler{h: h, client: httputil.NoRedirectClient(20 * time.Second)}
}

type fetchRequest struct {
	stepTicket
	Method  string            `json:"method"`
	URL     string            `json:"url" binding:"required"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	// Secret is the name of a brokered credential added as a Bearer token,
	// unless SecretHeader is set.
	Secret       string `json:"secret"`
	SecretHeader string `json:"secret_header"`
	SecretPrefix string `json:"secret_prefix"`
}

// Fetch POST /api/v1/sessions/:id/fetch
func (fh *FetchHandler) Fetch(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}

	var req fetchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "method not allowed"})
		return
	}
	if len(req.Body) > maxFetchBody {
		c.JSON(http.StatusBadRequest, gin.H{"error": "body too large"})
		return
	}
	if err := httputil.ValidatePublicURL(req.URL, true); err != nil {
		fh.deny(c, sessionID, req.URL, err.Error())
		return
	}
	u, err := url.Parse(req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid url"})
		return
	}
	if !hostAllowed(u.Hostname(), session.AllowedHosts) {
		fh.deny(c, sessionID, req.URL, "host is not in allowed_hosts")
		return
	}

	if sid := strings.TrimSpace(req.StepID); sid != "" && fh.h.steps != nil {
		stepID, err := uuid.Parse(sid)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid step_id"})
			return
		}
		peek, err := fh.h.steps.Get(c.Request.Context(), sessionID, stepID)
		if err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "step cannot be used: step not found"})
			return
		}
		if host := steps.ArgString(peek, "host"); host != "" && !strings.EqualFold(host, u.Hostname()) {
			fh.deny(c, sessionID, req.URL, "url host does not match the step")
			return
		}
		if raw := steps.ArgString(peek, "url"); raw != "" {
			su, err := url.Parse(raw)
			if err != nil || !strings.EqualFold(su.Hostname(), u.Hostname()) {
				fh.deny(c, sessionID, req.URL, "url host does not match the step")
				return
			}
		}
	}
	if _, ok := fh.h.consumeStep(c, sessionID, req.stepTicket, "fetch"); !ok {
		return
	}

	var secretVal string
	if name := strings.TrimSpace(req.Secret); name != "" {
		if fh.h.secrets == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "secrets broker is not configured"})
			return
		}
		if !fh.h.authorizeFetchSecret(c, name) {
			return
		}
		val, err := fh.h.secrets.GetSecret(c.Request.Context(), name)
		if err != nil {
			code, msg := secretClientError(name, err)
			c.JSON(code, gin.H{"error": msg})
			return
		}
		secretVal = val
	}

	var bodyReader io.Reader
	if req.Body != "" && method != http.MethodGet && method != http.MethodHead {
		bodyReader = strings.NewReader(req.Body)
	}
	out, err := http.NewRequestWithContext(c.Request.Context(), method, req.URL, bodyReader)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	for k, v := range req.Headers {
		if hopByHop(k) || strings.EqualFold(k, "Authorization") && secretVal != "" {
			continue
		}
		out.Header.Set(k, v)
	}
	if secretVal != "" {
		header := strings.TrimSpace(req.SecretHeader)
		if header == "" {
			header = "Authorization"
		}
		if hopByHop(header) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid secret_header"})
			return
		}
		prefix := req.SecretPrefix
		if prefix == "" && strings.EqualFold(header, "Authorization") {
			prefix = "Bearer "
		}
		out.Header.Set(header, prefix+secretVal)
	}

	resp, err := fh.client.Do(out)
	if err != nil {
		fh.deny(c, sessionID, req.URL, "upstream request failed")
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxFetchBody+1))
	truncated := len(raw) > maxFetchBody
	if truncated {
		raw = raw[:maxFetchBody]
	}
	text := string(raw)
	if secretVal != "" {
		text = secrets.NewRedactor(map[string]string{req.Secret: secretVal}).Redact(text)
	}

	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFetchCompleted,
		Metadata: models.JSONB{
			"method": method,
			"host":   u.Hostname(),
			"status": resp.StatusCode,
			"secret": req.Secret,
		},
	})
	c.JSON(http.StatusOK, gin.H{
		"status":    resp.StatusCode,
		"headers":   flattenHeaders(resp.Header),
		"body":      text,
		"truncated": truncated,
	})
}

func (fh *FetchHandler) deny(c *gin.Context, sessionID uuid.UUID, rawURL, reason string) {
	host := ""
	if u, err := url.Parse(rawURL); err == nil {
		host = u.Hostname()
	}
	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFetchDenied,
		Metadata:  models.JSONB{"host": host, "reason": reason},
	})
	c.JSON(http.StatusForbidden, gin.H{"error": reason})
}

func (h *Hub) authorizeFetchSecret(c *gin.Context, name string) bool {
	rh := &RunHandler{h: h}
	return rh.authorizeSecrets(c, []string{name})
}

func hostAllowed(host string, allowed []string) bool {
	if host == "" || len(allowed) == 0 {
		return false
	}
	host = strings.ToLower(host)
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if a == host {
			return true
		}
		if strings.HasPrefix(a, "*.") && strings.HasSuffix(host, a[1:]) {
			return true
		}
		if _, cidr, err := net.ParseCIDR(a); err == nil {
			if ip := net.ParseIP(host); ip != nil && cidr.Contains(ip) {
				return true
			}
		}
	}
	return false
}

func hopByHop(k string) bool {
	switch strings.ToLower(k) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailers", "transfer-encoding", "upgrade", "host", "content-length":
		return true
	}
	return false
}

func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vs := range h {
		if hopByHop(k) || strings.EqualFold(k, "set-cookie") {
			continue
		}
		out[k] = strings.Join(vs, ", ")
	}
	return out
}

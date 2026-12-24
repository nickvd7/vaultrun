package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/broker"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/secrets"
)

const brokerMaxBody = 1 << 20

// BrokerHandler runs S3, database and GitHub calls inside the API.
// The credential is read from the secrets provider and never returned.
type BrokerHandler struct {
	h *Hub
}

func NewBrokerHandler(h *Hub) *BrokerHandler {
	return &BrokerHandler{h: h}
}

type brokerSession struct {
	id      uuid.UUID
	session *models.Session
}

func (bh *BrokerHandler) session(c *gin.Context) (brokerSession, bool) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return brokerSession{}, false
	}
	session, ok := bh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return brokerSession{}, false
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return brokerSession{}, false
	}
	return brokerSession{id: sessionID, session: session}, true
}

func (bh *BrokerHandler) secret(c *gin.Context, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "secret name is required"})
		return "", false
	}
	if bh.h.secrets == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "secrets broker is not configured"})
		return "", false
	}
	if !bh.h.authorizeFetchSecret(c, name) {
		return "", false
	}
	val, err := bh.h.secrets.GetSecret(c.Request.Context(), name)
	if err != nil {
		code, msg := secretClientError(name, err)
		c.JSON(code, gin.H{"error": msg})
		return "", false
	}
	return val, true
}

func (bh *BrokerHandler) deny(c *gin.Context, sessionID uuid.UUID, kind, host, reason string) {
	bh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionBrokerDenied,
		Metadata:  models.JSONB{"kind": kind, "host": host, "reason": reason},
	})
	c.JSON(http.StatusForbidden, gin.H{"error": reason})
}

func (bh *BrokerHandler) done(c *gin.Context, sessionID uuid.UUID, kind, host string, extra models.JSONB) {
	meta := models.JSONB{"kind": kind, "host": host}
	for k, v := range extra {
		meta[k] = v
	}
	bh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionBrokerCompleted,
		Metadata:  meta,
	})
}

func redactAll(text string, values map[string]string) string {
	if len(values) == 0 {
		return text
	}
	return secrets.NewRedactor(values).Redact(text)
}

type s3BrokerRequest struct {
	stepTicket
	Operation          string `json:"operation" binding:"required"`
	Bucket             string `json:"bucket"`
	Key                string `json:"key"`
	Prefix             string `json:"prefix"`
	Content            string `json:"content"`
	ContentType        string `json:"content_type"`
	MaxKeys            int32  `json:"max_keys"`
	AccessKeySecret    string `json:"access_key_secret" binding:"required"`
	SecretKeySecret    string `json:"secret_key_secret" binding:"required"`
	SessionTokenSecret string `json:"session_token_secret"`
}

// S3 POST /api/v1/sessions/:id/s3
func (bh *BrokerHandler) S3(c *gin.Context) {
	bs, ok := bh.session(c)
	if !ok {
		return
	}
	var req s3BrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	switch op {
	case "list_buckets", "list", "get", "put", "delete", "head":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown s3 operation"})
		return
	}
	if op != "list_buckets" && strings.TrimSpace(req.Bucket) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bucket is required"})
		return
	}
	if (op == "get" || op == "put" || op == "delete" || op == "head") && strings.TrimSpace(req.Key) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "key is required"})
		return
	}
	if len(req.Content) > brokerMaxBody {
		c.JSON(http.StatusBadRequest, gin.H{"error": "content too large"})
		return
	}

	region := "us-east-1"
	endpoint := ""
	pathStyle := false
	if bh.h.cfg != nil {
		if bh.h.cfg.Broker.S3Region != "" {
			region = bh.h.cfg.Broker.S3Region
		}
		endpoint = bh.h.cfg.Broker.S3Endpoint
		pathStyle = bh.h.cfg.Broker.S3ForcePathStyle
	}
	bucket := req.Bucket
	if bucket == "" {
		bucket = "vaultrun"
	}
	hosts, err := broker.S3Hosts(bucket, region, endpoint)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if op == "list_buckets" && endpoint == "" {
		hosts = []string{"s3." + region + ".amazonaws.com", "s3.amazonaws.com"}
	}
	if err := broker.AnyHostAllowed(hosts, bs.session.AllowedHosts); err != nil {
		bh.deny(c, bs.id, "s3", hosts[0], err.Error())
		return
	}
	if _, ok := bh.h.consumeStep(c, bs.id, req.stepTicket, "s3_"+op); !ok {
		return
	}

	access, ok := bh.secret(c, req.AccessKeySecret)
	if !ok {
		return
	}
	secretKey, ok := bh.secret(c, req.SecretKeySecret)
	if !ok {
		return
	}
	token := ""
	if req.SessionTokenSecret != "" {
		token, ok = bh.secret(c, req.SessionTokenSecret)
		if !ok {
			return
		}
	}
	redact := map[string]string{req.AccessKeySecret: access, req.SecretKeySecret: secretKey}
	if token != "" {
		redact[req.SessionTokenSecret] = token
	}

	client, err := brokerS3Client(c.Request.Context(), region, endpoint, pathStyle, access, secretKey, token)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "s3 client"})
		return
	}
	body, err := runS3(c.Request.Context(), client, op, req)
	if err != nil {
		bh.deny(c, bs.id, "s3", hosts[0], "s3 request failed")
		return
	}
	body = redactAll(body, redact)
	bh.done(c, bs.id, "s3", hosts[0], models.JSONB{"operation": op, "bucket": req.Bucket})
	c.JSON(http.StatusOK, gin.H{"body": body})
}

func brokerS3Client(ctx context.Context, region, endpoint string, pathStyle bool, access, secret, token string) (*s3.Client, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(access, secret, token)),
	)
	if err != nil {
		return nil, err
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
		o.UsePathStyle = pathStyle
	}), nil
}

func runS3(ctx context.Context, client *s3.Client, op string, req s3BrokerRequest) (string, error) {
	switch op {
	case "list_buckets":
		out, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, bucket := range out.Buckets {
			fmt.Fprintf(&b, "%s\n", aws.ToString(bucket.Name))
		}
		return b.String(), nil
	case "list":
		maxKeys := req.MaxKeys
		if maxKeys <= 0 || maxKeys > 1000 {
			maxKeys = 100
		}
		in := &s3.ListObjectsV2Input{Bucket: aws.String(req.Bucket), MaxKeys: aws.Int32(maxKeys)}
		if req.Prefix != "" {
			in.Prefix = aws.String(req.Prefix)
		}
		out, err := client.ListObjectsV2(ctx, in)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, obj := range out.Contents {
			fmt.Fprintf(&b, "%s\n", aws.ToString(obj.Key))
		}
		return b.String(), nil
	case "get":
		out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(req.Bucket), Key: aws.String(req.Key)})
		if err != nil {
			return "", err
		}
		defer out.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(out.Body, brokerMaxBody+1))
		if err != nil {
			return "", err
		}
		if len(raw) > brokerMaxBody {
			return "", fmt.Errorf("object too large")
		}
		return string(raw), nil
	case "put":
		ct := req.ContentType
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		_, err := client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(req.Bucket), Key: aws.String(req.Key),
			Body: strings.NewReader(req.Content), ContentType: aws.String(ct),
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %d bytes", len(req.Content)), nil
	case "delete":
		_, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(req.Bucket), Key: aws.String(req.Key)})
		if err != nil {
			return "", err
		}
		return "deleted", nil
	case "head":
		out, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(req.Bucket), Key: aws.String(req.Key)})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("content_length=%d content_type=%s", aws.ToInt64(out.ContentLength), aws.ToString(out.ContentType)), nil
	}
	return "", fmt.Errorf("unknown operation")
}

type sqlBrokerRequest struct {
	stepTicket
	Secret string `json:"secret" binding:"required"`
	Mode   string `json:"mode" binding:"required"`
	SQL    string `json:"sql" binding:"required"`
}

// Query POST /api/v1/sessions/:id/query
func (bh *BrokerHandler) Query(c *gin.Context) {
	bs, ok := bh.session(c)
	if !ok {
		return
	}
	var req sqlBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "query" && mode != "execute" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be query or execute"})
		return
	}
	if len(req.SQL) > 64*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "sql too large"})
		return
	}
	dsn, ok := bh.secret(c, req.Secret)
	if !ok {
		return
	}
	host, err := broker.PostgresHost(dsn)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "postgres secret has no host"})
		return
	}
	if err := broker.DestinationAllowed(host, bs.session.AllowedHosts); err != nil {
		bh.deny(c, bs.id, "postgres", host, err.Error())
		return
	}
	if _, ok := bh.h.consumeStep(c, bs.id, req.stepTicket, "pg_"+mode); !ok {
		return
	}
	body, err := runPostgres(c.Request.Context(), dsn, mode, req.SQL)
	if err != nil {
		bh.deny(c, bs.id, "postgres", host, "database request failed")
		return
	}
	body = redactAll(body, map[string]string{req.Secret: dsn})
	bh.done(c, bs.id, "postgres", host, models.JSONB{"mode": mode})
	c.JSON(http.StatusOK, gin.H{"body": body})
}

func runPostgres(ctx context.Context, dsn, mode, statement string) (string, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return "", err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if mode == "execute" {
		res, err := db.ExecContext(ctx, statement)
		if err != nil {
			return "", err
		}
		n, _ := res.RowsAffected()
		return fmt.Sprintf("OK — %d row(s) affected", n), nil
	}
	rows, err := db.QueryContext(ctx, statement)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	return formatBrokerRows(rows)
}

func formatBrokerRows(rows *sql.Rows) (string, error) {
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(strings.Join(cols, " | "))
	b.WriteByte('\n')
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return "", err
		}
		parts := make([]string, len(cols))
		for i, v := range vals {
			if v == nil {
				parts[i] = "NULL"
			} else {
				parts[i] = fmt.Sprintf("%v", v)
			}
		}
		b.WriteString(strings.Join(parts, " | "))
		b.WriteByte('\n')
		n++
		if b.Len() > brokerMaxBody {
			return "", fmt.Errorf("result too large")
		}
	}
	fmt.Fprintf(&b, "(%d row(s))\n", n)
	return b.String(), rows.Err()
}

type mongoBrokerRequest struct {
	stepTicket
	Secret     string `json:"secret" binding:"required"`
	Operation  string `json:"operation" binding:"required"`
	Database   string `json:"database"`
	Collection string `json:"collection"`
	Filter     string `json:"filter"`
	Document   string `json:"document"`
	Update     string `json:"update"`
	Pipeline   string `json:"pipeline"`
	Many       bool   `json:"many"`
	Limit      int64  `json:"limit"`
}

// Mongo POST /api/v1/sessions/:id/mongo
func (bh *BrokerHandler) Mongo(c *gin.Context) {
	bs, ok := bh.session(c)
	if !ok {
		return
	}
	var req mongoBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	switch op {
	case "find", "insert", "update", "delete", "aggregate", "collections":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown mongo operation"})
		return
	}
	uri, ok := bh.secret(c, req.Secret)
	if !ok {
		return
	}
	host, err := broker.MongoHost(uri)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mongo secret has no host"})
		return
	}
	if err := broker.DestinationAllowed(host, bs.session.AllowedHosts); err != nil {
		bh.deny(c, bs.id, "mongo", host, err.Error())
		return
	}
	if _, ok := bh.h.consumeStep(c, bs.id, req.stepTicket, "mongo_"+op); !ok {
		return
	}
	body, err := runMongo(c.Request.Context(), uri, req, op)
	if err != nil {
		bh.deny(c, bs.id, "mongo", host, "database request failed")
		return
	}
	body = redactAll(body, map[string]string{req.Secret: uri})
	bh.done(c, bs.id, "mongo", host, models.JSONB{"operation": op})
	c.JSON(http.StatusOK, gin.H{"body": body})
}

func runMongo(ctx context.Context, uri string, req mongoBrokerRequest, op string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return "", err
	}
	defer client.Disconnect(context.Background())
	dbName := req.Database
	if dbName == "" {
		dbName = "test"
	}
	db := client.Database(dbName)
	if op == "collections" {
		names, err := db.ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return "", err
		}
		return strings.Join(names, "\n"), nil
	}
	if req.Collection == "" {
		return "", fmt.Errorf("collection is required")
	}
	coll := db.Collection(req.Collection)
	switch op {
	case "find":
		filter, err := parseBrokerDoc(req.Filter)
		if err != nil {
			return "", err
		}
		limit := req.Limit
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		cur, err := coll.Find(ctx, filter, options.Find().SetLimit(limit))
		if err != nil {
			return "", err
		}
		defer cur.Close(ctx)
		var b strings.Builder
		for cur.Next(ctx) {
			raw, err := bson.MarshalExtJSON(cur.Current, false, false)
			if err != nil {
				return "", err
			}
			b.Write(raw)
			b.WriteByte('\n')
			if b.Len() > brokerMaxBody {
				return "", fmt.Errorf("result too large")
			}
		}
		return b.String(), cur.Err()
	case "insert":
		doc, err := parseBrokerDoc(req.Document)
		if err != nil {
			return "", err
		}
		res, err := coll.InsertOne(ctx, doc)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("inserted %v", res.InsertedID), nil
	case "update":
		filter, err := parseBrokerDoc(req.Filter)
		if err != nil {
			return "", err
		}
		update, err := parseBrokerDoc(req.Update)
		if err != nil {
			return "", err
		}
		if req.Many {
			res, err := coll.UpdateMany(ctx, filter, update)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("matched=%d modified=%d", res.MatchedCount, res.ModifiedCount), nil
		}
		res, err := coll.UpdateOne(ctx, filter, update)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("matched=%d modified=%d", res.MatchedCount, res.ModifiedCount), nil
	case "delete":
		filter, err := parseBrokerDoc(req.Filter)
		if err != nil {
			return "", err
		}
		if req.Many {
			res, err := coll.DeleteMany(ctx, filter)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("deleted=%d", res.DeletedCount), nil
		}
		res, err := coll.DeleteOne(ctx, filter)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted=%d", res.DeletedCount), nil
	case "aggregate":
		var pipeline []bson.D
		if err := bson.UnmarshalExtJSON([]byte(req.Pipeline), false, &pipeline); err != nil {
			return "", fmt.Errorf("pipeline must be a JSON array")
		}
		cur, err := coll.Aggregate(ctx, pipeline)
		if err != nil {
			return "", err
		}
		defer cur.Close(ctx)
		var b strings.Builder
		for cur.Next(ctx) {
			raw, err := bson.MarshalExtJSON(cur.Current, false, false)
			if err != nil {
				return "", err
			}
			b.Write(raw)
			b.WriteByte('\n')
		}
		return b.String(), cur.Err()
	}
	return "", fmt.Errorf("unknown operation")
}

func parseBrokerDoc(raw string) (bson.D, error) {
	if strings.TrimSpace(raw) == "" {
		return bson.D{}, nil
	}
	var doc bson.D
	if err := bson.UnmarshalExtJSON([]byte(raw), false, &doc); err != nil {
		return nil, fmt.Errorf("document must be JSON")
	}
	return doc, nil
}

type githubBrokerRequest struct {
	stepTicket
	Secret string `json:"secret" binding:"required"`
	Action string `json:"action" binding:"required"`
	Owner  string `json:"owner" binding:"required"`
	Repo   string `json:"repo" binding:"required"`
	Number int    `json:"number"`
	Body   string `json:"body"`
}

// GitHub POST /api/v1/sessions/:id/github
func (bh *BrokerHandler) GitHub(c *gin.Context) {
	bs, ok := bh.session(c)
	if !ok {
		return
	}
	var req githubBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "comment" && action != "default_branch" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "action must be comment or default_branch"})
		return
	}
	if !githubName(req.Owner) || !githubName(req.Repo) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid owner or repo"})
		return
	}
	if action == "comment" && (req.Number <= 0 || strings.TrimSpace(req.Body) == "" || len(req.Body) > 65536) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "comment needs a positive number and a body"})
		return
	}
	const host = "api.github.com"
	if err := broker.DestinationAllowed(host, bs.session.AllowedHosts); err != nil {
		bh.deny(c, bs.id, "github", host, err.Error())
		return
	}
	if _, ok := bh.h.consumeStep(c, bs.id, req.stepTicket, "github_"+action); !ok {
		return
	}
	token, ok := bh.secret(c, req.Secret)
	if !ok {
		return
	}
	body, err := runGitHub(c.Request.Context(), token, action, req)
	if err != nil {
		bh.deny(c, bs.id, "github", host, "github request failed")
		return
	}
	body = redactAll(body, map[string]string{req.Secret: token})
	bh.done(c, bs.id, "github", host, models.JSONB{"action": action, "repo": req.Owner + "/" + req.Repo})
	c.JSON(http.StatusOK, gin.H{"body": body})
}

func githubName(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func runGitHub(ctx context.Context, token, action string, req githubBrokerRequest) (string, error) {
	path := "/repos/" + req.Owner + "/" + req.Repo
	method := http.MethodGet
	var payload io.Reader
	if action == "comment" {
		method = http.MethodPost
		path += fmt.Sprintf("/issues/%d/comments", req.Number)
		raw, _ := json.Marshal(map[string]string{"body": req.Body})
		payload = strings.NewReader(string(raw))
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, "https://api.github.com"+path, payload)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if payload != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, brokerMaxBody))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("github status %d", resp.StatusCode)
	}
	if action == "default_branch" {
		var parsed struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil || parsed.DefaultBranch == "" {
			return "", fmt.Errorf("no default branch")
		}
		return parsed.DefaultBranch, nil
	}
	var parsed struct {
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.HTMLURL == "" {
		return "", fmt.Errorf("no comment url")
	}
	return parsed.HTMLURL, nil
}

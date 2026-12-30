package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dist/main.js is copied from the frontend build during the Docker build.
//
//go:embed dist/main.js
var distFS embed.FS

//go:embed dist/icon.png
var iconData []byte

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

func everestAPIURL() string {
	// Explicit override wins (useful for local dev or air-gapped setups).
	if v := os.Getenv("EVEREST_API_URL"); v != "" {
		return strings.TrimRight(v, "/")
	}
	// Kubernetes automatically injects <SVCNAME>_SERVICE_HOST / _SERVICE_PORT
	// for every Service in the same namespace, so we get this for free when
	// the plugin pod runs alongside the "everest" Service in everest-system.
	if host := os.Getenv("EVEREST_SERVICE_HOST"); host != "" {
		port := os.Getenv("EVEREST_SERVICE_PORT")
		if port == "" {
			port = "8080"
		}
		return "http://" + host + ":" + port
	}
	// Fallback: stable DNS name of the everest Service.
	return "http://everest.everest-system.svc.cluster.local:8080"
}

const maxEverestErrorBody = 64 * 1024

// everestHTTPClient is a package variable so tests can replace it with a
// client using a custom transport. The timeout also protects requests made
// outside a caller-supplied discovery deadline.
var everestHTTPClient = &http.Client{Timeout: 15 * time.Second}

// doEverestJSON performs an authenticated request against the OpenEverest API
// and decodes its JSON response into destination.
func doEverestJSON(ctx context.Context, jwt, path string, destination any) error {
	apiURL := strings.TrimRight(everestAPIURL(), "/") + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/json")

	resp, err := everestHTTPClient.Do(req)
	if err != nil {
		return &everestError{http.StatusBadGateway, "OpenEverest request failed: " + err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxEverestErrorBody))
		var reply struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &reply)
		message := cmp.Or(reply.Message, strings.TrimSpace(string(body)), http.StatusText(resp.StatusCode))
		return &everestError{resp.StatusCode, message}
	}

	if err := json.NewDecoder(resp.Body).Decode(destination); err != nil {
		return &everestError{http.StatusBadGateway, "decode OpenEverest response: " + err.Error()}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Helper: extract the X-Everest-User JWT and required query params
// ---------------------------------------------------------------------------

// extractJWT returns the bearer token the backend should use when calling
// the Everest credential broker.
//
// Precedence:
//  1. X-Everest-User — set by the host proxy once that feature is live.
//  2. Authorization: Bearer <token> — forwarded by the proxy in the
//     meantime and usable directly against the Everest API.
func extractJWT(r *http.Request) (string, error) {
	if v := r.Header.Get("X-Everest-User"); v != "" {
		return v, nil
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer "), nil
	}
	return "", fmt.Errorf("no auth token: expected X-Everest-User header or Authorization: Bearer")
}

func extractParams(r *http.Request) (jwt, k8sCluster, instance, namespace string, err error) {
	jwt, err = extractJWT(r)
	if err != nil {
		return "", "", "", "", &requestError{http.StatusUnauthorized, err.Error()}
	}
	k8sCluster = r.URL.Query().Get("k8sCluster")
	if k8sCluster == "" {
		k8sCluster = "main"
	}
	instance = r.URL.Query().Get("cluster")
	namespace = r.URL.Query().Get("namespace")
	if instance == "" || namespace == "" {
		return "", "", "", "", &requestError{http.StatusBadRequest, "cluster and namespace query parameters are required"}
	}
	return jwt, k8sCluster, instance, namespace, nil
}

func getClient(r *http.Request) (*mongo.Client, func(), error) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	jwt, k8sCluster, instance, namespace, err := extractParams(r)
	if err != nil {
		return nil, nil, err
	}
	return openInstance(ctx, jwt, k8sCluster, namespace, instance)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON error: %v", err)
	}
}

func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

// GET /api/databases?cluster=X&namespace=Y
func handleListDatabases(w http.ResponseWriter, r *http.Request) {
	client, release, err := getClient(r)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	names, err := client.ListDatabaseNames(ctx, bson.M{})
	if err != nil {
		writeError(w, fmt.Errorf("list databases: %w", err))
		return
	}
	writeJSON(w, map[string]any{"databases": names})
}

// GET /api/databases/{db}/collections?cluster=X&namespace=Y
func handleListCollections(w http.ResponseWriter, r *http.Request) {
	db := r.PathValue("db")
	if db == "" {
		apiError(w, http.StatusBadRequest, "db path parameter is required")
		return
	}

	client, release, err := getClient(r)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	names, err := client.Database(db).ListCollectionNames(ctx, bson.M{})
	if err != nil {
		writeError(w, fmt.Errorf("list collections: %w", err))
		return
	}
	writeJSON(w, map[string]any{"collections": names})
}

// GET /api/overview?k8sCluster=X&cluster=Y&namespace=Z
//
// Returns a compact, read-only health summary of the target instance:
// replica-set membership + per-secondary replication lag, connection and
// opcounter vitals, and — for sharded clusters — shard and config-server
// member health, active mongos routers and balancer state. All commands are
// diagnostic reads.
func handleOverview(w http.ResponseWriter, r *http.Request) {
	client, release, err := getClient(r)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	admin := client.Database("admin")

	var hello bson.M
	if err := admin.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		writeError(w, fmt.Errorf("hello: %w", err))
		return
	}
	isMongos := hello["msg"] == "isdbgrid"

	out := map[string]any{"sharded": isMongos}

	// Replica set status (mongos has no replica set of its own).
	if !isMongos {
		var rs bson.M
		if err := admin.RunCommand(ctx, bson.D{{Key: "replSetGetStatus", Value: 1}}).Decode(&rs); err == nil {
			out["replicaSet"] = summarizeReplSet(rs)
		}
	}

	var ss bson.M
	if err := admin.RunCommand(ctx, bson.D{{Key: "serverStatus", Value: 1}}).Decode(&ss); err == nil {
		out["connections"] = ss["connections"]
		out["opcounters"] = ss["opcounters"]
		out["uptimeSeconds"] = ss["uptime"]
		out["version"] = ss["version"]
	}

	if isMongos {
		now := time.Now()
		if t, ok := hello["localTime"].(primitive.DateTime); ok {
			now = t.Time()
		}
		out["topology"] = fetchShardedTopology(ctx, client, now)

		var bal bson.M
		if err := admin.RunCommand(ctx, bson.D{{Key: "balancerStatus", Value: 1}}).Decode(&bal); err == nil {
			out["balancer"] = bal
		}
	}

	writeJSON(w, out)
}

// activeRouterWindow matches `sh.status()`: a mongos counts as active when it
// pinged the config servers within the last minute. Stale entries linger in
// config.mongos after a router is scaled down, so they are not reported.
const activeRouterWindow = time.Minute

type mongosDoc struct {
	ID           string    `bson:"_id"`
	MongoVersion string    `bson:"mongoVersion"`
	Up           int64     `bson:"up"`
	Ping         time.Time `bson:"ping"`
}

// fetchShardedTopology collects shard, config-server and router state through
// mongos. Member health comes from mongos's own replica-set monitor
// (connPoolStats), so no direct connection to shard members is needed. Every
// command is best-effort: missing data degrades to fewer details, not an error.
func fetchShardedTopology(ctx context.Context, client *mongo.Client, now time.Time) map[string]any {
	admin := client.Database("admin")

	var shards, shardMap, poolStats bson.M
	_ = admin.RunCommand(ctx, bson.D{{Key: "listShards", Value: 1}}).Decode(&shards)
	_ = admin.RunCommand(ctx, bson.D{{Key: "getShardMap", Value: 1}}).Decode(&shardMap)
	_ = admin.RunCommand(ctx, bson.D{{Key: "connPoolStats", Value: 1}}).Decode(&poolStats)

	var routers []mongosDoc
	cursor, err := client.Database("config").Collection("mongos").Find(ctx,
		bson.M{"ping": bson.M{"$gte": now.Add(-activeRouterWindow)}},
		options.Find().SetSort(bson.M{"_id": 1}),
	)
	if err == nil {
		_ = cursor.All(ctx, &routers)
	}

	shardList, _ := shards["shards"].(bson.A)
	hostMap, _ := shardMap["map"].(bson.M)
	monitored, _ := poolStats["replicaSets"].(bson.M)
	return buildShardedTopology(shardList, hostMap, monitored, routers, now)
}

func buildShardedTopology(shards bson.A, shardMap, monitored bson.M, routers []mongosDoc, now time.Time) map[string]any {
	shardSummaries := make([]map[string]any, 0, len(shards))
	for _, s := range shards {
		shard, _ := s.(bson.M)
		id, _ := shard["_id"].(string)
		host, _ := shard["host"].(string)
		draining, _ := shard["draining"].(bool)
		summary := summarizeMonitoredSet(host, monitored)
		summary["id"] = id
		summary["draining"] = draining
		shardSummaries = append(shardSummaries, summary)
	}

	topology := map[string]any{"shards": shardSummaries}

	if configHost, ok := shardMap["config"].(string); ok {
		topology["configServers"] = summarizeMonitoredSet(configHost, monitored)
	}

	routerSummaries := make([]map[string]any, 0, len(routers))
	for _, r := range routers {
		routerSummaries = append(routerSummaries, map[string]any{
			"name":               r.ID,
			"version":            r.MongoVersion,
			"uptimeSeconds":      r.Up,
			"lastPingSecondsAgo": max(0, now.Sub(r.Ping).Seconds()),
		})
	}
	topology["routers"] = routerSummaries

	return topology
}

// summarizeMonitoredSet resolves a "set/host1,host2" connection string into
// the member list mongos is monitoring for that set. Hosts the monitor does
// not know about are reported with unknown state and no health value.
func summarizeMonitoredSet(connString string, monitored bson.M) map[string]any {
	set, hostList, _ := strings.Cut(connString, "/")
	if hostList == "" {
		hostList, set = set, ""
	}

	monitoredSet, _ := monitored[set].(bson.M)
	hosts, _ := monitoredSet["hosts"].(bson.A)

	members := make([]map[string]any, 0, len(hosts))
	for _, h := range hosts {
		host, _ := h.(bson.M)
		members = append(members, summarizeMonitoredHost(host))
	}
	if len(members) == 0 {
		for _, addr := range strings.Split(hostList, ",") {
			if addr != "" {
				members = append(members, map[string]any{"name": addr, "stateStr": "UNKNOWN"})
			}
		}
	}

	return map[string]any{"set": set, "members": members}
}

func summarizeMonitoredHost(host bson.M) map[string]any {
	reachable, _ := host["ok"].(bool)
	primary, _ := host["ismaster"].(bool)
	secondary, _ := host["secondary"].(bool)
	hidden, _ := host["hidden"].(bool)

	state := "UNKNOWN"
	switch {
	case !reachable:
		state = "UNREACHABLE"
	case primary:
		state = "PRIMARY"
	case hidden:
		state = "HIDDEN"
	case secondary:
		state = "SECONDARY"
	}

	health := 0
	if reachable {
		health = 1
	}

	member := map[string]any{"name": host["addr"], "stateStr": state, "health": health}
	if ping, ok := host["pingTimeMillis"].(float64); ok {
		member["pingMs"] = ping
	}
	return member
}

// summarizeReplSet flattens replSetGetStatus into a compact member list with
// per-secondary replication lag relative to the primary's optime.
func summarizeReplSet(rs bson.M) map[string]any {
	members, _ := rs["members"].(bson.A)

	var primaryOptime time.Time
	for _, m := range members {
		mm, _ := m.(bson.M)
		if state, _ := mm["stateStr"].(string); state == "PRIMARY" {
			if t, ok := mm["optimeDate"].(primitive.DateTime); ok {
				primaryOptime = t.Time()
			}
		}
	}

	summary := make([]map[string]any, 0, len(members))
	for _, m := range members {
		mm, _ := m.(bson.M)
		var lagSeconds float64
		if !primaryOptime.IsZero() {
			if t, ok := mm["optimeDate"].(primitive.DateTime); ok {
				lagSeconds = primaryOptime.Sub(t.Time()).Seconds()
				if lagSeconds < 0 {
					lagSeconds = 0
				}
			}
		}
		summary = append(summary, map[string]any{
			"name":          mm["name"],
			"stateStr":      mm["stateStr"],
			"health":        mm["health"],
			"uptimeSeconds": mm["uptime"],
			"lagSeconds":    lagSeconds,
		})
	}

	return map[string]any{
		"set":     rs["set"],
		"members": summary,
	}
}

// QueryRequest is the payload for POST /api/query.
type QueryRequest struct {
	K8sCluster string         `json:"k8sCluster"`
	Cluster    string         `json:"cluster"`
	Namespace  string         `json:"namespace"`
	DB         string         `json:"db"`
	Collection string         `json:"collection"`
	Filter     map[string]any `json:"filter"`
	Projection map[string]any `json:"projection,omitempty"`
	Sort       map[string]any `json:"sort,omitempty"`
	Limit      int64          `json:"limit"`
}

const (
	maxQueryLimit            = int64(1000)
	defaultQueryPageSize     = 20
	maxQueryPageSize         = 100
	maxWorkbenchPipelineSize = 100
	maxWorkbenchRequestSize  = 128 * 1024
)

// WorkbenchQueryRequest is the read-only query format used by the workbench.
// Query remains Extended JSON until it reaches the MongoDB driver so BSON
// literals such as ObjectId and Date are preserved.
type WorkbenchQueryRequest struct {
	K8sCluster string `json:"k8sCluster"`
	Cluster    string `json:"cluster"`
	Namespace  string `json:"namespace"`
	DB         string `json:"db"`
	Collection string `json:"collection"`
	Mode       string `json:"mode"`
	Query      string `json:"query"`
	Page       int    `json:"page"`
	PageSize   int    `json:"pageSize"`
}

type parsedWorkbenchQuery struct {
	mode       string
	collection string
	filter     bson.D
	projection bson.D
	sort       bson.D
	baseSkip   int64
	limit      int64
	pipeline   mongo.Pipeline
}

// bsonDocument keeps the order of the fields: sort keys and embedded documents
// mean something else in a different order.
func bsonDocument(value any, field string) (bson.D, error) {
	if document, ok := value.(bson.D); ok {
		return document, nil
	}
	return nil, fmt.Errorf("%s must be an object", field)
}

// parsePipeline checks that the stages only read. Stages aren't limited in
// size: the page added after them bounds what is returned.
func parsePipeline(stages bson.A) (mongo.Pipeline, error) {
	if len(stages) > maxWorkbenchPipelineSize {
		return nil, fmt.Errorf("aggregation pipeline cannot exceed %d stages", maxWorkbenchPipelineSize)
	}
	pipeline := make(mongo.Pipeline, 0, len(stages)+2)
	for index, value := range stages {
		stage, err := bsonDocument(value, fmt.Sprintf("pipeline stage %d", index+1))
		if err != nil {
			return nil, err
		}
		if len(stage) != 1 {
			return nil, fmt.Errorf("pipeline stage %d must contain exactly one operator", index+1)
		}
		if operator := stage[0].Key; operator == "$out" || operator == "$merge" {
			return nil, fmt.Errorf("pipeline stage %s is disabled in the read-only workbench", operator)
		}
		pipeline = append(pipeline, stage)
	}
	return pipeline, nil
}

func bsonInteger(value any, field string) (int64, error) {
	switch number := value.(type) {
	case int32:
		return int64(number), nil
	case int64:
		return number, nil
	case int:
		return int64(number), nil
	case float64:
		if number != float64(int64(number)) {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		return int64(number), nil
	default:
		return 0, fmt.Errorf("%s must be an integer", field)
	}
}

func parseWorkbenchQuery(mode, source string) (*parsedWorkbenchQuery, error) {
	switch mode {
	case "mql":
		return parseMQLCommand(source)
	case "find":
		var command bson.D
		if err := bson.UnmarshalExtJSON([]byte(source), false, &command); err != nil {
			return nil, fmt.Errorf("invalid Extended JSON query: %w", err)
		}

		parsed := &parsedWorkbenchQuery{mode: mode, filter: bson.D{}, limit: maxQueryLimit}
		for _, field := range command {
			var err error
			switch field.Key {
			case "filter":
				parsed.filter, err = bsonDocument(field.Value, field.Key)
			case "projection":
				parsed.projection, err = bsonDocument(field.Value, field.Key)
			case "sort":
				parsed.sort, err = bsonDocument(field.Value, field.Key)
			case "limit":
				parsed.limit, err = bsonInteger(field.Value, field.Key)
				if err == nil && (parsed.limit < 1 || parsed.limit > maxQueryLimit) {
					err = fmt.Errorf("limit must be between 1 and %d", maxQueryLimit)
				}
			default:
				err = fmt.Errorf("find query contains unsupported field %q", field.Key)
			}
			if err != nil {
				return nil, err
			}
		}
		return parsed, nil

	case "aggregate":
		var stages bson.A
		if err := bson.UnmarshalExtJSON([]byte(source), false, &stages); err != nil {
			return nil, fmt.Errorf("invalid Extended JSON pipeline: %w", err)
		}
		if len(stages) == 0 {
			return nil, fmt.Errorf("aggregation pipeline must contain at least one stage")
		}
		pipeline, err := parsePipeline(stages)
		if err != nil {
			return nil, err
		}
		return &parsedWorkbenchQuery{mode: mode, pipeline: pipeline, limit: maxQueryLimit}, nil

	default:
		return nil, fmt.Errorf("mode must be %q or %q", "find", "aggregate")
	}
}

func queryPageWindow(page, pageSize int, totalLimit int64) (skip, fetchLimit int64, err error) {
	if page < 0 {
		return 0, 0, fmt.Errorf("page must not be negative")
	}
	if pageSize < 1 || pageSize > maxQueryPageSize {
		return 0, 0, fmt.Errorf("pageSize must be between 1 and %d", maxQueryPageSize)
	}
	if int64(page) > maxQueryLimit/int64(pageSize) {
		return 0, 0, fmt.Errorf("page is outside the %d-document result window", maxQueryLimit)
	}
	skip = int64(page) * int64(pageSize)
	if skip >= totalLimit {
		return skip, 0, nil
	}
	remaining := totalLimit - skip
	fetchLimit = int64(pageSize) + 1
	if fetchLimit > remaining {
		fetchLimit = remaining
	}
	return skip, fetchLimit, nil
}

// JavaScript numbers are exact only up to 2^53.
const maxSafeInteger = int64(1)<<53 - 1

// exactIntegers writes integers the browser would round as $numberLong, which
// carries them as text.
func exactIntegers(value any) any {
	switch value := value.(type) {
	case int64:
		if value > maxSafeInteger || value < -maxSafeInteger {
			return bson.D{{Key: "$numberLong", Value: strconv.FormatInt(value, 10)}}
		}
	case bson.D:
		for i := range value {
			value[i].Value = exactIntegers(value[i].Value)
		}
	case bson.A:
		for i := range value {
			value[i] = exactIntegers(value[i])
		}
	}
	return value
}

// POST /api/workbench/query
func handleWorkbenchQuery(w http.ResponseWriter, r *http.Request) {
	jwt, err := extractJWT(r)
	if err != nil {
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWorkbenchRequestSize)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req WorkbenchQueryRequest
	if err := decoder.Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		apiError(w, http.StatusBadRequest, "request body must contain one JSON object")
		return
	}
	if req.Cluster == "" || req.Namespace == "" || req.DB == "" || req.Collection == "" {
		apiError(w, http.StatusBadRequest, "cluster, namespace, db, and collection are required")
		return
	}
	if req.K8sCluster == "" {
		req.K8sCluster = "main"
	}

	query, err := parseWorkbenchQuery(req.Mode, req.Query)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if query.collection != "" && query.collection != req.Collection {
		apiError(
			w,
			http.StatusBadRequest,
			fmt.Sprintf("command targets collection %q, but %q is selected", query.collection, req.Collection),
		)
		return
	}
	if req.PageSize == 0 {
		req.PageSize = defaultQueryPageSize
	}
	skip, fetchLimit, err := queryPageWindow(req.Page, req.PageSize, query.limit)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	client, release, err := openInstance(ctx, jwt, req.K8sCluster, req.Namespace, req.Cluster)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()

	collection := client.Database(req.DB).Collection(req.Collection)
	started := time.Now()
	var cursor *mongo.Cursor
	documents := make([]json.RawMessage, 0)
	switch query.mode {
	case "find":
		if fetchLimit > 0 {
			options := options.Find().
				SetSkip(query.baseSkip + skip).
				SetLimit(fetchLimit).
				SetBatchSize(resultBatchSize).
				SetMaxTime(25 * time.Second)
			if len(query.projection) > 0 {
				options.SetProjection(query.projection)
			}
			if len(query.sort) > 0 {
				options.SetSort(query.sort)
			}
			cursor, err = collection.Find(ctx, query.filter, options)
		}
	case "aggregate":
		if fetchLimit > 0 {
			pipeline := append(mongo.Pipeline(nil), query.pipeline...)
			if skip > 0 {
				pipeline = append(pipeline, bson.D{{Key: "$skip", Value: skip}})
			}
			pipeline = append(pipeline, bson.D{{Key: "$limit", Value: fetchLimit}})
			cursor, err = collection.Aggregate(ctx, pipeline, options.Aggregate().
				SetBatchSize(resultBatchSize).
				SetMaxTime(25*time.Second))
		}
	}
	if err != nil {
		writeError(w, fmt.Errorf("%s query failed: %w", query.mode, err))
		return
	}
	hasMore := false
	if cursor != nil {
		defer cursor.Close(ctx)
		releaseSlot, err := acquireResultSlot(ctx)
		if err != nil {
			writeError(w, fmt.Errorf("read query results: %w", err))
			return
		}
		defer releaseSlot()
		hasMore, err = readDocuments(ctx, cursor, req.PageSize, func(raw bson.Raw) error {
			document, err := encodeExtJSON(raw)
			documents = append(documents, document)
			return err
		})
		if err != nil {
			writeError(w, fmt.Errorf("read query results: %w", err))
			return
		}
	}
	writeJSON(w, map[string]any{
		"documents":  documents,
		"durationMs": time.Since(started).Milliseconds(),
		"page":       req.Page,
		"pageSize":   req.PageSize,
		"hasMore":    hasMore,
	})
}

// POST /api/query
func handleQuery(w http.ResponseWriter, r *http.Request) {
	jwt, err := extractJWT(r)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}

	var req QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Cluster == "" || req.Namespace == "" || req.DB == "" || req.Collection == "" {
		apiError(w, http.StatusBadRequest, "cluster, namespace, db, and collection are required")
		return
	}
	if req.K8sCluster == "" {
		req.K8sCluster = "main"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	client, release, err := openInstance(ctx, jwt, req.K8sCluster, req.Namespace, req.Cluster)
	if err != nil {
		writeError(w, err)
		return
	}
	defer release()

	limit := req.Limit
	if limit <= 0 || limit > 1000 {
		limit = 20
	}

	filter := bson.M(req.Filter)
	if filter == nil {
		filter = bson.M{}
	}

	findOpts := options.Find().SetLimit(limit).SetBatchSize(resultBatchSize)
	if len(req.Projection) > 0 {
		findOpts.SetProjection(bson.M(req.Projection))
	}
	if len(req.Sort) > 0 {
		findOpts.SetSort(bson.M(req.Sort))
	}

	coll := client.Database(req.DB).Collection(req.Collection)
	cursor, err := coll.Find(ctx, filter, findOpts)
	if err != nil {
		writeError(w, fmt.Errorf("find: %w", err))
		return
	}
	defer cursor.Close(ctx)

	releaseSlot, err := acquireResultSlot(ctx)
	if err != nil {
		writeError(w, fmt.Errorf("cursor: %w", err))
		return
	}
	defer releaseSlot()
	documents := []map[string]any{}
	_, err = readDocuments(ctx, cursor, int(limit), func(raw bson.Raw) error {
		var document map[string]any
		err := bson.Unmarshal(raw, &document)
		documents = append(documents, document)
		return err
	})
	if err != nil {
		writeError(w, fmt.Errorf("cursor: %w", err))
		return
	}

	writeJSON(w, map[string]any{"documents": documents})
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

// bundleData and bundleETag are computed once: the frontend is embedded, so it
// never changes for the lifetime of the process (a new release ships a new
// image, hence a new process with a new ETag).
var (
	bundleData    []byte
	bundleDataErr error
	bundleETag    string
	bundleOnce    sync.Once
)

func loadBundle() {
	bundleData, bundleDataErr = distFS.ReadFile("dist/main.js")
	if bundleDataErr == nil {
		sum := sha256.Sum256(bundleData)
		bundleETag = `"` + hex.EncodeToString(sum[:]) + `"`
	}
}

// handleBundle serves the dynamically loaded plugin frontend.
//
// The URL is stable (`main.js`), so we can't rely on a hashed filename to bust
// the browser cache on release. Instead we serve a content-addressed ETag with
// `no-cache`: the browser revalidates on every load and gets a cheap 304 when
// the bundle is unchanged, but picks up a new release immediately.
func handleBundle(w http.ResponseWriter, r *http.Request) {
	bundleOnce.Do(loadBundle)
	if bundleDataErr != nil {
		http.Error(w, "bundle not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", bundleETag)
	if r.Header.Get("If-None-Match") == bundleETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(bundleData)
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()

	// Serve the frontend bundle — the host fetches this to load the plugin UI.
	mux.HandleFunc("GET /main.js", handleBundle)

	// Serve the plugin icon.
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(iconData)
	})

	// Backend API — proxied by the host from
	// /v1/clusters/{cluster}/plugins/{name}/api/*.
	mux.HandleFunc("GET /api/instances", handleListInstances)
	mux.HandleFunc("GET /api/databases", handleListDatabases)
	mux.HandleFunc("GET /api/databases/{db}/collections", handleListCollections)
	mux.HandleFunc("GET /api/overview", handleOverview)
	mux.HandleFunc("POST /api/query", handleQuery)
	mux.HandleFunc("POST /api/workbench/query", handleWorkbenchQuery)

	// Health check — used by the host for plugin liveness tracking.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func main() {
	mux := newMux()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := ":" + port
	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// A query may take 30 seconds before its results are written.
		WriteTimeout: time.Minute,
	}

	// Let running queries finish when the pod is replaced.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	log.Printf("mongo-explorer backend listening on %s", addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-stopped
}

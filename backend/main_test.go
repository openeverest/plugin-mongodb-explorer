package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

func TestBuildMongoURIStripsDuplicatePort(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "duplicate port on last replica set member",
			in:   "mongodb://user:pass@h1:27017,h2:27017,h3:27017:27017/admin?ssl=false",
			want: "mongodb://user:pass@h1:27017,h2:27017,h3:27017/admin?ssl=false",
		},
		{
			name: "no duplicate port — unchanged",
			in:   "mongodb://user:pass@h1:27017,h2:27017,h3:27017/admin?ssl=false",
			want: "mongodb://user:pass@h1:27017,h2:27017,h3:27017/admin?ssl=false",
		},
		{
			name: "single host no duplicate",
			in:   "mongodb://user:pass@h1:27017/admin",
			want: "mongodb://user:pass@h1:27017/admin",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildMongoURI(&Credentials{URI: tc.in})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("\ngot:  %s\nwant: %s", got, tc.want)
			}
		})
	}
}

func TestParseWorkbenchFindQuery(t *testing.T) {
	query, err := parseWorkbenchQuery("find", `{
		"filter": {"_id": {"$oid": "507f1f77bcf86cd799439011"}, "active": true},
		"projection": {"name": 1, "password": 0},
		"sort": {"createdAt": -1},
		"limit": 25
	}`)
	if err != nil {
		t.Fatalf("parseWorkbenchQuery() error = %v", err)
	}
	if query.mode != "find" {
		t.Fatalf("mode = %q, want find", query.mode)
	}
	if query.limit != 25 {
		t.Fatalf("limit = %d, want 25", query.limit)
	}
	wantProjection := bson.D{{Key: "name", Value: int32(1)}, {Key: "password", Value: int32(0)}}
	if !reflect.DeepEqual(query.projection, wantProjection) {
		t.Fatalf("projection = %#v, want %#v", query.projection, wantProjection)
	}
	if len(query.filter) != 2 || query.filter[1] != (bson.E{Key: "active", Value: true}) {
		t.Fatalf("filter = %#v", query.filter)
	}
}

func TestQueriesKeepFieldOrder(t *testing.T) {
	const fields = `{"z": 1, "y": 1, "x": 1, "w": 1, "v": 1}`
	keys := func(document bson.D) string {
		names := ""
		for _, field := range document {
			names += field.Key
		}
		return names
	}
	for _, test := range []struct{ mode, source string }{
		{"find", `{"filter": {"position": ` + fields + `}, "sort": ` + fields + `}`},
		{"mql", `find({position: ` + fields + `}).sort(` + fields + `)`},
	} {
		query, err := parseWorkbenchQuery(test.mode, test.source)
		if err != nil {
			t.Fatalf("%s: %v", test.mode, err)
		}
		if got := keys(query.sort); got != "zyxwv" {
			t.Errorf("%s sort order = %q", test.mode, got)
		}
		if got := keys(query.filter[0].Value.(bson.D)); got != "zyxwv" {
			t.Errorf("%s filter order = %q", test.mode, got)
		}
	}
	for _, test := range []struct{ mode, source string }{
		{"aggregate", `[{"$sort": ` + fields + `}]`},
		{"mql", `aggregate([{$sort: ` + fields + `}])`},
	} {
		query, err := parseWorkbenchQuery(test.mode, test.source)
		if err != nil {
			t.Fatalf("%s: %v", test.mode, err)
		}
		if got := keys(query.pipeline[0][0].Value.(bson.D)); got != "zyxwv" {
			t.Errorf("%s $sort order = %q", test.mode, got)
		}
	}
}

// A $limit before $unwind or $lookup says nothing about the number of results.
func TestStageLimitDoesNotCapResults(t *testing.T) {
	for _, test := range []struct{ mode, source string }{
		{"aggregate", `[{"$limit": 2}, {"$unwind": "$tags"}, {"$limit": 5000}]`},
		{"mql", `aggregate([{$limit: 2}, {$unwind: "$tags"}, {$limit: 5000}])`},
	} {
		query, err := parseWorkbenchQuery(test.mode, test.source)
		if err != nil {
			t.Fatalf("%s: %v", test.mode, err)
		}
		if query.limit != maxQueryLimit {
			t.Errorf("%s limit = %d, want %d", test.mode, query.limit, maxQueryLimit)
		}
	}
}

func TestResultsKeepLargeIntegers(t *testing.T) {
	document := bson.D{
		{Key: "safe", Value: int64(9007199254740991)},
		{Key: "large", Value: int64(9007199254740993)},
		{Key: "nested", Value: bson.A{bson.D{{Key: "n", Value: int64(-9007199254740993)}}}},
	}
	encoded, err := bson.MarshalExtJSON(exactIntegers(document), false, false)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"safe":9007199254740991,"large":{"$numberLong":"9007199254740993"},"nested":[{"n":{"$numberLong":"-9007199254740993"}}]}`
	if string(encoded) != want {
		t.Fatalf("encoded = %s, want %s", encoded, want)
	}
}

func TestParseWorkbenchFindDefaultsAndValidation(t *testing.T) {
	query, err := parseWorkbenchQuery("find", `{}`)
	if err != nil {
		t.Fatalf("parseWorkbenchQuery() error = %v", err)
	}
	if query.limit != maxQueryLimit {
		t.Fatalf("default limit = %d, want %d", query.limit, maxQueryLimit)
	}

	for _, test := range []struct {
		name   string
		source string
	}{
		{name: "wrong root", source: `[]`},
		{name: "unknown field", source: `{"delete": true}`},
		{name: "zero limit", source: `{"limit": 0}`},
		{name: "excessive limit", source: `{"limit": 1001}`},
		{name: "fractional limit", source: `{"limit": 1.5}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseWorkbenchQuery("find", test.source); err == nil {
				t.Fatal("parseWorkbenchQuery() expected an error")
			}
		})
	}
}

func TestParseWorkbenchAggregation(t *testing.T) {
	query, err := parseWorkbenchQuery("aggregate", `[
		{"$match": {"createdAt": {"$gte": {"$date": "2026-01-01T00:00:00Z"}}}},
		{"$sort": {"createdAt": -1}},
		{"$limit": 50}
	]`)
	if err != nil {
		t.Fatalf("parseWorkbenchQuery() error = %v", err)
	}
	if len(query.pipeline) != 3 {
		t.Fatalf("pipeline length = %d, want 3 before paging limits are added", len(query.pipeline))
	}
}

func TestQueryPageWindow(t *testing.T) {
	skip, limit, err := queryPageWindow(2, 20, maxQueryLimit)
	if err != nil {
		t.Fatalf("queryPageWindow() error = %v", err)
	}
	if skip != 40 || limit != 21 {
		t.Fatalf("window = (%d, %d), want (40, 21)", skip, limit)
	}

	skip, limit, err = queryPageWindow(9, 100, maxQueryLimit)
	if err != nil {
		t.Fatalf("queryPageWindow() error = %v", err)
	}
	if skip != 900 || limit != 100 {
		t.Fatalf("last window = (%d, %d), want (900, 100)", skip, limit)
	}

	skip, limit, err = queryPageWindow(10, 100, maxQueryLimit)
	if err != nil {
		t.Fatalf("queryPageWindow() error = %v", err)
	}
	if skip != 1000 || limit != 0 {
		t.Fatalf("exhausted window = (%d, %d), want (1000, 0)", skip, limit)
	}
}

func TestQueryPageWindowValidation(t *testing.T) {
	for _, test := range []struct {
		page     int
		pageSize int
	}{
		{page: -1, pageSize: 20},
		{page: 0, pageSize: 0},
		{page: 0, pageSize: 101},
		{page: 101, pageSize: 10},
	} {
		if _, _, err := queryPageWindow(test.page, test.pageSize, maxQueryLimit); err == nil {
			t.Fatalf("queryPageWindow(%d, %d) expected an error", test.page, test.pageSize)
		}
	}
}

func TestParseWorkbenchAggregationRejectsWrites(t *testing.T) {
	for _, source := range []string{
		`[{"$out": "archive"}]`,
		`[{"$merge": {"into": "archive"}}]`,
	} {
		if _, err := parseWorkbenchQuery("aggregate", source); err == nil {
			t.Fatalf("parseWorkbenchQuery(%s) expected an error", source)
		}
	}
}

func TestHandleWorkbenchQueryValidatesBeforeConnecting(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "unsupported mode",
			body: `{"cluster":"mongo","namespace":"db","db":"app","collection":"users","mode":"shell","query":""}`,
		},
		{
			name: "unsafe aggregation",
			body: `{"cluster":"mongo","namespace":"db","db":"app","collection":"users","mode":"aggregate","query":"[{\"$out\":\"archive\"}]"}`,
		},
		{
			name: "trailing JSON",
			body: `{"cluster":"mongo","namespace":"db","db":"app","collection":"users","mode":"find","query":"{}"} {}`,
		},
		{
			name: "MQL collection mismatch",
			body: `{"cluster":"mongo","namespace":"db","db":"app","collection":"users","mode":"mql","query":"db.events.find({})"}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/workbench/query", strings.NewReader(test.body))
			request.Header.Set("X-Everest-User", "secret-jwt")
			recorder := httptest.NewRecorder()

			newMux().ServeHTTP(recorder, request)

			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
			}
			if strings.Contains(recorder.Body.String(), "secret-jwt") {
				t.Fatal("validation error exposed the user token")
			}
		})
	}
}

func TestHandleWorkbenchQueryRequiresAuth(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/workbench/query",
		strings.NewReader(`{"cluster":"mongo","namespace":"db","db":"app","collection":"users","mode":"find","query":"{}"}`),
	)

	newMux().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
}

func TestDiscoverMongoInstances(t *testing.T) {
	var mu sync.Mutex
	var authorizationHeaders []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authorizationHeaders = append(authorizationHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.URL.Path == "/v1/clusters":
			_, _ = w.Write([]byte(`{"items":[{"name":"cluster-b"},{"name":"cluster-a"}]}`))
		case r.URL.Path == "/v1/clusters/cluster-a/namespaces":
			_, _ = w.Write([]byte(`["ns-z","ns-a"]`))
		case r.URL.Path == "/v1/clusters/cluster-b/namespaces":
			_, _ = w.Write([]byte(`["ns-b"]`))
		case r.URL.Path == "/v1/clusters/cluster-a/namespaces/ns-a/instances":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"mongo-a"},"spec":{"providerRef":{"name":"percona-server-mongodb"}}},{"metadata":{"name":"postgres"},"spec":{"providerRef":{"name":"postgresql"}}},{"metadata":{"name":"mongo-a","labels":{"core.openeverest.io/provider":"percona-server-mongodb"}}}]}`))
		case r.URL.Path == "/v1/clusters/cluster-a/namespaces/ns-z/instances":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"mongo-z"},"spec":{"provider":"percona-server-mongodb"}}]}`))
		case r.URL.Path == "/v1/clusters/cluster-b/namespaces/ns-b/instances":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"mongo-b"},"spec":{"provider":"percona-server-mongodb"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("EVEREST_API_URL", server.URL)

	instances, _, err := discoverMongoInstances(t.Context(), "jwt-token")
	if err != nil {
		t.Fatalf("discoverMongoInstances() error = %v", err)
	}
	want := []ExplorerInstance{
		{K8sCluster: "cluster-a", Namespace: "ns-a", Name: "mongo-a", Provider: "percona-server-mongodb"},
		{K8sCluster: "cluster-a", Namespace: "ns-z", Name: "mongo-z", Provider: "percona-server-mongodb"},
		{K8sCluster: "cluster-b", Namespace: "ns-b", Name: "mongo-b", Provider: "percona-server-mongodb"},
	}
	if !reflect.DeepEqual(instances, want) {
		t.Fatalf("instances = %#v, want %#v", instances, want)
	}
	if len(authorizationHeaders) == 0 {
		t.Fatal("expected discovery requests")
	}
	for _, header := range authorizationHeaders {
		if header != "Bearer jwt-token" {
			t.Errorf("authorization header = %q, want Bearer jwt-token", header)
		}
	}
}

func TestHandleListInstancesAuthAndSchema(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/clusters" {
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	t.Setenv("EVEREST_API_URL", server.URL)

	unauthenticated := httptest.NewRecorder()
	newMux().ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/api/instances", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want %d", unauthenticated.Code, http.StatusUnauthorized)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/instances", nil)
	request.Header.Set("Authorization", "Bearer jwt-token")
	recorder := httptest.NewRecorder()
	newMux().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Instances []ExplorerInstance `json:"instances"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Instances == nil {
		t.Fatal("instances response must be an array")
	}
}

func TestHandleListInstancesUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer server.Close()
	t.Setenv("EVEREST_API_URL", server.URL)

	request := httptest.NewRequest(http.MethodGet, "/api/instances", nil)
	request.Header.Set("X-Everest-User", "jwt-token")
	recorder := httptest.NewRecorder()
	newMux().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("upstream error status = %d, want %d", recorder.Code, http.StatusForbidden)
	}
	if strings.Contains(recorder.Body.String(), "jwt-token") {
		t.Fatal("error response must not expose the JWT")
	}
}

func TestBuildShardedTopology(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	shards := bson.A{
		bson.M{"_id": "rs0", "host": "rs0/rs0-0:27017,rs0-1:27017", "state": int32(1)},
		bson.M{"_id": "rs1", "host": "rs1/rs1-0:27017", "draining": true},
	}
	shardMap := bson.M{"rs0": "rs0/rs0-0:27017,rs0-1:27017", "config": "cfg/cfg-0:27017"}
	monitored := bson.M{
		"rs0": bson.M{"hosts": bson.A{
			bson.M{"addr": "rs0-0:27017", "ok": true, "ismaster": true, "pingTimeMillis": 0.4},
			bson.M{"addr": "rs0-1:27017", "ok": false, "secondary": true},
		}},
		"cfg": bson.M{"hosts": bson.A{
			bson.M{"addr": "cfg-0:27017", "ok": true, "secondary": true, "hidden": true},
		}},
	}
	routers := []mongosDoc{{ID: "mongos-0:27017", MongoVersion: "8.0.12", Up: 7200, Ping: now.Add(-5 * time.Second)}}

	got := buildShardedTopology(shards, shardMap, monitored, routers, now)

	want := map[string]any{
		"shards": []map[string]any{
			{
				"id": "rs0", "set": "rs0", "draining": false,
				"members": []map[string]any{
					{"name": "rs0-0:27017", "stateStr": "PRIMARY", "health": 1, "pingMs": 0.4},
					{"name": "rs0-1:27017", "stateStr": "UNREACHABLE", "health": 0},
				},
			},
			{
				// Not tracked by the mongos monitor: fall back to the shard host list.
				"id": "rs1", "set": "rs1", "draining": true,
				"members": []map[string]any{{"name": "rs1-0:27017", "stateStr": "UNKNOWN"}},
			},
		},
		"configServers": map[string]any{
			"set":     "cfg",
			"members": []map[string]any{{"name": "cfg-0:27017", "stateStr": "HIDDEN", "health": 1}},
		},
		"routers": []map[string]any{
			{"name": "mongos-0:27017", "version": "8.0.12", "uptimeSeconds": int64(7200), "lastPingSecondsAgo": 5.0},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected topology:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestBuildShardedTopologyWithoutData(t *testing.T) {
	got := buildShardedTopology(nil, nil, nil, nil, time.Now())
	want := map[string]any{"shards": []map[string]any{}, "routers": []map[string]any{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected topology: %#v", got)
	}
}

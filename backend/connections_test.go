package main

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/x/mongo/driver/topology"
)

func TestMongoClientOptionsTrustInstanceCA(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))

	opts, err := mongoClientOptions(&Credentials{URI: "mongodb://db.example.com:27017/?tls=true", CA: ca})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: opts.TLSConfig}}
	if _, err := client.Get(server.URL); err != nil {
		t.Errorf("a certificate signed by the instance's CA is rejected: %v", err)
	}

	if _, err := mongoClientOptions(&Credentials{URI: "mongodb://db:27017/?tls=true", CA: "junk"}); err == nil {
		t.Error("an invalid CA was ignored")
	}
	opts, err = mongoClientOptions(&Credentials{URI: "mongodb://db:27017/", CA: ca})
	if err != nil || opts.TLSConfig != nil {
		t.Errorf("TLS was enabled for a URI without it: %v, %v", opts, err)
	}
}

// testMongoClient returns a client without a server behind it.
func testMongoClient(t *testing.T) *mongo.Client {
	client, err := mongo.Connect(context.Background(), options.Client().
		ApplyURI("mongodb://127.0.0.1:1").SetServerSelectionTimeout(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func isClosed(client *mongo.Client) bool {
	return errors.Is(client.Ping(context.Background(), nil), mongo.ErrClientDisconnected)
}

func TestClientPoolSharesConnections(t *testing.T) {
	var connects atomic.Int32
	proceed := make(chan struct{})
	pool := newClientPool(time.Hour, func(context.Context, *Credentials) (*mongo.Client, error) {
		connects.Add(1)
		<-proceed
		return testMongoClient(t), nil
	})
	creds := &Credentials{URI: "mongodb://user:old@db"}

	// A caller that gives up doesn't break the connection for the others.
	impatient, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := pool.acquire(impatient, creds); errorStatus(err) != http.StatusBadGateway {
		t.Fatalf("canceled acquire = %v", err)
	}

	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, release, err := pool.acquire(context.Background(), creds)
			if err != nil {
				t.Error(err)
				return
			}
			release()
		}()
	}
	close(proceed)
	wg.Wait()
	if got := connects.Load(); got != 1 {
		t.Errorf("connected %d times, want 1", got)
	}

	if _, _, err := pool.acquire(context.Background(), &Credentials{URI: "mongodb://user:new@db"}); err != nil {
		t.Fatal(err)
	}
	if got := connects.Load(); got != 2 {
		t.Errorf("a changed password reused the old connection")
	}
}

func TestClientPoolClosesOnlyIdleClients(t *testing.T) {
	const idle = 20 * time.Millisecond
	pool := newClientPool(idle, func(context.Context, *Credentials) (*mongo.Client, error) {
		return testMongoClient(t), nil
	})
	creds := &Credentials{URI: "mongodb://db"}

	client, releaseFirst, err := pool.acquire(context.Background(), creds)
	if err != nil {
		t.Fatal(err)
	}
	_, releaseSecond, _ := pool.acquire(context.Background(), creds)
	releaseFirst()
	releaseFirst()
	time.Sleep(5 * idle)
	if isClosed(client) {
		t.Fatal("client was closed while in use")
	}

	releaseSecond()
	deadline := time.Now().Add(5 * time.Second)
	for !isClosed(client) {
		if time.Now().After(deadline) {
			t.Fatal("idle client was never closed")
		}
		time.Sleep(idle)
	}
	next, release, err := pool.acquire(context.Background(), creds)
	if err != nil || isClosed(next) {
		t.Fatalf("no working client after the idle one was closed: %v", err)
	}
	release()
}

func TestClientPoolRetriesFailedConnections(t *testing.T) {
	fail := true
	pool := newClientPool(time.Hour, func(context.Context, *Credentials) (*mongo.Client, error) {
		if fail {
			return nil, &connectError{errors.New("down")}
		}
		return testMongoClient(t), nil
	})
	creds := &Credentials{URI: "mongodb://db"}
	if _, _, err := pool.acquire(context.Background(), creds); err == nil {
		t.Fatal("expected the connection error")
	}
	fail = false
	if _, _, err := pool.acquire(context.Background(), creds); err != nil {
		t.Fatalf("the failure was cached: %v", err)
	}
}

func TestErrorStatus(t *testing.T) {
	for _, test := range []struct {
		err  error
		want int
	}{
		{&everestError{status: 401}, 401},
		{&everestError{status: 403}, 403},
		{&everestError{status: 404}, 404},
		{&everestError{status: 500}, 502},
		{&connectError{context.DeadlineExceeded}, 502},
		{topology.ServerSelectionError{Wrapped: context.DeadlineExceeded}, 502},
		{context.DeadlineExceeded, 504},
		{mongo.CommandError{Code: 50}, 504},
		{mongo.CommandError{Code: 13}, 403},
		{mongo.CommandError{Code: 40324}, 400},
		{errors.New("anything else"), 500},
	} {
		if got := errorStatus(fmt.Errorf("find: %w", test.err)); got != test.want {
			t.Errorf("errorStatus(%T %v) = %d, want %d", test.err, test.err, got, test.want)
		}
	}
}

// The UI recognizes a provisioning instance by core's message.
func TestConnectionErrorsPassThrough(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"connection details are not yet available"}`))
	}))
	defer server.Close()
	t.Setenv("EVEREST_API_URL", server.URL)

	request := httptest.NewRequest(http.MethodGet, "/api/databases?cluster=db&namespace=ns", nil)
	request.Header.Set("Authorization", "Bearer jwt")
	recorder := httptest.NewRecorder()
	newMux().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound ||
		!strings.Contains(recorder.Body.String(), `"get credentials: connection details are not yet available"`) {
		t.Fatalf("response = %d %s", recorder.Code, recorder.Body)
	}
}

func TestReadDocuments(t *testing.T) {
	read := func(limit int, sizes ...int) (int, bool, error) {
		documents := make([]any, len(sizes))
		for i, size := range sizes {
			documents[i] = bson.D{{Key: "v", Value: strings.Repeat("x", size)}}
		}
		cursor, err := mongo.NewCursorFromDocuments(documents, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		more, err := readDocuments(context.Background(), cursor, limit, func(bson.Raw) error { count++; return nil })
		return count, more, err
	}
	const mb = 1 << 20
	if count, more, err := read(2, 1, 1); count != 2 || more || err != nil {
		t.Errorf("last page = %d, %v, %v", count, more, err)
	}
	if count, more, err := read(2, 1, 1, 1); count != 2 || !more || err != nil {
		t.Errorf("full page = %d, %v, %v", count, more, err)
	}
	if count, more, err := read(1, 12*mb, 12*mb); count != 1 || !more || err != nil {
		t.Errorf("one large document = %d, %v, %v", count, more, err)
	}
	if _, _, err := read(5, 5*mb, 5*mb); err == nil || errorStatus(err) != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized page error = %v", err)
	}
}

func TestDiscoveryKeepsReachableNamespaces(t *testing.T) {
	broken := map[string]bool{"/v1/clusters/b/namespaces": true, "/v1/clusters/a/namespaces/bad/instances": true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken[r.URL.Path] {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		body := map[string]string{
			"/v1/clusters":                             `{"items":[{"name":"b"},{"name":"a"}]}`,
			"/v1/clusters/a/namespaces":                `["good","bad"]`,
			"/v1/clusters/a/namespaces/good/instances": `{"items":[{"metadata":{"name":"db"},"spec":{"provider":"percona-server-mongodb"}}]}`,
		}[r.URL.Path]
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	t.Setenv("EVEREST_API_URL", server.URL)

	instances, unavailable, err := discoverMongoInstances(t.Context(), "jwt")
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 1 || instances[0].Name != "db" {
		t.Errorf("instances = %v", instances)
	}
	want := "[{a bad boom} {b  boom}]"
	if got := fmt.Sprint(unavailable); got != want {
		t.Errorf("unavailable = %s, want %s", got, want)
	}

	broken["/v1/clusters/a/namespaces/good/instances"] = true
	if _, _, err := discoverMongoInstances(t.Context(), "jwt"); errorStatus(err) != http.StatusBadGateway {
		t.Errorf("error when nothing could be listed = %v", err)
	}
}

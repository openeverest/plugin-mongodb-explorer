package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	connectTimeout    = 10 * time.Second
	clientIdleTimeout = 10 * time.Minute
)

// Credentials is the response from
// GET /v1/clusters/{k8sCluster}/namespaces/{ns}/instances/{name}/connection
type Credentials struct {
	URI string `json:"uri"`
	// CA is the PEM certificate that signed the instance's TLS certificate.
	CA string `json:"ca.crt"`
}

func getCredentials(ctx context.Context, jwt, k8sCluster, namespace, instance string) (*Credentials, error) {
	path := fmt.Sprintf("/v1/clusters/%s/namespaces/%s/instances/%s/connection",
		url.PathEscape(k8sCluster), url.PathEscape(namespace), url.PathEscape(instance))
	var creds Credentials
	if err := doEverestJSON(ctx, jwt, path, &creds); err != nil {
		return nil, fmt.Errorf("get credentials: %w", err)
	}
	return &creds, nil
}

// duplicatePortRe matches a port that appears twice consecutively in a MongoDB
// URI host list, e.g. "host:27017:27017/" or "host:27017:27017,".
// This is a known quirk of the OpenEverest connection endpoint where the port
// field is appended again after the last replica-set member's port.
var duplicatePortRe = regexp.MustCompile(`:([0-9]+):[0-9]+([,/?]|$)`)

func buildMongoURI(creds *Credentials) (string, error) {
	if creds.URI == "" {
		return "", errors.New("credentials response contained no uri field")
	}
	// Strip duplicate port (e.g. ":27017:27017/" → ":27017/").
	return duplicatePortRe.ReplaceAllString(creds.URI, ":$1$2"), nil
}

func mongoClientOptions(creds *Credentials) (*options.ClientOptions, error) {
	uri, err := buildMongoURI(creds)
	if err != nil {
		return nil, err
	}
	opts := options.Client().
		ApplyURI(uri).
		SetConnectTimeout(connectTimeout).
		SetServerSelectionTimeout(connectTimeout)
	if opts.TLSConfig != nil && creds.CA != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(creds.CA)) {
			return nil, errors.New("the instance's CA certificate is not valid PEM")
		}
		opts.TLSConfig.RootCAs = roots
	}
	return opts, nil
}

func connectMongo(ctx context.Context, creds *Credentials) (*mongo.Client, error) {
	opts, err := mongoClientOptions(creds)
	if err != nil {
		return nil, &connectError{err}
	}
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, &connectError{err}
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, &connectError{err}
	}
	return client, nil
}

// clientPool shares one MongoDB client between requests with the same
// credentials. A client is closed only when nobody has used it for idle.
type clientPool struct {
	connect func(context.Context, *Credentials) (*mongo.Client, error)
	idle    time.Duration

	mu      sync.Mutex
	clients map[clientKey]*pooledClient
}

type clientKey [sha256.Size]byte

type pooledClient struct {
	ready  chan struct{} // closed once client or err is set
	client *mongo.Client
	err    error

	// Guarded by clientPool.mu.
	users int
	timer *time.Timer
}

func newClientPool(idle time.Duration, connect func(context.Context, *Credentials) (*mongo.Client, error)) *clientPool {
	return &clientPool{connect: connect, idle: idle, clients: map[clientKey]*pooledClient{}}
}

var mongoClients = newClientPool(clientIdleTimeout, connectMongo)

// acquire returns a client and a function that must be called when done with it.
func (p *clientPool) acquire(ctx context.Context, creds *Credentials) (*mongo.Client, func(), error) {
	// A changed password or a recreated instance gets a new key.
	key := clientKey(sha256.Sum256([]byte(creds.URI + "\x00" + creds.CA)))

	p.mu.Lock()
	entry, ok := p.clients[key]
	if !ok {
		entry = &pooledClient{ready: make(chan struct{})}
		p.clients[key] = entry
		// Not tied to this request: others may be waiting for the same client.
		go p.open(key, entry, creds)
	}
	entry.users++
	if entry.timer != nil {
		entry.timer.Stop()
	}
	p.mu.Unlock()

	release := sync.OnceFunc(func() { p.release(key, entry) })
	select {
	case <-entry.ready:
		if entry.err != nil {
			release()
			return nil, nil, entry.err
		}
		return entry.client, release, nil
	case <-ctx.Done():
		release()
		return nil, nil, &connectError{ctx.Err()}
	}
}

func (p *clientPool) open(key clientKey, entry *pooledClient, creds *Credentials) {
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout+time.Second)
	defer cancel()
	entry.client, entry.err = p.connect(ctx, creds)
	if entry.err != nil {
		p.mu.Lock()
		delete(p.clients, key)
		p.mu.Unlock()
	}
	close(entry.ready)
}

func (p *clientPool) release(key clientKey, entry *pooledClient) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry.users--
	if entry.users > 0 || p.clients[key] != entry {
		return
	}
	entry.timer = time.AfterFunc(p.idle, func() {
		p.mu.Lock()
		expired := entry.users == 0 && p.clients[key] == entry
		if expired {
			delete(p.clients, key)
		}
		p.mu.Unlock()
		if !expired {
			return
		}
		<-entry.ready
		if entry.client != nil {
			_ = entry.client.Disconnect(context.Background())
		}
	})
}

// openInstance connects to an instance with the credentials the user may read.
// They are requested every time, so a revoked permission applies at once.
func openInstance(ctx context.Context, jwt, k8sCluster, namespace, instance string) (*mongo.Client, func(), error) {
	creds, err := getCredentials(ctx, jwt, k8sCluster, namespace, instance)
	if err != nil {
		return nil, nil, err
	}
	return mongoClients.acquire(ctx, creds)
}

package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

const (
	mongoProvider        = "percona-server-mongodb"
	discoveryConcurrency = 8
)

// ExplorerInstance is the minimal instance metadata returned to the plugin
// frontend. Credentials are intentionally not part of this response.
type ExplorerInstance struct {
	K8sCluster string `json:"k8sCluster"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Provider   string `json:"provider"`
}

// UnavailableScope is a cluster, or one namespace of it, that couldn't be listed.
type UnavailableScope struct {
	K8sCluster string `json:"k8sCluster"`
	Namespace  string `json:"namespace,omitempty"`
	Error      string `json:"error"`
}

type explorerClusterList struct {
	Items []struct {
		Name string `json:"name"`
	} `json:"items"`
}

type explorerInstanceList struct {
	Items []struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Provider    string `json:"provider"`
			ProviderRef struct {
				Name string `json:"name"`
			} `json:"providerRef"`
		} `json:"spec"`
	} `json:"items"`
}

func listMongoInstances(ctx context.Context, jwt, cluster, namespace string) ([]ExplorerInstance, error) {
	path := fmt.Sprintf("/v1/clusters/%s/namespaces/%s/instances", url.PathEscape(cluster), url.PathEscape(namespace))
	var listed explorerInstanceList
	if err := doEverestJSON(ctx, jwt, path, &listed); err != nil {
		return nil, err
	}
	var instances []ExplorerInstance
	for _, instance := range listed.Items {
		provider := cmp.Or(instance.Spec.Provider, instance.Spec.ProviderRef.Name,
			instance.Metadata.Labels["core.openeverest.io/provider"])
		if provider == mongoProvider && instance.Metadata.Name != "" {
			instances = append(instances, ExplorerInstance{cluster, namespace, instance.Metadata.Name, provider})
		}
	}
	return instances, nil
}

// discoverMongoInstances lists what the user may see. One failing cluster or
// namespace doesn't hide the others: it's reported next to them.
func discoverMongoInstances(ctx context.Context, jwt string) ([]ExplorerInstance, []UnavailableScope, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var clusters explorerClusterList
	if err := doEverestJSON(ctx, jwt, "/v1/clusters", &clusters); err != nil {
		return nil, nil, err
	}

	var (
		wg    sync.WaitGroup
		slots = make(chan struct{}, discoveryConcurrency)

		mu          sync.Mutex
		instances   = []ExplorerInstance{}
		unavailable = []UnavailableScope{}
		listed      int
		firstErr    error
	)
	call := func(cluster, namespace string, request func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			err := request()
			<-slots
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				unavailable = append(unavailable, UnavailableScope{cluster, namespace, err.Error()})
				firstErr = cmp.Or(firstErr, err)
			}
		}()
	}
	for _, cluster := range clusters.Items {
		if cluster.Name == "" {
			continue
		}
		call(cluster.Name, "", func() error {
			var namespaces []string
			path := fmt.Sprintf("/v1/clusters/%s/namespaces", url.PathEscape(cluster.Name))
			if err := doEverestJSON(ctx, jwt, path, &namespaces); err != nil {
				return err
			}
			for _, namespace := range namespaces {
				if namespace == "" {
					continue
				}
				call(cluster.Name, namespace, func() error {
					found, err := listMongoInstances(ctx, jwt, cluster.Name, namespace)
					if err != nil {
						return err
					}
					mu.Lock()
					defer mu.Unlock()
					listed++
					instances = append(instances, found...)
					return nil
				})
			}
			return nil
		})
	}
	wg.Wait()

	if listed == 0 && firstErr != nil {
		return nil, nil, firstErr
	}
	slices.SortFunc(instances, func(a, b ExplorerInstance) int {
		return cmp.Or(cmp.Compare(a.K8sCluster, b.K8sCluster), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	slices.SortFunc(unavailable, func(a, b UnavailableScope) int {
		return cmp.Or(cmp.Compare(a.K8sCluster, b.K8sCluster), cmp.Compare(a.Namespace, b.Namespace))
	})
	return slices.Compact(instances), unavailable, nil
}

// GET /api/instances
func handleListInstances(w http.ResponseWriter, r *http.Request) {
	jwt, err := extractJWT(r)
	if err != nil {
		apiError(w, http.StatusUnauthorized, err.Error())
		return
	}

	instances, unavailable, err := discoverMongoInstances(r.Context(), jwt)
	if err != nil {
		writeError(w, fmt.Errorf("instance discovery failed: %w", err))
		return
	}
	writeJSON(w, map[string]any{"instances": instances, "unavailable": unavailable})
}

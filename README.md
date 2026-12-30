# OpenEverest MongoDB Explorer Plugin

A generic plugin for [OpenEverest](https://github.com/openeverest/openeverest) that adds a
**MongoDB Explorer** tab to PSMDB cluster detail pages, allowing users to:

- Discover available OpenEverest-managed MongoDB instances from the sidebar
- Browse databases and collections in the cluster
- Browse with a compact filter and query options, or paste real `find(...)` / `aggregate(...)` MQL commands
- Edit queries with syntax highlighting, inline diagnostics, and MongoDB operator completion
- Reuse recent queries and start from built-in examples
- Page through bounded results, choose visible columns, export the current page, and copy queries as `mongosh`
- View results as a table or raw JSON
- See query duration and copy results without exposing database credentials

## Install with Helm

Requires OpenEverest 2.0.0-rc.1 or later.

```bash
helm upgrade mongo-explorer oci://ghcr.io/openeverest/charts/plugin-mongodb-explorer \
   -n openeverest-system --install
```

Install it into the namespace OpenEverest runs in: `openeverest-system` on fresh installs,
`everest-system` on installs migrated from v1. To install it elsewhere, add
`--set openeverest.namespace=<namespace OpenEverest runs in>` (see
[Finding OpenEverest](#finding-openeverest)).

The chart always registers the `Plugin` as `plugin-mongodb-explorer`, whatever the release
name. Upgrading from a release that named the `Plugin` after the release (`mongo-explorer`)
replaces that `Plugin` with the new one; its UI pages move from `/plugins/mongo-explorer/…`
to `/plugins/plugin-mongodb-explorer/…`.

## Permissions

The plugin acts as the user who opens it, so it shows only what that user can access. With
RBAC enabled, a user who isn't an admin needs:

```csv
p, role:mongo-reader, plugins, use, main/plugin-mongodb-explorer
p, role:mongo-reader, clusters, read, main
p, role:mongo-reader, namespaces, read, main/my-namespace
p, role:mongo-reader, instances, read, main/my-namespace/*
p, role:mongo-reader, instances, read-connection, main/my-namespace/*
```

Without `clusters`, `namespaces` or `instances` `read`, instances are missing from the sidebar
page. Without `read-connection`, opening one is refused.

`read-connection` also lets the user see the instance's credentials in OpenEverest. The plugin
connects with those credentials: it only runs reads, but it doesn't narrow what can be read.

## Uninstall

```bash
helm uninstall mongo-explorer -n openeverest-system
```

## Architecture

```
plugin-mongodb-explorer/
├── src/
│   ├── main.tsx              # Frontend entry — registers the sidebar item, page and tab
│   ├── api/                  # Backend calls via the host proxy (api.fetch)
│   ├── components/           # MUI components, themed by @openeverest/plugin-theme
│   └── utils/
├── backend/
│   ├── main.go               # Backend — Go HTTP server
│   └── go.mod
├── charts/
│   └── plugin-mongodb-explorer/  # Helm chart
│       ├── Chart.yaml
│       ├── values.yaml
│       └── templates/
│           ├── _helpers.tpl
│           ├── deployment.yaml
│           ├── plugin-cr.yaml
│           └── service.yaml
├── Dockerfile
├── package.json
├── tsconfig.json
└── vite.config.ts
```

**Request flow:**

```
Browser → GET /v1/clusters/{cluster}/plugins/{name}/api/instances
         ↓ (host validates session, adds OpenEverest-Delegated-Token)
Backend → GET /v1/clusters
          GET /v1/clusters/{cluster}/namespaces
          GET /v1/clusters/{cluster}/namespaces/{namespace}/instances
         ↓ (selected PSMDB instance)
Backend → GET /v1/clusters/{cluster}/namespaces/{namespace}/instances/{name}/connection
         ↓ (connection details)
MongoDB → list databases / run query
         ↓
Browser ← JSON results
```

The backend also serves the frontend bundle at `GET /main.js`, which the OpenEverest
shell fetches at startup to dynamically load the plugin UI.

The sidebar lists only OpenEverest instances whose provider is
`percona-server-mongodb`. Users can select an instance from the selector to
navigate to its existing MongoDB Explorer tab. External MongoDB endpoints are
not supported yet.

## Finding OpenEverest

The backend finds OpenEverest the way the [OpenEverest extension contract](https://github.com/openeverest/openeverest/blob/main/api/contract/ENVIRONMENT.md#extensions-finding-core) says every extension does (`backend/core.go`):

| Variable | Chart value | Holds | When unset |
|---|---|---|---|
| `OPENEVEREST_URL` | `openeverest.url` | Base URL of the OpenEverest API server, scheme included | `http://openeverest-server.<namespace>.svc:8080`, OpenEverest's default Service in its namespace |
| `OPENEVEREST_NAMESPACE` | `openeverest.namespace` | Namespace OpenEverest runs in | The plugin's own namespace (`POD_NAMESPACE`, which the chart sets from the downward API) |

Plugin Hub sets both values when it installs the plugin. Installed by hand into the namespace OpenEverest runs in, the plugin needs neither. Installed anywhere else, set `openeverest.namespace`, and `openeverest.url` too when OpenEverest's Service has another name or port, or serves TLS. When the backend knows no namespace at all, it exits with an error naming both variables; when it cannot reach OpenEverest, the error says where it looked and what to set. It never reads the variables Kubernetes injects for other Services: the chart turns them off (`enableServiceLinks: false`).

## Permissions

For every request from a signed-in user, OpenEverest's plugin proxy sends the backend a delegated user token in the `OpenEverest-Delegated-Token` header, which the backend uses as `Authorization: Bearer` against the OpenEverest API. The token can do only what both the user's RBAC policy and the Plugin's `spec.access.delegated.permissions` allow. The chart declares what the backend calls: `read` on `clusters`, `namespaces` and `instances` to discover MongoDB instances, and `read-connection` on `instances` to fetch an instance's credentials.

## Prerequisites

- OpenEverest 2.0.0-rc.1 or later (the Plugin is an `extensions.openeverest.io/v1` resource, the backend reads `OpenEverest-Delegated-Token`, and the UI reads the `--openeverest-*` design tokens)
- Node.js 20+, Go 1.25+, Docker, Helm 3

## Local Development

### Build the frontend bundle

```bash
npm install
npm run build        # outputs dist/main.js
```

### Run the backend locally

```bash
# Generate go.sum and download dependencies
cd backend && go mod tidy

# Where OpenEverest is: outside a pod there is no POD_NAMESPACE, so set both,
# e.g. to a `kubectl port-forward -n openeverest-system svc/openeverest-server 8081:8080`.
export OPENEVEREST_URL=http://localhost:8081
export OPENEVEREST_NAMESPACE=openeverest-system

# The backend expects dist/main.js to exist (built above)
go run . 
# Listening on :8080
```

### Dev server (frontend hot-reload)

```bash
npm run dev          # Vite dev server on http://localhost:3001
```

Point the OpenEverest dev environment to `http://localhost:3001/main.js` for
hot-reload during development.

### Cluster test

`make test-e2e` installs OpenEverest and the plugin on the current `kubectl`
context and checks access and queries against a MongoDB. It adds test users,
turns on RBAC and creates a stand-in `percona-server-mongodb` provider, so only
run it on a throwaway cluster.

### Moving to a new OpenEverest release

The chart is stamped with the OpenEverest release the plugin is built against:
`openeverest.io/contract-version` in `Chart.yaml`, which the chart also writes on
the `Plugin`. Update it together with `OPENEVEREST_VERSION` in `test/e2e/run.sh`,
`dev/.env.example` and `dev/Tiltfile`; the cluster test fails when the stamp doesn't
match the OpenEverest it installs. For a patch release, keep the stamp of its minor
release.

## Build Docker Image

The frontend must be pre-built before building the Docker image:

```bash
npm run build                                   # produces dist/main.js
cd backend && go mod tidy && cd ..              # generates go.sum
docker build -t plugin-mongodb-explorer:dev .
```

## Configuration (`values.yaml`)

| Key | Description | Default |
|-----|-------------|---------|
| `image.repository` | Container image | `ghcr.io/openeverest/plugin-mongodb-explorer` |
| `image.tag` | Image tag | chart `appVersion` |
| `replicaCount` | Replicas | `1` |
| `service.port` | Service port | `8080` |
| `plugin.displayName` | Display name in the UI | `MongoDB Explorer` |
| `plugin.enabled` | Enable/disable the plugin | `true` |
| `openeverest.url` | OpenEverest API server URL (in-cluster), `OPENEVEREST_URL` | `""`: `http://openeverest-server.<namespace>.svc:8080` |
| `openeverest.namespace` | Namespace OpenEverest runs in, `OPENEVEREST_NAMESPACE` | `""`: the release's namespace |
| `compatibility.acknowledge.coreVersion` | OpenEverest release to run the plugin on although it isn't [compatible](https://openeverest.io/docs/next/extend/compatibility/) | `""` |

## Backend API

The plugin backend exposes `GET /api/instances` for sidebar discovery. It returns
instance identity and provider metadata only; MongoDB credentials are never sent
to the browser. Discovery follows the OpenEverest cluster → namespace → instance
hierarchy and uses the delegated user token, so OpenEverest RBAC restrictions are
preserved.

When the user selects an instance, the backend calls the OpenEverest connection
endpoint for the instance's credentials and uses them to query MongoDB:

```text
GET /v1/clusters/{cluster}/namespaces/{namespace}/instances/{name}/connection
```

The selected OpenEverest version must provide the v2 cluster/namespace/instance
API and connection endpoint.

### Query workbench

`POST /api/workbench/query` accepts a read-only `find` or `aggregate` query.
Queries are decoded as MongoDB Extended JSON in the backend, so values such as
`ObjectId` and `Date` keep their BSON types.

Integers beyond 2^53 are returned as `{"$numberLong": "…"}`, because JavaScript would round them.

Find mode accepts an object with `filter`, `projection`, `sort`, and `limit`
fields. Aggregate mode accepts a pipeline array. Requests are capped at 1,000
documents and 25 seconds, and a page to 8 MB of documents; `$out` and `$merge` are rejected so the workbench
remains read-only.

The existing `POST /api/query` endpoint remains available for compatibility.

## License

Apache-2.0

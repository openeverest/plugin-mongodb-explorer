#!/usr/bin/env bash
# Checks the plugin on a real cluster, through OpenEverest's proxy and RBAC.
# Uses the current kubectl context and needs helm, curl, jq and openssl.
#
#   IMAGE_TAG           plugin image tag to install (default: the chart's)
#   OPENEVEREST_VERSION OpenEverest version to install
#   SKIP_INSTALL=1      test the OpenEverest and plugin that are already there
set -euo pipefail
cd "$(dirname "$0")/../.."

OPENEVEREST_VERSION=${OPENEVEREST_VERSION:-2.0.0-rc.1}
# From 2.0.0-rc.1 the core chart is published at oci://ghcr.io/openeverest/charts.
OPENEVEREST_CHART=${OPENEVEREST_CHART:-oci://ghcr.io/openeverest/charts/openeverest}
SYSTEM=openeverest-system
NS=mongo-e2e
PLUGIN=plugin-mongodb-explorer
PORT=${PORT:-18081}
URL=http://localhost:$PORT/v1
# Only ever used on the test cluster.
PASSWORD=mongo-e2e
USERS=(mongo-reader mongo-lister mongo-outsider)
# All may use the plugin. The lister may see the instance but not connect to it.
POLICY="g, admin, role:admin
p, mongo-reader, plugins, use, main/$PLUGIN
p, mongo-reader, clusters, read, main
p, mongo-reader, namespaces, read, main/$NS
p, mongo-reader, instances, read, main/$NS/*
p, mongo-reader, instances, read-connection, main/$NS/*
p, mongo-lister, plugins, use, main/$PLUGIN
p, mongo-lister, clusters, read, main
p, mongo-lister, namespaces, read, main/$NS
p, mongo-lister, instances, read, main/$NS/mydb
p, mongo-outsider, plugins, use, main/$PLUGIN"

if [ -z "${SKIP_INSTALL:-}" ]; then
  helm upgrade --install openeverest "$OPENEVEREST_CHART" \
    --version "$OPENEVEREST_VERSION" -n $SYSTEM --create-namespace --wait --timeout 10m \
    --set telemetry=false --set plugins.hub.enabled=false
  helm upgrade --install $PLUGIN charts/$PLUGIN -n $SYSTEM --wait --timeout 5m \
    --set image.tag="${IMAGE_TAG:-}"
fi

users=$(kubectl -n $SYSTEM get secret openeverest-accounts -o jsonpath='{.data.users\.yaml}' | base64 -d)
for user in "${USERS[@]}"; do
  if ! grep -q "^$user:" <<<"$users"; then
    users+=$'\n'"$user: {passwordHash: $PASSWORD, enabled: true, capabilities: [login]}"
  fi
done
jq -n --arg users "$users" '{
    stringData: {"users.yaml": $users},
    metadata: {annotations: ($ARGS.positional | map({"insecure-password/\(.)": "true"}) | add)}
  }' --args "${USERS[@]}" |
  kubectl -n $SYSTEM patch secret openeverest-accounts --patch-file /dev/stdin
jq -n --arg policy "$POLICY" '{data: {enabled: "true", "policy.csv": $policy}}' |
  kubectl -n $SYSTEM patch configmap openeverest-rbac --patch-file /dev/stdin

kubectl create namespace $NS --dry-run=client -o yaml | kubectl apply -f -
if ! kubectl -n $NS get secret mydb-tls >/dev/null 2>&1; then
  tls=$(mktemp -d)
  host=mydb.$NS.svc
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=test-ca \
    -keyout "$tls/ca.key" -out "$tls/ca.crt" 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -subj "/CN=$host" -keyout "$tls/server.key" -out "$tls/server.csr" 2>/dev/null
  openssl x509 -req -in "$tls/server.csr" -CA "$tls/ca.crt" -CAkey "$tls/ca.key" -CAcreateserial -days 30 \
    -extfile <(echo "subjectAltName=DNS:$host") -out "$tls/server.crt" 2>/dev/null
  cat "$tls/server.key" "$tls/server.crt" >"$tls/server.pem"
  kubectl -n $NS create secret generic mydb-conn --from-file=ca.crt="$tls/ca.crt" \
    --from-literal=type=mongodb --from-literal=host="$host" --from-literal=port=27017 \
    --from-literal=username=root --from-literal=password="$PASSWORD" \
    --from-literal=uri="mongodb://root:$PASSWORD@$host:27017/admin?tls=true"
  kubectl -n $NS create secret generic mydb-tls --from-file="$tls/server.pem" --from-file="$tls/ca.crt"
  rm -r "$tls"
fi
kubectl -n $NS apply -f test/e2e/fixture.yaml
kubectl -n $NS wait pod/mydb-0 --for=condition=Ready --timeout=5m
kubectl -n $NS exec -i mydb-0 -- mongosh --quiet --tls --tlsAllowInvalidCertificates \
  -u root -p "$PASSWORD" --file /dev/stdin <test/e2e/seed.js
# What the provider runtime would report.
kubectl -n $NS patch instance mydb --subresource=status --type=merge \
  -p '{"status": {"connectionSecretRef": {"name": "mydb-conn"}}}'

kubectl -n $SYSTEM port-forward svc/openeverest-server "$PORT:8080" >/dev/null &
trap 'kill $!' EXIT

token() {
  curl -sf "$URL/auth/token" -H 'Content-Type: application/json' \
    -d "{\"grant_type\": \"password\", \"username\": \"$1\", \"password\": \"$PASSWORD\"}" | jq -r .access_token
}

# api <token> <path> [curl options]
api() {
  curl -s --max-time 40 -H "Authorization: Bearer $1" "$URL/clusters/main/plugins/$PLUGIN/api/$2" "${@:3}"
}
status() {
  api "$@" -o /dev/null -w '%{http_code}'
}

# check <description> <expected> <command...>: new users and policies take a while to load, so it retries.
failed=0
check() {
  local actual end=$((SECONDS + 60))
  while [ $SECONDS -lt $end ]; do
    actual=$("${@:3}" 2>&1) || true
    if [ "$actual" = "$2" ]; then
      echo "ok    $1"
      return
    fi
    sleep 3
  done
  printf 'FAIL  %s\n  expected: %s\n  actual:   %.500s\n' "$1" "$2" "$actual"
  failed=1
}

DB="cluster=mydb&namespace=$NS"
instances() {
  api "$1" instances | jq -c 'if .instances then [.instances[].name] | sort else . end'
}
# query <collection> <mode> <query>
query() {
  jq -n --arg ns $NS --arg collection "$1" --arg mode "$2" --arg query "$3" \
    '{cluster: "mydb", namespace: $ns, db: "shop", collection: $collection, mode: $mode, query: $query, pageSize: 100}' |
    api "$READER" workbench/query -H 'Content-Type: application/json' -d @- -w '\n%{http_code}'
}
ids() {
  query "$@" | head -1 | jq -c 'if .documents then [.documents[]._id] else . end'
}
query_status() {
  query "$@" | tail -1
}

check "OpenEverest answers" 200 curl -s -o /dev/null -w '%{http_code}' "http://localhost:$PORT/"
READER='' LISTER='' OUTSIDER=''
for _ in $(seq 30); do
  READER=$(token mongo-reader) && LISTER=$(token mongo-lister) && OUTSIDER=$(token mongo-outsider) && break
  sleep 2
done
if [ -z "$READER" ] || [ -z "$LISTER" ] || [ -z "$OUTSIDER" ]; then
  echo "FAIL  the test users can't log in"
  exit 1
fi

echo "# Compatibility"
stamp() {
  kubectl get "$1" -o jsonpath='{.metadata.annotations.openeverest\.io/contract-version}'
}
check "the plugin is stamped for this OpenEverest" \
  "$(stamp crd/plugins.extensions.openeverest.io)" stamp "plugins.extensions.openeverest.io/$PLUGIN"

echo "# Access"
check "lists the instances the user may read" '["mydb","starting"]' instances "$READER"
# Nothing else can work then.
[ $failed = 0 ] || exit 1
check "lists no others" '["mydb"]' instances "$LISTER"
check "lists nothing without access" '[]' instances "$OUTSIDER"
check "opens an instance over TLS" 200 status "$READER" "databases?$DB"
check "reading an instance isn't enough to open it" 403 status "$LISTER" "databases?$DB"
check "no access to the instance" 403 status "$OUTSIDER" "databases?$DB"
check "no token, no access" 401 status "" "databases?$DB"
check "an instance without connection details" 404 status "$READER" "databases?cluster=starting&namespace=$NS"

echo "# Queries"
check "sorts by several fields in order" '[3,2,1]' ids orders find '{"sort": {"city": 1, "qty": -1}}'
check "matches embedded documents by field order" '[1]' ids orders find '{"filter": {"pos": {"x": 1, "b": 1, "a": 1, "k": 1}}}'
check "an early \$limit doesn't cap the results" '[1,1,1,2,2,2]' \
  ids orders aggregate '[{"$sort": {"_id": 1}}, {"$limit": 2}, {"$unwind": "$tags"}]'
check "large integers stay exact" 1 bash -c "grep -c '9007199254740993' <<<'$(query counters find '{}')'"
check "an unknown operator is the user's mistake" 400 query_status orders find '{"filter": {"qty": {"$nope": 1}}}'
check "writes are refused" 400 query_status orders aggregate '[{"$out": "copy"}]'
check "a page that is too large" 413 query_status big find '{}'
check "the plugin survived" 0 kubectl -n $SYSTEM get pods -l app.kubernetes.io/name=$PLUGIN \
  -o jsonpath='{.items[*].status.containerStatuses[0].restartCount}'

exit $failed

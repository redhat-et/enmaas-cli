#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
NAMESPACE=enmaas-cli-dev
EXPECTED_SERVER="https://api.claws.bxz4.p1.openshiftapps.com:6443"
IMAGE_TAG=poc
render_dir=""

cleanup() {
  [[ -z "$render_dir" ]] || rm -rf "$render_dir"
}
trap cleanup EXIT

die() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 1
}

[[ "${CONFIRM_ENMAAS_DEPLOYMENT:-false}" == true ]] || \
  die "set CONFIRM_ENMAAS_DEPLOYMENT=true after reviewing the target cluster"

for command in oc kubectl yq envsubst openssl; do
  command -v "$command" >/dev/null || die "required command not found: $command"
done

for directory in enmaas-api pricetag-metering pricetag praxis-ai; do
  [[ -d "$ROOT/$directory" ]] || die "missing source repository: $directory"
done

actual_server="$(oc whoami --show-server 2>/dev/null)" || die "not logged in to OpenShift"
[[ "$actual_server" == "$EXPECTED_SERVER" ]] || die "connected to $actual_server, expected $EXPECTED_SERVER"

echo "==> validate and create namespace guardrails"
oc apply --dry-run=client -f "$ROOT/deploy/namespace.yaml" >/dev/null
oc apply -f "$ROOT/deploy/namespace.yaml"
oc apply -f "$ROOT/deploy/build-egress.yaml"

echo "==> build local images"
oc apply --dry-run=client -f "$ROOT/deploy/builds.yaml" >/dev/null
oc apply -f "$ROOT/deploy/builds.yaml"
if [[ "${SKIP_IMAGE_BUILDS:-false}" != true ]]; then
  oc -n "$NAMESPACE" start-build bc/enmaas-cli-maas-api --from-dir="$ROOT/enmaas-api" --follow --wait
  oc -n "$NAMESPACE" start-build bc/enmaas-cli-metering --from-dir="$ROOT/pricetag-metering" --follow --wait
  oc -n "$NAMESPACE" start-build bc/enmaas-cli-praxis --from-dir="$ROOT/praxis-ai" --follow --wait
else
  for image in maas-api metering-service praxis-ai; do
    oc -n "$NAMESPACE" get istag "$image:$IMAGE_TAG" >/dev/null || die "cannot skip builds; $image:$IMAGE_TAG is missing"
  done
fi

image_ref() {
  local name="$1"
  local ref
  ref="$(oc -n "$NAMESPACE" get istag "$name:$IMAGE_TAG" -o jsonpath='{.image.dockerImageReference}')"
  [[ "$ref" == *@sha256:* ]] || die "$name image is not digest-pinned: $ref"
  printf '%s' "$ref"
}

MAAS_API_IMAGE="$(image_ref maas-api)"
METERING_IMAGE="$(image_ref metering-service)"
PRAXIS_IMAGE="$(image_ref praxis-ai)"
export MAAS_API_IMAGE METERING_IMAGE PRAXIS_IMAGE
printf 'maas-api image: %s\nmetering-service image: %s\npraxis image: %s\n' \
  "$MAAS_API_IMAGE" "$METERING_IMAGE" "$PRAXIS_IMAGE"

echo "==> install MaaS CRDs and CNPG operator"
for crd in "$ROOT"/pricetag/deploy/openshift/crds/*.yaml; do
  oc apply -f "$crd" >/dev/null
done
if ! oc get crd clusters.postgresql.cnpg.io >/dev/null 2>&1; then
  oc apply --server-side --force-conflicts --field-manager=enmaas-cli-deploy \
    -f "$ROOT/pricetag-metering/deploy/cnpg/cnpg-operator-1.30.0.yaml" >/dev/null
fi
operator_uid="$(oc get namespace cnpg-system -o jsonpath='{.metadata.annotations.openshift\.io/sa\.scc\.uid-range}' | cut -d/ -f1)"
operator_gid="$(oc get namespace cnpg-system -o jsonpath='{.metadata.annotations.openshift\.io/sa\.scc\.supplemental-groups}' | cut -d/ -f1)"
[[ "$operator_uid" =~ ^[0-9]+$ && "$operator_gid" =~ ^[0-9]+$ ]] || \
  die "could not determine the OpenShift-assigned non-root UID range for cnpg-system"
oc -n cnpg-system patch deploy cnpg-controller-manager --type=json -p "$(cat <<EOF
[
  {"op":"replace","path":"/spec/template/spec/containers/0/securityContext/runAsUser","value":$operator_uid},
  {"op":"replace","path":"/spec/template/spec/containers/0/securityContext/runAsGroup","value":$operator_gid},
  {"op":"replace","path":"/spec/template/spec/containers/0/resources/requests/memory","value":"256Mi"},
  {"op":"replace","path":"/spec/template/spec/containers/0/resources/limits/memory","value":"512Mi"}
]
EOF
)"
oc -n cnpg-system rollout status deploy/cnpg-controller-manager --timeout=5m

secret_exists() {
  oc -n "$NAMESPACE" get secret "$1" >/dev/null 2>&1
}

echo "==> create generated local credentials"
if ! secret_exists aigateway-db-app; then
  pg_password="$(openssl rand -hex 32)"
  oc -n "$NAMESPACE" create secret generic aigateway-db-app \
    --from-literal=username=aigateway --from-literal=password="$pg_password" >/dev/null
  dsn="postgresql://aigateway:${pg_password}@aigateway-pg-rw:5432/aigateway?sslmode=disable"
  oc -n "$NAMESPACE" create secret generic postgresql-credentials \
    --from-literal=POSTGRES_USER=aigateway --from-literal=POSTGRES_PASSWORD="$pg_password" \
    --from-literal=POSTGRES_DB=aigateway --from-literal=MAAS_DB_URL="$dsn" \
    --from-literal=METERING_DB_URL="$dsn" >/dev/null
  oc -n "$NAMESPACE" create secret generic maas-db-config \
    --from-literal=DATABASE_URL="$dsn" \
    --from-literal=DB_CONNECTION_URL="$dsn" >/dev/null
  oc -n "$NAMESPACE" create secret generic metering-readonly-db-url \
    --from-literal=READ_DATABASE_URL="$dsn" >/dev/null
  unset pg_password dsn
fi
if ! secret_exists provider-credentials; then
  oc -n "$NAMESPACE" create secret generic provider-credentials \
    --from-literal=ANTHROPIC_API_KEY=local-disabled \
    --from-literal=OPENAI_API_KEY=local-disabled \
    --from-literal=LITELLM_API_KEY=local-disabled \
    --from-literal=CB_LITELLM_API_KEY=local-disabled >/dev/null
fi
if ! secret_exists pricetag-session; then
  oc -n "$NAMESPACE" create secret generic pricetag-session \
    --from-literal=SESSION_SECRET="$(openssl rand -hex 32)" >/dev/null
fi
if ! secret_exists metering-user-management-api; then
  oc -n "$NAMESPACE" create secret generic metering-user-management-api \
    --from-literal=token="$(openssl rand -hex 32)" >/dev/null
fi
if ! secret_exists metering-internal-auth; then
  oc -n "$NAMESPACE" create secret generic metering-internal-auth \
    --from-literal=token="$(openssl rand -hex 32)" >/dev/null
fi
if ! secret_exists metering-partner-api; then
  oc -n "$NAMESPACE" create secret generic metering-partner-api \
    --from-literal=usage-report="$(openssl rand -hex 32)" \
    --from-literal=usage-report-air="$(openssl rand -hex 32)" \
    --from-literal=usage-report-aibt="$(openssl rand -hex 32)" \
    --from-literal=model-policy="$(openssl rand -hex 32)" \
    --from-literal=model-policy-aibt="$(openssl rand -hex 32)" \
    --from-literal=model-catalog="$(openssl rand -hex 32)" \
    --from-literal=model-catalog-aibt="$(openssl rand -hex 32)" >/dev/null
fi
oc -n "$NAMESPACE" create configmap pricetag-config \
  --from-literal=ADMIN_USERS=octo-claw \
  --from-literal=SUPERADMIN_USERS=octo-claw \
  --from-literal=MAAS_SECURE=false \
  --from-literal=MAAS_DEBUG_MODE=false \
  --dry-run=client -o yaml | oc apply -f - >/dev/null

echo "==> create single-instance PostgreSQL"
oc -n "$NAMESPACE" apply -f "$ROOT/pricetag/deploy/openshift/overlays/stage/network-policy.yaml"
kube_api_ips="$(oc -n default get endpoints kubernetes -o jsonpath='{range .subsets[0].addresses[*]}{.ip}{"\n"}{end}')"
[[ -n "$kube_api_ips" ]] || die "could not resolve Kubernetes API endpoint IPs"
KUBE_DNS_SERVICE_IP="$(oc -n openshift-dns get service dns-default -o jsonpath='{.spec.clusterIP}')"
[[ "$KUBE_DNS_SERVICE_IP" =~ ^[0-9]+(\.[0-9]+){3}$ ]] || die "could not resolve the Kubernetes DNS service IP"
KUBE_DNS_SERVICE_IP="$KUBE_DNS_SERVICE_IP" envsubst '${KUBE_DNS_SERVICE_IP}' \
  <"$ROOT/deploy/network-policy-dns.yaml" | oc apply -f - >/dev/null
oc apply --dry-run=server -f "$ROOT/deploy/cnpg.yaml" >/dev/null
oc apply -f "$ROOT/deploy/cnpg.yaml"
oc -n "$NAMESPACE" wait cluster/aigateway-pg --for=condition=Ready --timeout=10m

route_domain="$(oc get ingress.config.openshift.io cluster -o jsonpath='{.spec.domain}')"
GATEWAY_HOST="ai-gateway-${NAMESPACE}.${route_domain}"
GATEWAY_URL="https://${GATEWAY_HOST}"
DASHBOARD_HOST="dashboard-${NAMESPACE}.${route_domain}"
QWEN_ENDPOINT=local-disabled.invalid
CB_GLM_ENDPOINT=local-disabled.invalid
export GATEWAY_HOST GATEWAY_URL DASHBOARD_HOST QWEN_ENDPOINT CB_GLM_ENDPOINT

render_dir="$(mktemp -d "$ROOT/deploy/.render.XXXXXX")"
cp "$ROOT/deploy/workloads/maas-api-patch.yaml" "$render_dir/maas-api-patch.yaml"
cp "$ROOT/deploy/workloads/metering-service-patch.yaml" "$render_dir/metering-service-patch.yaml"
cat >"$render_dir/kustomization.yaml" <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: $NAMESPACE
resources:
  - ../../pricetag/deploy/openshift/overlays/stage
images:
  - name: image-registry.openshift-image-registry.svc:5000/enmaas-stage/maas-api
    newName: image-registry.openshift-image-registry.svc:5000/$NAMESPACE/maas-api
    digest: ${MAAS_API_IMAGE##*@}
  - name: image-registry.openshift-image-registry.svc:5000/enmaas-stage/metering-service
    newName: image-registry.openshift-image-registry.svc:5000/$NAMESPACE/metering-service
    digest: ${METERING_IMAGE##*@}
  - name: image-registry.openshift-image-registry.svc:5000/enmaas-stage/praxis-ai
    newName: image-registry.openshift-image-registry.svc:5000/$NAMESPACE/praxis-ai
    digest: ${PRAXIS_IMAGE##*@}
patches:
  - path: maas-api-patch.yaml
    target:
      kind: Deployment
      name: maas-api
  - path: metering-service-patch.yaml
    target:
      kind: Deployment
      name: metering-service
EOF

echo "==> render, validate, and review workloads"
oc kustomize "$render_dir" >"$render_dir/kustomized.yaml"
envsubst '${GATEWAY_HOST} ${GATEWAY_URL} ${DASHBOARD_HOST} ${QWEN_ENDPOINT} ${CB_GLM_ENDPOINT}' \
  <"$render_dir/kustomized.yaml" >"$render_dir/final.yaml"
yq -i \
  '(select(.kind == "ConfigMap" and .metadata.name == "praxis-config") | .data["praxis.yaml"] |= sub("admin:\n  address: \"127.0.0.1:9901\"", "admin:\n  metrics_address: \"127.0.0.1:9901\"")) // .' \
  "$render_dir/final.yaml"
MAAS_API_IMAGE="$MAAS_API_IMAGE" yq -i \
  '(select(.kind == "Deployment" and .metadata.name == "maas-api") | .spec.template.spec.initContainers[0].image = strenv(MAAS_API_IMAGE)) // .' \
  "$render_dir/final.yaml"
yq -i \
  '(select(.kind == "ConfigMap" and .metadata.name == "praxis-config") | .data["praxis.yaml"] |= sub("model_policy_fail_open: false", "model_policy_check: true\n        model_policy_fail_open: false")) // .' \
  "$render_dir/final.yaml"
deployment_count="$(yq -r 'select(.kind == "Deployment") | .metadata.name' "$render_dir/final.yaml" | sed '/^---$/d;/^$/d' | wc -l | tr -d ' ')"
[[ "$deployment_count" == 3 ]] || die "render contains $deployment_count deployments, expected 3"
praxis_policy_count="$(grep -c 'model_policy_check: true' "$render_dir/final.yaml" || true)"
[[ "$praxis_policy_count" == 2 ]] || die "render enables model policy $praxis_policy_count times, expected 2"
grep -Fq 'metrics_address: "127.0.0.1:9901"' "$render_dir/final.yaml" || die "render does not expose the Praxis health endpoint"
for image_ref in "$MAAS_API_IMAGE" "$METERING_IMAGE" "$PRAXIS_IMAGE"; do
  grep -Fq "$image_ref" "$render_dir/final.yaml" || die "render is missing expected image $image_ref"
done
if grep -n '\${' "$render_dir/final.yaml"; then
  die "unresolved manifest variables"
fi
if yq -r 'select(.kind == "Deployment") | .spec.template.spec.containers[].image' "$render_dir/final.yaml" |
  sed '/^---$/d;/^$/d' | grep -v '@sha256:'; then
  die "render contains a mutable or missing image"
fi
if yq -r 'select(.kind == "Deployment") | .spec.template.spec.initContainers[]?.image' "$render_dir/final.yaml" |
  sed '/^---$/d;/^$/d' | grep -v '@sha256:'; then
  die "render contains a mutable or missing init image"
fi
oc apply --dry-run=server -f "$render_dir/final.yaml" >/dev/null
oc diff -f "$render_dir/final.yaml" || diff_status=$?
[[ "${diff_status:-0}" == 0 || "${diff_status:-0}" == 1 ]] || die "oc diff failed"

echo "==> apply workloads"
oc apply -f "$render_dir/final.yaml"
while read -r kube_api_ip; do
  oc -n "$NAMESPACE" patch networkpolicy enmaas-stage-allow-api --type=json \
    -p "$(printf '[{"op":"add","path":"/spec/egress/-","value":{"to":[{"ipBlock":{"cidr":"%s/32"}}],"ports":[{"protocol":"TCP","port":6443}]}}]' "$kube_api_ip")"
done <<<"$kube_api_ips"
for deployment in maas-api metering-service praxis; do
  oc -n "$NAMESPACE" rollout status "deploy/$deployment" --timeout=5m
done

echo "==> deployment complete"
oc -n "$NAMESPACE" get route -o custom-columns='NAME:.metadata.name,HOST:.spec.host,ADMITTED:.status.ingress[0].conditions[0].status'
printf 'GATEWAY_URL=%s\n' "$GATEWAY_URL"
printf 'DASHBOARD_URL=https://%s\n' "$DASHBOARD_HOST"

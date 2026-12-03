#!/usr/bin/env bash
set -euo pipefail
umask 077

mode="$1"
shift
work="${SMOKE_WORK:?missing smoke workspace}"
[[ "${work%/*}" == "${RUNNER_TEMP:?missing runner temp}" && ! -L "$work" ]]
[[ "${work##*/}" =~ ^enmaas-kind\.[[:alnum:]]{8}$ ]]
cluster="enmaas-smoke-$(printf '%s' "${work##*.}" | tr '[:upper:]' '[:lower:]')"
destination="$cluster-egress"
export KUBECONFIG="$work/kubeconfig" KIND_EXPERIMENTAL_PROVIDER=docker KIND_EXPERIMENTAL_DOCKER_NETWORK="$cluster"
export PATH="$work/bin:$PATH"
context="kind-$cluster"
kube=(kubectl --context "$context" --namespace enmaas)
chartctl=(helm --kube-context "$context" --namespace enmaas)
script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
active_pid=
forward_pid=

record() {
  printf '%s\n' "$*" >> "$work/summary"
}

# Waiting on a background timeout permits Bash to handle the runner's TERM/INT
# while a cluster or network command is running. timeout owns its process group.
run_bounded() {
  timeout --kill-after=2s "$@" &
  active_pid=$!
  local status=0
  wait "$active_pid" || status=$?
  active_pid=
  return "$status"
}

stop_forward() {
  local pid="$1" attempt args
  if kill -0 "$pid" 2>/dev/null; then
    if ! args="$(ps -p "$pid" -o args=)"; then
      if kill -0 "$pid" 2>/dev/null; then return 1; fi
      return 0
    fi
    # A stale pid file must not authorize killing an unrelated runner process.
    [[ "$args" == *"kubectl --context $context --namespace enmaas port-forward --address 127.0.0.1 service/enmaas-metering "* ]] || return 1
    kill "$pid" 2>/dev/null || true
    for (( attempt = 0; attempt < 10; attempt++ )); do
      kill -0 "$pid" 2>/dev/null || return 0
      sleep 0.2
    done
    kill -KILL "$pid" 2>/dev/null || true
    for (( attempt = 0; attempt < 10; attempt++ )); do
      kill -0 "$pid" 2>/dev/null || return 0
      sleep 0.2
    done
    return 1
  fi
}

finish_smoke() {
  local result=$? attempt
  trap - EXIT
  trap '' INT TERM
  if (( result == 0 )); then stage="script cleanup"; fi
  if [[ -n "$active_pid" ]]; then
    kill -TERM -- "-$active_pid" 2>/dev/null || kill -TERM "$active_pid" 2>/dev/null || true
    for (( attempt = 0; attempt < 10; attempt++ )); do
      kill -0 "$active_pid" 2>/dev/null || break
      sleep 0.2
    done
    if (( attempt == 10 )); then
      kill -KILL -- "-$active_pid" 2>/dev/null || kill -KILL "$active_pid" 2>/dev/null || true
    fi
  fi
  if [[ -n "$forward_pid" ]]; then
    if stop_forward "$forward_pid"; then
      wait "$forward_pid" 2>/dev/null || true
      if ! rm -f -- "$work/forward.pid" || ! record "- Loopback port-forward stopped."; then
        (( result != 0 )) || result=1
      fi
    else
      record "- Script could not confirm port-forward termination." || true
      (( result != 0 )) || result=1
    fi
  fi
  if (( result != 0 )); then
    record "- Smoke failed during $stage (exit $result)." || true
  fi
  touch "$work/smoke-finished" || { (( result != 0 )) || result=1; }
  exit "$result"
}

cleanup() {
  local status=0 pid inventory report clusters networks destination_ids
  local -a evidence=()
  if [[ ! -f "$work/smoke-finished" ]]; then
    evidence+=("- Smoke exit receipt is absent. The smoke may have stopped before running or been interrupted.")
  fi

  if [[ -e "$work/forward.pid" ]]; then
    if read -r pid < "$work/forward.pid" && [[ "$pid" =~ ^[1-9][0-9]*$ ]] && stop_forward "$pid"; then
      evidence+=("- Loopback port-forward stopped.")
    else
      evidence+=("- Loopback port-forward termination could not be verified.")
      status=1
    fi
  fi

  if [[ -f "$work/cluster-attempted" ]]; then
    # Check absence even if a delete command failed, retaining that failure.
    if ! timeout --kill-after=2s 20s docker rm -f "$destination" > /dev/null 2>&1; then
      # The fixture is normally removed immediately after the egress test.
      if ! destination_ids="$(timeout --kill-after=2s 10s docker ps -aq --filter "name=^/$destination$")" ||
         [[ -n "$destination_ids" ]]; then
        evidence+=("- Could not remove the egress fixture.")
        status=1
      fi
    fi
    if ! timeout --kill-after=2s 45s kind delete cluster --name "$cluster" > /dev/null 2>&1; then
      evidence+=("- kind delete reported a failure.")
      status=1
    fi
    if clusters="$(timeout --kill-after=2s 10s kind get clusters 2>/dev/null)" &&
       ! grep -Fxq -- "$cluster" <<< "$clusters"; then
      evidence+=("- kind cluster removal verified.")
    else
      evidence+=("- kind cluster removal could not be verified.")
      status=1
    fi

    if networks="$(timeout --kill-after=2s 10s docker network ls --filter "name=^$cluster$" --format '{{.ID}}')" &&
       { [[ -z "$networks" ]] || timeout --kill-after=2s 20s docker network rm "$cluster" > /dev/null; } &&
       inventory="$(timeout --kill-after=2s 10s docker network ls --filter "name=^$cluster$" --format '{{.ID}}')" &&
       [[ -z "$inventory" ]] &&
       destination_ids="$(timeout --kill-after=2s 10s docker ps -aq --filter "name=^/$destination$")" &&
       [[ -z "$destination_ids" ]]; then
      evidence+=("- Private Docker network and egress fixture removal verified.")
    else
      evidence+=("- Private Docker network or egress fixture removal could not be verified.")
      status=1
    fi
  fi

  report="### EnMaaS kind smoke"
  if [[ -e "$work/summary" ]]; then
    if ! report="$(cat -- "$work/summary")"; then
      report="### EnMaaS kind smoke"
      evidence+=("- Smoke receipt could not be read.")
      status=1
    fi
  fi
  if timeout --kill-after=2s 15s rm -rf -- "$work" && [[ ! -e "$work" ]]; then
    evidence+=("- Private files removed.")
  else
    evidence+=("- Private-file removal could not be verified.")
    status=1
  fi
  printf '%s\n' "$report" "${evidence[@]}"
  if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]] &&
     printf '%s\n' "$report" "${evidence[@]}" >> "$GITHUB_STEP_SUMMARY"; then
    echo "Local GitHub Actions job summary written."
  else
    echo "Could not write the local GitHub Actions job summary." >&2
    status=1
  fi
  return "$status"
}

download() {
  local url="$1" digest="$2" target="$3"
  curl -q --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --connect-timeout 10 --max-time 55 --output "$target" "$url"
  printf '%s  %s\n' "$digest" "$target" | sha256sum --check --status
}

if [[ "$mode" == cleanup ]]; then
  cleanup
  exit
fi
[[ -d "$work" && "$(uname -s):$(uname -m)" == Linux:x86_64 ]]
if [[ "$mode" == install ]]; then
  mkdir -- "$work/bin"
  download https://github.com/kubernetes-sigs/kind/releases/download/v0.27.0/kind-linux-amd64 \
    a6875aaea358acf0ac07786b1a6755d08fd640f4c79b7a2e46681cc13f49a04b "$work/bin/kind"
  download https://dl.k8s.io/release/v1.32.2/bin/linux/amd64/kubectl \
    4f6a959dcc5b702135f8354cc7109b542a2933c46b808b248a214c1f69f817ea "$work/bin/kubectl"
  download https://get.helm.sh/helm-v3.18.5-linux-amd64.tar.gz \
    9879bf9c471cdecbbee5ee17cf1de1849b0ffd12871ea01f17ede6861d7134f5 "$work/helm.tgz"
  tar -xzf "$work/helm.tgz" -C "$work/bin" --strip-components=1 linux-amd64/helm
  chmod 700 "$work/bin/kind" "$work/bin/kubectl" "$work/bin/helm"
  exit
fi
[[ "$mode" == smoke ]]
binary="$1"
version="$2"
digest="$3"
[[ "$binary" = /* && -f "$binary" && -x "$binary" && "$digest" =~ ^[a-f0-9]{64}$ ]]
[[ -x "$work/bin/kind" && -x "$work/bin/kubectl" && -x "$work/bin/helm" ]]
stage="candidate checksum verification"
trap finish_smoke EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

verify_candidate() {
  printf '%s  %s\n' "$digest" "$binary" | sha256sum --check --status
}

helm_revision=a7a0855b79cdbad49b7a9fb3c6e3b38989f506f6
chart_version=0.2.0
node_image=kindest/node:v1.32.2@sha256:f226345927d7e348497136874b6d207e0b32cc52154ad8323129352923a3142f
pins="$script_dir/enmaas-kind-images.json"
record "### EnMaaS kind smoke"
verify_candidate
run_bounded 15s env -i PATH="$PATH" "$binary" --version > "$work/cli.out" 2> "$work/cli.log"
[[ "$(< "$work/cli.out")" == "enmaas version $version" ]]
source_revision="$(git rev-parse HEAD)"
record "- CLI source $source_revision, version $version, verified SHA-256 $digest."

stage="Helm source verification"
[[ "$(helm version --template '{{.Version}}')" == v3.18.5 ]]
git init -q "$work/helm"
GIT_TERMINAL_PROMPT=0 run_bounded 90s git -C "$work/helm" -c credential.helper= fetch --quiet \
  --no-tags --depth=1 https://github.com/redhat-et/enmaas-helm.git "$helm_revision"
git -C "$work/helm" checkout --quiet --detach FETCH_HEAD
[[ "$(git -C "$work/helm" rev-parse HEAD)" == "$helm_revision" ]]
chart="$work/helm/charts/enmaas"
[[ "$(helm show chart "$chart" | awk '$1 == "version:" { print $2 }')" == "$chart_version" ]]
record "- Helm source $helm_revision, chart $chart_version."

stage="kind startup"
touch "$work/cluster-attempted"
run_bounded 5m kind create cluster --name "$cluster" --image "$node_image" --wait 180s > "$work/kind.log" 2>&1
server="$("${kube[@]}" config view --minify -o jsonpath='{.clusters[0].cluster.server}')"
[[ "$server" =~ ^https://127\.0\.0\.1:[0-9]+$ ]]
run_bounded 20s "${kube[@]}" --request-timeout=15s get nodes -o json > "$work/nodes"
pod_cidr="$(jq -er '
  .items | select(length == 1) | .[0]
  | select(.status.nodeInfo.architecture == "amd64")
  | select(any(.status.conditions[]; .type == "Ready" and .status == "True"))
  | .spec.podCIDRs | select(length == 1) | .[0]
' "$work/nodes")"
[[ "$pod_cidr" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]]
run_bounded 15s kind get nodes --name "$cluster" > "$work/node"
node="$(< "$work/node")"
[[ "$node" == "$cluster-control-plane" ]]

stage="provider egress positive control"
# The pinned kindnetd supports NetworkPolicy but can fail open. Check a second
# control in the node's IPv4 forwarding path before loading any provider Secret.
# The only destination is a private bridge sibling with a synthetic HTTP response
# on TCP 443. This probes packet filtering, independent of TLS or inference.
probe_image="docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"
run_bounded 60s docker run --detach --name "$destination" --network "$cluster" --platform linux/amd64 \
  --cap-drop=ALL --cap-add=NET_BIND_SERVICE --security-opt=no-new-privileges \
  "$probe_image" sh -ec 'mkdir /www; echo enmaas-egress-control > /www/index.html; exec httpd -f -p 443 -h /www' \
  > "$work/egress-container" 2> "$work/egress.log"
run_bounded 10s docker inspect --format "{{(index .NetworkSettings.Networks \"$cluster\").IPAddress}}" \
  "$destination" > "$work/egress-ip"
peer="$(< "$work/egress-ip")"
[[ "$peer" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ && "$peer" != 192.0.2.* ]]
probe_url="http://$peer:443/"
client_image="$(jq -er '.test.requested' "$pins")"
run_bounded 20s "${kube[@]}" --request-timeout=15s create namespace enmaas > "$work/deploy.log" 2>&1
run_bounded 20s "${kube[@]}" --request-timeout=15s run enmaas-egress-probe \
  --image="$client_image" --restart=Never --overrides='{"spec":{"automountServiceAccountToken":false}}' \
  --command -- sleep 600 >> "$work/egress.log" 2>&1
run_bounded 95s "${kube[@]}" wait --for=condition=Ready pod/enmaas-egress-probe --timeout=90s >> "$work/egress.log" 2>&1
run_bounded 20s "${kube[@]}" --request-timeout=15s get pod enmaas-egress-probe \
  -o jsonpath='{.status.podIP}' > "$work/probe-ip"
probe_ip="$(< "$work/probe-ip")"
[[ "$probe_ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]
probe=("${kube[@]}" exec enmaas-egress-probe -- curl -q --noproxy '*' -fsS --connect-timeout 3 --max-time 4 "$probe_url")
run_bounded 10s "${probe[@]}" > "$work/egress-response" 2>> "$work/egress.log"
[[ "$(< "$work/egress-response")" == enmaas-egress-control ]]

stage="provider egress denial"
reject_chain=ENMAAS_SMOKE_EGRESS
reject=(-j REJECT --reject-with tcp-reset)
# Both rejections are reached through the same provider egress guard. Count
# the probe's exact tuple separately so other blocked connections cannot prove it.
run_bounded 15s docker exec "$node" iptables -w 5 -N "$reject_chain"
run_bounded 15s docker exec "$node" iptables -w 5 -A "$reject_chain" \
  -s "$probe_ip" -d "$peer" -p tcp --dport 443 -m comment --comment "$cluster" "${reject[@]}"
run_bounded 15s docker exec "$node" iptables -w 5 -A "$reject_chain" -p tcp "${reject[@]}"
provider_egress=(-s "$pod_cidr" '!' -d 192.0.2.0/24 -p tcp --dport 443 -j "$reject_chain")
run_bounded 15s docker exec "$node" iptables -w 5 -I FORWARD 1 "${provider_egress[@]}"
run_bounded 15s docker exec "$node" iptables -w 5 -C FORWARD "${provider_egress[@]}"
run_bounded 15s docker exec "$node" iptables -w 5 -nvxL "$reject_chain" > "$work/egress-before"
# curl 7 is a refused connection. A kubectl/API error or a killed probe
# cannot stand in for an observed denial.
if run_bounded 10s "${probe[@]}" > "$work/egress-response" 2>> "$work/egress.log"; then
  echo "Provider egress reached the private control after filtering." >&2
  exit 1
else
  [[ "$?" == 7 ]] || exit 1
fi
run_bounded 15s docker exec "$node" iptables -w 5 -nvxL "$reject_chain" > "$work/egress-after"
awk -v rule="/* $cluster */" '
  index($0, rule) && $3 == "REJECT" && $1 ~ /^[0-9]+$/ {
    if (FNR == NR) { before = $1; before_matches++ }
    else { after = $1; after_matches++ }
  }
  END { exit !(before_matches == 1 && after_matches == 1 && after > before) }
' "$work/egress-before" "$work/egress-after"
run_bounded 10s docker exec "$node" curl -q --noproxy '*' -fsS --connect-timeout 3 --max-time 4 "$probe_url" \
  > "$work/egress-response" 2>> "$work/egress.log"
[[ "$(< "$work/egress-response")" == enmaas-egress-control ]]
run_bounded 20s "${kube[@]}" --request-timeout=15s delete pod enmaas-egress-probe --wait=false >> "$work/egress.log" 2>&1
run_bounded 20s docker rm -f "$destination" > /dev/null
record "- Pod TCP/443 reached the private control before filtering, then the node rule rejected it. The control remained reachable from the node."

stage="backend deployment"
run_bounded 20s "${kube[@]}" --request-timeout=15s create secret generic enmaas-smoke-provider \
  --from-literal=OPENAI_API_KEY=unused-kind-smoke-fixture >> "$work/deploy.log" 2>&1
run_bounded 7m "${chartctl[@]}" install enmaas "$chart" --values "$script_dir/enmaas-kind-values.yaml" \
  --wait --timeout 6m >> "$work/deploy.log" 2>&1
for workload in deployment/enmaas-maas-api deployment/enmaas-metering deployment/enmaas-praxis statefulset/enmaas-postgresql; do
  run_bounded 35s "${kube[@]}" rollout status "$workload" --timeout=30s >> "$work/deploy.log" 2>&1
done
run_bounded 20s "${kube[@]}" --request-timeout=15s get pvc data-enmaas-postgresql-0 -o json > "$work/pvc"
jq -e '
  .status.phase == "Bound" and .status.capacity.storage == "2Gi" and
  (.status.accessModes | index("ReadWriteOnce") != null)
' "$work/pvc" > /dev/null
record "- Four backend rollouts passed. PostgreSQL has a bound 2 GiB RWO volume."

stage="Helm connection test"
run_bounded 150s "${chartctl[@]}" test enmaas --timeout 2m > "$work/helm-test.log" 2>&1
record "- Helm connection test passed."

stage="runtime image verification"
run_bounded 20s "${kube[@]}" --request-timeout=15s get pods -l app.kubernetes.io/instance=enmaas -o json > "$work/pods"
jq -er --slurpfile pins "$pins" '
  def digest: capture("(^|[@/])(?<digest>sha256:[a-f0-9]{64})$").digest // "";
  $pins[0] as $expected
  | if ([.items[].metadata.labels["app.kubernetes.io/component"]] | sort) != ($expected | keys)
    then error("Unexpected smoke pod inventory") else .items[] end
  | .metadata.labels["app.kubernetes.io/component"] as $component
  | $expected[$component] as $pin | .status.containerStatuses[0] as $status
  | ($status.imageID // "" | digest) as $id
  | if [.spec.containers[].image] != [$pin.requested] or (.status.containerStatuses | length) != 1 or
       (if $component == "test"
        then .status.phase != "Succeeded" or $status.state.terminated.exitCode != 0
        else .status.phase != "Running" or $status.ready != true end)
    then error("Unexpected requested image or pod state for " + $component)
    elif $id == $pin.amd64_manifest_digest or $id == $pin.config_digest
    then [$component, $id, "-", "-"]
    elif $id == ($pin.requested | split("@")[1]) and
         ($status.containerID // "" | test("^containerd://[a-f0-9]{64}$"))
    then [$component, $id, ($status.containerID | ltrimstr("containerd://")), $pin.config_digest]
    else error("Runtime image did not match the pinned smoke profile for " + $component) end
  | @tsv
' "$work/pods" > "$work/images"
while IFS=$'\t' read -r component image container config; do
  if [[ "$container" != "-" ]]; then
    # CRI can report the index as imageRef. In the verbose create config,
    # kubelet's resolved image ID is stored separately from the requested ref.
    # shellcheck disable=SC2016 # Expand the positional arguments in the bounded Bash.
    run_bounded 15s bash -euo pipefail -c '
      docker exec "$1" crictl inspect "$2" | jq -e --arg id "$2" --arg config "$3" \
        ".status.id == \$id and .info.config.image.image == \$config" > /dev/null
    ' bash "$node" "$container" "$config" 2> "$work/runtime.log"
    image="$config"
  fi
  record "- Runtime $component AMD64 image $image."
done < "$work/images"

stage="loopback port-forward"
"${kube[@]}" port-forward --address 127.0.0.1 service/enmaas-metering :8080 \
  --pod-running-timeout=20s > "$work/forward.log" 2>&1 &
forward_pid=$!
printf '%s\n' "$forward_pid" > "$work/forward.pid"
port=
for (( attempt = 0; attempt < 40; attempt++ )); do
  kill -0 "$forward_pid" 2>/dev/null
  port="$(awk '/^Forwarding from 127\.0\.0\.1:[0-9]+ -> 8080$/ {split($3, address, ":"); print address[2]; exit}' "$work/forward.log")"
  [[ -z "$port" ]] || break
  sleep 0.5
done
[[ "$port" =~ ^[0-9]+$ ]]

for command in health ready; do
  stage="CLI $command"
  verify_candidate
  run_bounded 15s env -i PATH="$PATH" "$binary" --server "http://127.0.0.1:$port" --timeout 10s "$command" \
    > "$work/cli.out" 2> "$work/cli.log"
  [[ "$(< "$work/cli.out")" == "Status: ok" ]]
  record "- CLI $command passed."
done

stage="post-smoke checksum verification"
verify_candidate
record "- CLI still matches the verified candidate manifest after smoke."

#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
patch_dir="$script_dir/primev-native"
shutter_ref=f16acd2fbf8c041ee5ea279ceb54ac6b0b4003a9
sequencer_ref=54f88b6e39824f54c88578734fec3d6076736562
primev_ref=79f1e932be5a3bfe7cd6c984be738c2d027e8bad
shutter_contracts_ref=3b743179373a08390cd7da22256156b2da4af7a0

usage() {
    printf '%s\n' "Usage: $0 build WORK_DIR" \
        "       $0 setup WORK_DIR DEVNET_DIR FOUNDRY_BIN_DIR" \
        "       $0 initdb WORK_DIR CONFIG_DIR" \
        "       $0 up WORK_DIR CONFIG_DIR" >&2
    exit 2
}

checkout() {
    local path=$1 url=$2 revision=$3
    if [[ ! -d "$path/.git" ]]; then
        git init -q "$path"
        git -C "$path" remote add origin "$url"
    fi
    if ! git -C "$path" cat-file -e "$revision^{commit}" 2>/dev/null; then
        git -C "$path" fetch --depth=1 "$url" "$revision"
    fi
    if [[ $(git -C "$path" rev-parse -q --verify HEAD 2>/dev/null || true) != "$revision" ]]; then
        git -C "$path" checkout --detach "$revision"
    fi
}

apply_local_patch() {
    local path=$1 patch=$2
    if git -C "$path" apply --reverse --check "$patch" 2>/dev/null; then
        return
    fi
    git -C "$path" apply --check "$patch"
    git -C "$path" apply "$patch"
}

build() {
    mkdir -p "$work/bin"
    checkout "$work/shutter" https://github.com/shutter-network/rolling-shutter.git "$shutter_ref"
    checkout "$work/sequencer" https://github.com/shutter-network/primev-sequencer.git "$sequencer_ref"
    checkout "$work/mev-commit" https://github.com/primev/mev-commit.git "$primev_ref"
    apply_local_patch "$work/shutter" "$patch_dir/rolling-shutter.patch"
    apply_local_patch "$work/sequencer" "$patch_dir/sequencer.patch"
    apply_local_patch "$work/mev-commit" "$patch_dir/provider-emulator.patch"

    export GOWORK=off
    local go_bin=${PRIMEV_GO:-$script_dir/go.sh}
    (
        cd "$work/shutter/rolling-shutter"
        "$go_bin" build -o "$work/bin/rolling-shutter" .
    )
    (
        cd "$work/mev-commit/p2p"
        "$go_bin" build -o "$work/bin/mev-commit" ./cmd
        "$go_bin" build -o "$work/bin/provider-emulator" ./examples/provideremulator
        "$go_bin" build -o "$work/bin/devnet-keys" "$patch_dir/devnet-keys.go"
    )
    (
        cd "$work/sequencer/sequencer"
        "$go_bin" mod edit \
            -replace="github.com/shutter-network/rolling-shutter/rolling-shutter=$work/shutter/rolling-shutter" \
            -replace="github.com/primev/mev-commit/p2p=$work/mev-commit/p2p" \
            -replace="github.com/primev/mev-commit/contracts-abi=$work/mev-commit/contracts-abi" \
            -replace="github.com/primev/mev-commit/x=$work/mev-commit/x"
        "$go_bin" build -mod=mod -o "$work/bin/primev-sequencer" .
    )
}

setup() {
    checkout "$work/shutter-contracts" https://github.com/shutter-network/contracts.git "$shutter_contracts_ref"
    git -C "$work/shutter-contracts" submodule update --init --depth=1 --jobs=4
    git -C "$work/mev-commit" submodule update --init --depth=1 --jobs=4 -- \
        contracts/lib/forge-std contracts/lib/openzeppelin-contracts contracts/lib/openzeppelin-contracts-upgradeable
    git -C "$work/mev-commit/contracts/lib/openzeppelin-contracts-upgradeable" \
        submodule update --init --depth=1 -- lib/openzeppelin-contracts
    require_binary devnet-keys
    python3 "$patch_dir/devnet.py" --native "$work" --work "$1" --foundry "$2" \
        --shutter-contracts "$work/shutter-contracts"
}

require_file() {
    if [[ ! -f "$1" ]]; then
        printf 'Missing file: %s\n' "$1" >&2
        exit 1
    fi
}

require_binary() {
    if [[ ! -x "$work/bin/$1" ]]; then
        printf 'Run build first. Missing executable: %s\n' "$work/bin/$1" >&2
        exit 1
    fi
}

initdb() {
    require_binary rolling-shutter
    local n
    for n in 1 2 3; do
        require_file "$config/keyper-$n.toml"
        "$work/bin/rolling-shutter" primevkeyper initdb --config "$config/keyper-$n.toml"
    done
}

start() {
    local name=$1
    shift
    "$@" > "$logs/$name.log" 2>&1 &
    pids+=("$!")
    names+=("$name")
}

stop() {
    if [[ -n ${pids[*]:-} ]]; then
        kill "${pids[@]}" 2>/dev/null || true
        wait "${pids[@]}" 2>/dev/null || true
    fi
}

wait_for_grpc() {
    local address=$1 pid=$2
    local host=${address%:*} port=${address##*:} attempt
    for ((attempt=0; attempt<30; attempt++)); do
        if ! kill -0 "$pid" 2>/dev/null; then
            return 1
        fi
        if (exec 3<>"/dev/tcp/$host/$port") 2>/dev/null; then
            return 0
        fi
        sleep 1
    done
    return 1
}

wait_for_shuttermint() {
    local url=$1 pid=$2 attempt
    for ((attempt=0; attempt<30; attempt++)); do
        if ! kill -0 "$pid" 2>/dev/null; then
            return 1
        fi
        if curl --fail --silent --max-time 1 "${url%/}/status" >/dev/null; then
            return 0
        fi
        sleep 1
    done
    return 1
}

up() {
    local service n i provider_pid shuttermint_pid shuttermint_url
    for service in rolling-shutter mev-commit provider-emulator primev-sequencer; do
        require_binary "$service"
    done
    for service in local.env shuttermint.toml shutter-p2p.toml bidder.yaml bootnode.yaml; do
        require_file "$config/$service"
    done
    for n in 1 2 3; do
        require_file "$config/provider-$n.yaml"
        require_file "$config/keyper-$n.toml"
    done
    set -a
    # Shell assignments owned by the local operator.
    source "$config/local.env"
    set +a
    : "${GRPC_ADDR:?set the local bidder gRPC endpoint}"
    : "${PRIMEV_PROVIDER_GRPC:?set three provider gRPC endpoints}"
    : "${PRIMEV_PROVIDER_ADDRESSES:?set three provider signing addresses}"
    : "${PRIMEV_SEQUENCER_PEER_ID:?set the libp2p identity of the local sequencer}"
    : "${BIDDER_NODE_ADDRESS:?set the local bidder signing address}"
    : "${UPSTREAM_RPC_URL:?set the local execution RPC}"
    : "${KEYPER_SET_MANAGER_ADDRESS:?set the local Shutter keyper-set contract}"
    : "${KEY_BROADCAST_ADDRESS:?set the local Shutter key broadcast contract}"
    : "${INSTANCE_ID:?set the same instance ID on the sequencer and Keypers}"
    : "${P2P_KEY:?set the sequencer libp2p private key}"
    : "${P2P_BOOTSTRAP_ADDRESSES:?set the local Shutter libp2p bootstrap multiaddr}"
    export PRIMEV_BIDDER_ADDRESS=$BIDDER_NODE_ADDRESS
    export P2P_ENVIRONMENT=2
    export P2P_DISCOVERY_NAMESPACE=${P2P_DISCOVERY_NAMESPACE:-primev-local}
    export PRIMEV_BIND_HOST=127.0.0.1

    local endpoints
    IFS=, read -r -a endpoints <<< "$PRIMEV_PROVIDER_GRPC"
    if [[ ${#endpoints[@]} -ne 3 ]] || [[ ${endpoints[0]} == "${endpoints[1]}" || ${endpoints[0]} == "${endpoints[2]}" || ${endpoints[1]} == "${endpoints[2]}" ]]; then
        printf 'Configure three distinct provider gRPC endpoints.\n' >&2
        exit 1
    fi
    cd "$config"
    logs="$work/logs"
    mkdir -p "$logs"
    pids=()
    names=()
    trap stop EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    start shutter-p2p "$work/bin/rolling-shutter" p2pnode --config "$config/shutter-p2p.toml"
    start shuttermint "$work/bin/rolling-shutter" chain --config "$config/shuttermint.toml"
    shuttermint_pid=$!
    shuttermint_url=$(awk -F '["\047]' '/^[[:space:]]*ShuttermintURL[[:space:]]*=/ { print $2; exit }' \
        "$config/keyper-1.toml")
    if [[ -n $shuttermint_url ]] && ! wait_for_shuttermint "$shuttermint_url" "$shuttermint_pid"; then
        printf 'Shuttermint RPC never became ready. See %s.\n' "$logs/shuttermint.log" >&2
        exit 1
    fi
    start bootnode "$work/bin/mev-commit" --config "$config/bootnode.yaml" --peer-type bootnode
    start bidder "$work/bin/mev-commit" --config "$config/bidder.yaml" --peer-type bidder \
        --provider-whitelist "$PRIMEV_PROVIDER_ADDRESSES"
    for n in 1 2 3; do
        start "provider-$n" "$work/bin/mev-commit" --config "$config/provider-$n.yaml" --peer-type provider
        provider_pid=$!
        if ! wait_for_grpc "${endpoints[n-1]}" "$provider_pid"; then
            printf 'Provider %s RPC never became ready. See %s.\n' "$n" "$logs/provider-$n.log" >&2
            exit 1
        fi
        start "provider-emulator-$n" "$work/bin/provider-emulator" -server-addr "${endpoints[n-1]}"
        start "keyper-$n" "$work/bin/rolling-shutter" primevkeyper --config "$config/keyper-$n.toml"
    done
    start sequencer "$work/bin/primev-sequencer"
    printf 'Native Shutter + Primev processes launched. Logs: %s\n' "$logs"
    while true; do
        for i in "${!pids[@]}"; do
            if ! kill -0 "${pids[i]}" 2>/dev/null; then
                printf '%s exited. See %s.\n' "${names[i]}" "$logs/${names[i]}.log" >&2
                exit 1
            fi
        done
        sleep 1
    done
}

[[ $# -ge 2 ]] || usage
action=$1
mkdir -p "$2"
work=$(cd -- "$2" && pwd)
case "$action" in
    build) [[ $# -eq 2 ]] || usage; build ;;
    setup) [[ $# -eq 4 ]] || usage; setup "$3" "$4" ;;
    initdb|up)
        [[ $# -eq 3 && -d "$3" ]] || usage
        config=$(cd -- "$3" && pwd)
        "$action"
        ;;
    *) usage ;;
esac

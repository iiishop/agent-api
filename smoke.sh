#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
dir=$(mktemp -d)
cleanup(){
 if [[ -n ${pid:-} ]]; then stop; fi
 rm -rf "$dir"
}
stop(){
 kill "$pid" || true
 wait "$pid" || true
 pid=
}
trap cleanup EXIT
go build -o "$dir/api" .
export AGENT_API_ADMIN=$(openssl rand -hex 32)
start(){
 "$dir/api" serve --db "$dir/test.db" --addr 127.0.0.1:0 --output json > "$dir/ready" 2>>"$dir/log" &
 pid=$!
 for ((i=0;i<100;i++)); do
   if [[ -s $dir/ready ]]; then break; fi
   sleep 0.05
 done
 addr=$(jq -er .addr "$dir/ready")
 [[ $addr == 127.0.0.1:* ]]
}
cli(){ "$dir/api" "$@" --addr "$addr" --output json 2>>"$dir/log"; }
for command in "" serve status models channel "channel add" "channel list" lease "lease issue" "lease revoke"; do
 "$dir/api" $command --help > "$dir/help"
 grep -q 'Usage' "$dir/help"
done
start
cli status | jq -e '.status=="ok"'
cli channel add --name local --models a,b | jq -e '.name=="local"'
export MOCK_TOKEN
MOCK_TOKEN=$(openssl rand -hex 24)
cli channel add --type anthropic --name remote --models other --base-url http://127.0.0.1:1/v1 --api-key-env MOCK_TOKEN > "$dir/added"
jq -e '.has_api_key and (has("api_key")|not)' "$dir/added"
if cli channel add --name remote --models other --base-url http://127.0.0.1:1 --api-key-env MOCK_TOKEN > "$dir/duplicate"; then exit 1; fi
export AGENT_API_KEY
AGENT_API_KEY=$(cli lease issue --issue demo --models b,c --limit 10 --ttl 1h | jq -er .key)
stop
: > "$dir/ready"
start
cli channel list > "$dir/list"
jq -e '.[0].models==["a","b"] and (.[0].has_api_key|not) and .[1].has_api_key and .[1].type=="anthropic"' "$dir/list"
cli models | jq -e '.data==[{"id":"b","object":"model"}]'
cli lease revoke | jq -e '.status=="revoked"'
if "$dir/api" models --addr "$addr" --output json > "$dir/stdout" 2> "$dir/denied"; then exit 1; fi
test ! -s "$dir/stdout"
! grep -Fq "$MOCK_TOKEN" "$dir"/{added,list,duplicate,log,ready,denied,stdout} || exit 1
jq -e '.error=="Unauthorized"' "$dir/denied"
! grep -Fq -e "$AGENT_API_KEY" -e "$AGENT_API_ADMIN" "$dir/log" || exit 1

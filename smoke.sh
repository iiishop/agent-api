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
if cli import --name loop --base-url "http://$addr/v1" --models a; then exit 1; fi
if cli import --name loop --base-url "http://localhost:${addr##*:}" --models a; then exit 1; fi
if cli import --name loop --base-url http://127.0.0.1:1 --api-key-env AGENT_API_KEY --models a; then exit 1; fi
cli channel disable --name remote | jq -e '.status=="ok"'
if cli create --name bad --purpose test --quota 1 --ttl 721h; then exit 1; fi
issued=$(cli create --name shared --purpose testing --quota 25)
jq -e --arg url "http://$addr/v1" '.api_url==$url and .expires_at-.issued_at==86400 and .models==["a","b"] and .quota==25' <<<"$issued"
AGENT_API_KEY=$(jq -er .key <<<"$issued")
stop
: > "$dir/ready"
start
cli list | jq -e 'length==1 and .[0].key==env.AGENT_API_KEY and .[0].purpose=="testing"'
cli delete --name shared | jq -e '.status=="revoked"'
if cli models; then exit 1; fi
cli list | jq -e 'length==0'
cli list --all | jq -e 'length==2 and all(.[]; .status=="revoked" and (has("key")|not))'
printf 'manual\nreview\n30\n720h\n' | cli create | jq -e '.name=="manual" and .purpose=="review" and .quota==30 and .expires_at-.issued_at==2592000'
cli delete --id "$(cli list | jq -er '.[0].id')" | jq -e '.status=="revoked"'
cli channel enable --name remote | jq -e '.status=="ok"'
cli quota --global 200 | jq -e '.global_limit==200'
! grep -Fq -e "$AGENT_API_KEY" -e "$AGENT_API_ADMIN" "$dir/log" || exit 1
for kind in openai anthropic ollama llama_server; do
 cli import --name "$kind" --type "$kind" --base-url http://127.0.0.1:1/v1 --api-key-env MOCK_TOKEN --quota 100 --models model | jq -e --arg kind "$kind" '.type==$kind and .quota==100 and .has_api_key and (has("api_key")|not)'
done

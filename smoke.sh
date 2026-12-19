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
start
cli status | jq -e '.status=="ok"'
cli channel add --name local --models a,b | jq -e '.name=="local"'
export AGENT_API_KEY
AGENT_API_KEY=$(cli lease issue --issue demo --models b,c --limit 10 --ttl 1h | jq -er .key)
stop
: > "$dir/ready"
start
cli channel list | jq -e '.[0].models==["a","b"]'
cli models | jq -e '.data==[{"id":"b","object":"model"}]'
cli lease revoke | jq -e '.status=="revoked"'
if cli models > "$dir/denied"; then exit 1; fi
jq -e '.error=="Unauthorized"' "$dir/denied"
! grep -Fq -e "$AGENT_API_KEY" -e "$AGENT_API_ADMIN" "$dir/log" || exit 1

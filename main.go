package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

var usage = errors.New("invalid command or flags, try agent-api --help")

var examples = map[string]string{
	"create":          "Usage: agent-api create [--name demo --purpose testing --quota 10000] [--ttl 24h] [--models a,b]",
	"list":            "Usage: agent-api list [--all]",
	"delete":          "Usage: agent-api delete [--name demo | --id ID] (defaults to AGENT_API_KEY)",
	"import":          "Usage: agent-api import --name local --type ollama --base-url http://127.0.0.1:11434 --models a,b [--quota 10000] [--api-key-env UPSTREAM_KEY]",
	"channel enable":  "Usage: agent-api channel enable --name local",
	"channel disable": "Usage: agent-api channel disable --name local",
	"channel probe":   "Usage: agent-api channel probe --name local",
	"quota":           "Usage: agent-api quota --global 100000",
	"serve":           "Requires AGENT_API_ADMIN. Start the loopback server.\nUsage: agent-api serve",
	"status":          "Check server health. No token required.\nUsage: agent-api status",
	"models":          "Requires AGENT_API_KEY. List allowed models.\nUsage: agent-api models",
	"channel add":     "Requires AGENT_API_ADMIN, --name and --models (comma separated). Add --base-url to enable forwarding.\nUsage: agent-api channel add --name local --models a,b --type ollama --base-url http://127.0.0.1:11434",
	"channel list":    "Requires AGENT_API_ADMIN. List channels and key presence.\nUsage: agent-api channel list",
	"lease issue":     "Requires AGENT_API_ADMIN, --issue, --models, --limit (>0) and --ttl (>=1s).\nUsage: agent-api lease issue --issue demo --models a,b --limit 10 --ttl 1h",
	"lease revoke":    "Requires AGENT_API_ADMIN and target AGENT_API_KEY.\nUsage: agent-api lease revoke",
}

const defaultAddr = "127.0.0.1:8080"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usage
	}
	command, args := args[0], args[1:]
	if command == "--help" || command == "-h" {
		fmt.Println("Usage: agent-api <command> [--addr IP:port] [--output json]\nUse <command> --help for flags.")
		for _, cmd := range []string{"serve", "status", "models", "create", "list", "delete", "import", "channel enable", "channel disable", "channel probe", "quota", "channel add", "channel list", "lease issue", "lease revoke"} {
			fmt.Println(examples[cmd])
		}
		return nil
	}
	if command == "channel" || command == "lease" {
		if len(args) == 0 {
			return usage
		}
		if args[0] == "--help" || args[0] == "-h" {
			if command == "channel" {
				for _, cmd := range []string{"channel add", "channel list", "import", "channel enable", "channel disable", "channel probe"} {
					fmt.Println(examples[cmd])
				}
			} else {
				fmt.Println(examples["lease issue"], "\n"+examples["lease revoke"])
			}
			return nil
		}
		command += " " + args[0]
		args = args[1:]
	}
	if command == "channel import" {
		command = "import"
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addr := flags.String("addr", defaultAddr, "loopback IP:port")
	output := flags.String("output", "json", "json")
	var name, models, issue, ttl, path, dist, kind, base, keyEnv string
	var disabled, all bool
	var purpose, id string
	var limit int64
	switch command {
	case "serve":
		flags.StringVar(&path, "db", "agent-api.db", "SQLite path")
		flags.StringVar(&dist, "web", "web/dist", "static files")
	case "create":
		flags.StringVar(&name, "name", "", "key name")
		flags.StringVar(&purpose, "purpose", "", "intended use")
		flags.StringVar(&models, "models", "", "comma-separated IDs (defaults to enabled models)")
		flags.StringVar(&ttl, "ttl", "", "duration 1s to 720h (default 24h)")
		flags.Int64Var(&limit, "quota", 0, "token budget")
	case "list":
		flags.BoolVar(&all, "all", false, "include historical keys")
	case "delete":
		flags.StringVar(&name, "name", "", "unique name")
		flags.StringVar(&id, "id", "", "key ID")
	case "quota":
		flags.Int64Var(&limit, "global", -1, "global token budget")
	case "channel enable", "channel disable", "channel probe":
		flags.StringVar(&name, "name", "", "channel name")
	case "channel add", "import":
		flags.Int64Var(&limit, "quota", -1, "channel token budget")
		flags.StringVar(&kind, "type", "openai", "openai, anthropic, ollama or llama_server")
		flags.StringVar(&base, "base-url", "", "upstream URL with optional /v1 (omit for listing only)")
		flags.StringVar(&keyEnv, "api-key-env", "", "name of environment variable holding the upstream key")
		flags.StringVar(&name, "name", "", "channel name")
		flags.BoolVar(&disabled, "disabled", false, "disable channel")
		flags.StringVar(&models, "models", "", "model IDs")
	case "lease issue":
		flags.StringVar(&issue, "issue", "", "ticket")
		flags.StringVar(&ttl, "ttl", "", "duration")
		flags.Int64Var(&limit, "limit", 0, "quota")
		flags.StringVar(&models, "models", "", "model IDs")
	case "status", "models", "channel list", "lease revoke":
	default:
		return usage
	}
	parseErr := flags.Parse(args)
	if parseErr == flag.ErrHelp {
		fmt.Println(examples[command])
		flags.SetOutput(os.Stdout)
		flags.PrintDefaults()
		return nil
	}
	if parseErr != nil || flags.NArg() != 0 || *output != "json" {
		return usage
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("use a loopback IP and port")
	}
	admin := os.Getenv("AGENT_API_ADMIN")
	key := os.Getenv("AGENT_API_KEY")
	switch command {
	case "serve":
		if !valid(admin) || strings.HasPrefix(admin, "lease_") {
			return errors.New("set AGENT_API_ADMIN to a dedicated admin token")
		}
		return serve(*addr, path, dist, admin)
	case "status":
		return request(*addr, "/healthz", "", nil)
	case "models":
		return request(*addr, "/v1/models", key, nil)
	case "channel list":
		return request(*addr, "/admin/channels", admin, nil)
	case "create":
		in := lease{Name: name, Purpose: purpose, Quota: limit, TTL: ttl}
		if models != "" {
			in.Models = strings.Split(models, ",")
		}
		if name == "" && purpose == "" && limit == 0 && ttl == "" {
			if err := promptLease(&in); err != nil {
				return err
			}
		}
		return request(*addr, "/admin/leases", admin, in)
	case "list":
		return request(*addr, "/admin/leases?all="+strconv.FormatBool(all), admin, nil)
	case "delete":
		target := selector{Name: name, ID: id}
		if name == "" && id == "" {
			target.Key = key
		}
		return request(*addr, "/admin/leases/revoke", admin, target)
	case "channel enable", "channel disable", "channel probe":
		return request(*addr, "/admin/channels/"+strings.TrimPrefix(command, "channel "), admin, map[string]string{"name": name})
	case "quota":
		return request(*addr, "/admin/settings", admin, map[string]int64{"global_limit": limit})
	case "channel add", "import":
		if command == "import" && base == "" {
			return usage
		}
		var quota *int64
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "quota" {
				quota = &limit
			}
		})
		if kind == "llama-server" {
			kind = "llama_server"
		}
		var upstreamKey string
		if keyEnv != "" {
			upstreamKey = os.Getenv(keyEnv)
			if upstreamKey == "" || upstreamKey == admin || upstreamKey == key {
				return errors.New("set a dedicated upstream key variable")
			}
		}
		return request(*addr, "/admin/channels", admin, channelInput{
			channel: channel{Quota: quota, Kind: kind, BaseURL: base, Name: name, Models: strings.Split(models, ","), Disabled: disabled},
			APIKey:  upstreamKey,
		})
	case "lease issue":
		return request(*addr, "/admin/leases", admin, lease{Issue: issue, Models: strings.Split(models, ","), Limit: limit, TTL: ttl})
	case "lease revoke":
		return request(*addr, "/admin/leases/revoke", admin, map[string]string{"key": key})
	}
	return usage
}

func promptLease(in *lease) error {
	scan := bufio.NewScanner(os.Stdin)
	var quota string
	for _, field := range []struct {
		label string
		dest  *string
	}{{"Name", &in.Name}, {"Purpose", &in.Purpose}, {"Token quota", &quota}, {"TTL [24h]", &in.TTL}} {
		fmt.Fprint(os.Stderr, field.label, "> ")
		if !scan.Scan() {
			return usage
		}
		*field.dest = strings.TrimSpace(scan.Text())
	}
	n, err := strconv.ParseInt(quota, 10, 64)
	if err != nil {
		return usage
	}
	in.Quota = n
	return nil
}

func serve(addr, path, dist, admin string) error {
	db, err := openStore(path)
	if err != nil {
		return errors.New("cannot open or migrate SQLite database")
	}
	defer db.Close()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("cannot bind listener")
	}
	server := http.Server{Handler: routes(db, admin, dist, time.Now), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute}
	json.NewEncoder(os.Stdout).Encode(map[string]string{"addr": listener.Addr().String()})
	return server.Serve(listener)
}

func request(addr, path, token string, input any) error {
	method := "GET"
	var body bytes.Buffer
	if input != nil {
		method = "POST"
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, "http://"+addr+path, &body)
	if err != nil {
		return usage
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("local API unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := json.Marshal(map[string]any{"error": http.StatusText(resp.StatusCode), "status": resp.StatusCode})
		return errors.New(string(msg))
	}
	var result json.RawMessage
	if json.NewDecoder(resp.Body).Decode(&result) != nil {
		return errors.New("invalid API response")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

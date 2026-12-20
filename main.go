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

const defaultAddr = "127.0.0.1:8080"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type options struct {
	addr, output, admin, key                                 string
	name, models, issue, ttl, path, dist, kind, base, keyEnv string
	purpose, id                                              string
	disabled, all, quotaSet                                  bool
	limit                                                    int64
}

type command struct {
	name    string
	aliases []string
	usage   string
	flags   func(*flag.FlagSet, *options)
	run     func(*options) error
}

var commands = []command{
	{
		name: "serve", usage: "Requires AGENT_API_ADMIN. Start the loopback server.\nUsage: agent-api %s",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.StringVar(&o.path, "db", "agent-api.db", "SQLite path")
			flags.StringVar(&o.dist, "web", "web/dist", "static files")
		},
		run: func(o *options) error {
			if !valid(o.admin) || strings.HasPrefix(o.admin, "lease_") {
				return errors.New("set AGENT_API_ADMIN to a dedicated admin token")
			}
			return serve(o.addr, o.path, o.dist, o.admin)
		},
	},
	{
		name: "status", usage: "Check server health. No token required.\nUsage: agent-api %s",
		run: func(o *options) error {
			return request(o.addr, "/healthz", "", nil)
		},
	},
	{
		name: "models", usage: "Requires AGENT_API_KEY. List allowed models.\nUsage: agent-api %s",
		run: func(o *options) error {
			return request(o.addr, "/v1/models", o.key, nil)
		},
	},
	{
		name: "channel list", usage: "Requires AGENT_API_ADMIN. List channels and key presence.\nUsage: agent-api %s",
		run: func(o *options) error {
			return request(o.addr, "/admin/channels", o.admin, nil)
		},
	},
	{
		name: "create", usage: "Usage: agent-api %s [--name demo --purpose testing --quota 10000] [--ttl 24h] [--models a,b]",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.StringVar(&o.name, "name", "", "key name")
			flags.StringVar(&o.purpose, "purpose", "", "intended use")
			flags.StringVar(&o.models, "models", "", "comma-separated IDs (defaults to enabled models)")
			flags.StringVar(&o.ttl, "ttl", "", "duration 1s to 720h (default 24h)")
			flags.Int64Var(&o.limit, "quota", 0, "token budget")
		},
		run: func(o *options) error {
			in := lease{Name: o.name, Purpose: o.purpose, Quota: o.limit, TTL: o.ttl}
			if o.models != "" {
				in.Models = strings.Split(o.models, ",")
			}
			if o.name == "" && o.purpose == "" && o.limit == 0 && o.ttl == "" {
				if err := promptLease(&in); err != nil {
					return err
				}
			}
			return request(o.addr, "/admin/leases", o.admin, in)
		},
	},
	{
		name: "list", usage: "Usage: agent-api %s [--all]",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.BoolVar(&o.all, "all", false, "include historical keys")
		},
		run: func(o *options) error {
			return request(o.addr, "/admin/leases?all="+strconv.FormatBool(o.all), o.admin, nil)
		},
	},
	{
		name: "delete", usage: "Usage: agent-api %s [--name demo | --id ID] (defaults to AGENT_API_KEY)",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.StringVar(&o.name, "name", "", "unique name")
			flags.StringVar(&o.id, "id", "", "key ID")
		},
		run: func(o *options) error {
			target := selector{Name: o.name, ID: o.id}
			if o.name == "" && o.id == "" {
				target.Key = o.key
			}
			return request(o.addr, "/admin/leases/revoke", o.admin, target)
		},
	},
	channelCommand("enable"),
	channelCommand("disable"),
	channelCommand("probe"),
	{
		name: "quota", usage: "Usage: agent-api %s --global 100000",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.Int64Var(&o.limit, "global", -1, "global token budget")
		},
		run: func(o *options) error {
			return request(o.addr, "/admin/settings", o.admin, map[string]int64{"global_limit": o.limit})
		},
	},
	{
		name: "channel add", usage: "Requires AGENT_API_ADMIN, --name and --models (comma separated). Add --base-url to enable forwarding.\nUsage: agent-api %s --name local --models a,b --type ollama --base-url http://127.0.0.1:11434",
		flags: channelFlags, run: submitChannel(false),
	},
	{
		name: "import", aliases: []string{"channel import"}, usage: "Usage: agent-api %s --name local --type ollama --base-url http://127.0.0.1:11434 --models a,b [--quota 10000] [--api-key-env UPSTREAM_KEY]",
		flags: channelFlags, run: submitChannel(true),
	},
	{
		name: "lease issue", usage: "Requires AGENT_API_ADMIN, --issue, --models, --limit (>0) and --ttl (>=1s).\nUsage: agent-api %s --issue demo --models a,b --limit 10 --ttl 1h",
		flags: func(flags *flag.FlagSet, o *options) {
			flags.StringVar(&o.issue, "issue", "", "ticket")
			flags.StringVar(&o.ttl, "ttl", "", "duration")
			flags.Int64Var(&o.limit, "limit", 0, "quota")
			flags.StringVar(&o.models, "models", "", "model IDs")
		},
		run: func(o *options) error {
			return request(o.addr, "/admin/leases", o.admin, lease{Issue: o.issue, Models: strings.Split(o.models, ","), Limit: o.limit, TTL: o.ttl})
		},
	},
	{
		name: "lease revoke", usage: "Requires AGENT_API_ADMIN and target AGENT_API_KEY.\nUsage: agent-api %s",
		run: func(o *options) error {
			return request(o.addr, "/admin/leases/revoke", o.admin, map[string]string{"key": o.key})
		},
	},
}

func channelNameFlags(flags *flag.FlagSet, o *options) {
	flags.StringVar(&o.name, "name", "", "channel name")
}

func channelFlags(flags *flag.FlagSet, o *options) {
	flags.Int64Var(&o.limit, "quota", -1, "channel token budget")
	flags.StringVar(&o.kind, "type", "openai", "openai, anthropic, ollama or llama_server")
	flags.StringVar(&o.base, "base-url", "", "upstream URL with optional /v1 (omit for listing only)")
	flags.StringVar(&o.keyEnv, "api-key-env", "", "name of environment variable holding the upstream key")
	channelNameFlags(flags, o)
	flags.BoolVar(&o.disabled, "disabled", false, "disable channel")
	flags.StringVar(&o.models, "models", "", "model IDs")
}

func channelCommand(action string) command {
	return command{
		name: "channel " + action, usage: "Usage: agent-api %s --name local", flags: channelNameFlags,
		run: func(o *options) error {
			return request(o.addr, "/admin/channels/"+action, o.admin, map[string]string{"name": o.name})
		},
	}
}

func submitChannel(requireBase bool) func(*options) error {
	return func(o *options) error {
		if requireBase && o.base == "" {
			return usage
		}
		var quota *int64
		if o.quotaSet {
			quota = &o.limit
		}
		if o.kind == "llama-server" {
			o.kind = "llama_server"
		}
		var upstreamKey string
		if o.keyEnv != "" {
			upstreamKey = os.Getenv(o.keyEnv)
			if upstreamKey == "" || upstreamKey == o.admin || upstreamKey == o.key {
				return errors.New("set a dedicated upstream key variable")
			}
		}
		return request(o.addr, "/admin/channels", o.admin, channelInput{
			channel: channel{Quota: quota, Kind: o.kind, BaseURL: o.base, Name: o.name, Models: strings.Split(o.models, ","), Disabled: o.disabled},
			APIKey:  upstreamKey,
		})
	}
}

func isHelp(arg string) bool { return arg == "--help" || arg == "-h" }

func run(args []string) error {
	if len(args) == 0 {
		return usage
	}
	root := isHelp(args[0])
	if root {
		fmt.Println("Usage: agent-api <command> [--addr IP:port] [--output json]\nUse <command> --help for flags.")
	}
	printed := false
	for _, cmd := range commands {
		for _, name := range append([]string{cmd.name}, cmd.aliases...) {
			group, sub, grouped := strings.Cut(name, " ")
			if root || (grouped && args[0] == group && len(args) > 1 && isHelp(args[1])) {
				fmt.Printf(cmd.usage+"\n", name)
				printed = true
				continue
			}
			if args[0] == name {
				return cmd.execute(name, args[1:])
			}
			if grouped && args[0] == group && len(args) > 1 && args[1] == sub {
				return cmd.execute(name, args[2:])
			}
		}
	}
	if printed {
		return nil
	}
	return usage
}

func (cmd command) execute(name string, args []string) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var o options
	flags.StringVar(&o.addr, "addr", defaultAddr, "loopback IP:port")
	flags.StringVar(&o.output, "output", "json", "json")
	if cmd.flags != nil {
		cmd.flags(flags, &o)
	}
	parseErr := flags.Parse(args)
	if parseErr == flag.ErrHelp {
		fmt.Printf(cmd.usage+"\n", name)
		flags.SetOutput(os.Stdout)
		flags.PrintDefaults()
		return nil
	}
	if parseErr != nil || flags.NArg() != 0 || o.output != "json" {
		return usage
	}
	host, _, err := net.SplitHostPort(o.addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("use a loopback IP and port")
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "quota" {
			o.quotaSet = true
		}
	})
	o.admin = os.Getenv("AGENT_API_ADMIN")
	o.key = os.Getenv("AGENT_API_KEY")
	return cmd.run(&o)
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
		message := http.StatusText(resp.StatusCode)
		if resp.StatusCode == http.StatusBadRequest && path == "/admin/channels" && input != nil {
			var result struct{ Error string }
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) == nil && result.Error == "self_url" {
				message = "已阻止回环，请将 Base URL 换成上游地址，不能使用本机网关地址。"
			}
		}
		msg, _ := json.Marshal(map[string]any{"error": message, "status": resp.StatusCode})
		return errors.New(string(msg))
	}
	var result json.RawMessage
	if json.NewDecoder(resp.Body).Decode(&result) != nil {
		return errors.New("invalid API response")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

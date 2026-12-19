package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

var usage = errors.New("expected serve, status, models, channel add/list or lease issue/revoke with valid flags")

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
	if command == "channel" || command == "lease" {
		if len(args) == 0 {
			return usage
		}
		command += " " + args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addr := flags.String("addr", defaultAddr, "loopback IP:port")
	output := flags.String("output", "json", "json")
	var name, models, issue, ttl, path, dist string
	var disabled bool
	var limit int64
	switch command {
	case "serve":
		flags.StringVar(&path, "db", "agent-api.db", "SQLite path")
		flags.StringVar(&dist, "web", "web/dist", "static files")
	case "channel add":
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
	if flags.Parse(args) != nil || flags.NArg() != 0 || *output != "json" {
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
	case "channel add":
		return request(*addr, "/admin/channels", admin, channel{name, strings.Split(models, ","), disabled})
	case "lease issue":
		return request(*addr, "/admin/leases", admin, lease{issue, strings.Split(models, ","), limit, ttl})
	case "lease revoke":
		return request(*addr, "/admin/leases/revoke", admin, map[string]string{"key": key})
	}
	return usage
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
		json.NewEncoder(os.Stdout).Encode(map[string]string{"error": http.StatusText(resp.StatusCode)})
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var result json.RawMessage
	if json.NewDecoder(resp.Body).Decode(&result) != nil {
		return errors.New("invalid API response")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

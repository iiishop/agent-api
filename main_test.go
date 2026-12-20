package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCommandHelp(t *testing.T) {
	help := func(args ...string) string {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "help")
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stdout
		os.Stdout = f
		defer func() { os.Stdout = old }()
		err = run(append(args, "--help"))
		f.Close()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		out, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	root := help()
	groups := map[string]string{"channel": help("channel"), "lease": help("lease")}
	for name, extra := range map[string]string{
		"serve": "db web", "status": "", "models": "", "create": "name purpose models ttl quota", "list": "all", "delete": "name id", "quota": "global",
		"channel enable": "name", "channel disable": "name", "channel probe": "name",
		"channel list": "", "lease issue": "issue ttl limit models", "lease revoke": "",
		"channel add":    "quota type base-url api-key-env name disabled models",
		"import":         "quota type base-url api-key-env name disabled models",
		"channel import": "quota type base-url api-key-env name disabled models",
	} {
		words := strings.Fields(name)
		leaf := help(words...)
		want := "Usage: agent-api " + name
		if !strings.Contains(root, want) || !strings.Contains(leaf, want) || len(words) == 2 && !strings.Contains(groups[words[0]], want) {
			t.Errorf("missing usage for %s", name)
		}
		for _, flag := range strings.Fields("addr output " + extra) {
			if !strings.Contains(leaf, "  -"+flag) {
				t.Errorf("%s missing %s", name, flag)
			}
		}
	}
}

func TestChannelCLIError(t *testing.T) {
	h, _ := gateway(t, "openai", nil)
	s := httptest.NewServer(h)
	defer s.Close()
	t.Setenv("AGENT_API_ADMIN", "admin")
	for _, name := range []string{"channel add", "channel import", "import"} {
		for _, base := range []string{s.URL + "/v1", "http://localhost:99999"} {
			err := run(append(strings.Fields(name), "--addr", s.Listener.Addr().String(), "--name", "local", "--models", "m", "--base-url", base))
			var result struct {
				Error  string
				Status int
			}
			if err == nil || json.Unmarshal([]byte(err.Error()), &result) != nil || result.Status != 400 {
				t.Fatalf("%s: %v", name, err)
			}
			if base == s.URL+"/v1" {
				if !strings.Contains(result.Error, "上游地址") {
					t.Errorf("%s: %v", name, err)
				}
			} else if result.Error != "Bad Request" {
				t.Errorf("unexpected error %v", err)
			}
		}
	}
}

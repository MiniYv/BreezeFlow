package boot

// config_validate_test.go — the validation added here is the difference between
// "the instance fails to start halfway through" and "the config key is named in
// the error". Each case is one field that used to pass silently.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadConfigBody(t *testing.T, body string) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "obrt.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	return err
}

func TestValidateRejectsBadConfigs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			"unknown source kind",
			`{"instances":[{"id":"a","source":{"kind":"carrier-pigeon"}}]}`,
			"source.kind",
		},
		{
			"qq without dllPath",
			`{"instances":[{"id":"a","source":{"kind":"qq"}}]}`,
			"source.dllPath",
		},
		{
			"unknown log level",
			`{"log":{"level":"verbose"},"instances":[{"id":"a"}]}`,
			"log.level",
		},
		{
			"unknown server kind",
			`{"instances":[{"id":"a","onebot":{"servers":[{"id":"s1","kind":"udp"}]}}]}`,
			"kind",
		},
		{
			"duplicate server id",
			`{"instances":[{"id":"a","onebot":{"servers":[{"id":"s1","kind":"http"},{"id":"s1","kind":"http"}]}}]}`,
			"duplicate server id",
		},
		{
			"ws-client without target",
			`{"instances":[{"id":"a","onebot":{"servers":[{"id":"c1","kind":"ws-client","enabled":true}]}}]}`,
			"requires target",
		},
		{
			"http and ws on one address",
			`{"instances":[{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100},"ws":{"enabled":true,"host":"127.0.0.1","port":3100}}}]}`,
			"both bind",
		},
		{
			"panel and instance on one address",
			`{"webui":{"port":3100},"instances":[{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100}}}]}`,
			"both bind",
		},
		{
			"server clashes with primary slot",
			`{"instances":[{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100},"servers":[{"id":"s1","kind":"http","enabled":true,"host":"127.0.0.1","port":3100}]}}]}`,
			"both bind",
		},
		{
			"wildcard host covers loopback",
			`{"instances":[{"id":"a","onebot":{"http":{"enabled":true,"host":"0.0.0.0","port":3100},"servers":[{"id":"s1","kind":"http","enabled":true,"host":"127.0.0.1","port":3100}]}}]}`,
			"both bind",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := loadConfigBody(t, c.body)
			if err == nil {
				t.Fatalf("config should have been rejected")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q should mention %q", err, c.want)
			}
		})
	}
}

func TestValidateAcceptsWorkableConfigs(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			"different loopback-free hosts may share a port",
			`{"instances":[
				{"id":"a","onebot":{"http":{"enabled":true,"host":"127.0.0.1","port":3100}}},
				{"id":"b","onebot":{"http":{"enabled":true,"host":"192.168.1.5","port":3100}}}]}`,
		},
		{
			"disabled slot does not hold its port",
			`{"instances":[{"id":"a","onebot":{"http":{"enabled":false,"host":"127.0.0.1","port":3100},"ws":{"enabled":true,"host":"127.0.0.1","port":3100}}}]}`,
		},
		{
			"mirrored primary entry is not a second listener",
			`{"instances":[{"id":"a","onebot":{"ws":{"enabled":true,"host":"127.0.0.1","port":3100},
				"servers":[{"id":"ws","kind":"ws-server","enabled":true,"host":"127.0.0.1","port":3100}]}}]}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := loadConfigBody(t, c.body); err != nil {
				t.Fatalf("config should be accepted: %v", err)
			}
		})
	}
}

// The template that ships in the repository must stay loadable: it is what a
// fresh install starts from.
func TestValidateAcceptsShippedExample(t *testing.T) {
	if _, err := Load(filepath.Join("..", "..", "obrt.example.json")); err != nil {
		t.Fatalf("obrt.example.json rejected: %v", err)
	}
}

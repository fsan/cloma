package netmon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const policySample = `Starting sandboxd daemon...
{"updated_at":"2026-12-01T10:00:00Z","allowed":[
  {"sandbox_id":"cloma-demo","host":"api.anthropic.com","proxy_type":"forward","rule":"domain-allowed","reason":"","count":7,"first_seen":"2026-12-01T09:00:00Z","last_seen":"2026-12-01T10:00:00Z"},
  {"sandbox_id":"cloma-demo","host":"registry.npmjs.org","proxy_type":"forward-bypass","rule":"domain-allowed","reason":"install","count":3,"first_seen":"2026-12-01T09:30:00Z","last_seen":"2026-12-01T09:59:00Z"}
],"blocked":[
  {"sandbox_id":"cloma-demo","host":"blocked.example.com","proxy_type":"transparent","rule":"domain-blocked","reason":"policy","count":2,"first_seen":"2026-12-01T09:10:00Z","last_seen":"2026-12-01T09:55:00Z"}
]}`

func TestParsePolicyLog(t *testing.T) {
	log, err := parsePolicyLog([]byte(policySample), "cloma-demo")
	if err != nil {
		t.Fatalf("parsePolicyLog: %v", err)
	}
	if !log.UpdatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("updated_at = %v", log.UpdatedAt)
	}
	if len(log.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(log.Entries))
	}

	first := log.Entries[0]
	if first.Verdict != VerdictAllowed || first.Host != "api.anthropic.com" {
		t.Errorf("first entry = %+v", first)
	}
	if first.ProxyType != "forward" || first.Rule != "domain-allowed" || first.Count != 7 {
		t.Errorf("first entry fields = %+v", first)
	}
	if first.Sandbox != "cloma-demo" {
		t.Errorf("sandbox = %q", first.Sandbox)
	}
	if first.LastSeen == nil || !first.LastSeen.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("last_seen = %v", first.LastSeen)
	}

	blocked := log.Entries[2]
	if blocked.Verdict != VerdictBlocked || blocked.Host != "blocked.example.com" || blocked.Count != 2 {
		t.Errorf("blocked entry = %+v", blocked)
	}
}

func TestParsePolicyLogLegacyKeys(t *testing.T) {
	legacy := `{"allowed_hosts":[{"host":"api.github.com","count":4}],"blocked_hosts":[{"host":"evil.example","count":1}]}`
	log, err := parsePolicyLog([]byte(legacy), "cloma-demo")
	if err != nil {
		t.Fatalf("parsePolicyLog: %v", err)
	}
	if len(log.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(log.Entries))
	}
	if log.Entries[0].Host != "api.github.com" || log.Entries[0].Verdict != VerdictAllowed {
		t.Errorf("allowed entry = %+v", log.Entries[0])
	}
	if log.Entries[1].Host != "evil.example" || log.Entries[1].Verdict != VerdictBlocked {
		t.Errorf("blocked entry = %+v", log.Entries[1])
	}
	if log.Entries[0].Sandbox != "cloma-demo" {
		t.Errorf("sandbox fallback = %q", log.Entries[0].Sandbox)
	}
}

func TestParsePolicyLogRejectsGarbage(t *testing.T) {
	_, err := parsePolicyLog([]byte("not json"), "cloma-demo")
	if err == nil || !strings.Contains(err.Error(), "no JSON document") {
		t.Fatalf("error = %v, want no JSON document", err)
	}
}

func TestFetchPolicyLogWithFakeCLI(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_ARGS_FILE"
printf '%s\n' '{"updated_at":"2026-12-01T10:00:00Z","allowed":[{"host":"api.anthropic.com","proxy_type":"forward","count":1}],"blocked":[]}'
`
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake sbx: %v", err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_ARGS_FILE", argsFile)

	log, err := fetchPolicyLog(context.Background(), "cloma-demo")
	if err != nil {
		t.Fatalf("fetchPolicyLog: %v", err)
	}
	if len(log.Entries) != 1 || log.Entries[0].Host != "api.anthropic.com" {
		t.Fatalf("entries = %+v", log.Entries)
	}

	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	want := "policy\nlog\ncloma-demo\n--json\n--limit\n0\n"
	if string(args) != want {
		t.Errorf("sbx args = %q, want %q", args, want)
	}
}

func TestFetchPolicyLogRetriesWithoutLimitFlag(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--limit" ]; then
    echo "unknown flag: --limit" >&2
    exit 1
  fi
done
echo '{"updated_at":"2026-12-01T10:00:00Z","allowed":[{"host":"api.github.com","count":2}],"blocked":[]}'
`
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake sbx: %v", err)
	}
	t.Setenv("PATH", dir)

	log, err := fetchPolicyLog(context.Background(), "cloma-demo")
	if err != nil {
		t.Fatalf("fetchPolicyLog: %v", err)
	}
	if len(log.Entries) != 1 || log.Entries[0].Host != "api.github.com" {
		t.Fatalf("entries = %+v", log.Entries)
	}
}

func TestFetchPolicyLogUnknownCommand(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'unknown command: policy' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0755); err != nil {
		t.Fatalf("write fake sbx: %v", err)
	}
	t.Setenv("PATH", dir)

	_, err := fetchPolicyLog(context.Background(), "cloma-demo")
	if !errors.Is(err, ErrPolicyUnsupported) {
		t.Fatalf("error = %v, want ErrPolicyUnsupported", err)
	}
}

func TestFetchPolicyLogUnsupportedBackend(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	t.Setenv("PATH", dir)

	_, err := fetchPolicyLog(context.Background(), "cloma-demo")
	if !errors.Is(err, ErrPolicyUnsupported) {
		t.Fatalf("error = %v, want ErrPolicyUnsupported", err)
	}
}

func TestFlexTime(t *testing.T) {
	tests := []struct {
		input string
		want  time.Time
	}{
		{`"2026-12-01T10:00:00Z"`, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		{`"2026-12-01 10:00:00"`, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		{`1700000000`, time.Unix(1700000000, 0)},
		{`null`, time.Time{}},
		{`"not a time"`, time.Time{}},
	}
	for _, tt := range tests {
		var got flexTime
		if err := got.UnmarshalJSON([]byte(tt.input)); err != nil {
			t.Errorf("UnmarshalJSON(%s): %v", tt.input, err)
			continue
		}
		if !got.Time.Equal(tt.want) {
			t.Errorf("UnmarshalJSON(%s) = %v, want %v", tt.input, got.Time, tt.want)
		}
	}
}

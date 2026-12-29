package mywant

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeHome(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// What could not be made again goes in; secrets, logs, old copies, the
// customs themselves and the pictures of things do not; and it comes back.
func TestBackupRoundTrip(t *testing.T) {
	home := t.TempDir()
	writeHome(t, home, map[string]string{
		"characters.yaml":                                      "wants: []\n# kept\nweather:\n  params:\n    city: 中野\n    google_client_secret: s3cret-in-state\n  list:\n    - spotify_refresh_token: tok-in-list\n",
		"want-contexts/want-1.json":                       `{"want":"want-1"}`,
		"stories/chr-a/digest/2026-12-20.yaml":            "visits: 3\n",
		"stories/chr-a/memory.json":                       `{}`,
		"characters.yaml.bak":                                  "old",
		"robot-initiative.jsonl.before-injected-20261108": "old",
		"secrets/google.json":                             "token",
		"server.log":                                      "log",
		"tiles/want-1.png":                                "png",
		"thing-art/a.png":                                 "art-a",
		"customs/mywant-x/types/x.yaml":                   "x",
		"customs.yaml":                                    "customs:\n  - name: mywant-x\n    source: owner/mywant-x\n    origin: github\n    version: v1.2.3\n    commit: abc\n",
		"config.yaml":                                     "server_port: 8080\nenvironments:\n  GOOGLE_CLIENT_SECRET: s3cret\n",
	})
	var buf bytes.Buffer
	m, err := BuildBackup(home, "test", &buf)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, f := range m.Files {
		paths[f.Path] = true
	}
	for _, want := range []string{"characters.yaml", "want-contexts/want-1.json", "stories/chr-a/digest/2026-12-20.yaml", "stories/chr-a/memory.json", "config.yaml", "customs.txt"} {
		if !paths[want] {
			t.Fatalf("%s left out: %v", want, paths)
		}
	}
	for p := range paths {
		if strings.Contains(p, ".bak") || strings.Contains(p, ".before-") || strings.HasPrefix(p, "secrets") || strings.HasSuffix(p, ".log") ||
			strings.HasPrefix(p, "tiles") || strings.HasPrefix(p, "thing-art") || strings.HasPrefix(p, "customs/") {
			t.Fatalf("%s put in", p)
		}
	}
	if len(m.ThingArt) != 1 || m.ThingArt[0].Path != "a.png" {
		t.Fatalf("thing art: %v", m.ThingArt)
	}
	// The same content, the same hash.
	m2, _, _ := BuildBackupManifest(home, "test")
	if m2.ContentHash != m.ContentHash {
		t.Fatal("the same files, another hash")
	}
	for _, secret := range []string{"s3cret", "tok-in-list"} {
		if bytes.Contains(buf.Bytes(), []byte(secret)) {
			t.Fatalf("a secret in the backup: %s", secret)
		}
	}

	// Put back elsewhere: pending, then taken in at start.
	other := t.TempDir()
	writeHome(t, other, map[string]string{"characters.yaml": "wants: [mine]\n", "config.yaml": "server_port: 9090\n"})
	rep, err := RestoreBackup(other, buf.Bytes(), true)
	if err != nil || rep.Pending || len(rep.Customs) != 1 || !strings.HasPrefix(rep.Customs[0], "mywant-x\towner/mywant-x") {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(other, BackupPendingDir)); err == nil {
		t.Fatal("a dry run put something back")
	}
	if rep, err = RestoreBackup(other, buf.Bytes(), false); err != nil || !rep.Pending {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	n, err := ApplyPendingRestore(other)
	if err != nil || n == 0 {
		t.Fatalf("apply: %d %v", n, err)
	}
	if data, _ := os.ReadFile(filepath.Join(other, "characters.yaml")); !strings.Contains(string(data), "city: 中野") || !strings.Contains(string(data), "# kept") || !strings.Contains(string(data), `google_client_secret: ""`) {
		t.Fatalf("characters.yaml: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(other, "characters.yaml.before-restore")); string(data) != "wants: [mine]\n" {
		t.Fatalf("what it replaced: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(other, "config.yaml")); string(data) != "server_port: 9090\n" {
		t.Fatalf("config.yaml put back: %q", data)
	}
	if _, err := os.Stat(filepath.Join(other, BackupPendingDir)); err == nil {
		t.Fatal("pending left")
	}
	// A zip whose files do not match its manifest is refused.
	if _, err := RestoreBackup(other, []byte("not a zip"), true); err == nil {
		t.Fatal("not a zip taken")
	}
}

// Where this machine sends its traces stays on this machine: not in a backup.
func TestBackupConfigLeavesOutTheTraceReceiver(t *testing.T) {
	home := t.TempDir()
	cfg := "otel_endpoint: localhost:4317\nenvironments:\n  OTEL_EXPORTER_OTLP_ENDPOINT: http://localhost:4317\n  OTEL_EXPORTER_OTLP_INSECURE: \"true\"\n  GOOGLE_CLIENT_ID: secret-id\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := backupConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "OTEL_") || strings.Contains(s, "otel_endpoint") || strings.Contains(s, "secret-id") || !strings.Contains(s, "GOOGLE_CLIENT_ID") {
		t.Fatalf("backup config:\n%s", s)
	}
}

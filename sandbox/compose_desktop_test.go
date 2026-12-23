package sandbox

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Render the actual merge: appending a parent mount leaves the base's child
// bind mounts in place, masking the shared workspace and audit directories.
func TestComposeDesktopRunnerSharesData(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI not available")
	}
	for _, base := range []string{"docker-compose.yml", "docker-compose.ghcr.yml"} {
		for _, custom := range []bool{false, true} {
			name := base + "/default"
			if custom {
				name = base + "/custom-project-and-socket"
			}
			t.Run(name, func(t *testing.T) {
				args := []string{"compose", "--env-file", os.DevNull}
				socket := "/var/run/docker.sock"
				if custom {
					args = append(args, "--project-name", "desktop-regression")
					socket = "/run/user/1000/docker.sock"
				}
				args = append(args, "-f", "../"+base, "-f", "../docker-compose.desktop.yml", "config", "--format", "json")
				cmd := exec.Command("docker", args...)
				// Avoid local .env and Compose overrides influencing the fixture.
				for _, entry := range os.Environ() {
					if !strings.HasPrefix(entry, "COMPOSE_") && !strings.HasPrefix(entry, "ARTEX_") &&
						!strings.HasPrefix(entry, "ANTHROPIC_") && !strings.HasPrefix(entry, "OPENAI_") {
						cmd.Env = append(cmd.Env, entry)
					}
				}
				cmd.Env = append(cmd.Env, "POSTGRES_PASSWORD=test", "ARTEX_RUNNER_TOKEN=testtoken", "ARTEX_DOCKER_SOCK="+socket)
				out, err := cmd.Output()
				if err != nil {
					if exit, ok := err.(*exec.ExitError); ok {
						t.Fatalf("docker compose config: %v\n%s", err, exit.Stderr)
					}
					t.Fatalf("docker compose config: %v", err)
				}
				type mount struct {
					Type     string `json:"type"`
					Source   string `json:"source"`
					Target   string `json:"target"`
					ReadOnly bool   `json:"read_only"`
					Volume   struct {
						Subpath string `json:"subpath"`
					} `json:"volume"`
				}
				var cfg struct {
					Services map[string]struct {
						Volumes     []mount           `json:"volumes"`
						Environment map[string]string `json:"environment"`
					} `json:"services"`
					Volumes map[string]struct {
						Name string `json:"name"`
					} `json:"volumes"`
				}
				if err := json.Unmarshal(out, &cfg); err != nil {
					t.Fatalf("decode compose config: %v", err)
				}
				runner := cfg.Services["artex-runner"]
				if len(runner.Volumes) != 2 {
					t.Errorf("runner must have only socket and data mounts, got %d", len(runner.Volumes))
				}
				shared, socketMounted := false, false
				for _, m := range runner.Volumes {
					switch m.Target {
					case "/app/data":
						shared = m.Type == "volume" && m.Source == "data" && !m.ReadOnly && m.Volume.Subpath == ""
					case "/var/run/docker.sock":
						socketMounted = m.Type == "bind" && m.Source == socket
					default:
						t.Errorf("unexpected runner mount at %s (may mask shared data)", m.Target)
					}
				}
				if !shared || !socketMounted {
					t.Errorf("runner shared data mount = %v, socket mount = %v", shared, socketMounted)
				}
				panelShared := false
				for _, m := range cfg.Services["artex"].Volumes {
					if m.Target == "/app/data" && m.Type == "volume" && m.Source == "data" {
						panelShared = true
					}
				}
				if !panelShared {
					t.Error("panel must share the runner's data volume")
				}
				volume := cfg.Volumes["data"].Name
				if volume == "" || custom && volume != "desktop-regression_data" {
					t.Fatalf("unexpected data volume name %q", volume)
				}
				for key, suffix := range map[string]string{
					"ARTEX_HOST_WORKSPACE_ROOT": "tasks",
					"ARTEX_HOST_AUDIT_ROOT":     "egress-audit",
				} {
					want := "/var/lib/docker/volumes/" + volume + "/_data/" + suffix
					if got := runner.Environment[key]; got != want {
						t.Errorf("%s = %q, want %q", key, got, want)
					}
				}
			})
		}
	}
}

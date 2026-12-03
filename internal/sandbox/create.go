package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// sameWorkspacePath reports whether two workspace paths refer to the same
// path after lexical cleaning. This prevents a spurious rebuild when one side
// has a trailing slash or a redundant "." segment (for example when resuming a
// named sandbox by its recorded workspace).
func sameWorkspacePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// Create creates a new sandbox with the given name for the specified workspace.
// If a warm template is available, it will be used to speed up sandbox creation.
// The sandbox is provisioned with the agent start script.
//
// When a sandbox with the given name already exists:
//   - If the recorded workspace matches the requested workspace, the existing
//     sandbox is reused as-is (no re-provisioning, no rebuild).
//   - If the workspace differs, the old sandbox is removed and a fresh one is
//     created so the new workspace path is mounted correctly.
func (c *SandboxClient) Create(sandboxName, workspace string) error {
	// Check if sandbox already exists
	exists, err := Exists(sandboxName)
	if err != nil {
		return fmt.Errorf("failed to check if sandbox exists: %w", err)
	}
	if exists {
		stored, err := GetStoredWorkspace(sandboxName)
		if err != nil {
			return fmt.Errorf("failed to read stored workspace: %w", err)
		}

		if sameWorkspacePath(stored, workspace) {
			// The sandbox already exists with the same workspace; reuse it
			// as-is instead of rebuilding.
			return nil
		}

		// The workspace changed: remove the old sandbox so we can create a
		// fresh one with the new workspace mounted.
		fmt.Fprintf(os.Stderr, "Workspace changed (was %q, now %q); rebuilding sandbox %s\n", stored, workspace, sandboxName)
		if err := Clean(sandboxName); err != nil {
			return fmt.Errorf("failed to remove stale sandbox: %w", err)
		}
	}

	// Create the sandbox. `sbx` and the legacy plugin both take the agent
	// name and the workspace path positionally. Only the legacy plugin needs
	// --load-local-template alongside -t; sbx templates are already loaded.
	backend := DetectBackend()
	args := []string{"create", "--name", sandboxName}
	if c.templateExists() {
		if !backend.IsSBX() {
			args = append(args, "--load-local-template")
		}
		args = append(args, "-t", c.TemplateTag)
	}
	// Non-Claude agents (grok, kimi, openclaw, junie, pi, dsh) are not
	// built-in sbx agents, so every sandbox is created from the claude base
	// image and the provision script installs the selected agent.
	args = append(args, "claude", workspace)
	cmd := backend.Command(args...)

	// Progress goes to stderr so stdout stays available for machine-readable
	// results (`cloma rename --json` rebuilds a sandbox and must emit only
	// JSON on stdout).
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to create sandbox: %w", err)
	}

	// Grant host access before provisioning. The sandbox has no direct egress
	// to the host, so the agent install (npm/curl) can fail with ECONNREFUSED
	// until the Ollama port is reachable. The run command applies the full
	// network policy later; this early call only needs to open that path for
	// the install.
	if c.OllamaPort > 0 {
		if err := c.ConfigureProxy(sandboxName, c.OllamaPort); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not configure sandbox network proxy before provisioning: %v\n", err)
		}
	}

	// Provision with start script
	if err := c.provisionSandbox(sandboxName); err != nil {
		// Provisioning is not resumable and a half-provisioned sandbox cannot
		// launch the agent. Remove it so a later run does not reuse a broken
		// sandbox and so it does not linger in `cloma list`.
		if cleanErr := Clean(sandboxName); cleanErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not remove failed sandbox %s: %v\n", sandboxName, cleanErr)
		} else {
			fmt.Fprintf(os.Stderr, "Removed partially provisioned sandbox %s; re-run to rebuild it.\n", sandboxName)
		}
		return fmt.Errorf("failed to provision sandbox: %w", err)
	}

	// Record the workspace (and agent) so a later run with the same name can
	// detect whether the sandbox should be reused or rebuilt, and so the list
	// command / menu bar app can group by agent and sort by creation time.
	if err := StoreMetadata(sandboxName, workspace, c.Agent); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not store workspace mapping: %v\n", err)
	}

	return nil
}

// templateExists checks if the warm template image exists.
//
// sbx keeps templates in its own store and exposes them as names via
// `sbx template ls -q`; the legacy plugin reused Docker's image store, so the
// Docker image inspect is kept for that backend only.
func (c *SandboxClient) templateExists() bool {
	backend := DetectBackend()
	if !backend.IsSBX() {
		return exec.Command("docker", "image", "inspect", c.TemplateTag).Run() == nil
	}

	output, err := backend.Command("template", "ls", "-q").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(output), "\n") {
		if strings.TrimSpace(line) == c.TemplateTag {
			return true
		}
	}
	return false
}

// provisionSandbox installs the agent start script into the sandbox.
func (c *SandboxClient) provisionSandbox(sandboxName string) error {
	// Use embedded start script (base64-encoded)
	scriptB64 := c.StartScriptBase64()

	// Run provision script inside the sandbox
	provisionScript := `
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

# The base image can still be running its own apt/dpkg process when
# provisioning starts (seen as "Could not get lock /var/lib/apt/lists/lock").
# Wait for the lock holders visible in /proc, then retry transient failures
# instead of aborting the whole sandbox.
apt_lock_held() {
	local lock fd
	for lock in /var/lib/apt/lists/lock /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock; do
		[ -e "${lock}" ] || continue
		for fd in /proc/[0-9]*/fd/*; do
			if [ "$(readlink "${fd}" 2>/dev/null)" = "${lock}" ]; then
				return 0
			fi
		done
	done
	return 1
}

wait_apt_lock() {
	local waited=0
	while apt_lock_held; do
		if [ "${waited}" -ge 300 ]; then
			echo "apt lock still held after 300s; continuing anyway" >&2
			return 0
		fi
		sleep 5
		waited=$((waited + 5))
	done
}

apt_get() {
	local attempt
	for attempt in 1 2 3 4 5 6; do
		wait_apt_lock
		if apt-get -o DPkg::Lock::Timeout=180 "$@"; then
			return 0
		fi
		echo "apt-get $* failed (attempt ${attempt}/6); retrying in 5s..." >&2
		sleep 5
	done
	return 1
}

# Install Node.js from the official tarball. NodeSource's setup script runs
# its own apt-get update, which races the base image's boot-time apt process
# and can leave the package lists empty ("Unable to locate package nodejs").
# The tarball avoids apt entirely and is fast enough for provisioning.
install_node() {
	local version="${CLOMA_NODE_VERSION:-24.23.0}"
	local arch dir tarball tmp
	case "$(uname -m)" in
		aarch64|arm64) arch=arm64 ;;
		x86_64|amd64) arch=x64 ;;
		*) echo "unsupported architecture for Node.js: $(uname -m)" >&2; return 1 ;;
	esac
	dir="node-v${version}-linux-${arch}"
	tarball="${dir}.tar.gz"
	tmp="$(mktemp -d)"
	echo "Installing Node.js ${version} (${arch}) from nodejs.org..." >&2
	if ! curl -fsSL "https://nodejs.org/dist/v${version}/${tarball}" -o "${tmp}/${tarball}"; then
		echo "failed to download Node.js ${version}" >&2
		rm -rf "${tmp}"
		return 1
	fi
	if ! tar -xzf "${tmp}/${tarball}" -C "${tmp}"; then
		rm -rf "${tmp}"
		return 1
	fi
	# /usr/local normally precedes /usr/bin on PATH, so this also shadows an
	# older Node installed by the base image.
	cp -a "${tmp}/${dir}/." /usr/local/
	rm -rf "${tmp}"
	hash -r
	node --version
}

# ensure_node_min installs a current Node.js when it is missing or too old.
# The tarball version (24.23.0) satisfies Pi (>=22.19), dsh (>=24.9), and
# OpenClaw (>=24.16 <25 || >=26.1).
ensure_node_min() {
	local want_major="$1" want_minor="$2" major minor
	if command -v node >/dev/null 2>&1; then
		major="$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)"
		minor="$(node -p 'process.versions.node.split(".")[1]' 2>/dev/null || echo 0)"
		if [ "${major}" -gt "${want_major}" ] || { [ "${major}" -eq "${want_major}" ] && [ "${minor}" -ge "${want_minor}" ]; }; then
			return 0
		fi
	fi
	install_node
}

# Install dependencies if needed
if ! command -v curl >/dev/null 2>&1 || ! command -v git >/dev/null 2>&1; then
	apt_get update
	apt_get install -y --no-install-recommends curl ca-certificates git
	rm -rf /var/lib/apt/lists/*
fi

# tcpdump powers the cloma net capture command. Install it with the base tools
# so a later capture start does not need network access. This is best-effort:
# a restricted apt mirror must not make sandbox creation fail, and the capture
# script retries the install on demand.
if ! command -v tcpdump >/dev/null 2>&1; then
	if apt_get update && apt_get install -y --no-install-recommends tcpdump; then
		:
	else
		echo "warning: could not install tcpdump; cloma net capture will retry on demand" >&2
	fi
	rm -rf /var/lib/apt/lists/* || true
fi

# Install the requested agent CLI if not present.
# CLOMA_AGENT selects which agent to install: "claude" (default), "grok",
# "kimi", "openclaw", "junie", "pi" or "dsh".
CLOMA_AGENT="${CLOMA_AGENT:-claude}"
case "$CLOMA_AGENT" in
  grok)
    if ! command -v grok >/dev/null 2>&1; then
      curl -fsSL https://x.ai/cli/install.sh | bash
    fi
    ;;
  kimi)
    if ! command -v kimi >/dev/null 2>&1; then
      curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash
    fi
    # Kimi's start script runs a small python3 relay to bridge Node fetch to
    # Ollama through cloma's non-tunneling proxy. Ensure python3 is present.
    if ! command -v python3 >/dev/null 2>&1; then
      apt_get update
      apt_get install -y --no-install-recommends python3
      rm -rf /var/lib/apt/lists/*
    fi
    ;;
  openclaw)
    # OpenClaw 2026.11+ requires Node.js >=24.16 <25 (or >=26.1). Install it
    # from the official tarball when the base image's Node is missing or too
    # old. The agent's start script also relies on python3 for the Ollama
    # relay (shared with kimi), so ensure it is present too.
    ensure_node_min 24 16
    if ! command -v openclaw >/dev/null 2>&1; then
      curl -fsSL https://openclaw.ai/install.sh | bash
    fi
    # DuckDuckGo web search is a plugin provider, not built in. Install it now
    # (best effort) so a launch with OPENCLAW_WEB_SEARCH_PROVIDER=duckduckgo
    # generates a config that validates; otherwise OpenClaw refuses the config
    # and prompts to run 'openclaw doctor'. The plugin installer validates the
    # config first, so write a minimal valid one; start-agent.sh replaces it
    # at launch. If this fails, the launch falls back to the Ollama provider.
    openclaw_bin="$(command -v openclaw 2>/dev/null || true)"
    if [ -z "${openclaw_bin}" ]; then
      for candidate in /usr/local/bin/openclaw "${HOME}/.local/bin/openclaw" /home/agent/.local/bin/openclaw; do
        if [ -x "${candidate}" ]; then
          openclaw_bin="${candidate}"
          break
        fi
      done
    fi
    if [ -n "${openclaw_bin}" ] && id agent >/dev/null 2>&1; then
      agent_home=/home/agent
      install -d -m 0755 "${agent_home}/.openclaw"
      cat > "${agent_home}/.openclaw/openclaw.json" <<'OCMIN'
{
  "agents": {
    "defaults": { "model": { "primary": "ollama/dummy" } },
    "entries": { "main": {} }
  },
  "models": {
    "providers": {
      "ollama": {
        "baseUrl": "http://127.0.0.1:18999",
        "apiKey": "ollama",
        "api": "ollama",
        "models": [ { "id": "dummy", "name": "Dummy" } ]
      }
    }
  },
  "tools": { "web": { "search": { "enabled": true, "provider": "ollama" } } }
}
OCMIN
      oc_version="$("${openclaw_bin}" --version 2>/dev/null | awk 'NR==1 {print $2}')"
      plugin_spec="@openclaw/duckduckgo-plugin"
      [ -n "${oc_version}" ] && plugin_spec="${plugin_spec}@${oc_version}"
      if ! HOME="${agent_home}" OPENCLAW_STATE_DIR="${agent_home}/.openclaw" \
           "${openclaw_bin}" plugins install "${plugin_spec}" >/dev/null 2>&1; then
        echo "Warning: could not install the DuckDuckGo web-search plugin; web search will fall back to the Ollama provider" >&2
      fi
      rm -f "${agent_home}/.openclaw/openclaw.json"
    fi
    if ! command -v python3 >/dev/null 2>&1; then
      apt_get update
      apt_get install -y --no-install-recommends python3
      rm -rf /var/lib/apt/lists/*
    fi
    # Make Python usable for a coding agent: provide a "python" command,
    # ensure pip + venv are present, and disable PEP 668's
    # "externally-managed-environment" guard so the agent can run plain
    # "pip install <pkg>". This sandbox is ephemeral and the agent is expected
    # to install the dependencies it needs; the Debian guard that blocks
    # global pip installs is counterproductive here. Removing the
    # EXTERNALLY-MANAGED marker avoids needing --break-system-packages on
    # every call (which a small model will forget to pass).
    apt_get update
    apt_get install -y --no-install-recommends python3-pip python3-venv
    rm -rf /var/lib/apt/lists/*
    ln -sf "$(command -v python3)" /usr/local/bin/python
    rm -f /usr/lib/python3.*/EXTERNALLY-MANAGED
    # Install a headless Chromium for OpenClaw's browser tool. The sandbox is
    # arm64 (Apple Silicon host), so the amd64-only google-chrome .deb won't
    # work; Playwright's bundled Chromium ships for both arm64 and x86_64 and
    # is the same method the official OpenClaw Docker image uses
    # (openclaw/openclaw#18449). --with-deps pulls the system libs Chromium
    # needs via apt (provisioning runs as root). Browsers install to a shared
    # path made world-readable so the agent user (uid 1000) can use them at
    # runtime; start-agent.sh points OpenClaw at the binary via executablePath.
    if ! ls /opt/browsers/chromium-*/chrome-linux/chrome >/dev/null 2>&1; then
      PLAYWRIGHT_BROWSERS_PATH=/opt/browsers npx --yes playwright install --with-deps chromium || true
      chmod -R a+rX /opt/browsers 2>/dev/null || true
    fi
    ;;
  junie)
    # Junie CLI (JetBrains). Custom model profiles — needed to point Junie at
    # a local Ollama instance via an OpenAI-compatible endpoint — require the
    # Early Access Program (EAP) build, so install that instead of the stable
    # channel. The agent's start script runs the shared python3 Ollama relay
    # (same as kimi/openclaw) to bridge Junie's HTTP client to the host Ollama
    # through cloma's non-tunneling proxy, so ensure python3 is present.
    if ! command -v junie >/dev/null 2>&1; then
      curl -fsSL https://junie.jetbrains.com/install-eap.sh | bash
    fi
    if ! command -v python3 >/dev/null 2>&1; then
      apt_get update
      apt_get install -y --no-install-recommends python3
      rm -rf /var/lib/apt/lists/*
    fi
    ;;
  pi)
    # Pi coding agent (pi.dev). Pi is a Node.js application (npm package
    # @earendil-works/pi-coding-agent) whose official installer requires
    # Node.js 22.19+ and npm; the base sandbox image does not guarantee a
    # new-enough Node, so install Node 22.19 from the official tarball when
    # missing or too old before running Pi's installer. The installer is
    # non-interactive when no TTY is attached (provisioning runs headless),
    # which is how it is invoked here. The agent's start script runs the
    # shared python3 Ollama relay (same as kimi/openclaw/junie) to bridge
    # Pi's Node fetch to the host Ollama through cloma's non-tunneling
    # proxy, so ensure python3 is present too.
    ensure_node_min 22 19
    if ! command -v pi >/dev/null 2>&1; then
      curl -fsSL https://pi.dev/install.sh | sh
    fi
    if ! command -v python3 >/dev/null 2>&1; then
      apt_get update
      apt_get install -y --no-install-recommends python3
      rm -rf /var/lib/apt/lists/*
    fi
    ;;
  dsh)
    # DeepSeek Harness (dsh) is a Node.js application (npm package
    # @deepseek-ai/dsh) requiring Node.js >=24.9. Install Node from the
    # official tarball when missing or too old before installing dsh globally
    # with npm. The agent's start script runs the shared python3 Ollama relay
    # (same as kimi/openclaw/junie/pi) to bridge dsh's Node fetch to the host
    # Ollama through cloma's non-tunneling proxy, so ensure python3 is present
    # too.
    ensure_node_min 24 9
    if ! command -v dsh >/dev/null 2>&1; then
      # The proxy can take a moment to accept connections right after the
      # sandbox boots; retry so a transient ECONNREFUSED does not fail
      # provisioning.
      dsh_installed=0
      for attempt in 1 2 3 4 5; do
        if npm install -g @deepseek-ai/dsh; then
          dsh_installed=1
          break
        fi
        echo "npm install attempt ${attempt} failed; retrying in 5s..." >&2
        sleep 5
      done
      if [ "${dsh_installed}" -ne 1 ]; then
        echo "failed to install @deepseek-ai/dsh after retries" >&2
        exit 1
      fi
    fi
    if ! command -v python3 >/dev/null 2>&1; then
      apt_get update
      apt_get install -y --no-install-recommends python3
      rm -rf /var/lib/apt/lists/*
    fi
    ;;
  claude|*)
    if ! command -v claude >/dev/null 2>&1; then
      curl -fsSL https://claude.ai/install.sh | bash
    fi
    ;;
esac

# Provisioning runs as root, and some agent installers write into the agent
# user's home because the backend keeps HOME=/home/agent for root (observed:
# Pi scaffolds ~/.pi/agent/models.json as root). Left root-owned, the start
# script cannot rewrite those files when it runs as agent ("models.json:
# Permission denied"), and a template cannot overlay them. Hand the known
# agent config directories back to the agent user, and make them writable.
#
# find -xdev does not descend into mounted filesystems, which keeps the
# read-only sbx skills mount (~/.claude/skills) untouched.
fix_agent_dir() {
	local d="$1"
	[ -e "$d" ] || return 0
	find "$d" -xdev -exec chown -h agent:agent {} + 2>/dev/null || true
	find "$d" -xdev \( -type f -o -type d \) -exec chmod u+rwX {} + 2>/dev/null || true
}
for d in \
  /home/agent/.claude /home/agent/.agents \
  /home/agent/.pi /home/agent/.openclaw /home/agent/.kimi-code \
  /home/agent/.grok /home/agent/.junie /home/agent/.dsh \
  /home/agent/.local /home/agent/.npm /home/agent/.cache /home/agent/.config; do
	fix_agent_dir "$d"
done

# Ensure start script directory exists
install -d -m 0755 /usr/local/bin

# Decode and install start script
printf "%s" "$SCRIPT_B64" | base64 -d > /usr/local/bin/start-agent.sh
chmod 0755 /usr/local/bin/start-agent.sh
chown agent:agent /usr/local/bin/start-agent.sh 2>/dev/null || true

printf "Start script installed successfully\n"
`

	// sbx has no --privileged flag; running as root is the documented way to
	// perform provisioning work there.
	backend := DetectBackend()
	args := []string{"exec"}
	if !backend.IsSBX() {
		args = append(args, "--privileged")
	}
	args = append(args,
		"-u", "root",
		"-e", "CLOMA_AGENT_VERSION="+c.AgentVersion,
		"-e", "CLOMA_AGENT="+c.Agent,
		"-e", "SCRIPT_B64="+scriptB64,
		sandboxName,
		"bash", "-lc", provisionScript,
	)
	cmd := backend.Command(args...)

	// Provisioning output is progress, not command output: keep stdout clean
	// for commands that print JSON (cloma rename --json).
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("provision script failed: %w", err)
	}

	return nil
}

// Package securitybaseline renders the canonical Architecture v2 universal host
// policy script (security-only unattended upgrades and managed kernel
// parameters). Firewall, sshd and fail2ban are owned per site kind by the Home
// and Cloud host-security owners, not by this script.
package securitybaseline

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

const (
	EvidenceSchemaVersionArchitectureV2 = "stackkit.security-baseline/v2"
	EvidenceModeArchitectureV2          = "architecture-v2-foundation"
)

// Mode selects the governed policy generation. Architecture-v2 deliberately
// contains only target-neutral controls; access, identity, firewall, and
// routing remain owned by typed product modules.
type Mode string

const (
	ModeArchitectureV2 Mode = "architecture-v2"
)

// Config contains inputs for rendering a security-baseline script. The v2
// policy is input-free apart from the package-manager safety prelude.
type Config struct {
	Mode                         Mode
	PackageManagerLockWaitScript string
}

// Build renders a POSIX-sh compatible baseline script.
func Build(cfg Config) (string, error) {
	switch cfg.Mode {
	case ModeArchitectureV2:
		return buildArchitectureV2(cfg)
	default:
		return "", fmt.Errorf("unsupported security baseline mode %q", cfg.Mode)
	}
}

func buildArchitectureV2(cfg Config) (string, error) {
	replacer := strings.NewReplacer(
		"@@PACKAGE_MANAGER_LOCK_WAIT@@", strings.TrimSpace(cfg.PackageManagerLockWaitScript),
		"@@EVIDENCE_SCHEMA_VERSION@@", EvidenceSchemaVersionArchitectureV2,
		"@@EVIDENCE_MODE@@", EvidenceModeArchitectureV2,
	)
	return resolveTemplate(replacer.Replace(architectureV2ScriptTemplate))
}

func resolveTemplate(rendered string) (string, error) {
	if strings.Contains(rendered, "@@") {
		return "", fmt.Errorf("security baseline script contains an unresolved template token")
	}
	return rendered, nil
}

// RenderV2HostPolicy renders the canonical, self-contained architecture-v2
// host policy. Renderers should use this convenience instead of constructing a
// v2 Config so the policy and its package-manager safety prelude cannot drift.
func RenderV2HostPolicy() ([]byte, error) {
	script, err := Build(Config{
		Mode:                         ModeArchitectureV2,
		PackageManagerLockWaitScript: defaultPackageManagerLockWaitScript,
	})
	if err != nil {
		return nil, err
	}
	return []byte(script), nil
}

// ContractHash returns the canonical sha256-prefixed digest of an exact
// rendered policy. It can be stored directly alongside a render unit for drift
// detection.
func ContractHash(policy []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(policy))
}

const defaultPackageManagerLockWaitScript = `if command -v apt-get >/dev/null 2>&1; then
  for i in $(seq 1 144); do
    if command -v fuser >/dev/null 2>&1 && fuser /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock /var/cache/apt/archives/lock >/dev/null 2>&1; then
      echo "Waiting for apt/dpkg lock to be released..."
      sleep 5
      continue
    fi
    if pgrep -x apt-get >/dev/null 2>&1 || pgrep -x apt >/dev/null 2>&1 || pgrep -x dpkg >/dev/null 2>&1 || ps -eo args | grep -E '(^|[ /])unattended-upgrade([[:space:]]|$)' | grep -v 'unattended-upgrade-shutdown' | grep -v grep >/dev/null 2>&1; then
      echo "Waiting for apt/dpkg process to finish..."
      sleep 5
      continue
    fi
    break
  done
  if command -v fuser >/dev/null 2>&1 && fuser /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock /var/cache/apt/archives/lock >/dev/null 2>&1; then
    echo "apt_lock_timeout: Timed out waiting for apt/dpkg lock" >&2
    exit 1
  fi
  if pgrep -x apt-get >/dev/null 2>&1 || pgrep -x apt >/dev/null 2>&1 || pgrep -x dpkg >/dev/null 2>&1 || ps -eo args | grep -E '(^|[ /])unattended-upgrade([[:space:]]|$)' | grep -v 'unattended-upgrade-shutdown' | grep -v grep >/dev/null 2>&1; then
    echo "apt_process_timeout: Timed out waiting for apt/dpkg process" >&2
    ps -eo pid,comm,args | grep -E 'apt|dpkg|unattended' | grep -v grep >&2 || true
    exit 1
  fi
fi`

// architectureV2ScriptTemplate intentionally does not own access or network
// semantics. In particular it must not install or configure SSH, UFW,
// fail2ban, routing, or device credentials. Those controls require node-bound
// Local/Cloud/Identity/Network inputs that this input-free Foundation unit does
// not possess.
const architectureV2ScriptTemplate = `#!/bin/sh
set -eu
@@PACKAGE_MANAGER_LOCK_WAIT@@
PACKAGE_FAMILY=""
if command -v apt-get >/dev/null 2>&1; then
  PACKAGE_FAMILY="apt"
elif command -v apk >/dev/null 2>&1; then
  PACKAGE_FAMILY="apk"
else
  echo "StackKit Architecture v2 Foundation host hardening requires apt or apk." >&2
  exit 1
fi
if [ "$(id -u)" -eq 0 ]; then SUDO=""; else SUDO="sudo"; fi
if [ "$(id -u)" -ne 0 ] && ! command -v sudo >/dev/null 2>&1; then
  echo "sudo is required to apply StackKit Architecture v2 Foundation host hardening." >&2
  exit 1
fi
SYSTEMD_RUNNING=0
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ] && [ "$(cat /proc/1/comm 2>/dev/null || true)" = "systemd" ]; then
  SYSTEMD_RUNNING=1
fi
positive_number() {
  case "$1" in "" | *[!0-9]* | 0*) return 1 ;; esac
}
# apt runs a periodic step for "always" or a positive number of days, or of the
# seconds, minutes, hours or days its suffix names.
apt_interval() {
  [ "$1" = "always" ] || positive_number "${1%[smhd]}"
}
# apt_schedule_conflict names the first unit that keeps the updates from ever
# running. Switching a unit on again is the owner's decision, never this
# script's. Without systemd nothing here can say whether they run.
apt_schedule_conflict() {
  [ "$SYSTEMD_RUNNING" = "1" ] || return 0
  for unit in apt-daily.timer apt-daily-upgrade.timer; do
    state="$(systemctl is-enabled "$unit" 2>/dev/null || true)"
    case "$state" in enabled | enabled-runtime | static) ;; *) echo "$unit is ${state:-missing}"; return 0 ;; esac
    state="$(systemctl is-active "$unit" 2>/dev/null || true)"
    if [ "$state" != "active" ]; then echo "$unit is ${state:-not active}"; return 0; fi
  done
  for unit in apt-daily.service apt-daily-upgrade.service unattended-upgrades.service; do
    state="$(systemctl is-enabled "$unit" 2>/dev/null || true)"
    case "$unit $state" in
      *" masked" | *" masked-runtime" | "unattended-upgrades.service disabled") echo "$unit is $state"; return 0 ;;
    esac
  done
}
# apt_policy_conflict names the first value apt really uses, over all its files,
# that this policy does not allow; nothing when there is none. $1 is an extra
# apt configuration file, or empty.
apt_policy_conflict() {
  if ! effective="$($SUDO env APT_CONFIG="$1" apt-config shell \
    enable APT::Periodic::Enable \
    lists APT::Periodic::Update-Package-Lists \
    upgrade APT::Periodic::Unattended-Upgrade \
    reboot Unattended-Upgrade::Automatic-Reboot/b)" ||
    ! origins="$($SUDO env APT_CONFIG="$1" apt-config dump Unattended-Upgrade::Allowed-Origins)"; then
    echo "apt cannot read its settings"
    return 0
  fi
  enable=1 lists=0 upgrade=0 reboot=false
  eval "$effective"
  if ! positive_number "$enable"; then echo "APT::Periodic::Enable is \"$enable\""; return 0; fi
  if ! apt_interval "$lists"; then echo "APT::Periodic::Update-Package-Lists is \"$lists\""; return 0; fi
  if ! apt_interval "$upgrade"; then echo "APT::Periodic::Unattended-Upgrade is \"$upgrade\""; return 0; fi
  if [ "$reboot" != "false" ]; then echo "Unattended-Upgrade::Automatic-Reboot is $reboot"; return 0; fi
  if ! printf '%s\n' "$origins" | grep -qF '"${distro_id}:${distro_codename}-security"'; then
    echo "Unattended-Upgrade::Allowed-Origins has no security updates"
  fi
}
# apt_trial_conflict asks apt about its files as they would be with this policy.
# The copy it reads is gone afterwards, however this ends.
apt_trial_conflict() (
  trial="$(mktemp -d)"
  trap '$SUDO rm -rf "$trial"' EXIT
  trap 'exit 1' HUP INT TERM
  mkdir "$trial/parts"
  for file in /etc/apt/apt.conf.d/*; do
    if $SUDO test -f "$file"; then $SUDO cp -L "$file" "$trial/parts/"; fi
  done
  printf '%s\n' "$APT_POLICY" | $SUDO tee "$trial/parts/${APT_POLICY_FILE##*/}" >/dev/null
  printf 'Dir::Etc::parts "%s";\n' "$trial/parts" > "$trial/apt.conf"
  apt_policy_conflict "$trial/apt.conf"
)
mkdir -p .stackkit
$SUDO mkdir -p /etc/sysctl.d /var/log/stackkit
case "$PACKAGE_FAMILY" in
  apt)
    # Ubuntu's 20auto-upgrades holds the owner's own choice and is never
    # written. This file is read after it. Without it that choice applies again,
    # except on a Cloud site, whose 60-stackkits-cloud-host-security stays.
    # What anyone else put there stays: only the exact bytes of this or an
    # earlier release are replaced, and that is settled before any change.
    APT_POLICY_FILE=/etc/apt/apt.conf.d/50unattended-upgrades-stackkit
    APT_POLICY_EARLIER='Unattended-Upgrade::Allowed-Origins {
        "${distro_id}:${distro_codename}-security";
};
Unattended-Upgrade::Automatic-Reboot "false";'
    APT_POLICY='APT::Periodic::Enable "1";
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
APT::Periodic::AutocleanInterval "7";
'"$APT_POLICY_EARLIER"
    if $SUDO test -e "$APT_POLICY_FILE" || $SUDO test -L "$APT_POLICY_FILE"; then
      APT_POLICY_FOUND=""
      if $SUDO test -f "$APT_POLICY_FILE" && ! $SUDO test -L "$APT_POLICY_FILE"; then
        APT_POLICY_FOUND="$($SUDO cat "$APT_POLICY_FILE")"
      fi
      if [ "$APT_POLICY_FOUND" != "$APT_POLICY" ] && [ "$APT_POLICY_FOUND" != "$APT_POLICY_EARLIER" ]; then
        echo "security baseline stopped before any change: $APT_POLICY_FILE was not written by StackKits or was edited. Move it elsewhere, then start again." >&2
        exit 1
      fi
    fi
    # apt decides by all its files together. A local setting read after this
    # file would win over it, so apt itself is asked before any change.
    APT_CONFLICT="$(apt_trial_conflict)"
    [ -n "$APT_CONFLICT" ] || APT_CONFLICT="$(apt_schedule_conflict)"
    if [ -n "$APT_CONFLICT" ]; then
      echo "security baseline stopped before any change: with the settings of this server automatic security updates would not work as intended ($APT_CONFLICT). Change that first, then start again." >&2
      exit 1
    fi
    $SUDO mkdir -p /etc/apt/apt.conf.d
    PACKAGES_READY=1
    for package in unattended-upgrades procps; do
      if ! dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q 'ok installed'; then
        PACKAGES_READY=0
      fi
    done
    if [ "$PACKAGES_READY" != "1" ]; then
      $SUDO apt-get update -y
      $SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends unattended-upgrades procps
    fi
    printf '%s\n' "$APT_POLICY" | $SUDO tee "$APT_POLICY_FILE" >/dev/null
    if [ "$SYSTEMD_RUNNING" = "1" ] && systemctl list-unit-files unattended-upgrades.service >/dev/null 2>&1; then
      $SUDO systemctl enable --now unattended-upgrades
    elif command -v service >/dev/null 2>&1; then
      $SUDO service unattended-upgrades restart
    fi
    ;;
  apk)
    $SUDO apk add --no-cache apk-tools procps
    $SUDO mkdir -p /etc/periodic/daily
    $SUDO tee /etc/periodic/daily/stackkit-security-upgrades >/dev/null <<'STACKKIT_APK_UPGRADES'
#!/bin/sh
exec apk upgrade --no-cache
STACKKIT_APK_UPGRADES
    $SUDO chmod 0755 /etc/periodic/daily/stackkit-security-upgrades
    $SUDO rc-update add crond default
    $SUDO rc-service crond status >/dev/null 2>&1 || $SUDO rc-service crond start
    ;;
esac

# Routing and reverse-path filtering are deliberately absent. Their safe values
# depend on Local, Cloud, multi-NIC, VPN, mesh, and federation topology.
$SUDO tee /etc/sysctl.d/99-stackkit-foundation-hardening.conf >/dev/null <<'STACKKIT_SYSCTL'
net.ipv4.tcp_syncookies=1
kernel.kptr_restrict=1
kernel.dmesg_restrict=1
fs.protected_hardlinks=1
fs.protected_symlinks=1
fs.protected_fifos=2
fs.protected_regular=2
STACKKIT_SYSCTL
$SUDO sh -c 'sysctl -p /etc/sysctl.d/99-stackkit-foundation-hardening.conf > /var/log/stackkit/security-baseline-sysctl.log'

fail_stackkit_control() {
  echo "security baseline control probe failed: $1" >&2
  exit 1
}
case "$PACKAGE_FAMILY" in
  apt)
    APT_CONFLICT="$(apt_policy_conflict "")"
    [ -n "$APT_CONFLICT" ] || APT_CONFLICT="$(apt_schedule_conflict)"
    [ -z "$APT_CONFLICT" ] || fail_stackkit_control "automatic security updates are not in effect: $APT_CONFLICT"
    [ "$SYSTEMD_RUNNING" = "1" ] || echo "Not confirmed: without systemd this script cannot tell whether apt's daily update job runs." >&2
    ;;
  apk)
    $SUDO test -x /etc/periodic/daily/stackkit-security-upgrades || fail_stackkit_control "Alpine stable-repository upgrade job is not executable"
    $SUDO grep -q '^exec apk upgrade --no-cache$' /etc/periodic/daily/stackkit-security-upgrades || fail_stackkit_control "Alpine stable-repository upgrade job is not canonical"
    $SUDO rc-service crond status >/dev/null 2>&1 || fail_stackkit_control "Alpine periodic upgrade scheduler is not active"
    ;;
esac
CONTROL_UNATTENDED_UPGRADES="security"

probe_sysctl() {
  key="$1"
  want="$2"
  got="$($SUDO sysctl -n "$key" 2>/dev/null || true)"
  if [ "$got" != "$want" ]; then
    echo "security baseline sysctl probe $key=$got, want $want" >&2
    return 1
  fi
  return 0
}
probe_sysctl net.ipv4.tcp_syncookies 1 || fail_stackkit_control "tcp_syncookies not applied"
probe_sysctl fs.protected_hardlinks 1 || fail_stackkit_control "protected_hardlinks not applied"
probe_sysctl fs.protected_symlinks 1 || fail_stackkit_control "protected_symlinks not applied"
CONTROL_SYSCTL="applied"

applied_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat > .stackkit/security-baseline.json <<STACKKIT_SECURITY_BASELINE_JSON
{
  "schemaVersion": "@@EVIDENCE_SCHEMA_VERSION@@",
  "status": "pass",
  "mode": "@@EVIDENCE_MODE@@",
  "appliedAt": "$applied_at",
  "controls": {
    "firewall": "delegated",
    "sshPasswordAuthentication": "delegated",
    "sshRootLogin": "delegated",
    "sshPort": "delegated",
    "fail2ban": "delegated",
    "unattendedUpgrades": "$CONTROL_UNATTENDED_UPGRADES",
    "sysctl": "$CONTROL_SYSCTL"
  }
}
STACKKIT_SECURITY_BASELINE_JSON
chmod 600 .stackkit/security-baseline.json
`

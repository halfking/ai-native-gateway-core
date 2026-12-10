%define debug_package %{nil}
%define _build_id_links none

Name:    llm-gateway-go
Version:        %{version}
Release:        1%{?dist}
Summary:        LLM Gateway - API aggregation and routing service
License: Proprietary
Homepage:       https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go
Vendor:         LLM Gateway Team
URL:     https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go

# Architecture specifications
ExclusiveArch:  x86_64 aarch64

# Build requirements (not needed if using pre-built binary)
BuildRequires:  systemd-rpm-macros
BuildRequires:  bash

# Runtime requirements
Requires:       docker >= 20.10
Requires:       docker-compose >= 1.29 | docker-compose-plugin >= 2.0
Requires:       postgresql >= 12
Requires:       redis >= 6.0
Requires:       curl >= 7.68
Requires:jq >= 1.6
Requires:       systemd >= 219

# Optional recommendations
Recommends:     docker-ce
Recommends:     docker-compose-plugin

# Provide virtual packages for upgrades/downgrades
Provides:       llm-gateway = %{version}

# Set proper permissions for files
%define llmgw_user   llmgw
%define llmgw_group  llmgw
%define llmgw_uid    1800
%define llmgw_gid    1800
%define llmgw_home   /var/lib/llm-gateway
%define llmgw_confdir /etc/llm-gateway
%define llmgw_logdir  /var/log/llm-gateway
%define llmgw_rundir  /run/llm-gateway

# ==============================================================================
# Package Description
# ==============================================================================

%description
llm-gateway-go is a comprehensive API gateway for Large Language Models,
providing request routing, rate limiting, authentication, and monitoring
capabilities.

Features:
 - Multi-provider LLM support (OpenAI, Anthropic, etc.)
 - Request/response routing and optimization
 - Built-in rate limiting and quota management
 - Authentication and authorization
 - Comprehensive monitoring and logging
 - Blue-green deployment support
 - Stateful request survival and recovery

This package includes Docker Compose setup with PostgreSQL and Redis
integration for production deployments.

For detailed documentation, visit:
https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go

# ==============================================================================
# Installation Files Section
# ==============================================================================

%files
%dir %attr(755, root, root) %{llmgw_confdir}
%dir %attr(755, %{llmgw_user}, %{llmgw_group}) %{llmgw_home}
%dir %attr(755, %{llmgw_user}, %{llmgw_group}) %{llmgw_logdir}
%dir %attr(755, root, root) %{llmgw_rundir}

# Configuration files
%config(noreplace) %attr(640, root, %{llmgw_group}) %{llmgw_confdir}/.env
%config(noreplace) %attr(640, root, %{llmgw_group}) %{llmgw_confdir}/docker-compose.yml
%config(noreplace) %attr(640, root, %{llmgw_group}) %{llmgw_confdir}/config.yaml

# Systemd service files
%{_unitdir}/llm-gateway.service
%{_unitdir}/llm-gateway.socket
%{_presetdir}/90-llm-gateway.preset

# Documentation
%doc
%license

# ==============================================================================
# Pre-Installation Script
# ==============================================================================

%pre
# Create system group
getent group %{llmgw_group} >/dev/null 2>&1 || \
    groupadd --system --gid %{llmgw_gid} %{llmgw_group} 2>/dev/null || \
    groupadd --system %{llmgw_group} 2>/dev/null || true

# Create system user
getent passwd %{llmgw_user} >/dev/null 2>&1 || \
    useradd --system --uid %{llmgw_uid} --gid %{llmgw_group} \
     --home %{llmgw_home} --shell /sbin/nologin \
     --comment "LLM Gateway service account" %{llmgw_user} 2>/dev/null || \
    useradd --system --gid %{llmgw_group} \
     --home %{llmgw_home} --shell /sbin/nologin \
     --comment "LLM Gateway service account" %{llmgw_user} 2>/dev/null || true

exit 0

# ==============================================================================
# Post-Installation Script
# ==============================================================================

%post

# Set up logging infrastructure
mkdir -p /var/log/llm-gateway-rpm-install
LOG_FILE="/var/log/llm-gateway-rpm-install/$(date +%Y%m%d-%H%M%S).log"

log_info() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] INFO: $*" | tee -a "$LOG_FILE"
}

log_warn() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] WARN: $*" | tee -a "$LOG_FILE" >&2
}

log_error() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] ERROR: $*" | tee -a "$LOG_FILE" >&2
}

log_info "Beginning llm-gateway-go post-installation setup (RPM package: %%{version}-%%{release})"

# ── Create Directory Structure ──────────────────────────────────────────────

log_info "Creating directory structure..."

for dir in \
    %{llmgw_confdir} \
    %{llmgw_home}/db/data \
    %{llmgw_home}/db/init \
    %{llmgw_home}/redis/data \
    %{llmgw_home}/attachments \
    %{llmgw_home}/backups \
    %{llmgw_logdir} \
    %{llmgw_rundir}; do

    if [ ! -d "$dir" ]; then
        mkdir -p "$dir"
 log_info "Created directory: $dir"
    fi
done

# ── Set Directory Permissions ──────────────────────────────────────────────

log_info "Setting directory permissions..."

chown -R root:%{llmgw_group} %{llmgw_confdir}
chmod 750 %{llmgw_confdir}

chown -R %{llmgw_user}:%{llmgw_group} %{llmgw_home}
chmod 700 %{llmgw_home}
chmod 700 %{llmgw_home}/db/data
chmod 755 %{llmgw_home}/db/init
chmod 700 %{llmgw_home}/redis/data
chmod 755 %{llmgw_home}/attachments
chmod 755 %{llmgw_home}/backups

chown -R %{llmgw_user}:%{llmgw_group} %{llmgw_logdir}
chmod 755 %{llmgw_logdir}

chown -R %{llmgw_user}:%{llmgw_group} %{llmgw_rundir}
chmod 755 %{llmgw_rundir}

# ── Set .env File Permissions ──────────────────────────────────────────────

if [ -f %{llmgw_confdir}/.env ]; then
    chown root:%{llmgw_group} %{llmgw_confdir}/.env
    chmod 640 %{llmgw_confdir}/.env
    log_info "Set .env file permissions to 640"
fi

# ── Reload Systemd Daemon ──────────────────────────────────────────────────

log_info "Reloading systemd daemon..."
%systemd_post llm-gateway.service llm-gateway.socket 2>/dev/null || {
    if command -v systemctl &>/dev/null; then
 systemctl daemon-reload 2>/dev/null || log_warn "Failed to reload systemd daemon"
    fi
}

# ── Print Installation Information ──────────────────────────────────────────

log_info "=================================================="
log_info "LLM Gateway Installation Complete (RPM)"
log_info "=================================================="
log_info ""
log_info "Next steps:"
log_info ""
log_info "1. Configure environment and credentials:"
log_info "   sudo nano %{llmgw_confdir}/.env"
log_info ""
log_info "2. Start the service:"
log_info "   sudo systemctl start llm-gateway"
log_info ""
log_info "3. Enable auto-start on boot:"
log_info "   sudo systemctl enable llm-gateway"
log_info ""
log_info "4. Check service status:"
log_info "   sudo systemctl status llm-gateway"
log_info ""
log_info "5. View logs:"
log_info "   sudo journalctl -u llm-gateway -f"
log_info ""
log_info "Documentation:"
log_info "  Config: %{llmgw_confdir}"
log_info "  Data:   %{llmgw_home}"
log_info "  Logs:   %{llmgw_logdir}"
log_info ""

exit 0

# ==============================================================================
# Post-Uninstall Script
# ==============================================================================

%preun

# Stop service before removal
%systemd_preun llm-gateway.service llm-gateway.socket 2>/dev/null || {
    if command -v systemctl &>/dev/null; then
 systemctl stop llm-gateway 2>/dev/null || true
 systemctl disable llm-gateway 2>/dev/null || true
    fi
}

exit 0

# ==============================================================================
# Post-Uninstall Script (after files are removed)
# ==============================================================================

%postun

# Reload systemd after removal
%systemd_postun llm-gateway.service llm-gateway.socket 2>/dev/null || {
    if command -v systemctl &>/dev/null; then
 systemctl daemon-reload 2>/dev/null || true
    fi
}

LOG_FILE="/var/log/llm-gateway-rpm-install/uninstall-$(date +%Y%m%d-%H%M%S).log"

log_info() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] INFO: $*" >> "$LOG_FILE"
}

log_info "LLM Gateway removed"
log_info ""
log_info "To completely remove llm-gateway:"
log_info ""
log_info "  # 1. Remove configuration:"
log_info "  sudo rm -rf %{llmgw_confdir}"
log_info ""
log_info "  # 2. Remove all data and backups:"
log_info "  sudo rm -rf %{llmgw_home}"
log_info ""
log_info "  # 3. Remove system user (optional):"
log_info "  sudo userdel %{llmgw_user}"
log_info "  sudo groupdel %{llmgw_group}"
log_info ""

exit 0

# ==============================================================================
# Changelog
# ==============================================================================

%changelog
* Tue Dec 10 2024 LLM Gateway Team <gateway-team@kxpms.cn>
- Initial RPM package release for llm-gateway-go
- Support for CentOS 8+, RHEL 8+, and compatible distributions
- Includes systemd service integration
- Docker Compose setup with PostgreSQL and Redis
- Comprehensive post-installation configuration

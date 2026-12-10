# Linux Debian and RPM Packaging

This directory contains all files necessary to build native Linux packages (Debian and RPM) for the LLM Gateway application.

## Overview

The packaging system provides:

- **Debian packages** for Debian 11+, Ubuntu 20.04 LTS+
- **RPM packages** for CentOS 8+, RHEL 8+, Fedora 33+, Amazon Linux 2
- **Multi-architecture support**: x86_64 (amd64) and ARM64 (aarch64)
- **Systemd integration** with service and socket activation
- **Security hardening** with dedicated system user and restrictive permissions
- **Automatic dependency management** via package managers
- **Configuration file protection** with dpkg/rpm conffile handling

## Directory Structure

```
linux-deb-rpm/
├── debian/ # Debian package metadata and scripts
│   ├── control    # Package metadata and dependencies
│   ├── preinst    # Pre-installation validation script
│   ├── postinst          # Post-installation setup script
│   ├── postrm     # Post-removal cleanup script
│   └── conffiles  # Protected configuration files list
├── rpm/    # RPM package specification
│   └── llm-gw-installer.spec   # RPM spec file (CentOS/RHEL/Fedora)
├── systemd/       # Systemd integration
│   ├── llm-gateway.service     # Service unit file
│   └── llm-gateway.socket      # Socket activation unit (optional)
├── build-linux-packages.sh     # Main build orchestration script
└── README.md      # This file
```

## Supported Platforms

### Debian-based Systems
- **Debian 11** (Bullseye) or later
- **Ubuntu 20.04 LTS** or later
- **Ubuntu 22.04 LTS**
- **Linux Mint** 21+
- **Pop!_OS** 22.04+

### RPM-based Systems
- **CentOS 8** or later
- **RHEL 8** or later
- **Fedora 33+**
- **Amazon Linux 2**
- **AlmaLinux 8+**
- **Rocky Linux 8+**

### Architecture Support
- **x86_64** (Intel/AMD 64-bit)
- **aarch64** (ARM 64-bit, including Apple Silicon via Parallels/UTM)

## Package Contents

### Installation Directories

```
/etc/llm-gateway/        Configuration directory (root:llmgw, 750)
  ├── .env        Environment variables (chmod 640)
  ├── docker-compose.yml Compose configuration
  └── config.yaml        Application configuration

/var/lib/llm-gateway/    Data and runtime files (llmgw:llmgw, 700)
  ├── db/data/    PostgreSQL data directory
  ├── db/init/           SQL initialization scripts
  ├── redis/data/        Redis data directory
  ├── attachments/Application file attachments
  └── backups/           Backup directory

/var/log/llm-gateway/    Application logs (llmgw:llmgw, 755)

/run/llm-gateway/        Runtime state (llmgw:llmgw, 755)

/etc/systemd/system/     Systemd units
  ├── llm-gateway.service      Service unit
  └── llm-gateway.socket       Socket activation (optional)
```

### System User and Group

- **User**: `llmgw` (UID: 1800)
- **Group**: `llmgw` (GID: 1800)
- **Home**: `/var/lib/llm-gateway`
- **Shell**: `/usr/sbin/nologin` (non-login account for security)

### Dependencies

| Component | Minimum Version | Purpose |
|-----------|-----------------|---------|
| Docker | 20.10 | Container runtime |
| Docker Compose | 1.29 | Multi-container orchestration |
| PostgreSQL client | 12 | Database connectivity |
| Redis | 6.0 | Cache and sessions |
| curl | 7.68 | HTTP client utilities |
| jq | 1.6 | JSON processing |
| systemd | 219/247 | Service management |

## Installation

### From Pre-built Packages

#### Debian/Ubuntu:
```bash
# Download the package
wget https://releases.example.com/llm-gateway-go_1.0.0_amd64.deb

# Install
sudo dpkg -i llm-gateway-go_1.0.0_amd64.deb

# Verify
sudo systemctl status llm-gateway
```

#### CentOS/RHEL:
```bash
# Download the package
wget https://releases.example.com/llm-gateway-go-1.0.0-1.x86_64.rpm

# Install
sudo yum install ./llm-gateway-go-1.0.0-1.x86_64.rpm

# Verify
sudo systemctl status llm-gateway
```

### Building Packages from Source

#### Prerequisites

For Debian/Ubuntu:
```bash
sudo apt-get install -y \
    debhelper \
    dpkg-dev \
    devscripts \
    lintian \
    fakeroot \
    build-essential \
    docker.io
```

For CentOS/RHEL:
```bash
sudo yum install -y \
    rpm-build \
    rpmdevtools \
    rpmlint \
    mock \
    docker
```

#### Build Process

1. **Prepare packaging files:**
```bash
cd packaging/linux-deb-rpm
./build-linux-packages.sh v1.0.0
```

2. **Build Debian packages:**
```bash
cd .build-linux-packages/debian
dpkg-buildpackage -us -uc -b
lintian ../llm-gateway-go_*.deb
```

3. **Build RPM packages:**
```bash
cd .build-linux-packages/rpmbuild
rpmbuild --define='_topdir %{pwd}' -bb SPECS/llm-gw-installer.spec
rpmlint RPMS/x86_64/llm-gateway-go-*.rpm
```

## Configuration

### Initial Setup

1. **Edit environment file:**
```bash
sudo nano /etc/llm-gateway/.env
```

Required environment variables:
```bash
# Database credentials
POSTGRES_USER=kxuser
POSTGRES_PASSWORD=your_secure_password
PG_PORT=5432

# Redis configuration
REDIS_PASSWORD=your_redis_password
REDIS_PORT=6379

# Application settings
LLM_GATEWAY_LISTEN=:8781
LLM_GATEWAY_LOG_LEVEL=info
LLM_GATEWAY_DEPLOY_ENV=production

# API Provider Credentials (as needed)
OPENAI_API_KEY=your_key_here
ANTHROPIC_API_KEY=your_key_here
```

2. **Set proper permissions:**
```bash
sudo chmod 640 /etc/llm-gateway/.env
sudo chown root:llmgw /etc/llm-gateway/.env
```

3. **Configure docker-compose:**
```bash
sudo cp /etc/llm-gateway/docker-compose.yml \
 /var/lib/llm-gateway/docker-compose.yml
sudo chown llmgw:llmgw /var/lib/llm-gateway/docker-compose.yml
```

### Starting the Service

```bash
# Start the service
sudo systemctl start llm-gateway

# Enable auto-start on boot
sudo systemctl enable llm-gateway

# Check status
sudo systemctl status llm-gateway

# View real-time logs
sudo journalctl -u llm-gateway -f

# View service errors
sudo journalctl -u llm-gateway -n 50 --priority=err
```

## Service Management

### Common Operations

```bash
# Start service
sudo systemctl start llm-gateway

# Stop service
sudo systemctl stop llm-gateway

# Restart service
sudo systemctl restart llm-gateway

# Check status
sudo systemctl status llm-gateway

# Enable auto-start
sudo systemctl enable llm-gateway

# Disable auto-start
sudo systemctl disable llm-gateway

# View service logs (last 50 lines)
sudo journalctl -u llm-gateway -n 50

# Follow logs in real-time
sudo journalctl -u llm-gateway -f

# Filter by severity
sudo journalctl -u llm-gateway --priority=err
sudo journalctl -u llm-gateway --priority=warn

# View socket status
sudo systemctl status llm-gateway.socket
```

### Troubleshooting

#### Service fails to start
```bash
# Check detailed error messages
sudo journalctl -u llm-gateway -n 100

# Verify .env file permissions
ls -la /etc/llm-gateway/.env

# Verify Docker daemon is running
sudo systemctl status docker

# Check port availability
sudo ss -tlnp | grep 8781
```

#### Permission denied errors
```bash
# Verify directory ownership
ls -la /var/lib/llm-gateway/
ls -la /var/log/llm-gateway/

# Fix permissions if needed
sudo chown -R llmgw:llmgw /var/lib/llm-gateway
sudo chown -R llmgw:llmgw /var/log/llm-gateway
```

#### Container health checks failing
```bash
# Check Docker containers
docker ps
docker logs kx-citus
docker logs kx-redis
docker logs kx-llm-gateway-go

# Inspect network
docker network ls
docker network inspect bridge
```

## Upgrade and Migration

### Upgrading from Previous Version

#### Debian/Ubuntu:
```bash
# Backup current configuration
sudo cp -r /etc/llm-gateway /etc/llm-gateway.backup

# Download new package
wget https://releases.example.com/llm-gateway-go_1.1.0_amd64.deb

# Install (automatically stops and restarts service)
sudo dpkg -i llm-gateway-go_1.1.0_amd64.deb

# Verify
sudo systemctl status llm-gateway
```

#### CentOS/RHEL:
```bash
# Backup current configuration
sudo cp -r /etc/llm-gateway /etc/llm-gateway.backup

# Download new package
wget https://releases.example.com/llm-gateway-go-1.1.0-1.x86_64.rpm

# Install (automatically stops and restarts service)
sudo yum install ./llm-gateway-go-1.1.0-1.x86_64.rpm

# Verify
sudo systemctl status llm-gateway
```

### Preserving Configuration During Upgrade

The package manager automatically preserves configuration files marked as `conffiles` (Debian) or `%config(noreplace)` (RPM):

- `/etc/llm-gateway/.env` — Preserved
- `/etc/llm-gateway/docker-compose.yml` — Preserved
- `/etc/llm-gateway/config.yaml` — Preserved

If a new version requires configuration changes, you'll be prompted during installation.

## Uninstallation

### Debian/Ubuntu:
```bash
# Remove package (keeps configuration and data)
sudo apt-get remove llm-gateway-go

# Completely remove (including configuration)
sudo apt-get purge llm-gateway-go

# Remove related files (if needed)
sudo rm -rf /var/lib/llm-gateway
sudo rm -rf /var/log/llm-gateway
```

### CentOS/RHEL:
```bash
# Remove package (keeps configuration and data)
sudo yum remove llm-gateway-go

# Remove specific files
sudo userdel llmgw
sudo groupdel llmgw
sudo rm -rf /var/lib/llm-gateway
sudo rm -rf /var/log/llm-gateway
```

## Security Considerations

### File Permissions

| Path | Owner | Permissions | Purpose |
|------|-------|-------------|---------|
| `/etc/llm-gateway` | root:llmgw | 750 | Configuration directory |
| `/etc/llm-gateway/.env` | root:llmgw | 640 | Credentials protection |
| `/var/lib/llm-gateway` | llmgw:llmgw | 700 | Application data |
| `/var/log/llm-gateway` | llmgw:llmgw | 755 | Log directory |

### Environment Variables

The `.env` file contains sensitive credentials:
- Database passwords
- API keys
- Authentication tokens
- Redis passwords

**Always protect this file:** `chmod 640 /etc/llm-gateway/.env`

### Systemd Hardening

The service unit includes security hardening:
- Runs as non-root user (`llmgw`)
- Read-only root filesystem
- No network raw sockets
- Restricted system calls
- Private `/tmp` and devices
- Capability restrictions

### Docker Security

- Uses user namespace mapping (if configured)
- Containers run with restricted capabilities
- Network isolation via Docker networks
- Volume mount restrictions

## Monitoring and Logging

### View Logs

```bash
# Real-time logs
sudo journalctl -u llm-gateway -f

# Last 100 lines
sudo journalctl -u llm-gateway -n 100

# Since last boot
sudo journalctl -u llm-gateway -b

# Specific time range
sudo journalctl -u llm-gateway --since "2024-01-01" --until "2024-01-02"
```

### Log Rotation

System logs are automatically rotated by journald. Application logs are stored in:
- `/var/log/llm-gateway/` — Rotated by logrotate (if configured)
- journald journal — Automatic rotation by systemd

### Metrics and Health Checks

Access application metrics at:
```bash
curl http://localhost:8781/metrics
```

Health check endpoint:
```bash
curl http://localhost:8781/health
```

## Performance Tuning

### Docker Resource Limits

Edit the systemd service to adjust resource limits:
```bash
sudo systemctl edit llm-gateway
```

Add resource limits:
```ini
[Service]
MemoryLimit=4G
CPUQuota=200%
```

### Database Connection Pooling

Configure in `/etc/llm-gateway/.env`:
```bash
LLM_GATEWAY_DB_MAX_CONNS=200
REDIS_POOL_SIZE=50
```

### Logging Level

Adjust logging verbosity:
```bash
# /etc/llm-gateway/.env
LLM_GATEWAY_LOG_LEVEL=debug    # More verbose
LLM_GATEWAY_LOG_LEVEL=info     # Normal (default)
LLM_GATEWAY_LOG_LEVEL=warn     # Less verbose
LLM_GATEWAY_LOG_LEVEL=error    # Only errors
```

## Backup and Recovery

### Backup Strategy

```bash
# Backup configuration
sudo tar -czf llm-gateway-config-$(date +%Y%m%d).tar.gz \
    /etc/llm-gateway/

# Backup application data
sudo tar -czf llm-gateway-data-$(date +%Y%m%d).tar.gz \
    /var/lib/llm-gateway/

# Backup database
docker exec kx-citus pg_dump -U kxuser llm_gateway | \
    gzip > llm-gateway-db-$(date +%Y%m%d).sql.gz

# Backup Redis
docker exec kx-redis redis-cli BGSAVE
docker cp kx-redis:/data/dump.rdb ./redis-dump-$(date +%Y%m%d).rdb
```

### Recovery Procedure

```bash
# Stop service
sudo systemctl stop llm-gateway

# Restore configuration
sudo tar -xzf llm-gateway-config-*.tar.gz -C /

# Restore data
sudo tar -xzf llm-gateway-data-*.tar.gz -C /

# Fix permissions
sudo chown -R llmgw:llmgw /var/lib/llm-gateway

# Start service
sudo systemctl start llm-gateway
```

## Troubleshooting Guide

### Common Issues

#### Issue: Service fails to start with "Permission denied"
**Solution:**
```bash
sudo chown -R llmgw:llmgw /var/lib/llm-gateway
sudo chmod 700 /var/lib/llm-gateway
```

#### Issue: "Docker command not found" or "Docker daemon not running"
**Solution:**
```bash
sudo systemctl start docker
sudo systemctl enable docker
docker version
```

#### Issue: PostgreSQL container won't start
**Solution:**
```bash
docker logs kx-citus
docker exec kx-citus pg_isready -U kxuser
```

#### Issue: Cannot connect to application on port 8781
**Solution:**
```bash
# Check if service is running
sudo systemctl status llm-gateway

# Check port binding
sudo ss -tlnp | grep 8781

# Check Docker containers
docker ps | grep llm-gateway

# Check firewall
sudo ufw allow 8781/tcp  # Ubuntu/Debian
sudo firewall-cmd --add-port=8781/tcp  # CentOS/RHEL
```

#### Issue: Out of disk space
**Solution:**
```bash
# Clean up Docker system
docker system prune -a --volumes

# Check log size
du -sh /var/log/llm-gateway/

# Rotate or delete old logs
sudo journalctl --vacuum=1G
```

## Development and Contributing

### Modifying Packaging Files

1. **Edit relevant file** in `packaging/linux-deb-rpm/`
2. **Test changes:**
   - For Debian: `lintian` with built package
   - For RPM: `rpmlint` with built package
3. **Verify scripts** are executable:
   ```bash
   chmod +x debian/preinst debian/postinst debian/postrm
   ```
4. **Update versioning** in package metadata

### Version Bumping

For Debian packages, update `debian/control`:
```
Version: 1.0.0
```

For RPM packages, update `rpm/llm-gw-installer.spec`:
```
Version:        1.0.0
Release:        1%{?dist}
```

### Testing New Packages

```bash
# In clean VM or container
docker run --rm -it debian:11 bash
# or
docker run --rm -it centos:8 bash

# Install package and test functionality
dpkg -i llm-gateway-go_1.0.0_amd64.deb
# or
yum install ./llm-gateway-go-1.0.0-1.x86_64.rpm

systemctl start llm-gateway
curl http://localhost:8781/health
```

## References

- [Debian Policy Manual](https://www.debian.org/doc/debian-policy/)
- [RPM Packaging Guide](https://rpm-guide.readthedocs.io/)
- [systemd Unit File Documentation](https://www.freedesktop.org/software/systemd/man/systemd.unit.html)
- [Docker Installation Guide](https://docs.docker.com/install/)
- [PostgreSQL Administration](https://www.postgresql.org/docs/current/admin.html)

## Support and Documentation

For issues and questions:
- **GitHub Issues**: https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go/issues
- **Documentation**: https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go/docs
- **Email**: support@example.com

---

**Last Updated**: 2024-12-10  
**Package Version**: 1.0.0  
**Maintainer**: LLM Gateway Team

Name:    llm-gateway
Version:        2.6.20
Release:        1
Summary:        LLM Gateway - API Gateway for Large Language Models
License:        Apache-2.0
URL:     https://github.com/official-deploy/llm-gateway
Source0:        llm-gw-installer-%{version}

Requires:       glibc
Requires:       openssl
BuildRequires:  gcc

%description
LLM Gateway is a cloud-native API gateway for LLM services with
multi-provider support and intelligent routing. It provides
high-performance request routing, rate limiting, and monitoring
for large language models.

%prep
%setup -q -c

%build
# Binary is pre-built
true

%install
mkdir -p %{buildroot}%{_bindir}
mkdir -p %{buildroot}/opt/llm-gateway/bin
mkdir -p %{buildroot}/etc/llm-gateway
mkdir -p %{buildroot}/lib/systemd/system

# Install binary
install -D -m 0755 llm-gw-installer-%{version} %{buildroot}/opt/llm-gateway/bin/llm-gw-installer
ln -s /opt/llm-gateway/bin/llm-gw-installer %{buildroot}%{_bindir}/llm-gw-installer

%files
/opt/llm-gateway/bin/llm-gw-installer
%{_bindir}/llm-gw-installer
%dir /etc/llm-gateway

%post
# Create service user if doesn't exist
getent passwd llm-gateway >/dev/null || useradd --system --no-create-home llm-gateway

# Enable systemd service
if command -v systemctl &>/dev/null; then
  systemctl daemon-reload || true
  echo "Service can be started with: systemctl start llm-gateway"
fi

%preun
# Stop service before removing
if command -v systemctl &>/dev/null; then
  systemctl stop llm-gateway || true
fi

%postun
# Clean up service user (optional)
userdel llm-gateway 2>/dev/null || true

%changelog
* Mon Dec 10 2026 Official Deploy Team <team@kxpms.cn>
- Initial RPM package release
- Version 2.6.20

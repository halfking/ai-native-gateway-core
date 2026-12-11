# C-06 Provider Pool Plugin - Deployment Guide

## Production Deployment

### Configuration

**Production Settings**:
```json
{
  "strategy": "weighted",
  "upstreams": [
    {"name": "primary", "url": "https://api.primary.com", "weight": 60},
    {"name": "backup", "url": "https://api.backup.com", "weight": 40}
  ],
  "health_check": {
    "enabled": true,
    "interval_sec": 15,
    "timeout_ms": 8000,
    "fail_threshold": 3
  }
}
```

### Deployment Steps

1. **Build**: `go build .`
2. **Test**: `go test ./...`
3. **Deploy Config**: Place in `/etc/llm-gateway/plugins/c06-provider.json`
4. **Restart Gateway**: `systemctl restart llm-gateway`
5. **Verify**: `curl http://localhost:8080/admin/plugins`

### Hot Configuration Reload

```bash
curl -X POST http://localhost:8080/admin/plugins/c06-provider/reload \
  -H "Content-Type: application/json" \
  -d @new-config.json
```

### Monitoring

**Key Metrics** (access at `/admin/metrics/c06-provider`):
- `total_requests`: Total requests processed
- `success_rate`: Success rate (target > 0.99)
- `upstream_health`: Health status per upstream

**Alerting Thresholds**:
- Warning: `success_rate < 0.99`
- Critical: `success_rate < 0.95` or all upstreams unhealthy

### Strategy Selection

| Scenario | Strategy | Config |
|----------|----------|--------|
| Equal providers | round-robin | Default weights |
| Different capacities | weighted | Set weights 1-100 |
| Variable request duration | least-conn | Requires ReleaseConnection() |

### Troubleshooting

**All Upstreams Unhealthy**:
1. Check upstream manually: `curl https://provider.com/health`
2. Verify network: `ping provider.com`
3. Check logs: `journalctl -u llm-gateway -n 100`

**High Error Rate**:
1. Check metrics: `curl /admin/metrics/c06-provider`
2. Review upstream logs
3. Consider adding more upstreams

### Rollback

```bash
cp /backup/c06-provider.json.bak /etc/llm-gateway/plugins/c06-provider.json
systemctl restart llm-gateway
```

## Version History

- v1.0.0: Initial release (round-robin, weighted, least-conn)
- v1.1.0: Added hot reload and metrics (2026-12-11)

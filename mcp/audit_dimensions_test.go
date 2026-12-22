package mcp

import (
	"context"
	"testing"
)

func TestAuditEventForToolCarriesIdentityAndServiceDimensions(t *testing.T) {
	id := &Identity{
		TenantID: "tenant-a", OrgID: "dept-a", UserID: "alice", KeyID: "key-1", AgentID: "agent-1",
		ApplicationCode: "codex", ClientProfile: "research", WorkloadID: "workload-1",
	}
	adapter := Adapter{Name: "memora", Capability: "memory", Work: []string{"retrieve", "summarize"}, Sensitivity: SensitivityRead}
	tool := &Tool{Name: "search", Sensitivity: SensitivityHigh}
	event := auditEventForTool(context.Background(), id, adapter, tool, AuditEvent{Kind: AuditKindCall})
	if event.TenantID != "tenant-a" || event.OrgID != "dept-a" || event.UserID != "alice" || event.KeyID != "key-1" || event.AgentID != "agent-1" {
		t.Fatalf("identity dimensions = %#v", event)
	}
	if event.ApplicationCode != "codex" || event.ClientProfile != "research" || event.WorkloadID != "workload-1" || event.Team != "dept-a" {
		t.Fatalf("workload dimensions = %#v", event)
	}
	if event.Adapter != "memora" || event.Capability != "memory" || event.Work != "retrieve" || event.Sensitivity != SensitivityHigh {
		t.Fatalf("service dimensions = %#v", event)
	}
}

func TestAnalysisDimensionsKeepWorkloadAndSensitivityDistinct(t *testing.T) {
	values := eventDimensionValues(AuditEvent{
		ClientProfile: "profile-a", WorkloadID: "workload-a", Sensitivity: SensitivityHigh,
	})
	if values[AnalysisDimensionWorkload] != "workload-a" {
		t.Fatalf("workload dimension = %q", values[AnalysisDimensionWorkload])
	}
	if values[AnalysisDimensionSensitivity] != string(SensitivityHigh) {
		t.Fatalf("sensitivity dimension = %q", values[AnalysisDimensionSensitivity])
	}
}
